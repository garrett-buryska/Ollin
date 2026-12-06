package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
