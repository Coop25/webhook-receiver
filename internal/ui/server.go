package ui

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"webhook-reciver/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

type Config struct {
	Port                string
	BaseURL             string
	PublicWebhookURL    string
	SessionSecret       string
	ReceiverBaseURL     string
	InternalAPIToken    string
	DiscordClientID     string
	DiscordClientSecret string
	DiscordRedirectURL  string
	AllowedUserIDs      []string
	AllowedGuildIDs     []string
	EventStore          *store.Store
}

type Server struct {
	cfg       Config
	templates *template.Template
	sessions  *sessionStore
	client    *http.Client
}

type session struct {
	User      discordUser
	CreatedAt time.Time
}

type sessionStore struct {
	mu       sync.RWMutex
	sessions map[string]session
}

type discordUser struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	GlobalName    string `json:"global_name"`
	Discriminator string `json:"discriminator"`
	Avatar        string `json:"avatar"`
}

type discordGuild struct {
	ID string `json:"id"`
}

func New(cfg Config) (*Server, error) {
	if cfg.SessionSecret == "" {
		return nil, errors.New("SESSION_SECRET is required")
	}
	if cfg.ReceiverBaseURL == "" {
		if cfg.EventStore == nil {
			return nil, errors.New("RECEIVER_BASE_URL is required")
		}
	}
	if cfg.EventStore == nil && cfg.InternalAPIToken == "" {
		return nil, errors.New("INTERNAL_API_TOKEN is required")
	}

	templates, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:       cfg,
		templates: templates,
		sessions: &sessionStore{
			sessions: make(map[string]session),
		},
		client: &http.Client{Timeout: 15 * time.Second},
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("GET /auth/discord/start", s.handleDiscordStart)
	mux.HandleFunc("GET /auth/discord/callback", s.handleDiscordCallback)
	mux.HandleFunc("GET /api/events", s.requireSession(s.handleEvents))
	mux.HandleFunc("GET /api/events/{id}", s.requireSession(s.handleEvent))
	mux.HandleFunc("GET /api/events/stream", s.requireSession(s.handleEventStream))
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	currentSession, ok := s.currentSession(r)
	data := map[string]any{
		"Authenticated":   ok,
		"User":            currentSession.User,
		"DiscordReady":    s.discordReady(),
		"PublicWebhookURL": s.cfg.PublicWebhookURL,
	}

	if err := s.templates.ExecuteTemplate(w, "index.html", data); err != nil {
		http.Error(w, "failed to render page", http.StatusInternalServerError)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/auth/discord/start", http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("session")
	if err == nil {
		if sessionID, ok := s.verifySignedValue(cookie.Value); ok {
			s.sessions.delete(sessionID)
		}
	}

	expired := &http.Cookie{
		Name:     "session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	}
	http.SetCookie(w, expired)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleDiscordStart(w http.ResponseWriter, r *http.Request) {
	if !s.discordReady() {
		http.Error(w, "discord oauth is not configured", http.StatusServiceUnavailable)
		return
	}

	state := randomToken(16)
	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state",
		Value:    s.signedValue(state),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.HasPrefix(s.cfg.BaseURL, "https://"),
		MaxAge:   600,
	})

	values := url.Values{}
	values.Set("client_id", s.cfg.DiscordClientID)
	values.Set("redirect_uri", s.cfg.DiscordRedirectURL)
	values.Set("response_type", "code")
	values.Set("scope", "identify guilds")
	values.Set("state", state)
	http.Redirect(w, r, "https://discord.com/oauth2/authorize?"+values.Encode(), http.StatusFound)
}

func (s *Server) handleDiscordCallback(w http.ResponseWriter, r *http.Request) {
	stateCookie, err := r.Cookie("oauth_state")
	if err != nil {
		http.Error(w, "invalid oauth state", http.StatusBadRequest)
		return
	}

	state, ok := s.verifySignedValue(stateCookie.Value)
	if !ok || r.URL.Query().Get("state") == "" || state != r.URL.Query().Get("state") {
		http.Error(w, "invalid oauth state", http.StatusBadRequest)
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "missing oauth code", http.StatusBadRequest)
		return
	}

	token, err := s.exchangeCode(r.Context(), code)
	if err != nil {
		http.Error(w, "failed to complete discord oauth", http.StatusBadGateway)
		return
	}

	user, err := s.fetchDiscordUser(r.Context(), token)
	if err != nil {
		http.Error(w, "failed to fetch discord user", http.StatusBadGateway)
		return
	}

	if !s.userAllowed(r.Context(), token, user) {
		http.Error(w, "discord account is not allowed", http.StatusForbidden)
		return
	}

	sessionID := randomToken(24)
	s.sessions.put(sessionID, session{
		User:      user,
		CreatedAt: time.Now(),
	})

	http.SetCookie(w, &http.Cookie{
		Name:     "session",
		Value:    s.signedValue(sessionID),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.HasPrefix(s.cfg.BaseURL, "https://"),
		MaxAge:   60 * 60 * 24 * 7,
	})

	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if s.cfg.EventStore != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"events": s.cfg.EventStore.List(100),
		})
		return
	}

	payload, status, err := s.proxyReceiver(r.Context(), "/api/events?limit=100")
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeRawJSON(w, payload)
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	if s.cfg.EventStore != nil {
		event, ok := s.cfg.EventStore.Get(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, event)
		return
	}

	path := "/api/events/" + url.PathEscape(r.PathValue("id"))
	payload, status, err := s.proxyReceiver(r.Context(), path)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeRawJSON(w, payload)
}

func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) {
	if s.cfg.EventStore != nil {
		s.handleDirectEventStream(w, r)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(s.cfg.ReceiverBaseURL, "/")+"/api/events/stream", nil)
	if err != nil {
		http.Error(w, "failed to prepare event stream", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.InternalAPIToken)

	resp, err := s.client.Do(req)
	if err != nil {
		http.Error(w, "failed to reach receiver stream", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		http.Error(w, "receiver stream unavailable", resp.StatusCode)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	buffer := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buffer)
		if n > 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return
			}
			flusher.Flush()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			return
		}
	}
}

func (s *Server) handleDirectEventStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	events := s.cfg.EventStore.List(100)
	for i := len(events) - 1; i >= 0; i-- {
		payload, err := store.EncodeSSE(events[i])
		if err != nil {
			continue
		}
		_, _ = w.Write(payload)
		flusher.Flush()
	}

	ch, cancel := s.cfg.EventStore.Subscribe()
	defer cancel()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-ch:
			payload, err := store.EncodeSSE(event)
			if err != nil {
				continue
			}
			if _, err := w.Write(payload); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.currentSession(r); !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (s *Server) currentSession(r *http.Request) (session, bool) {
	cookie, err := r.Cookie("session")
	if err != nil || cookie.Value == "" {
		return session{}, false
	}
	sessionID, ok := s.verifySignedValue(cookie.Value)
	if !ok {
		return session{}, false
	}
	return s.sessions.get(sessionID)
}

func (s *Server) proxyReceiver(ctx context.Context, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.cfg.ReceiverBaseURL, "/")+path, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.InternalAPIToken)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, errors.New("failed to reach receiver api")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, http.StatusBadGateway, errors.New("failed to read receiver response")
	}
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("receiver returned %s", resp.Status)
	}
	return body, http.StatusOK, nil
}

func (s *Server) exchangeCode(ctx context.Context, code string) (string, error) {
	values := url.Values{}
	values.Set("client_id", s.cfg.DiscordClientID)
	values.Set("client_secret", s.cfg.DiscordClientSecret)
	values.Set("grant_type", "authorization_code")
	values.Set("code", code)
	values.Set("redirect_uri", s.cfg.DiscordRedirectURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://discord.com/api/oauth2/token", strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.AccessToken == "" {
		return "", errors.New("discord did not return an access token")
	}

	return result.AccessToken, nil
}

func (s *Server) fetchDiscordUser(ctx context.Context, token string) (discordUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://discord.com/api/users/@me", nil)
	if err != nil {
		return discordUser{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := s.client.Do(req)
	if err != nil {
		return discordUser{}, err
	}
	defer resp.Body.Close()

	var user discordUser
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return discordUser{}, err
	}
	if user.ID == "" {
		return discordUser{}, errors.New("discord user response was empty")
	}

	return user, nil
}

func (s *Server) userAllowed(ctx context.Context, token string, user discordUser) bool {
	if len(s.cfg.AllowedUserIDs) > 0 && !slices.Contains(s.cfg.AllowedUserIDs, user.ID) {
		return false
	}
	if len(s.cfg.AllowedGuildIDs) == 0 {
		return true
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://discord.com/api/users/@me/guilds", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	var guilds []discordGuild
	if err := json.NewDecoder(resp.Body).Decode(&guilds); err != nil {
		return false
	}

	for _, guild := range guilds {
		if slices.Contains(s.cfg.AllowedGuildIDs, guild.ID) {
			return true
		}
	}

	return false
}

func (s *Server) discordReady() bool {
	return s.cfg.DiscordClientID != "" && s.cfg.DiscordClientSecret != "" && s.cfg.DiscordRedirectURL != ""
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRawJSON(w http.ResponseWriter, payload []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func randomToken(length int) string {
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(bytes)
}

func (s *sessionStore) get(id string) (session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.sessions[s.hash(id)]
	return value, ok
}

func (s *sessionStore) put(id string, value session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[s.hash(id)] = value
}

func (s *sessionStore) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, s.hash(id))
}

func (s *sessionStore) hash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func sign(secret, value string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) signedValue(value string) string {
	return value + "." + sign(s.cfg.SessionSecret, value)
}

func (s *Server) verifySignedValue(value string) (string, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return "", false
	}
	expected := sign(s.cfg.SessionSecret, parts[0])
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return "", false
	}
	return parts[0], true
}
