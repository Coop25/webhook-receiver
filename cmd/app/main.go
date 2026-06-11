package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"

	"webhook-reciver/internal/receiver"
	"webhook-reciver/internal/store"
	"webhook-reciver/internal/ui"
)

func main() {
	receiverCfg := receiver.Config{
		Port:             envOrDefault("RECEIVER_PORT", "7000"),
		InternalAPIToken: os.Getenv("INTERNAL_API_TOKEN"),
	}

	uiCfg := ui.Config{
		Port:                envOrDefault("UI_PORT", "7001"),
		BaseURL:             envOrDefault("UI_BASE_URL", "http://localhost:7001"),
		PublicWebhookURL:    envOrDefault("PUBLIC_WEBHOOK_URL", "http://localhost:7000"),
		SessionSecret:       os.Getenv("SESSION_SECRET"),
		InternalAPIToken:    os.Getenv("INTERNAL_API_TOKEN"),
		DiscordClientID:     os.Getenv("DISCORD_CLIENT_ID"),
		DiscordClientSecret: os.Getenv("DISCORD_CLIENT_SECRET"),
		DiscordRedirectURL:  os.Getenv("DISCORD_REDIRECT_URL"),
		AllowedUserIDs:      splitCSV(os.Getenv("DISCORD_ALLOWED_USER_IDS")),
		AllowedGuildIDs:     splitCSV(os.Getenv("DISCORD_ALLOWED_GUILD_IDS")),
	}

	sharedStore := store.New()

	receiverServer, err := receiver.NewWithStore(receiverCfg, sharedStore)
	if err != nil {
		log.Fatalf("failed to start receiver: %v", err)
	}

	uiCfg.EventStore = sharedStore
	uiServer, err := ui.New(uiCfg)
	if err != nil {
		log.Fatalf("failed to start ui: %v", err)
	}

	errCh := make(chan error, 2)

	go serve("receiver", ":"+receiverCfg.Port, receiverServer.Handler(), errCh)
	go serve("ui", ":"+uiCfg.Port, uiServer.Handler(), errCh)

	if err := <-errCh; err != nil {
		log.Fatal(err)
	}
}

func serve(name, addr string, handler http.Handler, errCh chan<- error) {
	log.Printf("%s listening on %s", name, addr)
	if err := http.ListenAndServe(addr, handler); err != nil && !errors.Is(err, http.ErrServerClosed) {
		errCh <- err
	}
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func splitCSV(value string) []string {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}
