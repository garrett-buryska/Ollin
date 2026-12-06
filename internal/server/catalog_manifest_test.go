package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCatalogBrowsingBundledAndConfigurable(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	// Non-admin is forbidden.
	memberReq := httptest.NewRequest(http.MethodGet, "/api/admin/catalog", nil)
	memberReq.AddCookie(memberCookie)
	memberRec := httptest.NewRecorder()
	handler.ServeHTTP(memberRec, memberReq)
	if memberRec.Code != http.StatusForbidden {
		t.Fatalf("non-admin catalog status = %d, want 403", memberRec.Code)
	}

	// Bundled fallback catalog.
	req := httptest.NewRequest(http.MethodGet, "/api/admin/catalog", nil)
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bundled catalog status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var bundled struct {
		Entries []apps.CatalogEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bundled); err != nil {
		t.Fatalf("decode bundled catalog: %v", err)
	}
	if len(bundled.Entries) == 0 {
		t.Fatalf("expected non-empty bundled catalog")
	}
	for _, entry := range bundled.Entries {
		if entry.Icon == "" {
			t.Fatalf("bundled catalog entry %q missing icon", entry.Slug)
		}
	}

	// Configurable remote catalog via httptest.Server.
	remoteCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"entries": [
				{
					"slug": "custom-notes",
					"name": "Custom Notes",
					"description": "Household markdown notes",
					"version": "1.2.3",
					"image": "ghcr.io/garrett-buryska/ollin-notes:1.2.3",
					"manifest_url": "https://github.com/garrett-buryska/ollin-notes",
					"icon": "/icon.svg"
				}
			]
		}`))
	}))
	defer remoteCatalog.Close()

	dbURL := "postgres://localhost:5432/ollin_test?sslmode=disable"
	pool2, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool2.Close()

	cfg := config.Config{
		Addr:          ":8080",
		DatabaseURL:   dbURL,
		Domain:        "example.com",
		Origin:        "https://ollin.example.com",
		RPID:          "example.com",
		TrustProxy:    true,
		AdminUsername: "admin",
		AdminPassword: "correct-horse-battery-staple",
		CatalogURL:    remoteCatalog.URL,
	}
	_ = db.SeedAdmin(t.Context(), pool2, cfg.AdminUsername, cfg.AdminPassword)
	remoteHandler := server.New(pool2, cfg)

	req2 := httptest.NewRequest(http.MethodGet, "/api/admin/catalog", nil)
	req2.AddCookie(adminCookie)
	rec2 := httptest.NewRecorder()
	remoteHandler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("remote catalog status = %d, body = %s", rec2.Code, rec2.Body.String())
	}

	var remote struct {
		Entries []apps.CatalogEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &remote); err != nil {
		t.Fatalf("decode remote catalog: %v", err)
	}
	if len(remote.Entries) != 1 || remote.Entries[0].Slug != "custom-notes" || remote.Entries[0].Icon != "/icon.svg" {
		t.Fatalf("unexpected remote catalog entries: %+v", remote.Entries)
	}

	// Remote catalog entry missing or invalid icon fails validation.
	badCatalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"entries": [
				{
					"slug": "bad-notes",
					"name": "Bad Notes",
					"manifest_url": "https://github.com/garrett-buryska/ollin-notes"
				}
			]
		}`))
	}))
	defer badCatalog.Close()

	cfgBad := cfg
	cfgBad.CatalogURL = badCatalog.URL
	badHandler := server.New(pool2, cfgBad)
	badReq := httptest.NewRequest(http.MethodGet, "/api/admin/catalog", nil)
	badReq.AddCookie(adminCookie)
	badRec := httptest.NewRecorder()
	badHandler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadGateway {
		t.Fatalf("invalid catalog status = %d, want 502, body = %s", badRec.Code, badRec.Body.String())
	}
}

func TestManifestResolutionAndValidation(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, mgr := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "member-pass-1234")

	validManifest := `{
		"slug": "notes",
		"name": "Ollin Notes",
		"description": "Household notes",
		"version": "1.0.0",
		"image": "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
		"port": 3000,
		"icon": "/icon.svg",
		"healthcheck": "/healthz",
		"database": "postgres",
		"auth_mode": "headers",
		"volumes": ["ollin-notes-data:/data"],
		"env": {
			"NOTES_TITLE": {"description": "Display title", "default": "Family Notes"},
			"NOTES_SECRET": {"description": "Signing secret", "required": true, "secret": true}
		}
	}`

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/direct/ollin-app.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(validManifest))
		case "/garrett-buryska/ollin-notes/master/ollin-app.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(validManifest))
		case "/bad/missing-port.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":0}`))
		case "/bad/invalid-auth.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"auth_mode":"oauth"}`))
		case "/bad/invalid-db.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"database":"mysql"}`))
		case "/bad/reserved-slug.json":
			_, _ = w.Write([]byte(`{"slug":"ollin","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"icon":"/icon.svg"}`))
		case "/bad/missing-icon.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80}`))
		case "/bad/external-icon.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"icon":"https://cdn.example.com/icon.png"}`))
		case "/bad/protocol-relative-icon.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"icon":"//cdn.example.com/icon.png"}`))
		case "/bad/traversal-icon.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"icon":"/../secret.png"}`))
		case "/bad/non-image-icon.json":
			_, _ = w.Write([]byte(`{"slug":"bad","name":"Bad","version":"1.0.0","image":"alpine:latest","port":80,"icon":"/api/data"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer manifestServer.Close()

	mgr.GitHubRawBaseURL = manifestServer.URL

	// Non-admin is forbidden.
	forbidRec := postJSONWithCookie(t, handler, "/api/admin/apps/manifest/preview", map[string]string{
		"url": manifestServer.URL + "/direct/ollin-app.json",
	}, memberCookie)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("non-admin preview status = %d, want 403", forbidRec.Code)
	}

	// Direct URL preview.
	rec := postJSONWithCookie(t, handler, "/api/admin/apps/manifest/preview", map[string]string{
		"url": manifestServer.URL + "/direct/ollin-app.json",
	}, adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("direct preview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var directResp struct {
		Manifest    apps.Manifest `json:"manifest"`
		ResolvedURL string        `json:"resolved_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &directResp); err != nil {
		t.Fatalf("decode direct preview: %v", err)
	}
	if directResp.Manifest.Slug != "notes" || directResp.Manifest.Port != 3000 || directResp.Manifest.AuthMode != apps.AuthModeHeaders || directResp.Manifest.Icon != "/icon.svg" {
		t.Fatalf("unexpected manifest: %+v", directResp.Manifest)
	}
	if !directResp.Manifest.Env["NOTES_SECRET"].Secret || !directResp.Manifest.Env["NOTES_SECRET"].Required {
		t.Fatalf("expected NOTES_SECRET secret+required metadata, got %+v", directResp.Manifest.Env["NOTES_SECRET"])
	}

	// GitHub repository URL resolution (falls back from main 404 to master 200).
	ghRec := postJSONWithCookie(t, handler, "/api/admin/apps/manifest/preview", map[string]string{
		"url": "https://github.com/garrett-buryska/ollin-notes",
	}, adminCookie)
	if ghRec.Code != http.StatusOK {
		t.Fatalf("github preview status = %d, body = %s", ghRec.Code, ghRec.Body.String())
	}
	var ghResp struct {
		Manifest    apps.Manifest `json:"manifest"`
		ResolvedURL string        `json:"resolved_url"`
	}
	if err := json.Unmarshal(ghRec.Body.Bytes(), &ghResp); err != nil {
		t.Fatalf("decode github preview: %v", err)
	}
	if ghResp.ResolvedURL != manifestServer.URL+"/garrett-buryska/ollin-notes/master/ollin-app.json" {
		t.Fatalf("resolved_url = %q", ghResp.ResolvedURL)
	}

	// Invalid manifests return 400.
	for _, badPath := range []string{
		"/bad/missing-port.json",
		"/bad/invalid-auth.json",
		"/bad/invalid-db.json",
		"/bad/reserved-slug.json",
		"/bad/missing-icon.json",
		"/bad/external-icon.json",
		"/bad/protocol-relative-icon.json",
		"/bad/traversal-icon.json",
		"/bad/non-image-icon.json",
	} {
		badRec := postJSONWithCookie(t, handler, "/api/admin/apps/manifest/preview", map[string]string{
			"url": manifestServer.URL + badPath,
		}, adminCookie)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400, body = %s", badPath, badRec.Code, badRec.Body.String())
		}
	}
}

func TestAttachAppFromManifestAndAuthModes(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/notes/ollin-app.json":
			_, _ = w.Write([]byte(`{
				"slug": "notes",
				"name": "Ollin Notes",
				"description": "Household notes",
				"version": "1.0.0",
				"image": "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
				"port": 3000,
				"icon": "/icon.svg",
				"healthcheck": "/healthz",
				"database": "postgres",
				"auth_mode": "headers",
				"volumes": ["notes-data:/data"],
				"env": {
					"NOTES_TITLE": {"description": "Display title", "default": "Family Notes"},
					"NOTES_SECRET": {"description": "Signing secret", "required": true, "secret": true}
				}
			}`))
		case "/wiki/ollin-app.json":
			_, _ = w.Write([]byte(`{
				"slug": "wiki",
				"name": "Household Wiki",
				"version": "0.5.0",
				"image": "ghcr.io/example/wiki:0.5.0",
				"port": 8080,
				"icon": "/icon.png",
				"auth_mode": "proxy_only"
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer manifestServer.Close()

	// Missing required env var returns 400.
	missingEnvRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "catalog",
		"manifest_url": manifestServer.URL + "/notes/ollin-app.json",
		"subdomain":    "my-notes",
		"env":          map[string]string{},
	}, adminCookie)
	if missingEnvRec.Code != http.StatusBadRequest {
		t.Fatalf("missing required env status = %d, want 400, body = %s", missingEnvRec.Code, missingEnvRec.Body.String())
	}

	// Attach headers-mode App from catalog manifest with custom subdomain and default env fallback.
	attachRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "catalog",
		"manifest_url": manifestServer.URL + "/notes/ollin-app.json",
		"subdomain":    "my-notes",
		"env":          map[string]string{"NOTES_SECRET": "topsecret"},
	}, adminCookie)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach manifest status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}

	var notesResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(attachRec.Body.Bytes(), &notesResp); err != nil {
		t.Fatalf("decode attached app: %v", err)
	}
	if notesResp.App.Slug != "notes" || notesResp.App.Subdomain != "my-notes" {
		t.Fatalf("slug/subdomain = %s/%s", notesResp.App.Slug, notesResp.App.Subdomain)
	}
	if notesResp.App.SourceType != "catalog" || notesResp.App.Version != "1.0.0" || notesResp.App.Healthcheck != "/healthz" {
		t.Fatalf("unexpected manifest metadata: %+v", notesResp.App)
	}
	if notesResp.App.AuthMode != apps.AuthModeHeaders {
		t.Fatalf("auth_mode = %q, want headers", notesResp.App.AuthMode)
	}
	if notesResp.App.DatabaseName != "ollin_app_my-notes" {
		t.Fatalf("database_name = %q, want ollin_app_my-notes", notesResp.App.DatabaseName)
	}
	if notesResp.App.EnvConfig["NOTES_TITLE"] != "Family Notes" || notesResp.App.EnvConfig["NOTES_SECRET"] != "topsecret" {
		t.Fatalf("unexpected env_config: %+v", notesResp.App.EnvConfig)
	}

	// Attach proxy_only App from manifest URL with default subdomain.
	wikiRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"manifest_url": manifestServer.URL + "/wiki/ollin-app.json",
	}, adminCookie)
	if wikiRec.Code != http.StatusCreated {
		t.Fatalf("attach wiki status = %d, body = %s", wikiRec.Code, wikiRec.Body.String())
	}
	var wikiResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(wikiRec.Body.Bytes(), &wikiResp); err != nil {
		t.Fatalf("decode wiki app: %v", err)
	}
	if wikiResp.App.Subdomain != "wiki" || wikiResp.App.SourceType != "manifest" || wikiResp.App.AuthMode != apps.AuthModeProxyOnly {
		t.Fatalf("unexpected wiki app: %+v", wikiResp.App)
	}

	if len(caddy.upserted) != 2 {
		t.Fatalf("expected 2 caddy routes, got %d", len(caddy.upserted))
	}
	if caddy.upserted[0].AuthMode != apps.AuthModeHeaders || caddy.upserted[1].AuthMode != apps.AuthModeProxyOnly {
		t.Fatalf("caddy auth modes = [%q, %q]", caddy.upserted[0].AuthMode, caddy.upserted[1].AuthMode)
	}
}
