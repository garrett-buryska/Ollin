package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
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

type cliFakeDocker struct {
	pulledImages   []string
	pullErrByImage map[string]error
	nextN          int
}

func (f *cliFakeDocker) PullImage(_ context.Context, image string) error {
	f.pulledImages = append(f.pulledImages, image)
	if err, ok := f.pullErrByImage[image]; ok {
		return err
	}
	return nil
}

func (f *cliFakeDocker) CreateContainer(_ context.Context, spec apps.ContainerSpec) (string, error) {
	f.nextN++
	return "ctr-" + spec.Name + "-" + string(rune('0'+f.nextN)), nil
}

func (f *cliFakeDocker) StartContainer(_ context.Context, _ string) error   { return nil }
func (f *cliFakeDocker) StopContainer(_ context.Context, _ string) error    { return nil }
func (f *cliFakeDocker) RestartContainer(_ context.Context, _ string) error { return nil }
func (f *cliFakeDocker) InspectContainer(_ context.Context, _ string) (apps.ContainerStatus, error) {
	return apps.ContainerStatus{State: "running", Running: true, Image: "sha256:pre"}, nil
}
func (f *cliFakeDocker) InspectImage(_ context.Context, imageRef string) (apps.ImageInfo, error) {
	return apps.ImageInfo{ID: "sha256:pre", RepoDigests: []string{imageRef + "@sha256:pre"}}, nil
}
func (f *cliFakeDocker) ContainerLogs(_ context.Context, _ string, _ int) (string, error) {
	return "", nil
}
func (f *cliFakeDocker) RemoveContainer(_ context.Context, _ string) error { return nil }
func (f *cliFakeDocker) RemoveVolume(_ context.Context, _ string) error    { return nil }

type cliFakeCaddy struct{}

func (f *cliFakeCaddy) UpsertAppRoute(_ context.Context, _ apps.CaddyRoute) error { return nil }
func (f *cliFakeCaddy) RemoveAppRoute(_ context.Context, _ string) error          { return nil }

func TestCLIUpdateApps(t *testing.T) {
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
	if _, err := pool.Exec(ctx, "TRUNCATE TABLE audit_entries, installed_apps, invites, webauthn_challenges, passkeys, recovery_codes, sessions, members RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}
	if err := db.SeedAdmin(ctx, pool, "admin", "admin-password-123"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	t.Setenv("DATABASE_URL", dbURL)
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "admin-password-123")

	docker := &cliFakeDocker{}
	caddy := &cliFakeCaddy{}
	factory := func(p *pgxpool.Pool, c config.Config) *apps.Manager {
		return apps.NewManager(p, c, docker, caddy)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	mgr := factory(pool, cfg)
	actor := apps.Actor{Username: "admin", IsAdmin: true}
	if _, err := mgr.AttachRawOCI(ctx, actor, apps.AttachRawOCIInput{
		Name:          "Notes",
		Subdomain:     "notes",
		Image:         "ollin/notes:latest",
		ContainerPort: 3000,
	}); err != nil {
		t.Fatalf("attach notes: %v", err)
	}
	if _, err := mgr.AttachRawOCI(ctx, actor, apps.AttachRawOCIInput{
		Name:          "Broken",
		Subdomain:     "broken",
		Image:         "ollin/broken:latest",
		ContainerPort: 4000,
	}); err != nil {
		t.Fatalf("attach broken: %v", err)
	}

	// 1. Target single slug that succeeds while broken would fail.
	docker.pulledImages = nil
	docker.pullErrByImage = map[string]error{
		"ollin/broken:latest": os.ErrNotExist,
	}
	var stdout bytes.Buffer
	if err := runWithDeps(ctx, []string{"update-apps", "notes"}, &stdout, factory); err != nil {
		t.Fatalf("update-apps notes failed: %v", err)
	}
	if len(docker.pulledImages) != 1 || docker.pulledImages[0] != "ollin/notes:latest" {
		t.Fatalf("expected only notes image pulled, got %v", docker.pulledImages)
	}
	if !strings.Contains(stdout.String(), "notes") || !strings.Contains(stdout.String(), "succeeded") {
		t.Fatalf("expected notes succeeded in stdout, got %q", stdout.String())
	}

	// 2. Update all: partial failure must return an error (non-zero exit) and print summary.
	stdout.Reset()
	docker.pulledImages = nil
	err = runWithDeps(ctx, []string{"update-apps"}, &stdout, factory)
	if err == nil {
		t.Fatal("expected error from update-apps when an app fails")
	}
	if !strings.Contains(stdout.String(), "notes") || !strings.Contains(stdout.String(), "broken") {
		t.Fatalf("expected both apps in summary stdout, got %q", stdout.String())
	}

	// 3. Unknown slug must return an error.
	stdout.Reset()
	if err := runWithDeps(ctx, []string{"update-apps", "missing-app"}, &stdout, factory); err == nil {
		t.Fatal("expected error for unknown slug")
	}
}
