package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds runtime configuration for the Ollin server.
type Config struct {
	Addr               string
	DatabaseURL        string
	Origin             string
	RPID               string
	TrustProxy         bool
	AdminUsername      string
	AdminPassword      string
	AuditRetentionDays int
}

// Load reads configuration from .env (if present) and environment variables.
func Load() (Config, error) {
	_ = godotenv.Load()

	retentionDays := 90
	if rawRetention := strings.TrimSpace(os.Getenv("AUDIT_RETENTION_DAYS")); rawRetention != "" {
		parsed, err := strconv.Atoi(rawRetention)
		if err != nil || parsed < 0 {
			return Config{}, fmt.Errorf("AUDIT_RETENTION_DAYS must be a non-negative integer")
		}
		retentionDays = parsed
	}

	origin := envOrDefault("ORIGIN", "http://localhost:8080")
	cfg := Config{
		Addr:               envOrDefault("ADDR", ":8080"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		Origin:             origin,
		RPID:               envOrDefault("RP_ID", DefaultRPID(origin)),
		TrustProxy:         strings.EqualFold(os.Getenv("TRUST_PROXY"), "true"),
		AdminUsername:      os.Getenv("ADMIN_USERNAME"),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
		AuditRetentionDays: retentionDays,
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}

	return cfg, nil
}

// DefaultRPID derives a WebAuthn Relying Party ID from an origin URL, falling back to "localhost".
func DefaultRPID(origin string) string {
	u, err := url.Parse(origin)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "localhost"
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
