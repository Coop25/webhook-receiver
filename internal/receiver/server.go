package receiver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"webhook-reciver/internal/models"
	"webhook-reciver/internal/store"
)

type Config struct {
	Port             string
	InternalAPIToken string
}

type Server struct {
	cfg   Config
	store *store.Store
}

func New(cfg Config) (*Server, error) {
	return NewWithStore(cfg, nil)
}

func NewWithStore(cfg Config, sharedStore *store.Store) (*Server, error) {
	if sharedStore == nil {
		sharedStore = store.New()
	}

	return &Server{
		cfg:   cfg,
		store: sharedStore,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/events", s.withInternalAuth(s.handleListEvents))
	mux.HandleFunc("GET /api/events/{id}", s.withInternalAuth(s.handleGetEvent))
	mux.HandleFunc("GET /api/events/stream", s.withInternalAuth(s.handleStreamEvents))
	mux.HandleFunc("/", s.handleCapture)
	return withRequestLogging(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"events":       s.store.Count(),
		"subscribers":  s.store.SubscriberCount(),
		"loggingAlive": s.store.SubscriberCount() > 0,
	})
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		fmt.Sscanf(raw, "%d", &limit)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"events": s.store.List(limit),
	})
}

func (s *Server) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	event, ok := s.store.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}

	writeJSON(w, http.StatusOK, event)
}

func (s *Server) handleStreamEvents(w http.ResponseWriter, r *http.Request) {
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

	events := s.store.List(100)
	for i := len(events) - 1; i >= 0; i-- {
		payload, err := store.EncodeSSE(events[i])
		if err != nil {
			continue
		}
		_, _ = w.Write(payload)
		flusher.Flush()
	}

	ch, cancel := s.store.Subscribe()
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

func (s *Server) handleCapture(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	sum := sha256.Sum256(body)
	event := models.Event{
		ID:               randomID(),
		ReceivedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		Method:           r.Method,
		Scheme:           requestScheme(r),
		Host:             r.Host,
		Path:             r.URL.Path,
		RawPath:          r.URL.EscapedPath(),
		RawQuery:         r.URL.RawQuery,
		Query:            r.URL.Query(),
		RemoteAddr:       hostOnly(r.RemoteAddr),
		ForwardedFor:     splitAndTrim(r.Header.Values("X-Forwarded-For")),
		ForwardedProto:   r.Header.Get("X-Forwarded-Proto"),
		ForwardedHost:    r.Header.Get("X-Forwarded-Host"),
		CFConnectingIP:   r.Header.Get("CF-Connecting-IP"),
		Country:          r.Header.Get("CF-IPCountry"),
		City:             r.Header.Get("CF-IPCity"),
		Region:           r.Header.Get("CF-Region"),
		RayID:            r.Header.Get("CF-Ray"),
		UserAgent:        r.UserAgent(),
		ContentLength:    r.ContentLength,
		TransferEncoding: append([]string(nil), r.TransferEncoding...),
		Headers:          cloneHeaders(r.Header),
		BodyBase64:       base64.StdEncoding.EncodeToString(body),
		BodyPreview:      previewBody(body),
		BodySHA256:       hex.EncodeToString(sum[:]),
	}

	s.store.Append(event)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"eventId":    event.ID,
		"receivedAt": event.ReceivedAt,
		"logged":     s.store.SubscriberCount() > 0,
	})
}

func (s *Server) withInternalAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.InternalAPIToken == "" {
			http.Error(w, "internal api token is not configured", http.StatusServiceUnavailable)
			return
		}

		expected := "Bearer " + s.cfg.InternalAPIToken
		if r.Header.Get("Authorization") != expected {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		next(w, r)
	}
}

func withRequestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Printf("%s %s %s from %s\n", time.Now().Format(time.RFC3339), r.Method, r.URL.RequestURI(), r.RemoteAddr)
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func cloneHeaders(headers http.Header) map[string][]string {
	cloned := make(map[string][]string, len(headers))
	for key, values := range headers {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}

func splitAndTrim(values []string) []string {
	var result []string
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			item = strings.TrimSpace(item)
			if item != "" {
				result = append(result, item)
			}
		}
	}
	return result
}

func previewBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}

	if utf8.Valid(body) {
		text := string(body)
		if len(text) > 4000 {
			return text[:4000] + "...(truncated)"
		}
		return text
	}

	return "(binary body; inspect base64 field)"
}

func requestScheme(r *http.Request) string {
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		return proto
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func hostOnly(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

func randomID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
