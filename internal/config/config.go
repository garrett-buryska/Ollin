package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds runtime configuration for the Ollin server.
type Config struct {
	Addr          string
	DatabaseURL   string
	Origin        string
	TrustProxy    bool
	AdminUsername string
	AdminPassword string
}

// Load reads configuration from .env (if present) and environment variables.
func Load() (Config, error) {
	_ = godotenv.Load()

	cfg := Config{
		Addr:          envOrDefault("ADDR", ":8080"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		Origin:        envOrDefault("ORIGIN", "http://localhost:8080"),
		TrustProxy:    strings.EqualFold(os.Getenv("TRUST_PROXY"), "true"),
		AdminUsername: os.Getenv("ADMIN_USERNAME"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}

	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
