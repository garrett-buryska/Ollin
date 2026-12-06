package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/garrett-buryska/ollin/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

func postLogin(t *testing.T, handler http.Handler, username, password string, headers ...map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, h := range headers {
		for k, v := range h {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func findSessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

func setupTestApp(t *testing.T, cfgOverrides ...func(*config.Config)) http.Handler {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://localhost:5432/ollin_test?sslmode=disable"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	if _, err := pool.Exec(ctx, "TRUNCATE TABLE sessions, members RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	cfg := config.Config{
		Addr:          ":8080",
		DatabaseURL:   dbURL,
		Origin:        "http://localhost:8080",
		TrustProxy:    false,
		AdminUsername: "admin",
		AdminPassword: "correct-horse-battery-staple",
	}
	for _, fn := range cfgOverrides {
		fn(&cfg)
	}

	if err := db.SeedAdmin(ctx, pool, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	// Verify idempotency on restart: second call must not error or duplicate.
	if err := db.SeedAdmin(ctx, pool, cfg.AdminUsername, "different-ignored-password"); err != nil {
		t.Fatalf("idempotent seed admin: %v", err)
	}

	return server.New(pool, cfg)
}

func TestAdminBootstrapAndLogin(t *testing.T) {
	handler := setupTestApp(t)

	rec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	sessionCookie := findSessionCookie(t, rec)
	if sessionCookie == nil {
		t.Fatalf("expected ollin_session cookie to be set")
	}
	if !sessionCookie.HttpOnly {
		t.Errorf("expected HttpOnly cookie")
	}
	if sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("expected SameSite=Lax, got %v", sessionCookie.SameSite)
	}
	if sessionCookie.Secure {
		t.Errorf("expected Secure=false for http://localhost:8080 origin")
	}

	var resp struct {
		Member struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"member"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Member.Username != "admin" || resp.Member.Role != "admin" {
		t.Errorf("unexpected member payload: %+v", resp.Member)
	}
}

func TestInvalidCredentialsReturn401(t *testing.T) {
	handler := setupTestApp(t)

	for _, creds := range [][2]string{
		{"admin", "wrong-password"},
		{"nobody", "correct-horse-battery-staple"},
	} {
		rec := postLogin(t, handler, creds[0], creds[1])

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for %v, got %d", creds[0], rec.Code)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Errorf("expected no cookies on failed login")
		}
	}
}

func TestTrustProxySetsSecureCookie(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.TrustProxy = true
		cfg.Origin = "https://ollin.example.com"
	})

	rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
		"X-Forwarded-Proto": "https",
	})

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	sessionCookie := findSessionCookie(t, rec)
	if sessionCookie == nil || !sessionCookie.Secure {
		t.Fatalf("expected Secure=true cookie behind HTTPS proxy, got %+v", sessionCookie)
	}
}

func TestOriginEnforcementRejectsCrossOriginPost(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.Origin = "https://ollin.example.com"
	})

	rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
		"Origin": "https://evil.example.com",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for mismatched Origin, got %d", rec.Code)
	}
}

func TestSessionMeAndLogout(t *testing.T) {
	handler := setupTestApp(t)

	// 1. Unauthenticated /api/auth/me returns 401.
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", meRec.Code)
	}

	// 2. Login to obtain session cookie.
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	cookie := findSessionCookie(t, loginRec)
	if cookie == nil {
		t.Fatalf("expected session cookie")
	}

	// 3. Authenticated /api/auth/me returns 200 and Member info.
	authMeReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	authMeReq.AddCookie(cookie)
	authMeRec := httptest.NewRecorder()
	handler.ServeHTTP(authMeRec, authMeReq)
	if authMeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/auth/me, got %d: %s", authMeRec.Code, authMeRec.Body.String())
	}
	var meResp struct {
		Member struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"member"`
	}
	if err := json.Unmarshal(authMeRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode me response: %v", err)
	}
	if meResp.Member.Username != "admin" || meResp.Member.Role != "admin" {
		t.Errorf("unexpected member: %+v", meResp.Member)
	}

	// 4. Logout invalidates the server-side session and clears cookie.
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutReq.AddCookie(cookie)
	logoutRec := httptest.NewRecorder()
	handler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on logout, got %d", logoutRec.Code)
	}

	// 5. Reusing the old cookie on /api/auth/me must return 401.
	afterReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	afterReq.AddCookie(cookie)
	afterRec := httptest.NewRecorder()
	handler.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterRec.Code)
	}
}

func TestEmbeddedSPAServesIndexHTML(t *testing.T) {
	if _, err := web.DistFS.Open("dist/index.html"); err != nil {
		t.Skip("web/dist/index.html not built; run make build-web first")
	}

	handler := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Errorf("expected Content-Type header")
	}
}

