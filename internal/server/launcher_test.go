package server_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/garrett-buryska/ollin/internal/apps"
)

func TestLauncherScriptServed(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	req := httptest.NewRequest(http.MethodGet, "/launcher.js", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /launcher.js status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "javascript") {
		t.Fatalf("Content-Type = %q, want javascript", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache, must-revalidate" {
		t.Fatalf("Cache-Control = %q, want no-cache, must-revalidate", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag header on GET /launcher.js")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "ollin-app-launcher") {
		t.Fatalf("GET /launcher.js body does not register ollin-app-launcher")
	}
	if !strings.Contains(body, "attachShadow") {
		t.Fatalf("GET /launcher.js body does not use Shadow DOM (attachShadow)")
	}

	condReq := httptest.NewRequest(http.MethodGet, "/launcher.js", nil)
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	handler.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET /launcher.js status = %d, want 304", condRec.Code)
	}
}

func TestAppsLauncherCORS(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	t.Run("allows attached app subdomain origin with credentials", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
		req.Header.Set("Origin", "https://calendar.example.com")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/apps status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://calendar.example.com" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want https://calendar.example.com", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want true", got)
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Fatalf("Vary = %q, want Origin", rec.Header().Get("Vary"))
		}
	})

	t.Run("withholds CORS headers for untrusted origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
		req.Header.Set("Origin", "https://evil.com")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want empty", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want empty", got)
		}
	})

	t.Run("handles OPTIONS preflight for allowed subdomain origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/apps", nil)
		req.Header.Set("Origin", "https://notes.example.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS /api/apps status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://notes.example.com" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want https://notes.example.com", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want true", got)
		}
	})
}

func TestLauncherAppsIconURL(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"slug": "notes",
			"name": "Ollin Notes",
			"description": "Household notes",
			"version": "1.0.0",
			"image": "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
			"port": 3000,
			"icon": "/icon.svg"
		}`))
	}))
	defer manifestServer.Close()

	// Attach manifest App (has icon)
	manifestRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "manifest",
		"manifest_url": manifestServer.URL + "/ollin-app.json",
	}, adminCookie)
	if manifestRec.Code != http.StatusCreated {
		t.Fatalf("attach manifest app status = %d, body = %s", manifestRec.Code, manifestRec.Body.String())
	}

	// Attach raw OCI App (no icon)
	ociRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:latest",
		"container_port": 80,
	}, adminCookie)
	if ociRec.Code != http.StatusCreated {
		t.Fatalf("attach oci app status = %d, body = %s", ociRec.Code, ociRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Apps []apps.App `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET /api/apps: %v", err)
	}
	if len(resp.Apps) != 2 {
		t.Fatalf("expected 2 apps, got %d", len(resp.Apps))
	}

	bySubdomain := map[string]apps.App{}
	for _, a := range resp.Apps {
		bySubdomain[a.Subdomain] = a
	}

	notes := bySubdomain["notes"]
	if notes.Icon != "/icon.svg" {
		t.Fatalf("notes.Icon = %q, want /icon.svg", notes.Icon)
	}
	if notes.IconURL != "https://notes.example.com/icon.svg" {
		t.Fatalf("notes.IconURL = %q, want https://notes.example.com/icon.svg", notes.IconURL)
	}

	whoami := bySubdomain["whoami"]
	if whoami.Icon != "" || whoami.IconURL != "" {
		t.Fatalf("expected empty icon/icon_url for raw OCI app, got icon=%q icon_url=%q", whoami.Icon, whoami.IconURL)
	}
}

func TestAppsInjectLauncherDefaultsAndToggle(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)
	memberCookie := createAndLoginMember(t, handler, pool, adminCookie, "alice", "MemberPass123!")

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"slug": "notes",
			"name": "Ollin Notes",
			"version": "1.0.0",
			"image": "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
			"port": 3000,
			"icon": "/icon.svg"
		}`))
	}))
	defer manifestServer.Close()

	// Manifest App defaults inject_launcher to false.
	manifestRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "manifest",
		"manifest_url": manifestServer.URL + "/ollin-app.json",
	}, adminCookie)
	if manifestRec.Code != http.StatusCreated {
		t.Fatalf("attach manifest app status = %d, body = %s", manifestRec.Code, manifestRec.Body.String())
	}
	var manifestResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(manifestRec.Body.Bytes(), &manifestResp); err != nil {
		t.Fatalf("decode manifest app: %v", err)
	}
	if manifestResp.App.InjectLauncher {
		t.Fatalf("manifest App InjectLauncher = true, want false")
	}
	if got := latestCaddyRoute(caddy, "ollin_app_notes"); got.InjectLauncher {
		t.Fatalf("manifest CaddyRoute.InjectLauncher = true, want false")
	}

	// Raw OCI App defaults inject_launcher to true.
	ociRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:latest",
		"container_port": 80,
	}, adminCookie)
	if ociRec.Code != http.StatusCreated {
		t.Fatalf("attach oci app status = %d, body = %s", ociRec.Code, ociRec.Body.String())
	}
	var ociResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(ociRec.Body.Bytes(), &ociResp); err != nil {
		t.Fatalf("decode oci app: %v", err)
	}
	if !ociResp.App.InjectLauncher {
		t.Fatalf("raw OCI App InjectLauncher = false, want true")
	}
	if got := latestCaddyRoute(caddy, "ollin_app_whoami"); !got.InjectLauncher {
		t.Fatalf("raw OCI CaddyRoute.InjectLauncher = false, want true")
	}

	// Non-admin Member is forbidden from toggling inject_launcher.
	forbidRec := putJSONWithCookie(t, handler, "/api/admin/apps/"+ociResp.App.ID+"/launcher", map[string]any{
		"inject_launcher": false,
	}, memberCookie)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("member PUT launcher status = %d, want 403", forbidRec.Code)
	}

	// Admin disables inject_launcher for raw OCI App.
	disableRec := putJSONWithCookie(t, handler, "/api/admin/apps/"+ociResp.App.ID+"/launcher", map[string]any{
		"inject_launcher": false,
	}, adminCookie)
	if disableRec.Code != http.StatusOK {
		t.Fatalf("admin disable launcher status = %d, body = %s", disableRec.Code, disableRec.Body.String())
	}
	var disabledResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(disableRec.Body.Bytes(), &disabledResp); err != nil {
		t.Fatalf("decode disabled resp: %v", err)
	}
	if disabledResp.App.InjectLauncher {
		t.Fatalf("disabled App.InjectLauncher = true, want false")
	}
	if got := latestCaddyRoute(caddy, "ollin_app_whoami"); got.InjectLauncher {
		t.Fatalf("updated CaddyRoute.InjectLauncher = true, want false")
	}

	// Admin enables inject_launcher for manifest App.
	enableRec := putJSONWithCookie(t, handler, "/api/admin/apps/"+manifestResp.App.ID+"/launcher", map[string]any{
		"inject_launcher": true,
	}, adminCookie)
	if enableRec.Code != http.StatusOK {
		t.Fatalf("admin enable launcher status = %d, body = %s", enableRec.Code, enableRec.Body.String())
	}
	var enabledResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(enableRec.Body.Bytes(), &enabledResp); err != nil {
		t.Fatalf("decode enabled resp: %v", err)
	}
	if !enabledResp.App.InjectLauncher {
		t.Fatalf("enabled App.InjectLauncher = false, want true")
	}
	if got := latestCaddyRoute(caddy, "ollin_app_notes"); !got.InjectLauncher {
		t.Fatalf("updated manifest CaddyRoute.InjectLauncher = false, want true")
	}
}

func latestCaddyRoute(caddy *fakeCaddyClient, id string) apps.CaddyRoute {
	for i := len(caddy.upserted) - 1; i >= 0; i-- {
		if caddy.upserted[i].ID == id {
			return caddy.upserted[i]
		}
	}
	return apps.CaddyRoute{}
}

func putJSONWithCookie(t *testing.T, handler http.Handler, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAppsHTMLInjectionProxy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><h1>Hello</h1></body></html>"))
		case "/gzip":
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			_, _ = gz.Write([]byte("<html><body><p>Compressed</p></BODY></html>"))
			_ = gz.Close()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(buf.Bytes())
		case "/api/data":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/submit":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("submitted"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}
	upstreamPort, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse upstream port: %v", err)
	}

	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)
	_, _, adminCookie := enrollAdminTOTP(t, handler)

	ociRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"name":           "Whoami",
		"subdomain":      "whoami",
		"image":          "traefik/whoami:latest",
		"container_port": 80,
	}, adminCookie)
	if ociRec.Code != http.StatusCreated {
		t.Fatalf("attach oci app status = %d, body = %s", ociRec.Code, ociRec.Body.String())
	}
	var ociResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(ociRec.Body.Bytes(), &ociResp); err != nil {
		t.Fatalf("decode oci app: %v", err)
	}

	if _, err := pool.Exec(context.Background(), `UPDATE installed_apps SET host_port = $1 WHERE id = $2`, upstreamPort, ociResp.App.ID); err != nil {
		t.Fatalf("update host_port: %v", err)
	}

	// 1. text/html response gets /launcher.js and <ollin-app-launcher floating> injected before </body>.
	htmlReq := httptest.NewRequest(http.MethodGet, "/", nil)
	htmlReq.Host = "whoami.example.com"
	htmlRec := httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, body = %s", htmlRec.Code, htmlRec.Body.String())
	}
	htmlBody := htmlRec.Body.String()
	wantSnippet := `<script src="https://ollin.example.com/launcher.js" defer></script><ollin-app-launcher floating core-url="https://ollin.example.com"></ollin-app-launcher>`
	if !strings.Contains(htmlBody, wantSnippet+"</body>") {
		t.Fatalf("HTML body = %q, want %q before </body>", htmlBody, wantSnippet)
	}

	// 2. gzip-encoded text/html response is decompressed and injected before </BODY>.
	gzReq := httptest.NewRequest(http.MethodGet, "/gzip", nil)
	gzReq.Host = "whoami.example.com"
	gzRec := httptest.NewRecorder()
	handler.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK {
		t.Fatalf("GET /gzip status = %d, body = %s", gzRec.Code, gzRec.Body.String())
	}
	if got := gzRec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q, want empty after decompression", got)
	}
	if !strings.Contains(gzRec.Body.String(), wantSnippet+"</BODY>") {
		t.Fatalf("gzipped HTML body = %q, want %q before </BODY>", gzRec.Body.String(), wantSnippet)
	}

	// 3. Non-HTML response is left untouched.
	jsonReq := httptest.NewRequest(http.MethodGet, "/api/data", nil)
	jsonReq.Host = "whoami.example.com"
	jsonRec := httptest.NewRecorder()
	handler.ServeHTTP(jsonRec, jsonReq)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("GET /api/data status = %d", jsonRec.Code)
	}
	if jsonRec.Body.String() != `{"ok":true}` {
		t.Fatalf("JSON body = %q, want {\"ok\":true}", jsonRec.Body.String())
	}

	// 4. POST from the App's own origin is not blocked by Core's requireSameOrigin.
	postReq := httptest.NewRequest(http.MethodPost, "/submit", nil)
	postReq.Host = "whoami.example.com"
	postReq.Header.Set("Origin", "https://whoami.example.com")
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK || postRec.Body.String() != "submitted" {
		t.Fatalf("POST /submit status = %d body = %q, want 200 submitted", postRec.Code, postRec.Body.String())
	}

	// 5. Disabling inject_launcher stops proxying for that host.
	disableRec := putJSONWithCookie(t, handler, "/api/admin/apps/"+ociResp.App.ID+"/launcher", map[string]any{
		"inject_launcher": false,
	}, adminCookie)
	if disableRec.Code != http.StatusOK {
		t.Fatalf("disable inject_launcher status = %d", disableRec.Code)
	}
	disabledReq := httptest.NewRequest(http.MethodGet, "/api/data", nil)
	disabledReq.Host = "whoami.example.com"
	disabledRec := httptest.NewRecorder()
	handler.ServeHTTP(disabledRec, disabledReq)
	if disabledRec.Body.String() == `{"ok":true}` {
		t.Fatalf("expected disabled app host not to proxy to upstream")
	}
}
