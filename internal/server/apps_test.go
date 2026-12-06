package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
