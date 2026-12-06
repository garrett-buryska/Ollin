package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

var suiteSubdomains = []string{"ollin", "notes", "calendar"}

// Config holds runtime configuration for the Ollin server.
type Config struct {
	Addr               string
	DatabaseURL        string
	Domain             string
	Origin             string
	RPID               string
	TrustProxy         bool
	AdminUsername      string
	AdminPassword      string
	AuditRetentionDays int
	DockerSocket       string
	CaddyAdminURL      string
	CoreInternalURL    string
	AppNetwork         string
	CatalogURL         string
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

	addr := envOrDefault("ADDR", ":8080")
	domain := normalizeDomain(os.Getenv("DOMAIN"))

	var origin string
	var defaultRPID string
	if domain != "" {
		suite := deriveSuiteOrigins(domain, addr)
		origin = envOrDefault("ORIGIN", suite[0])
		defaultRPID = domain
	} else {
		origin = envOrDefault("ORIGIN", "http://localhost:8080")
		defaultRPID = DefaultRPID(origin)
	}

	cfg := Config{
		Addr:               addr,
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		Domain:             domain,
		Origin:             origin,
		RPID:               envOrDefault("RP_ID", defaultRPID),
		TrustProxy:         strings.EqualFold(os.Getenv("TRUST_PROXY"), "true"),
		AdminUsername:      os.Getenv("ADMIN_USERNAME"),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
		AuditRetentionDays: retentionDays,
		DockerSocket:       envOrDefault("DOCKER_SOCKET", "/var/run/docker.sock"),
		CaddyAdminURL:      strings.TrimRight(envOrDefault("CADDY_ADMIN_URL", "http://host.docker.internal:2019"), "/"),
		CoreInternalURL:    strings.TrimRight(os.Getenv("OLLIN_CORE_URL"), "/"),
		AppNetwork:         strings.TrimSpace(os.Getenv("APP_DOCKER_NETWORK")),
		CatalogURL:         strings.TrimSpace(os.Getenv("CATALOG_URL")),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}

	return cfg, nil
}

// AppOrigin returns the public origin URL for an attached App subdomain.
func (c Config) AppOrigin(subdomain string, hostPort int) string {
	d := normalizeDomain(c.Domain)
	sub := strings.ToLower(strings.TrimSpace(subdomain))
	if d != "" && sub != "" {
		if d == "localhost" {
			return fmt.Sprintf("http://%s.%s:%s", sub, d, portFromAddr(c.Addr))
		}
		return fmt.Sprintf("https://%s.%s", sub, d)
	}
	if hostPort > 0 {
		return fmt.Sprintf("http://127.0.0.1:%d", hostPort)
	}
	return c.OllinOrigin()
}

// CoreURL returns the internal base URL that attached App containers use to reach Ollin Core.
func (c Config) CoreURL() string {
	if u := strings.TrimRight(strings.TrimSpace(c.CoreInternalURL), "/"); u != "" {
		return u
	}
	return fmt.Sprintf("http://host.docker.internal:%s", portFromAddr(c.Addr))
}

// AppHost returns the hostname (<subdomain>.<domain>) for Caddy routing.
func (c Config) AppHost(subdomain string) string {
	d := normalizeDomain(c.Domain)
	sub := strings.ToLower(strings.TrimSpace(subdomain))
	if d == "" {
		d = "localhost"
	}
	if sub == "" {
		return d
	}
	return sub + "." + d
}

// OllinOrigin returns the primary Ollin app origin ("https://ollin.<domain>" or
// "http://ollin.localhost:<port>" when Domain is set, otherwise Origin).
func (c Config) OllinOrigin() string {
	if d := normalizeDomain(c.Domain); d != "" {
		return deriveSuiteOrigins(d, c.Addr)[0]
	}
	return strings.TrimRight(c.Origin, "/")
}

// IsAllowedRedirectHost reports whether host is permitted as a forward-auth
// post-login redirect target (matching *.<Domain> or *.<localhost> in local dev).
func (c Config) IsAllowedRedirectHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}

	if d := normalizeDomain(c.Domain); d != "" {
		return h == d || strings.HasSuffix(h, "."+d)
	}

	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if c.Origin != "" && strings.EqualFold(h, DefaultRPID(c.Origin)) {
		return true
	}
	return false
}

// CookieDomain returns the parent-domain cookie attribute (".<domain>") when Domain
// is configured and is not a bare IP address, or "" for host-only cookies.
func (c Config) CookieDomain() string {
	d := normalizeDomain(c.Domain)
	if d == "" || net.ParseIP(d) != nil {
		return ""
	}
	return "." + d
}

// EffectiveRPID returns the configured RPID, or derives it from Domain or Origin.
func (c Config) EffectiveRPID() string {
	if rpID := strings.TrimSpace(c.RPID); rpID != "" {
		return rpID
	}
	if d := normalizeDomain(c.Domain); d != "" {
		return d
	}
	return DefaultRPID(c.Origin)
}

// EffectiveOrigins returns all allowed origins for the configured suite or single-origin deployment.
func (c Config) EffectiveOrigins() []string {
	d := normalizeDomain(c.Domain)
	if d == "" {
		if c.Origin == "" {
			return nil
		}
		return []string{c.Origin}
	}

	origins := deriveSuiteOrigins(d, c.Addr)
	if c.Origin != "" && !slices.ContainsFunc(origins, func(s string) bool {
		return strings.EqualFold(s, c.Origin)
	}) {
		origins = append(origins, c.Origin)
	}
	return origins
}

func normalizeDomain(raw string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), ".")
}

func deriveSuiteOrigins(domain, addr string) []string {
	scheme := "https"
	portSuffix := ""
	if domain == "localhost" {
		scheme = "http"
		portSuffix = ":" + portFromAddr(addr)
	}
	origins := make([]string, 0, len(suiteSubdomains))
	for _, sub := range suiteSubdomains {
		origins = append(origins, fmt.Sprintf("%s://%s.%s%s", scheme, sub, domain, portSuffix))
	}
	return origins
}

func portFromAddr(addr string) string {
	if _, port, err := net.SplitHostPort(strings.TrimSpace(addr)); err == nil && port != "" {
		return port
	}
	return "8080"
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
