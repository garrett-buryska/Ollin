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
