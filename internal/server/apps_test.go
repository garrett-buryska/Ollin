package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
)

type fakeDockerClient struct {
	pulledImages   []string
	createdSpecs   []apps.ContainerSpec
	startedIDs     []string
	stoppedIDs     []string
	removedIDs     []string
	removedVolumes []string
	pullErr        error
	createErr      error
	startErr       error
	nextContainerN int
}

func (f *fakeDockerClient) PullImage(_ context.Context, image string) error {
	f.pulledImages = append(f.pulledImages, image)
	return f.pullErr
}

func (f *fakeDockerClient) CreateContainer(_ context.Context, spec apps.ContainerSpec) (string, error) {
	f.createdSpecs = append(f.createdSpecs, spec)
	if f.createErr != nil {
		return "", f.createErr
	}
	f.nextContainerN++
	return "ctr-" + spec.Name, nil
}

func (f *fakeDockerClient) StartContainer(_ context.Context, containerID string) error {
	f.startedIDs = append(f.startedIDs, containerID)
	return f.startErr
}

func (f *fakeDockerClient) StopContainer(_ context.Context, containerID string) error {
	f.stoppedIDs = append(f.stoppedIDs, containerID)
	return nil
}

func (f *fakeDockerClient) RemoveContainer(_ context.Context, containerID string) error {
	f.removedIDs = append(f.removedIDs, containerID)
	return nil
}

func (f *fakeDockerClient) RemoveVolume(_ context.Context, volumeName string) error {
	f.removedVolumes = append(f.removedVolumes, volumeName)
	return nil
}

type fakeCaddyClient struct {
	upserted []apps.CaddyRoute
	removed  []string
	upsertErr error
}

func (f *fakeCaddyClient) UpsertAppRoute(_ context.Context, route apps.CaddyRoute) error {
	f.upserted = append(f.upserted, route)
	return f.upsertErr
}

func (f *fakeCaddyClient) RemoveAppRoute(_ context.Context, routeID string) error {
	f.removed = append(f.removed, routeID)
	return nil
}

func setupTestAppsServer(t *testing.T, docker apps.DockerClient, caddy apps.CaddyClient) (http.Handler, *pgxpool.Pool, *apps.Manager) {
	t.Helper()

	ctx := context.Background()
	dbURL := "postgres://localhost:5432/ollin_test?sslmode=disable"
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	if _, err := pool.Exec(ctx, "TRUNCATE TABLE installed_apps, audit_entries, invites, webauthn_challenges, sessions, members RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	cfg := config.Config{
		Addr:          ":8080",
		DatabaseURL:   dbURL,
		Domain:        "example.com",
		Origin:        "https://ollin.example.com",
		RPID:          "example.com",
		TrustProxy:    true,
		AdminUsername: "admin",
		AdminPassword: "correct-horse-battery-staple",
	}
	if err := db.SeedAdmin(ctx, pool, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	mgr := apps.NewManager(pool, cfg, docker, caddy)
	h := server.NewWithDeps(pool, cfg, server.Deps{Apps: mgr})
	return h, pool, mgr
}

func TestAttachRawOCIAppAndMemberLauncher(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	// Attach a raw OCI app.
	payload := map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:v1.10",
		"container_port": 80,
		"env":            map[string]string{"WHOAMI_NAME": "OllinTest"},
		"volumes":        []string{"/tmp/whoami:/data"},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var attached struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attached); err != nil {
		t.Fatalf("decode attach response: %v", err)
	}
	if attached.App.Subdomain != "whoami" {
		t.Fatalf("subdomain = %q, want whoami", attached.App.Subdomain)
	}
	if attached.App.HostPort != 8081 {
		t.Fatalf("host_port = %d, want 8081", attached.App.HostPort)
	}
	if attached.App.Status != "running" {
		t.Fatalf("status = %q, want running", attached.App.Status)
	}
	if attached.App.URL != "https://whoami.example.com" {
		t.Fatalf("url = %q, want https://whoami.example.com", attached.App.URL)
	}
	if attached.App.AuthMode != "proxy_only" {
		t.Fatalf("auth_mode = %q, want proxy_only", attached.App.AuthMode)
	}

	if len(docker.pulledImages) != 1 || docker.pulledImages[0] != "traefik/whoami:v1.10" {
		t.Fatalf("pulledImages = %v", docker.pulledImages)
	}
	if len(docker.createdSpecs) != 1 || docker.createdSpecs[0].HostPort != 8081 || docker.createdSpecs[0].ContainerPort != 80 {
		t.Fatalf("createdSpecs = %+v", docker.createdSpecs)
	}
	if len(caddy.upserted) != 1 || caddy.upserted[0].Host != "whoami.example.com" || caddy.upserted[0].Upstream != "127.0.0.1:8081" {
		t.Fatalf("caddy upserted = %+v", caddy.upserted)
	}

	// Create a non-admin Member and verify GET /api/apps returns running Apps while admin endpoints are forbidden.
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	memberAppsReq := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	memberAppsReq.AddCookie(memberCookie)
	memberAppsRec := httptest.NewRecorder()
	handler.ServeHTTP(memberAppsRec, memberAppsReq)
	if memberAppsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps status = %d, body = %s", memberAppsRec.Code, memberAppsRec.Body.String())
	}
	var launcherResp struct {
		Apps []apps.App `json:"apps"`
	}
	_ = json.Unmarshal(memberAppsRec.Body.Bytes(), &launcherResp)
	if len(launcherResp.Apps) != 1 || launcherResp.Apps[0].URL != "https://whoami.example.com" {
		t.Fatalf("launcher apps = %+v", launcherResp.Apps)
	}

	forbiddenReq := httptest.NewRequest(http.MethodGet, "/api/admin/apps", nil)
	forbiddenReq.AddCookie(memberCookie)
	forbiddenRec := httptest.NewRecorder()
	handler.ServeHTTP(forbiddenRec, forbiddenReq)
	if forbiddenRec.Code != http.StatusForbidden {
		t.Fatalf("member GET /api/admin/apps status = %d, want 403", forbiddenRec.Code)
	}

	unauthReq := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/apps status = %d, want 401", unauthRec.Code)
	}
}

func TestAttachAppSubdomainValidation(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	postApp := func(subdomain string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"subdomain":      subdomain,
			"image":          "nginx:alpine",
			"container_port": 80,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := postApp("ollin"); rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved subdomain 'ollin' status = %d, want 400", rec.Code)
	}
	if rec := postApp("bad_slug!"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid subdomain status = %d, want 400", rec.Code)
	}
	if rec := postApp("notes"); rec.Code != http.StatusCreated {
		t.Fatalf("first 'notes' status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	if rec := postApp("notes"); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate 'notes' status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
}

func TestAttachAppRollbackOnFailures(t *testing.T) {
	t.Run("rolls back DB row when pull fails", func(t *testing.T) {
		docker := &fakeDockerClient{pullErr: errors.New("registry unreachable")}
		caddy := &fakeCaddyClient{}
		handler, _, _ := setupTestAppsServer(t, docker, caddy)
		_, _, adminCookie := enrollAdminTOTP(t, handler)

		body, _ := json.Marshal(map[string]any{
			"subdomain":      "files",
			"image":          "filebrowser/filebrowser:latest",
			"container_port": 80,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("pull failure status = %d, want 502", rec.Code)
		}

		// Retry with pull working: subdomain must be free because rollback deleted the row.
		docker.pullErr = nil
		retryReq := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		retryReq.Header.Set("Content-Type", "application/json")
		retryReq.AddCookie(adminCookie)
		retryRec := httptest.NewRecorder()
		handler.ServeHTTP(retryRec, retryReq)
		if retryRec.Code != http.StatusCreated {
			t.Fatalf("retry after rollback status = %d, want 201 (%s)", retryRec.Code, retryRec.Body.String())
		}
	})

	t.Run("removes container and DB row when Caddy sync fails", func(t *testing.T) {
		docker := &fakeDockerClient{}
		caddy := &fakeCaddyClient{upsertErr: errors.New("caddy admin unreachable")}
		handler, _, _ := setupTestAppsServer(t, docker, caddy)
		_, _, adminCookie := enrollAdminTOTP(t, handler)

		body, _ := json.Marshal(map[string]any{
			"subdomain":      "photos",
			"image":          "immich/server:latest",
			"container_port": 3001,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("caddy failure status = %d, want 502", rec.Code)
		}
		if len(docker.stoppedIDs) != 1 || len(docker.removedIDs) != 1 {
			t.Fatalf("expected container stop+remove on rollback, got stopped=%v removed=%v", docker.stoppedIDs, docker.removedIDs)
		}
	})
}

func TestReconcileAppRoutesOnStartup(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, mgr := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	body, _ := json.Marshal(map[string]any{
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d", rec.Code)
	}

	caddy.upserted = nil
	if err := mgr.ReconcileRoutes(context.Background()); err != nil {
		t.Fatalf("ReconcileRoutes: %v", err)
	}
	if len(caddy.upserted) != 1 || caddy.upserted[0].Host != "notes.example.com" || caddy.upserted[0].Upstream != "127.0.0.1:8081" {
		t.Fatalf("reconciled routes = %+v", caddy.upserted)
	}
}

func TestAttachAppPostgresProvisioningAndIsolation(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	ctx := context.Background()
	cleanupAppDB := func(name string) {
		_, _ = pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		_, _ = pool.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`"`)
		_, _ = pool.Exec(ctx, `DROP ROLE IF EXISTS "`+name+`"`)
	}
	cleanupAppDB("ollin_app_notes")
	cleanupAppDB("ollin_app_calendar")
	t.Cleanup(func() {
		cleanupAppDB("ollin_app_notes")
		cleanupAppDB("ollin_app_calendar")
	})

	attachWithDB := func(subdomain string) apps.App {
		body, _ := json.Marshal(map[string]any{
			"name":           subdomain,
			"subdomain":      subdomain,
			"image":          "ollin/" + subdomain + ":latest",
			"container_port": 3000,
			"database":       "postgres",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("attach %s status = %d, body = %s", subdomain, rec.Code, rec.Body.String())
		}
		var resp struct {
			App apps.App `json:"app"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode attach %s: %v", subdomain, err)
		}
		return resp.App
	}

	notesApp := attachWithDB("notes")
	if notesApp.DatabaseName != "ollin_app_notes" || notesApp.DatabaseUser != "ollin_app_notes" {
		t.Fatalf("unexpected db metadata: %+v", notesApp)
	}
	if _, leaked := notesApp.EnvConfig["DATABASE_URL"]; leaked {
		t.Fatalf("DATABASE_URL must not be persisted in env_config")
	}

	_ = attachWithDB("calendar")

	findEnv := func(spec apps.ContainerSpec, key string) string {
		prefix := key + "="
		for _, kv := range spec.Env {
			if strings.HasPrefix(kv, prefix) {
				return strings.TrimPrefix(kv, prefix)
			}
		}
		return ""
	}

	notesDBURL := findEnv(docker.createdSpecs[0], "DATABASE_URL")
	if notesDBURL == "" || !strings.Contains(notesDBURL, "/ollin_app_notes") {
		t.Fatalf("expected DATABASE_URL for notes, got %q", notesDBURL)
	}

	// Verify notes role can connect to its own DB and create a table.
	notesPool, err := pgxpool.New(ctx, notesDBURL)
	if err != nil {
		t.Fatalf("connect notes db: %v", err)
	}
	defer notesPool.Close()
	if _, err := notesPool.Exec(ctx, `CREATE TABLE IF NOT EXISTS test_items (id INT PRIMARY KEY)`); err != nil {
		t.Fatalf("notes role should be able to create tables in its own DB: %v", err)
	}

	// Verify notes role cannot access Ollin Core tables (members).
	coreURLForNotes := strings.Replace(notesDBURL, "/ollin_app_notes", "/ollin_test", 1)
	if corePool, err := pgxpool.New(ctx, coreURLForNotes); err == nil {
		defer corePool.Close()
		var count int
		if err := corePool.QueryRow(ctx, `SELECT count(*) FROM members`).Scan(&count); err == nil {
			t.Fatalf("notes role must not be able to query Ollin Core members table")
		}
	}

	// Verify notes role cannot access calendar app's database.
	calURLForNotes := strings.Replace(notesDBURL, "/ollin_app_notes", "/ollin_app_calendar", 1)
	if calPool, err := pgxpool.New(ctx, calURLForNotes); err == nil {
		defer calPool.Close()
		if err := calPool.Ping(ctx); err == nil {
			t.Fatalf("notes role must not be able to connect to ollin_app_calendar")
		}
	}

	// Verify admin.app.attach audit entry was recorded.
	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.attach", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit status = %d", auditRec.Code)
	}
	if !strings.Contains(auditRec.Body.String(), "admin.app.attach") || !strings.Contains(auditRec.Body.String(), "notes") {
		t.Fatalf("expected admin.app.attach audit entry in %s", auditRec.Body.String())
	}
}

func TestDetachAppPreservesDataByDefaultAndDeletesWhenRequested(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "bob", "member-pass-1234")

	ctx := context.Background()
	cleanupAppDB := func(name string) {
		_, _ = pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		_, _ = pool.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`"`)
		_, _ = pool.Exec(ctx, `DROP ROLE IF EXISTS "`+name+`"`)
	}
	cleanupAppDB("ollin_app_notes")
	t.Cleanup(func() { cleanupAppDB("ollin_app_notes") })

	attachNotes := func() apps.App {
		body, _ := json.Marshal(map[string]any{
			"name":           "Notes",
			"subdomain":      "notes",
			"image":          "ollin/notes:latest",
			"container_port": 3000,
			"database":       "postgres",
			"volumes":        []string{"notes_data:/data", "/tmp/notes-cache:/cache"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("attach status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			App apps.App `json:"app"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp.App
	}

	app1 := attachNotes()

	// Write a row into the app's DB to prove preservation across default detach + re-attach.
	var notesDBURL string
	for _, kv := range docker.createdSpecs[0].Env {
		if strings.HasPrefix(kv, "DATABASE_URL=") {
			notesDBURL = strings.TrimPrefix(kv, "DATABASE_URL=")
		}
	}
	notesPool, err := pgxpool.New(ctx, notesDBURL)
	if err != nil {
		t.Fatalf("connect notes db: %v", err)
	}
	if _, err := notesPool.Exec(ctx, `CREATE TABLE notes_test (val TEXT); INSERT INTO notes_test (val) VALUES ('keep-me');`); err != nil {
		notesPool.Close()
		t.Fatalf("seed notes db: %v", err)
	}
	notesPool.Close()

	// Non-admin cannot detach.
	forbidReq := httptest.NewRequest(http.MethodDelete, "/api/admin/apps/"+app1.ID, nil)
	forbidReq.AddCookie(memberCookie)
	forbidRec := httptest.NewRecorder()
	handler.ServeHTTP(forbidRec, forbidReq)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("member DELETE status = %d, want 403", forbidRec.Code)
	}

	// Default detach: removes container & Caddy route, preserves DB and volumes.
	detachReq := httptest.NewRequest(http.MethodDelete, "/api/admin/apps/"+app1.ID, nil)
	detachReq.AddCookie(adminCookie)
	detachRec := httptest.NewRecorder()
	handler.ServeHTTP(detachRec, detachReq)
	if detachRec.Code != http.StatusOK {
		t.Fatalf("default detach status = %d, body = %s", detachRec.Code, detachRec.Body.String())
	}

	if len(caddy.removed) != 1 || caddy.removed[0] != "ollin_app_notes" {
		t.Fatalf("caddy removed = %v, want [ollin_app_notes]", caddy.removed)
	}
	if len(docker.stoppedIDs) != 1 || len(docker.removedIDs) != 1 {
		t.Fatalf("expected stop+remove container, got stopped=%v removed=%v", docker.stoppedIDs, docker.removedIDs)
	}
	if len(docker.removedVolumes) != 0 {
		t.Fatalf("expected volumes preserved on default detach, got removedVolumes=%v", docker.removedVolumes)
	}

	var dbExists bool
	_ = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = 'ollin_app_notes')`).Scan(&dbExists)
	if !dbExists {
		t.Fatalf("expected ollin_app_notes database to be preserved on default detach")
	}

	// Re-attach and verify preserved data is still intact.
	app2 := attachNotes()
	var notesDBURL2 string
	for _, kv := range docker.createdSpecs[1].Env {
		if strings.HasPrefix(kv, "DATABASE_URL=") {
			notesDBURL2 = strings.TrimPrefix(kv, "DATABASE_URL=")
		}
	}
	notesPool2, err := pgxpool.New(ctx, notesDBURL2)
	if err != nil {
		t.Fatalf("reconnect notes db: %v", err)
	}
	var preservedVal string
	err = notesPool2.QueryRow(ctx, `SELECT val FROM notes_test`).Scan(&preservedVal)
	notesPool2.Close()
	if err != nil || preservedVal != "keep-me" {
		t.Fatalf("expected preserved row 'keep-me', got %q (err=%v)", preservedVal, err)
	}

	// Detach with delete_data: true drops DB, role, and named persistent volumes.
	deleteBody, _ := json.Marshal(map[string]bool{"delete_data": true})
	purgeReq := httptest.NewRequest(http.MethodDelete, "/api/admin/apps/"+app2.ID, bytes.NewReader(deleteBody))
	purgeReq.Header.Set("Content-Type", "application/json")
	purgeReq.AddCookie(adminCookie)
	purgeRec := httptest.NewRecorder()
	handler.ServeHTTP(purgeRec, purgeReq)
	if purgeRec.Code != http.StatusOK {
		t.Fatalf("purge detach status = %d, body = %s", purgeRec.Code, purgeRec.Body.String())
	}

	if len(docker.removedVolumes) != 1 || docker.removedVolumes[0] != "notes_data" {
		t.Fatalf("removedVolumes = %v, want [notes_data]", docker.removedVolumes)
	}
	_ = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = 'ollin_app_notes')`).Scan(&dbExists)
	if dbExists {
		t.Fatalf("expected ollin_app_notes database to be dropped when delete_data=true")
	}
	var roleExists bool
	_ = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = 'ollin_app_notes')`).Scan(&roleExists)
	if roleExists {
		t.Fatalf("expected ollin_app_notes role to be dropped when delete_data=true")
	}

	// Verify admin.app.detach audit entries were recorded.
	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.detach", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit status = %d", auditRec.Code)
	}
	if !strings.Contains(auditRec.Body.String(), "admin.app.detach") {
		t.Fatalf("expected admin.app.detach audit entry in %s", auditRec.Body.String())
	}
}

func createAndLoginMember(t *testing.T, handler http.Handler, _ *pgxpool.Pool, adminCookie *http.Cookie, username, password string) *http.Cookie {
	t.Helper()
	invBody, _ := json.Marshal(map[string]string{"role": "member"})
	invReq := httptest.NewRequest(http.MethodPost, "/api/admin/invites", bytes.NewReader(invBody))
	invReq.Header.Set("Content-Type", "application/json")
	invReq.AddCookie(adminCookie)
	invRec := httptest.NewRecorder()
	handler.ServeHTTP(invRec, invReq)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("create invite status = %d: %s", invRec.Code, invRec.Body.String())
	}
	var invResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &invResp)

	accBody, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})
	accReq := httptest.NewRequest(http.MethodPost, "/api/invites/"+invResp.Token+"/accept", bytes.NewReader(accBody))
	accReq.Header.Set("Content-Type", "application/json")
	accRec := httptest.NewRecorder()
	handler.ServeHTTP(accRec, accReq)
	if accRec.Code != http.StatusCreated && accRec.Code != http.StatusOK {
		t.Fatalf("accept invite status = %d: %s", accRec.Code, accRec.Body.String())
	}
	cookie := findSessionCookie(t, accRec)
	setupRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/setup", map[string]string{}, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("member totp setup status = %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupResp struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupResp)
	code, err := totp.GenerateCode(setupResp.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("totp generate: %v", err)
	}
	verifyRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("member totp verify status = %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	return cookie
}
