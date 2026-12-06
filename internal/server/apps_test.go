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
	restartedIDs   []string
	removedIDs     []string
	removedVolumes []string
	inspectStatus  apps.ContainerStatus
	inspectImage   apps.ImageInfo
	ops            []string
	logsOutput     string
	pullErr        error
	pullErrByImage map[string]error
	createErr      error
	startErr       error
	startErrs      []error
	nextContainerN int
}

func (f *fakeDockerClient) PullImage(_ context.Context, image string) error {
	f.ops = append(f.ops, "pull:"+image)
	f.pulledImages = append(f.pulledImages, image)
	if err, ok := f.pullErrByImage[image]; ok {
		return err
	}
	return f.pullErr
}

func (f *fakeDockerClient) CreateContainer(_ context.Context, spec apps.ContainerSpec) (string, error) {
	f.createdSpecs = append(f.createdSpecs, spec)
	if f.createErr != nil {
		return "", f.createErr
	}
	f.nextContainerN++
	return "ctr-" + spec.Name + "-" + string(rune('0'+f.nextContainerN)), nil
}

func (f *fakeDockerClient) StartContainer(_ context.Context, containerID string) error {
	f.startedIDs = append(f.startedIDs, containerID)
	if len(f.startErrs) > 0 {
		err := f.startErrs[0]
		f.startErrs = f.startErrs[1:]
		return err
	}
	return f.startErr
}

func (f *fakeDockerClient) StopContainer(_ context.Context, containerID string) error {
	f.stoppedIDs = append(f.stoppedIDs, containerID)
	return nil
}

func (f *fakeDockerClient) RestartContainer(_ context.Context, containerID string) error {
	f.restartedIDs = append(f.restartedIDs, containerID)
	return nil
}

func (f *fakeDockerClient) InspectContainer(_ context.Context, containerID string) (apps.ContainerStatus, error) {
	f.ops = append(f.ops, "inspect_container:"+containerID)
	if f.inspectStatus.State == "" {
		return apps.ContainerStatus{State: "running", Running: true, Image: f.inspectStatus.Image}, nil
	}
	return f.inspectStatus, nil
}

func (f *fakeDockerClient) InspectImage(_ context.Context, imageRef string) (apps.ImageInfo, error) {
	f.ops = append(f.ops, "inspect_image:"+imageRef)
	return f.inspectImage, nil
}

func (f *fakeDockerClient) ContainerLogs(_ context.Context, _ string, _ int) (string, error) {
	return f.logsOutput, nil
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
	cleanupAppDB(ctx, pool, "ollin_app_notes")
	cleanupAppDB(ctx, pool, "ollin_app_calendar")
	t.Cleanup(func() {
		cleanupAppDB(ctx, pool, "ollin_app_notes")
		cleanupAppDB(ctx, pool, "ollin_app_calendar")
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

	notesDBURL := findContainerEnv(docker.createdSpecs[0], "DATABASE_URL")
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
	cleanupAppDB(ctx, pool, "ollin_app_notes")
	t.Cleanup(func() { cleanupAppDB(ctx, pool, "ollin_app_notes") })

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
	notesDBURL := findContainerEnv(docker.createdSpecs[0], "DATABASE_URL")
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
	notesDBURL2 := findContainerEnv(docker.createdSpecs[1], "DATABASE_URL")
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

func TestAppLifecycleStartStopRestart(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:v1.10",
		"container_port": 80,
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)

	// Non-admin Member is forbidden from lifecycle actions.
	for _, action := range []string{"stop", "start", "restart"} {
		rec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/"+action, nil, memberCookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member %s status = %d, want 403", action, rec.Code)
		}
	}

	// Stop App.
	stopRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/stop", nil, adminCookie)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status = %d, body = %s", stopRec.Code, stopRec.Body.String())
	}
	var stopped struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(stopRec.Body.Bytes(), &stopped)
	if stopped.App.Status != apps.StatusStopped {
		t.Fatalf("stopped status = %q, want stopped", stopped.App.Status)
	}
	if len(docker.stoppedIDs) != 1 || docker.stoppedIDs[0] != attached.App.ContainerID {
		t.Fatalf("stoppedIDs = %v, want [%s]", docker.stoppedIDs, attached.App.ContainerID)
	}
	if len(caddy.removed) != 1 || caddy.removed[0] != "ollin_app_whoami" {
		t.Fatalf("caddy removed = %v, want [ollin_app_whoami]", caddy.removed)
	}

	// Stopped app is excluded from Member launcher.
	launcherReq := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	launcherReq.AddCookie(memberCookie)
	launcherRec := httptest.NewRecorder()
	handler.ServeHTTP(launcherRec, launcherReq)
	if strings.Contains(launcherRec.Body.String(), "whoami") {
		t.Fatalf("expected stopped app to be absent from launcher, got %s", launcherRec.Body.String())
	}

	// Start App.
	startRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/start", nil, adminCookie)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d, body = %s", startRec.Code, startRec.Body.String())
	}
	var started struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)
	if started.App.Status != apps.StatusRunning {
		t.Fatalf("started status = %q, want running", started.App.Status)
	}
	if len(docker.startedIDs) != 2 || docker.startedIDs[1] != attached.App.ContainerID {
		t.Fatalf("startedIDs = %v", docker.startedIDs)
	}
	if len(caddy.upserted) != 2 {
		t.Fatalf("caddy upserted count = %d, want 2", len(caddy.upserted))
	}

	// Restart App.
	restartRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/restart", nil, adminCookie)
	if restartRec.Code != http.StatusOK {
		t.Fatalf("restart status = %d, body = %s", restartRec.Code, restartRec.Body.String())
	}
	var restarted struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(restartRec.Body.Bytes(), &restarted)
	if restarted.App.Status != apps.StatusRunning {
		t.Fatalf("restarted status = %q, want running", restarted.App.Status)
	}
	if len(docker.restartedIDs) != 1 || docker.restartedIDs[0] != attached.App.ContainerID {
		t.Fatalf("restartedIDs = %v, want [%s]", docker.restartedIDs, attached.App.ContainerID)
	}
	if len(caddy.upserted) != 3 {
		t.Fatalf("caddy upserted count = %d, want 3", len(caddy.upserted))
	}

	// Verify audit entries for stop, start, restart.
	for _, action := range []string{"admin.app.stop", "admin.app.start", "admin.app.restart"} {
		auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action="+action, nil)
		auditReq.AddCookie(adminCookie)
		auditRec := httptest.NewRecorder()
		handler.ServeHTTP(auditRec, auditReq)
		if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), action) {
			t.Fatalf("expected %s audit entry, got status=%d body=%s", action, auditRec.Code, auditRec.Body.String())
		}
	}
}

func TestAppUpdateRepullsAndPreservesData(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:v1",
		"container_port": 3000,
		"database":       "postgres",
		"env":            map[string]string{"NOTES_MODE": "family"},
		"volumes":        []string{"notes_data:/data"},
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)

	// Extract initial DATABASE_URL and write data into the provisioned DB.
	var dbURL string
	for _, kv := range docker.createdSpecs[0].Env {
		if strings.HasPrefix(kv, "DATABASE_URL=") {
			dbURL = strings.TrimPrefix(kv, "DATABASE_URL=")
		}
	}
	if dbURL == "" {
		t.Fatal("expected DATABASE_URL in initial container env")
	}
	notesPool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("connect notes db: %v", err)
	}
	_, err = notesPool.Exec(context.Background(), `DROP TABLE IF EXISTS notes_update_test; CREATE TABLE notes_update_test (val TEXT); INSERT INTO notes_update_test VALUES ('persist-across-update');`)
	notesPool.Close()
	if err != nil {
		t.Fatalf("seed notes db: %v", err)
	}

	// Trigger App update.
	updateRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/update", nil, adminCookie)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updateRec.Code, updateRec.Body.String())
	}
	var updated struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(updateRec.Body.Bytes(), &updated)
	if updated.App.Status != apps.StatusRunning {
		t.Fatalf("updated status = %q, want running", updated.App.Status)
	}

	if len(docker.pulledImages) != 2 || docker.pulledImages[1] != "ollin/notes:v1" {
		t.Fatalf("pulledImages = %v", docker.pulledImages)
	}
	if len(docker.stoppedIDs) != 1 || len(docker.removedIDs) != 1 {
		t.Fatalf("expected old container stopped and removed; stopped=%v removed=%v", docker.stoppedIDs, docker.removedIDs)
	}
	if len(docker.removedVolumes) != 0 {
		t.Fatalf("expected volumes preserved, got removedVolumes=%v", docker.removedVolumes)
	}
	if len(docker.createdSpecs) != 2 {
		t.Fatalf("createdSpecs len = %d, want 2", len(docker.createdSpecs))
	}
	recreated := docker.createdSpecs[1]
	if recreated.HostPort != attached.App.HostPort || len(recreated.Binds) != 1 || recreated.Binds[0] != "notes_data:/data" {
		t.Fatalf("recreated spec = %+v", recreated)
	}
	if !strings.Contains(strings.Join(recreated.Env, "\n"), "NOTES_MODE=family") {
		t.Fatalf("expected NOTES_MODE=family in recreated env: %v", recreated.Env)
	}

	// Verify DB data survived update and new DATABASE_URL works.
	var newDBURL string
	for _, kv := range recreated.Env {
		if strings.HasPrefix(kv, "DATABASE_URL=") {
			newDBURL = strings.TrimPrefix(kv, "DATABASE_URL=")
		}
	}
	notesPool2, err := pgxpool.New(context.Background(), newDBURL)
	if err != nil {
		t.Fatalf("reconnect notes db: %v", err)
	}
	var val string
	err = notesPool2.QueryRow(context.Background(), `SELECT val FROM notes_update_test`).Scan(&val)
	notesPool2.Close()
	if err != nil || val != "persist-across-update" {
		t.Fatalf("expected 'persist-across-update', got %q (err=%v)", val, err)
	}

	// Verify admin.app.update audit entry.
	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.update", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), "admin.app.update") {
		t.Fatalf("expected admin.app.update audit entry, got status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
}

func TestAppUpdateEnvConfig(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:v1.10",
		"container_port": 80,
		"env":            map[string]string{"FOO": "old", "REMOVE_ME": "gone"},
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)

	putJSON := func(path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Non-admin Member is forbidden.
	memberRec := putJSON("/api/admin/apps/"+attached.App.ID+"/env", map[string]any{
		"env": map[string]string{"FOO": "hacked"},
	}, memberCookie)
	if memberRec.Code != http.StatusForbidden {
		t.Fatalf("member env update status = %d, want 403", memberRec.Code)
	}

	// Admin updates env config.
	envRec := putJSON("/api/admin/apps/"+attached.App.ID+"/env", map[string]any{
		"env": map[string]string{"FOO": "new", "ADDED": "secret-val"},
	}, adminCookie)
	if envRec.Code != http.StatusOK {
		t.Fatalf("env update status = %d, body = %s", envRec.Code, envRec.Body.String())
	}
	var updated struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(envRec.Body.Bytes(), &updated)
	if updated.App.EnvConfig["FOO"] != "new" || updated.App.EnvConfig["ADDED"] != "secret-val" {
		t.Fatalf("updated env_config = %v", updated.App.EnvConfig)
	}
	if _, exists := updated.App.EnvConfig["REMOVE_ME"]; exists {
		t.Fatalf("expected REMOVE_ME to be removed, got %v", updated.App.EnvConfig)
	}

	if len(docker.createdSpecs) != 2 {
		t.Fatalf("createdSpecs len = %d, want 2", len(docker.createdSpecs))
	}
	joinedEnv := strings.Join(docker.createdSpecs[1].Env, "\n")
	if !strings.Contains(joinedEnv, "FOO=new") || !strings.Contains(joinedEnv, "ADDED=secret-val") || strings.Contains(joinedEnv, "REMOVE_ME") {
		t.Fatalf("recreated env = %v", docker.createdSpecs[1].Env)
	}

	// Verify admin.app.env_update audit entry (and secret value is not logged).
	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.env_update", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), "admin.app.env_update") {
		t.Fatalf("expected admin.app.env_update audit entry, got status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	if strings.Contains(auditRec.Body.String(), "secret-val") {
		t.Fatalf("audit entry should not leak env values: %s", auditRec.Body.String())
	}
}

func TestAppStatusLogsAndManualReconcile(t *testing.T) {
	docker := &fakeDockerClient{
		inspectStatus: apps.ContainerStatus{
			State:     "running",
			Running:   true,
			ExitCode:  0,
			StartedAt: "2026-12-06T01:00:00Z",
		},
		logsOutput: "listening on :80\nGET / 200\n",
	}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:v1.10",
		"container_port": 80,
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)

	// Non-admin Member is forbidden.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/admin/apps/" + attached.App.ID + "/status"},
		{http.MethodGet, "/api/admin/apps/" + attached.App.ID + "/logs"},
		{http.MethodPost, "/api/admin/apps/reconcile"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.AddCookie(memberCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member %s %s status = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Inspect live status.
	statusReq := httptest.NewRequest(http.MethodGet, "/api/admin/apps/"+attached.App.ID+"/status", nil)
	statusReq.AddCookie(adminCookie)
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status endpoint code = %d, body = %s", statusRec.Code, statusRec.Body.String())
	}
	var statusResp struct {
		Status apps.ContainerStatus `json:"status"`
	}
	_ = json.Unmarshal(statusRec.Body.Bytes(), &statusResp)
	if statusResp.Status.State != "running" || !statusResp.Status.Running || statusResp.Status.StartedAt != "2026-12-06T01:00:00Z" {
		t.Fatalf("statusResp = %+v", statusResp)
	}

	// Fetch container logs.
	logsReq := httptest.NewRequest(http.MethodGet, "/api/admin/apps/"+attached.App.ID+"/logs?tail=100", nil)
	logsReq.AddCookie(adminCookie)
	logsRec := httptest.NewRecorder()
	handler.ServeHTTP(logsRec, logsReq)
	if logsRec.Code != http.StatusOK {
		t.Fatalf("logs endpoint code = %d, body = %s", logsRec.Code, logsRec.Body.String())
	}
	var logsResp struct {
		Logs string `json:"logs"`
	}
	_ = json.Unmarshal(logsRec.Body.Bytes(), &logsResp)
	if logsResp.Logs != "listening on :80\nGET / 200\n" {
		t.Fatalf("logsResp.Logs = %q", logsResp.Logs)
	}

	// Manual Caddy route reconciliation.
	caddy.upserted = nil
	reconcileRec := postJSONWithCookie(t, handler, "/api/admin/apps/reconcile", nil, adminCookie)
	if reconcileRec.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d, body = %s", reconcileRec.Code, reconcileRec.Body.String())
	}
	if len(caddy.upserted) != 1 || caddy.upserted[0].Host != "whoami.example.com" {
		t.Fatalf("caddy upserted after reconcile = %+v", caddy.upserted)
	}

	// Verify admin.app.reconcile audit entry.
	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.reconcile", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), "admin.app.reconcile") {
		t.Fatalf("expected admin.app.reconcile audit entry, got status=%d body=%s", auditRec.Code, auditRec.Body.String())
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

func cleanupAppDB(ctx context.Context, pool *pgxpool.Pool, name string) {
	_, _ = pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
	_, _ = pool.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`"`)
	_, _ = pool.Exec(ctx, `DROP ROLE IF EXISTS "`+name+`"`)
}

func findContainerEnv(spec apps.ContainerSpec, key string) string {
	prefix := key + "="
	for _, kv := range spec.Env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix)
		}
	}
	return ""
}

func newPreUpdateNotesDocker() *fakeDockerClient {
	return &fakeDockerClient{
		inspectStatus: apps.ContainerStatus{
			Image:   "sha256:pre-update-id",
			State:   "running",
			Running: true,
		},
		inspectImage: apps.ImageInfo{
			ID:          "sha256:pre-update-id",
			RepoDigests: []string{"ollin/notes@sha256:pre-update-digest"},
		},
	}
}

func attachTestNotesApp(t *testing.T, handler http.Handler, adminCookie *http.Cookie, payload map[string]any) apps.App {
	t.Helper()
	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", payload, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)
	return attached.App
}

func TestAppUpdateCapturesPreviousImageBeforePull(t *testing.T) {
	docker := newPreUpdateNotesDocker()
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	attachedApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
	})

	docker.ops = nil
	updateRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/update", nil, adminCookie)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updateRec.Code, updateRec.Body.String())
	}
	var updated struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(updateRec.Body.Bytes(), &updated)
	if updated.App.PreviousImage != "ollin/notes@sha256:pre-update-digest" {
		t.Fatalf("previous_image = %q, want %q", updated.App.PreviousImage, "ollin/notes@sha256:pre-update-digest")
	}

	var dbPrev string
	if err := pool.QueryRow(context.Background(), `SELECT previous_image FROM installed_apps WHERE id = $1`, attachedApp.ID).Scan(&dbPrev); err != nil {
		t.Fatalf("query previous_image: %v", err)
	}
	if dbPrev != "ollin/notes@sha256:pre-update-digest" {
		t.Fatalf("db previous_image = %q, want %q", dbPrev, "ollin/notes@sha256:pre-update-digest")
	}

	inspectIdx, pullIdx := -1, -1
	for i, op := range docker.ops {
		if strings.HasPrefix(op, "inspect_") && inspectIdx == -1 {
			inspectIdx = i
		}
		if strings.HasPrefix(op, "pull:") && pullIdx == -1 {
			pullIdx = i
		}
	}
	if inspectIdx == -1 || pullIdx == -1 || inspectIdx > pullIdx {
		t.Fatalf("expected inspect before pull, got ops = %v", docker.ops)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAppUpdateRestoresPreviousContainerOnStartFailure(t *testing.T) {
	docker := newPreUpdateNotesDocker()
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	attachedApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
		"database":       "postgres",
		"volumes":        []string{"notes_data:/data"},
	})

	dbURL := findContainerEnv(docker.createdSpecs[0], "DATABASE_URL")
	notesPool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("connect notes db: %v", err)
	}
	_, err = notesPool.Exec(context.Background(), `DROP TABLE IF EXISTS notes_restore_test; CREATE TABLE notes_restore_test (val TEXT); INSERT INTO notes_restore_test VALUES ('keep-me');`)
	notesPool.Close()
	if err != nil {
		t.Fatalf("seed notes db: %v", err)
	}

	// Fail the new container start, then allow the restored container start to succeed.
	docker.startErrs = []error{errors.New("boom on new container start"), nil}
	caddy.upserted = nil

	updateRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/update", nil, adminCookie)
	if updateRec.Code != http.StatusBadGateway {
		t.Fatalf("update status = %d, want 502; body = %s", updateRec.Code, updateRec.Body.String())
	}

	if len(docker.createdSpecs) != 3 {
		t.Fatalf("expected 3 created containers (initial, failed update, restored), got %d", len(docker.createdSpecs))
	}
	restoredSpec := docker.createdSpecs[2]
	if restoredSpec.Image != "ollin/notes@sha256:pre-update-digest" {
		t.Fatalf("restored image = %q, want %q", restoredSpec.Image, "ollin/notes@sha256:pre-update-digest")
	}
	if len(restoredSpec.Binds) != 1 || restoredSpec.Binds[0] != "notes_data:/data" {
		t.Fatalf("restored binds = %v, want [notes_data:/data]", restoredSpec.Binds)
	}
	if findContainerEnv(restoredSpec, "DATABASE_URL") == "" {
		t.Fatal("expected restored container to preserve DATABASE_URL")
	}
	if len(caddy.upserted) == 0 {
		t.Fatal("expected Caddy route to be reconciled for restored container")
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/admin/apps", nil)
	listReq.AddCookie(adminCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	var listed struct {
		Apps []apps.App `json:"apps"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listed)
	if len(listed.Apps) != 1 || listed.Apps[0].Status != apps.StatusRunning {
		t.Fatalf("expected restored app to be running, got %+v", listed.Apps)
	}

	// Verify DB data is preserved.
	notesPool, err = pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("reconnect notes db: %v", err)
	}
	defer notesPool.Close()
	var val string
	if err := notesPool.QueryRow(context.Background(), `SELECT val FROM notes_restore_test`).Scan(&val); err != nil || val != "keep-me" {
		t.Fatalf("expected DB data preserved, got val=%q err=%v", val, err)
	}
}

func TestAppUpdateRestoresPreviousContainerOnHealthcheckFailure(t *testing.T) {
	docker := newPreUpdateNotesDocker()
	caddy := &fakeCaddyClient{}
	handler, pool, mgr := setupTestAppsServer(t, docker, caddy)
	mgr.HealthcheckTimeout = 40 * time.Millisecond
	mgr.HealthcheckInterval = 10 * time.Millisecond
	mgr.HTTP = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusServiceUnavailable)
			return rec.Result(), nil
		}),
	}
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	attachedApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
	})

	if _, err := pool.Exec(context.Background(), `UPDATE installed_apps SET healthcheck = '/healthz' WHERE id = $1`, attachedApp.ID); err != nil {
		t.Fatalf("set healthcheck: %v", err)
	}

	updateRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/update", nil, adminCookie)
	if updateRec.Code != http.StatusBadGateway {
		t.Fatalf("update status = %d, want 502; body = %s", updateRec.Code, updateRec.Body.String())
	}

	if len(docker.createdSpecs) != 3 {
		t.Fatalf("expected 3 created containers (initial, unhealthy update, restored), got %d", len(docker.createdSpecs))
	}
	if docker.createdSpecs[2].Image != "ollin/notes@sha256:pre-update-digest" {
		t.Fatalf("restored image = %q, want %q", docker.createdSpecs[2].Image, "ollin/notes@sha256:pre-update-digest")
	}
}

func TestAppRollbackRevertsContainerReconcilesAndAudits(t *testing.T) {
	docker := newPreUpdateNotesDocker()
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	attachedApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
	})

	// Rolling back before any update should fail with 409 Conflict.
	noPrevRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/rollback", nil, adminCookie)
	if noPrevRec.Code != http.StatusConflict {
		t.Fatalf("rollback without previous_image status = %d, want 409; body = %s", noPrevRec.Code, noPrevRec.Body.String())
	}

	updateRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/update", nil, adminCookie)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updateRec.Code, updateRec.Body.String())
	}

	docker.createdSpecs = nil
	caddy.upserted = nil

	rollbackRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attachedApp.ID+"/rollback", nil, adminCookie)
	if rollbackRec.Code != http.StatusOK {
		t.Fatalf("rollback status = %d, body = %s", rollbackRec.Code, rollbackRec.Body.String())
	}
	var rolledBack struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(rollbackRec.Body.Bytes(), &rolledBack)
	if rolledBack.App.Status != apps.StatusRunning {
		t.Fatalf("rollback status = %q, want running", rolledBack.App.Status)
	}
	if rolledBack.App.PreviousImage != "" {
		t.Fatalf("expected previous_image cleared after rollback, got %q", rolledBack.App.PreviousImage)
	}
	if len(docker.createdSpecs) != 1 || docker.createdSpecs[0].Image != "ollin/notes@sha256:pre-update-digest" {
		t.Fatalf("expected container recreated with previous_image, got %+v", docker.createdSpecs)
	}
	if len(caddy.upserted) != 1 {
		t.Fatalf("expected caddy route reconciled, got %+v", caddy.upserted)
	}

	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?action=admin.app.rollback", nil)
	auditReq.AddCookie(adminCookie)
	auditRec := httptest.NewRecorder()
	handler.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), "admin.app.rollback") {
		t.Fatalf("expected admin.app.rollback audit entry, got status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
}

func TestAdminUpdateAllPartialFailureSummary(t *testing.T) {
	docker := newPreUpdateNotesDocker()
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	notesApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Notes",
		"subdomain":      "notes",
		"image":          "ollin/notes:latest",
		"container_port": 3000,
	})
	brokenApp := attachTestNotesApp(t, handler, adminCookie, map[string]any{
		"name":           "Broken",
		"subdomain":      "broken",
		"image":          "ollin/broken:latest",
		"container_port": 4000,
	})

	// Fail the second app's image pull while allowing the first app's update to succeed.
	docker.pullErrByImage = map[string]error{
		"ollin/broken:latest": errors.New("registry unavailable"),
	}
	docker.removedIDs = nil

	rec := postJSONWithCookie(t, handler, "/api/admin/apps/update-all", nil, adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update-all status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var summary struct {
		Succeeded []struct {
			AppID     string `json:"app_id"`
			Slug      string `json:"slug"`
			Subdomain string `json:"subdomain"`
			Status    string `json:"status"`
		} `json:"succeeded"`
		Failed []struct {
			AppID     string `json:"app_id"`
			Slug      string `json:"slug"`
			Subdomain string `json:"subdomain"`
			Status    string `json:"status"`
			Error     string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal update-all summary: %v", err)
	}
	if len(summary.Succeeded) != 1 || summary.Succeeded[0].AppID != notesApp.ID || summary.Succeeded[0].Status != "succeeded" {
		t.Fatalf("unexpected succeeded summary: %+v", summary.Succeeded)
	}
	if len(summary.Failed) != 1 || summary.Failed[0].AppID != brokenApp.ID || summary.Failed[0].Status != "failed" || !strings.Contains(summary.Failed[0].Error, "registry unavailable") {
		t.Fatalf("unexpected failed summary: %+v", summary.Failed)
	}

	// Verify the failing app's previous container was preserved (not removed).
	for _, removed := range docker.removedIDs {
		if removed == brokenApp.ContainerID {
			t.Fatalf("expected failing app container %q to be preserved, but it was removed", brokenApp.ContainerID)
		}
	}
	var brokenContainerID string
	if err := pool.QueryRow(context.Background(), `SELECT container_id FROM installed_apps WHERE id = $1`, brokenApp.ID).Scan(&brokenContainerID); err != nil {
		t.Fatalf("query broken app container_id: %v", err)
	}
	if brokenContainerID != brokenApp.ContainerID {
		t.Fatalf("broken app container_id = %q, want preserved %q", brokenContainerID, brokenApp.ContainerID)
	}
}

func TestAppStartRecreatesMissingContainer(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:v1.10",
		"container_port": 80,
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}
	var attached struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(attachRec.Body.Bytes(), &attached)

	// Simulate an interrupted update leaving container_id empty and status stopped.
	if _, err := pool.Exec(context.Background(), `UPDATE installed_apps SET container_id = '', status = 'stopped' WHERE id = $1`, attached.App.ID); err != nil {
		t.Fatalf("clear container_id: %v", err)
	}
	createdBefore := len(docker.createdSpecs)

	startRec := postJSONWithCookie(t, handler, "/api/admin/apps/"+attached.App.ID+"/start", nil, adminCookie)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200 (body=%s)", startRec.Code, startRec.Body.String())
	}
	var started struct {
		App apps.App `json:"app"`
	}
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)
	if started.App.Status != apps.StatusRunning {
		t.Fatalf("started status = %q, want running", started.App.Status)
	}
	if started.App.ContainerID == "" {
		t.Fatalf("expected Start to recreate missing container, got empty container_id")
	}
	if len(docker.createdSpecs) != createdBefore+1 {
		t.Fatalf("expected 1 new container created, got %d", len(docker.createdSpecs)-createdBefore)
	}
}
