package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	body := rec.Body.String()
	if !strings.Contains(body, "ollin-app-launcher") {
		t.Fatalf("GET /launcher.js body does not register ollin-app-launcher")
	}
	if !strings.Contains(body, "attachShadow") {
		t.Fatalf("GET /launcher.js body does not use Shadow DOM (attachShadow)")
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
