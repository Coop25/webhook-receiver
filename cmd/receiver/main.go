package main

import (
	"log"
	"net/http"
	"os"

	"webhook-reciver/internal/receiver"
)

func main() {
	cfg := receiver.Config{
		Port:             envOrDefault("RECEIVER_PORT", "7000"),
		InternalAPIToken: os.Getenv("INTERNAL_API_TOKEN"),
	}

	server, err := receiver.New(cfg)
	if err != nil {
		log.Fatalf("failed to start receiver: %v", err)
	}

	log.Printf("receiver listening on :%s", cfg.Port)
	if err := http.ListenAndServe(":"+cfg.Port, server.Handler()); err != nil {
		log.Fatalf("receiver stopped: %v", err)
	}
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
