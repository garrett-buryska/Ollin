package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAuthVerify_AuthenticatedMemberReturnsIdentityHeaders(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.Domain = "example.com"
		cfg.Origin = "https://ollin.example.com"
	})
	cookie := authenticateAdmin(t, handler)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Ollin-Member-ID"); got == "" {
		t.Errorf("expected non-empty X-Ollin-Member-ID header")
	}
	if got := rec.Header().Get("X-Ollin-Username"); got != "admin" {
		t.Errorf("expected X-Ollin-Username=admin, got %q", got)
	}
	if got := rec.Header().Get("X-Ollin-Role"); got != "admin" {
		t.Errorf("expected X-Ollin-Role=admin, got %q", got)
	}
}

func TestAuthVerify_UnauthenticatedExpiredRevokedAPI(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.Domain = "example.com"
		cfg.Origin = "https://ollin.example.com"
	})

	// 1. Missing cookie -> 401.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing cookie: expected 401, got %d", rec.Code)
	}

	// 2. Pending 2FA session (not yet authenticated) -> 401 with no identity headers.
	pendingRec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
		"Origin": "https://ollin.example.com",
	})
	pendingCookie := findSessionCookie(t, pendingRec)
	if pendingCookie == nil {
		t.Fatalf("expected pending session cookie")
	}
	pendingReq := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	pendingReq.AddCookie(pendingCookie)
	pendingReq.Header.Set("Accept", "application/json")
	pendingVerifyRec := httptest.NewRecorder()
	handler.ServeHTTP(pendingVerifyRec, pendingReq)
	if pendingVerifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("pending 2FA session: expected 401, got %d", pendingVerifyRec.Code)
	}
	if pendingVerifyRec.Header().Get("X-Ollin-Member-ID") != "" {
		t.Errorf("expected no X-Ollin-Member-ID on 401")
	}

	// 3. XHR / fetch requests with Accept: text/html still get 401.
	for name, headers := range map[string]map[string]string{
		"X-Requested-With": {"Accept": "text/html", "X-Requested-With": "XMLHttpRequest"},
		"Sec-Fetch-Mode":   {"Accept": "text/html", "Sec-Fetch-Mode": "cors"},
	} {
		t.Run(name, func(t *testing.T) {
			xhrReq := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
			for k, v := range headers {
				xhrReq.Header.Set(k, v)
			}
			xhrRec := httptest.NewRecorder()
			handler.ServeHTTP(xhrRec, xhrReq)
			if xhrRec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: expected 401, got %d", name, xhrRec.Code)
			}
		})
	}

	// 4. Revoked session (logged out) -> 401.
	cookie := authenticateAdmin(t, handler)
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutReq.Header.Set("Origin", "https://ollin.example.com")
	logoutReq.AddCookie(cookie)
	logoutRec := httptest.NewRecorder()
	handler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("logout expected 204, got %d", logoutRec.Code)
	}

	revokedReq := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	revokedReq.AddCookie(cookie)
	revokedRec := httptest.NewRecorder()
	handler.ServeHTTP(revokedRec, revokedReq)
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session: expected 401, got %d", revokedRec.Code)
	}

	// 5. Expired session -> 401.
	expiredHandler := setupTestApp(t, func(cfg *config.Config) {
		cfg.Domain = "example.com"
		cfg.Origin = "https://ollin.example.com"
	})
	freshCookie := authenticateAdmin(t, expiredHandler)
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://localhost:5432/ollin_test?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), "UPDATE sessions SET expires_at = now() - interval '1 minute'"); err != nil {
		t.Fatalf("expire sessions: %v", err)
	}

	expiredReq := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	expiredReq.AddCookie(freshCookie)
	expiredRec := httptest.NewRecorder()
	expiredHandler.ServeHTTP(expiredRec, expiredReq)
	if expiredRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired session: expected 401, got %d", expiredRec.Code)
	}
}

func TestAuthVerify_UnauthenticatedBrowserNavigationRedirects(t *testing.T) {
	t.Run("production DOMAIN redirects with validated forwarded URL", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "example.com"
			cfg.Origin = "https://ollin.example.com"
		})

		req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "notes.example.com")
		req.Header.Set("X-Forwarded-Uri", "/notes/123?tab=edit")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302 Found, got %d", rec.Code)
		}
		want := "https://ollin.example.com/login?redirect=" + url.QueryEscape("https://notes.example.com/notes/123?tab=edit")
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("expected Location %q, got %q", want, got)
		}
	})

	t.Run("localhost DOMAIN redirects to ollin.localhost with port", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "localhost"
			cfg.Addr = ":8080"
			cfg.Origin = "http://ollin.localhost:8080"
		})

		req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("X-Forwarded-Host", "notes.localhost:8080")
		req.Header.Set("X-Forwarded-Uri", "/")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302 Found, got %d", rec.Code)
		}
		want := "http://ollin.localhost:8080/login?redirect=" + url.QueryEscape("http://notes.localhost:8080/")
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("expected Location %q, got %q", want, got)
		}
	})

	t.Run("missing X-Forwarded-Host redirects to login without redirect param", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "example.com"
			cfg.Origin = "https://ollin.example.com"
		})

		req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302 Found, got %d", rec.Code)
		}
		want := "https://ollin.example.com/login"
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("expected Location %q, got %q", want, got)
		}
	})
}

func TestAuthVerify_OpenRedirectRejection(t *testing.T) {
	cases := []struct {
		name         string
		domain       string
		origin       string
		proto        string
		host         string
		uri          string
		wantRedirect bool
	}{
		{
			name:         "external domain rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "evil.com",
			uri:          "/phish",
			wantRedirect: false,
		},
		{
			name:         "suffix lookalike rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "notexample.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "domain prefix on evil host rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "example.com.evil.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "localhost rejected when production DOMAIN configured",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "http",
			host:         "notes.localhost:8080",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "external domain rejected in localhost dev",
			domain:       "localhost",
			origin:       "http://ollin.localhost:8080",
			proto:        "https",
			host:         "evil.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "javascript proto rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "javascript",
			host:         "notes.example.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "userinfo in host rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "notes.example.com@evil.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "non-slash uri rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "notes.example.com",
			uri:          ".evil.com/phish",
			wantRedirect: false,
		},
		{
			name:         "comma-separated host rejected",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "notes.example.com, evil.com",
			uri:          "/",
			wantRedirect: false,
		},
		{
			name:         "nested subdomain allowed",
			domain:       "example.com",
			origin:       "https://ollin.example.com",
			proto:        "https",
			host:         "app.notes.example.com",
			uri:          "/board",
			wantRedirect: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := setupTestApp(t, func(cfg *config.Config) {
				cfg.Domain = tc.domain
				cfg.Origin = tc.origin
			})

			req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
			req.Header.Set("Accept", "text/html")
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			req.Header.Set("X-Forwarded-Host", tc.host)
			req.Header.Set("X-Forwarded-Uri", tc.uri)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusFound {
				t.Fatalf("expected 302 Found, got %d", rec.Code)
			}
			loc := rec.Header().Get("Location")
			u, err := url.Parse(loc)
			if err != nil {
				t.Fatalf("parse Location %q: %v", loc, err)
			}
			hasRedirect := u.Query().Get("redirect") != ""
			if hasRedirect != tc.wantRedirect {
				t.Errorf("Location=%q: hasRedirect=%v, want %v", loc, hasRedirect, tc.wantRedirect)
			}
			if !tc.wantRedirect && loc != tc.origin+"/login" {
				t.Errorf("expected Location %q, got %q", tc.origin+"/login", loc)
			}
		})
	}
}
