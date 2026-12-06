package config

import "testing"

func TestLoadAuditRetentionDays(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/ollin?sslmode=disable")

	t.Run("defaults to 90 when unset", func(t *testing.T) {
		t.Setenv("AUDIT_RETENTION_DAYS", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.AuditRetentionDays != 90 {
			t.Fatalf("AuditRetentionDays = %d, want 90", cfg.AuditRetentionDays)
		}
	})

	t.Run("parses custom positive integer", func(t *testing.T) {
		t.Setenv("AUDIT_RETENTION_DAYS", "30")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.AuditRetentionDays != 30 {
			t.Fatalf("AuditRetentionDays = %d, want 30", cfg.AuditRetentionDays)
		}
	})

	t.Run("allows 0 to disable pruning", func(t *testing.T) {
		t.Setenv("AUDIT_RETENTION_DAYS", "0")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.AuditRetentionDays != 0 {
			t.Fatalf("AuditRetentionDays = %d, want 0", cfg.AuditRetentionDays)
		}
	})

		t.Run("rejects negative or non-numeric values", func(t *testing.T) {
		for _, val := range []string{"-5", "abc"} {
			t.Setenv("AUDIT_RETENTION_DAYS", val)
			if _, err := Load(); err == nil {
				t.Fatalf("Load() with AUDIT_RETENTION_DAYS=%q expected error, got nil", val)
			}
		}
	})
}

func TestLoadDomainAndSuiteOrigins(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/ollin?sslmode=disable")

	t.Run("preserves single-origin defaults when DOMAIN is unset", func(t *testing.T) {
		t.Setenv("DOMAIN", "")
		t.Setenv("ORIGIN", "https://home.example.com")
		t.Setenv("RP_ID", "")
		t.Setenv("ADDR", ":8080")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Domain != "" {
			t.Fatalf("Domain = %q, want empty", cfg.Domain)
		}
		if cfg.Origin != "https://home.example.com" {
			t.Fatalf("Origin = %q, want https://home.example.com", cfg.Origin)
		}
		if cfg.RPID != "home.example.com" {
			t.Fatalf("RPID = %q, want home.example.com", cfg.RPID)
		}
		if cfg.CookieDomain() != "" {
			t.Fatalf("CookieDomain() = %q, want empty", cfg.CookieDomain())
		}
		gotOrigins := cfg.EffectiveOrigins()
		wantOrigins := []string{"https://home.example.com"}
		if len(gotOrigins) != len(wantOrigins) || gotOrigins[0] != wantOrigins[0] {
			t.Fatalf("EffectiveOrigins() = %v, want %v", gotOrigins, wantOrigins)
		}
	})

	t.Run("derives production https suite origins and RP_ID from DOMAIN", func(t *testing.T) {
		t.Setenv("DOMAIN", "example.com")
		t.Setenv("ORIGIN", "")
		t.Setenv("RP_ID", "")
		t.Setenv("ADDR", ":8080")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Domain != "example.com" {
			t.Fatalf("Domain = %q, want example.com", cfg.Domain)
		}
		if cfg.Origin != "https://ollin.example.com" {
			t.Fatalf("Origin = %q, want https://ollin.example.com", cfg.Origin)
		}
		if cfg.RPID != "example.com" {
			t.Fatalf("RPID = %q, want example.com", cfg.RPID)
		}
		if cfg.CookieDomain() != ".example.com" {
			t.Fatalf("CookieDomain() = %q, want .example.com", cfg.CookieDomain())
		}
		wantOrigins := []string{
			"https://ollin.example.com",
			"https://notes.example.com",
			"https://calendar.example.com",
		}
		gotOrigins := cfg.EffectiveOrigins()
		if len(gotOrigins) != len(wantOrigins) {
			t.Fatalf("EffectiveOrigins() = %v, want %v", gotOrigins, wantOrigins)
		}
		for i := range wantOrigins {
			if gotOrigins[i] != wantOrigins[i] {
				t.Fatalf("EffectiveOrigins()[%d] = %q, want %q", i, gotOrigins[i], wantOrigins[i])
			}
		}
	})

	t.Run("derives http localhost suite origins with port when DOMAIN=localhost", func(t *testing.T) {
		t.Setenv("DOMAIN", "localhost")
		t.Setenv("ORIGIN", "")
		t.Setenv("RP_ID", "")
		t.Setenv("ADDR", ":9090")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Origin != "http://ollin.localhost:9090" {
			t.Fatalf("Origin = %q, want http://ollin.localhost:9090", cfg.Origin)
		}
		if cfg.RPID != "localhost" {
			t.Fatalf("RPID = %q, want localhost", cfg.RPID)
		}
		if cfg.CookieDomain() != ".localhost" {
			t.Fatalf("CookieDomain() = %q, want .localhost", cfg.CookieDomain())
		}
		wantOrigins := []string{
			"http://ollin.localhost:9090",
			"http://notes.localhost:9090",
			"http://calendar.localhost:9090",
		}
		gotOrigins := cfg.EffectiveOrigins()
		if len(gotOrigins) != len(wantOrigins) {
			t.Fatalf("EffectiveOrigins() = %v, want %v", gotOrigins, wantOrigins)
		}
		for i := range wantOrigins {
			if gotOrigins[i] != wantOrigins[i] {
				t.Fatalf("EffectiveOrigins()[%d] = %q, want %q", i, gotOrigins[i], wantOrigins[i])
			}
		}
	})

	t.Run("allows explicit RP_ID override when DOMAIN is set", func(t *testing.T) {
		t.Setenv("DOMAIN", "example.com")
		t.Setenv("ORIGIN", "")
		t.Setenv("RP_ID", "auth.example.com")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.RPID != "auth.example.com" {
			t.Fatalf("RPID = %q, want auth.example.com", cfg.RPID)
		}
	})
}
