package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func TestCLIResetAdmin(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://localhost:5432/ollin_test?sslmode=disable"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	if _, err := pool.Exec(ctx, "TRUNCATE TABLE invites, webauthn_challenges, passkeys, recovery_codes, sessions, members RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	if err := db.SeedAdmin(ctx, pool, "admin", "old-password-123"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	// Simulate enrolled TOTP, passkey, recovery code, and active session for admin
	var adminID string
	if err := pool.QueryRow(ctx, `
		UPDATE members
		SET totp_secret = 'JBSWY3DPEHPK3PXP', totp_enrolled_at = now(), disabled_at = now()
		WHERE role = 'admin'
		RETURNING id::text
	`).Scan(&adminID); err != nil {
		t.Fatalf("update admin: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO recovery_codes (member_id, code_hash) VALUES ($1, 'hash1')`, adminID); err != nil {
		t.Fatalf("insert recovery code: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO passkeys (member_id, credential_id, credential, label) VALUES ($1, '\x0102', '{}', 'YubiKey')`, adminID); err != nil {
		t.Fatalf("insert passkey: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash, member_id, state, expires_at) VALUES ('tok1', $1, 'authenticated', $2)`, adminID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	t.Setenv("DATABASE_URL", dbURL)
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "new-recovered-password")

	var stdout bytes.Buffer
	if err := run(ctx, []string{"reset-admin"}, &stdout); err != nil {
		t.Fatalf("run reset-admin: %v", err)
	}
	if !strings.Contains(stdout.String(), "reset") {
		t.Fatalf("expected reset confirmation in stdout, got %q", stdout.String())
	}

	// Verify password updated, TOTP/disabled cleared, and dependent auth rows deleted
	var hash string
	var totpSecret *string
	var totpEnrolledAt, disabledAt *time.Time
	if err := pool.QueryRow(ctx, `
		SELECT password_hash, totp_secret, totp_enrolled_at, disabled_at
		FROM members WHERE id = $1
	`, adminID).Scan(&hash, &totpSecret, &totpEnrolledAt, &disabledAt); err != nil {
		t.Fatalf("query admin after reset: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("new-recovered-password")); err != nil {
		t.Fatalf("password was not updated: %v", err)
	}
	if totpSecret != nil || totpEnrolledAt != nil || disabledAt != nil {
		t.Fatalf("expected totp and disabled_at cleared, got secret=%v enrolled=%v disabled=%v", totpSecret, totpEnrolledAt, disabledAt)
	}

	for _, table := range []string{"recovery_codes", "passkeys", "sessions"} {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE member_id = $1", adminID).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("expected 0 rows in %s after reset-admin, got %d", table, count)
		}
	}

	if err := run(ctx, []string{"unknown-cmd"}, &stdout); err == nil {
		t.Fatal("expected error for unknown subcommand")
	}
}
