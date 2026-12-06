package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/garrett-buryska/ollin/web"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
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

	if _, err := pool.Exec(ctx, "TRUNCATE TABLE webauthn_challenges, sessions, members RESTART IDENTITY CASCADE"); err != nil {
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

func TestMultiOriginEnforcement(t *testing.T) {
	t.Run("accepts all production suite origins and rejects untrusted origin", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "example.com"
			cfg.Origin = "https://ollin.example.com"
		})

		for _, origin := range []string{
			"https://ollin.example.com",
			"https://notes.example.com",
			"https://calendar.example.com",
		} {
			rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
				"Origin": origin,
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for suite origin %s, got %d: %s", origin, rec.Code, rec.Body.String())
			}
		}

		for _, badOrigin := range []string{
			"https://evil.example.com",
			"https://evil.com",
		} {
			rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
				"Origin": badOrigin,
			})
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for untrusted origin %s, got %d", badOrigin, rec.Code)
			}
		}
	})

	t.Run("accepts all localhost suite origins and rejects untrusted origin", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "localhost"
			cfg.Origin = "http://ollin.localhost:8080"
		})

		for _, origin := range []string{
			"http://ollin.localhost:8080",
			"http://notes.localhost:8080",
			"http://calendar.localhost:8080",
		} {
			rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
				"Origin": origin,
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for localhost suite origin %s, got %d: %s", origin, rec.Code, rec.Body.String())
			}
		}

		rec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
			"Origin": "http://evil.localhost:8080",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for untrusted origin, got %d", rec.Code)
		}
	})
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

func TestDomainSessionCookieLoginAndLogout(t *testing.T) {
	t.Run("production DOMAIN sets Domain=.example.com and Secure on login and logout", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "example.com"
			cfg.Origin = "https://ollin.example.com"
		})

		loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
			"Origin": "https://ollin.example.com",
		})
		if loginRec.Code != http.StatusOK {
			t.Fatalf("login expected 200, got %d: %s", loginRec.Code, loginRec.Body.String())
		}

		cookie := findSessionCookie(t, loginRec)
		if cookie == nil || cookie.Domain != "example.com" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || !cookie.Secure {
			t.Fatalf("unexpected cookie attributes: %+v", cookie)
		}

		logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
		logoutReq.Header.Set("Origin", "https://ollin.example.com")
		logoutReq.AddCookie(cookie)
		logoutRec := httptest.NewRecorder()
		handler.ServeHTTP(logoutRec, logoutReq)
		if logoutRec.Code != http.StatusNoContent {
			t.Fatalf("logout expected 204, got %d: %s", logoutRec.Code, logoutRec.Body.String())
		}

		cleared := findSessionCookie(t, logoutRec)
		if cleared == nil || cleared.Domain != "example.com" || cleared.MaxAge >= 0 {
			t.Fatalf("expected cleared cookie with Domain=example.com and MaxAge < 0, got %+v", cleared)
		}
	})

	t.Run("localhost DOMAIN sets Domain=localhost without Secure", func(t *testing.T) {
		handler := setupTestApp(t, func(cfg *config.Config) {
			cfg.Domain = "localhost"
			cfg.Origin = "http://ollin.localhost:8080"
		})

		loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple", map[string]string{
			"Origin": "http://ollin.localhost:8080",
		})
		if loginRec.Code != http.StatusOK {
			t.Fatalf("login expected 200, got %d: %s", loginRec.Code, loginRec.Body.String())
		}

		cookie := findSessionCookie(t, loginRec)
		if cookie == nil || cookie.Domain != "localhost" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure {
			t.Fatalf("unexpected cookie attributes: %+v", cookie)
		}

		logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
		logoutReq.Header.Set("Origin", "http://notes.localhost:8080")
		logoutReq.AddCookie(cookie)
		logoutRec := httptest.NewRecorder()
		handler.ServeHTTP(logoutRec, logoutReq)
		if logoutRec.Code != http.StatusNoContent {
			t.Fatalf("logout expected 204, got %d: %s", logoutRec.Code, logoutRec.Body.String())
		}

		cleared := findSessionCookie(t, logoutRec)
		if cleared == nil || cleared.Domain != "localhost" || cleared.MaxAge >= 0 {
			t.Fatalf("expected cleared cookie with Domain=localhost and MaxAge < 0, got %+v", cleared)
		}
	})
}

func TestRevokeOtherSessions(t *testing.T) {
	handler := setupTestApp(t)

	// Log in twice as admin to create two separate active sessions.
	secret, _, cookie1 := enrollAdminTOTP(t, handler)
	login2 := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if login2.Code != http.StatusOK {
		t.Fatalf("second login failed: %d", login2.Code)
	}
	var login2Cookie *http.Cookie
	for _, c := range login2.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			login2Cookie = c
		}
	}
	code, err := totp.GenerateCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("generate totp code: %v", err)
	}
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/auth/totp/verify", bytes.NewBufferString(`{"code":"`+code+`"}`))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.AddCookie(login2Cookie)
	verifyRec := httptest.NewRecorder()
	handler.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("verify second session failed: %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	cookie2 := verifyRec.Result().Cookies()[0]

	// Revoke other sessions using cookie2.
	revokeReq := httptest.NewRequest(http.MethodPost, "/api/auth/sessions/revoke-others", nil)
	revokeReq.AddCookie(cookie2)
	revokeRec := httptest.NewRecorder()
	handler.ServeHTTP(revokeRec, revokeReq)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from revoke-others, got %d: %s", revokeRec.Code, revokeRec.Body.String())
	}

	// cookie2 remains valid; cookie1 is invalidated.
	me2Req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	me2Req.AddCookie(cookie2)
	me2Rec := httptest.NewRecorder()
	handler.ServeHTTP(me2Rec, me2Req)
	if me2Rec.Code != http.StatusOK {
		t.Errorf("expected current session to remain valid (200), got %d", me2Rec.Code)
	}

	me1Req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	me1Req.AddCookie(cookie1)
	me1Rec := httptest.NewRecorder()
	handler.ServeHTTP(me1Rec, me1Req)
	if me1Rec.Code != http.StatusUnauthorized {
		t.Errorf("expected other session to be revoked (401), got %d", me1Rec.Code)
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

func postJSONWithCookie(t *testing.T, handler http.Handler, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestTOTPEnrollmentRequiredOnFirstLogin(t *testing.T) {
	handler := setupTestApp(t)

	// 1. Login without TOTP enrolled returns totp_enroll_required status.
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	var loginResp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if loginResp.Status != "totp_enroll_required" {
		t.Fatalf("expected status totp_enroll_required, got %q", loginResp.Status)
	}
	cookie := findSessionCookie(t, loginRec)
	if cookie == nil {
		t.Fatalf("expected session cookie")
	}

	// 2. /api/auth/me reflects totp_enroll_required.
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.AddCookie(cookie)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/auth/me, got %d", meRec.Code)
	}
	var meResp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode me response: %v", err)
	}
	if meResp.Status != "totp_enroll_required" {
		t.Fatalf("expected me status totp_enroll_required, got %q", meResp.Status)
	}

	// 3. Setup returns secret, otpauth_url, and offline PNG data URL.
	setupRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/setup", nil, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on enroll setup, got %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupResp struct {
		Secret     string `json:"secret"`
		OtpauthURL string `json:"otpauth_url"`
		QRDataURL  string `json:"qr_data_url"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupResp); err != nil {
		t.Fatalf("decode setup response: %v", err)
	}
	if setupResp.Secret == "" {
		t.Errorf("expected non-empty secret")
	}
	if !strings.HasPrefix(setupResp.OtpauthURL, "otpauth://totp/") {
		t.Errorf("expected otpauth://totp/ URL, got %q", setupResp.OtpauthURL)
	}
	if !strings.HasPrefix(setupResp.QRDataURL, "data:image/png;base64,") {
		t.Errorf("expected offline PNG data URL, got %q", setupResp.QRDataURL)
	}

	// 4. Invalid TOTP code is rejected and session stays totp_enroll_required.
	badVerifyRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/verify", map[string]string{
		"code": "000000",
	}, cookie)
	if badVerifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid TOTP code, got %d: %s", badVerifyRec.Code, badVerifyRec.Body.String())
	}

	// 5. Valid TOTP code completes enrollment, returns backup recovery codes, and upgrades session.
	validCode, err := totp.GenerateCode(setupResp.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate totp code: %v", err)
	}
	verifyRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/verify", map[string]string{
		"code": validCode,
	}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on enroll verify, got %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	var verifyResp struct {
		Status        string   `json:"status"`
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal(verifyRec.Body.Bytes(), &verifyResp); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if verifyResp.Status != "authenticated" {
		t.Errorf("expected status authenticated, got %q", verifyResp.Status)
	}
	if len(verifyResp.RecoveryCodes) != 8 {
		t.Errorf("expected 8 recovery codes, got %d", len(verifyResp.RecoveryCodes))
	}

	// 6. /api/auth/me now reports authenticated.
	meReq2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq2.AddCookie(cookie)
	meRec2 := httptest.NewRecorder()
	handler.ServeHTTP(meRec2, meReq2)
	if err := json.Unmarshal(meRec2.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode me2 response: %v", err)
	}
	if meResp.Status != "authenticated" {
		t.Errorf("expected authenticated after enrollment, got %q", meResp.Status)
	}
}

func enrollAdminTOTP(t *testing.T, handler http.Handler) (secret string, recoveryCodes []string, cookie *http.Cookie) {
	t.Helper()
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	cookie = findSessionCookie(t, loginRec)
	setupRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/setup", nil, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("enroll setup failed: %d", setupRec.Code)
	}
	var setupResp struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupResp)

	code, err := totp.GenerateCode(setupResp.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate totp: %v", err)
	}
	verifyRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("enroll verify failed: %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	var verifyResp struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	_ = json.Unmarshal(verifyRec.Body.Bytes(), &verifyResp)
	return setupResp.Secret, verifyResp.RecoveryCodes, cookie
}

func TestSubsequentLoginRequiresTOTPOrBackupCode(t *testing.T) {
	handler := setupTestApp(t)
	secret, recoveryCodes, _ := enrollAdminTOTP(t, handler)

	// 1. Subsequent login requires TOTP verification.
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", loginRec.Code)
	}
	var loginResp struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginResp)
	if loginResp.Status != "totp_verify_required" {
		t.Fatalf("expected totp_verify_required, got %q", loginResp.Status)
	}
	cookie := findSessionCookie(t, loginRec)

	// 2. Invalid code is rejected.
	badRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": "000000"}, cookie)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid verification code, got %d", badRec.Code)
	}

	// 3. Valid TOTP code authenticates session.
	totpCode, _ := totp.GenerateCode(secret, time.Now())
	okRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": totpCode}, cookie)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on TOTP verify, got %d: %s", okRec.Code, okRec.Body.String())
	}
	var okResp struct {
		Status           string `json:"status"`
		UsedRecoveryCode bool   `json:"used_recovery_code"`
	}
	_ = json.Unmarshal(okRec.Body.Bytes(), &okResp)
	if okResp.Status != "authenticated" || okResp.UsedRecoveryCode {
		t.Errorf("unexpected TOTP verify response: %+v", okResp)
	}

	// 4. Backup recovery code works once and cannot be reused.
	loginRec2 := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	cookie2 := findSessionCookie(t, loginRec2)
	recovRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": recoveryCodes[0]}, cookie2)
	if recovRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on backup code verify, got %d: %s", recovRec.Code, recovRec.Body.String())
	}
	var recovResp struct {
		Status           string `json:"status"`
		UsedRecoveryCode bool   `json:"used_recovery_code"`
	}
	_ = json.Unmarshal(recovRec.Body.Bytes(), &recovResp)
	if recovResp.Status != "authenticated" || !recovResp.UsedRecoveryCode {
		t.Errorf("expected authenticated with used_recovery_code=true, got %+v", recovResp)
	}

	// Reusing the same backup code must fail.
	loginRec3 := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	cookie3 := findSessionCookie(t, loginRec3)
	reuseRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": recoveryCodes[0]}, cookie3)
	if reuseRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when reusing backup code, got %d", reuseRec.Code)
	}

	// Another unused backup code (normalized without hyphen/lowercase) succeeds.
	normalized := strings.ToLower(strings.ReplaceAll(recoveryCodes[1], "-", ""))
	recovRec2 := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": normalized}, cookie3)
	if recovRec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for normalized backup code, got %d", recovRec2.Code)
	}
}

func TestTOTPSecretRotationRequiresReauthAndInvalidatesOldCredentials(t *testing.T) {
	handler := setupTestApp(t)
	secret1, recoveryCodes1, cookie := enrollAdminTOTP(t, handler)

	// 1. Wrong password on rotate/setup is rejected.
	badPassSetup := postJSONWithCookie(t, handler, "/api/auth/totp/rotate/setup", map[string]string{
		"password": "wrong-password",
	}, cookie)
	if badPassSetup.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong password, got %d", badPassSetup.Code)
	}

	// 2. Correct password generates new pending secret + offline QR.
	setupRec := postJSONWithCookie(t, handler, "/api/auth/totp/rotate/setup", map[string]string{
		"password": "correct-horse-battery-staple",
	}, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on rotate setup, got %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupResp struct {
		Secret    string `json:"secret"`
		QRDataURL string `json:"qr_data_url"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupResp)
	if setupResp.Secret == "" || setupResp.Secret == secret1 {
		t.Fatalf("expected new secret distinct from old secret")
	}
	if !strings.HasPrefix(setupResp.QRDataURL, "data:image/png;base64,") {
		t.Errorf("expected offline PNG data URL, got %q", setupResp.QRDataURL)
	}

	// 3. Invalid code or wrong password on rotate/confirm is rejected.
	badCodeConfirm := postJSONWithCookie(t, handler, "/api/auth/totp/rotate/confirm", map[string]string{
		"password": "correct-horse-battery-staple",
		"code":     "000000",
	}, cookie)
	if badCodeConfirm.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid code on rotate confirm, got %d", badCodeConfirm.Code)
	}

	newCode, _ := totp.GenerateCode(setupResp.Secret, time.Now())
	badPassConfirm := postJSONWithCookie(t, handler, "/api/auth/totp/rotate/confirm", map[string]string{
		"password": "wrong-password",
		"code":     newCode,
	}, cookie)
	if badPassConfirm.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong password on rotate confirm, got %d", badPassConfirm.Code)
	}

	// 4. Valid password + new TOTP code confirms rotation and returns fresh recovery codes.
	confirmRec := postJSONWithCookie(t, handler, "/api/auth/totp/rotate/confirm", map[string]string{
		"password": "correct-horse-battery-staple",
		"code":     newCode,
	}, cookie)
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on rotate confirm, got %d: %s", confirmRec.Code, confirmRec.Body.String())
	}
	var confirmResp struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	_ = json.Unmarshal(confirmRec.Body.Bytes(), &confirmResp)
	if len(confirmResp.RecoveryCodes) != 8 {
		t.Fatalf("expected 8 new recovery codes, got %d", len(confirmResp.RecoveryCodes))
	}

	// 5. Subsequent login rejects old TOTP secret and old backup codes, accepts new secret.
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	loginCookie := findSessionCookie(t, loginRec)

	oldCode, _ := totp.GenerateCode(secret1, time.Now())
	if oldCode != newCode {
		oldCodeRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": oldCode}, loginCookie)
		if oldCodeRec.Code != http.StatusUnauthorized {
			t.Fatalf("expected old TOTP secret to be rejected, got %d", oldCodeRec.Code)
		}
	}

	oldBackupRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": recoveryCodes1[2]}, loginCookie)
	if oldBackupRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old backup code to be invalidated, got %d", oldBackupRec.Code)
	}

	freshCode, _ := totp.GenerateCode(setupResp.Secret, time.Now())
	okRec := postJSONWithCookie(t, handler, "/api/auth/totp/verify", map[string]string{"code": freshCode}, loginCookie)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected new TOTP secret to succeed, got %d: %s", okRec.Code, okRec.Body.String())
	}
}
