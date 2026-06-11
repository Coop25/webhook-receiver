package main

import (
	"log"
	"net/http"
	"os"
	"strings"

	"webhook-reciver/internal/ui"
)

func main() {
	cfg := ui.Config{
		Port:                envOrDefault("UI_PORT", "7001"),
		BaseURL:             envOrDefault("UI_BASE_URL", "http://localhost:7001"),
		PublicWebhookURL:    envOrDefault("PUBLIC_WEBHOOK_URL", "http://localhost:7000"),
		SessionSecret:       os.Getenv("SESSION_SECRET"),
		ReceiverBaseURL:     envOrDefault("RECEIVER_BASE_URL", "http://receiver:8080"),
		InternalAPIToken:    os.Getenv("INTERNAL_API_TOKEN"),
		DiscordClientID:     os.Getenv("DISCORD_CLIENT_ID"),
		DiscordClientSecret: os.Getenv("DISCORD_CLIENT_SECRET"),
		DiscordRedirectURL:  os.Getenv("DISCORD_REDIRECT_URL"),
		AllowedUserIDs:      splitCSV(os.Getenv("DISCORD_ALLOWED_USER_IDS")),
		AllowedGuildIDs:     splitCSV(os.Getenv("DISCORD_ALLOWED_GUILD_IDS")),
	}

	server, err := ui.New(cfg)
	if err != nil {
		log.Fatalf("failed to start ui: %v", err)
	}

	log.Printf("ui listening on :%s", cfg.Port)
	if err := http.ListenAndServe(":"+cfg.Port, server.Handler()); err != nil {
		log.Fatalf("ui stopped: %v", err)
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
