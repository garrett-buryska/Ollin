package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/pquerna/otp/totp"
)

func getJSON(t *testing.T, handler http.Handler, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func authedJSON(t *testing.T, handler http.Handler, method, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func enrollAndVerifyAdmin(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	loginRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("admin login status = %d, want 200: %s", loginRec.Code, loginRec.Body.String())
	}
	cookie := findSessionCookie(t, loginRec)

	setupRec := authedJSON(t, handler, http.MethodPost, "/api/auth/totp/enroll/setup", nil, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("totp enroll setup = %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupBody struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupBody); err != nil {
		t.Fatalf("decode totp setup: %v", err)
	}
	code, err := totp.GenerateCode(setupBody.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate totp: %v", err)
	}
	verifyRec := authedJSON(t, handler, http.MethodPost, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("totp enroll verify = %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	if upgraded := findSessionCookie(t, verifyRec); upgraded != nil {
		return upgraded
	}
	return cookie
}

func decodeAuditList(t *testing.T, rec *httptest.ResponseRecorder) []audit.Entry {
	t.Helper()
	var body struct {
		Entries []audit.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode audit entries: %v (body=%s)", err, rec.Body.String())
	}
	return body.Entries
}

func hasAuditAction(entries []audit.Entry, action string) bool {
	for _, e := range entries {
		if e.Action == action {
			return true
		}
	}
	return false
}

func TestAuditSecurityEventsAndAdminLog(t *testing.T) {
	handler := setupTestApp(t)

	// Unauthenticated request is rejected.
	if rec := getJSON(t, handler, "/api/audit", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/audit = %d, want 401", rec.Code)
	}

	// Failed login emits auth.login.failed.
	if rec := postLogin(t, handler, "admin", "wrong-password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", rec.Code)
	}

	// Admin login + TOTP enrollment emits auth.login.success and auth.totp.enrolled.
	adminCookie := enrollAndVerifyAdmin(t, handler)

	// Creating an invite emits admin.invite.created.
	invRec := authedJSON(t, handler, http.MethodPost, "/api/admin/invites", map[string]int{"expires_in_hours": 24}, adminCookie)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("create invite = %d: %s", invRec.Code, invRec.Body.String())
	}

	auditRec := getJSON(t, handler, "/api/audit?category=security", adminCookie)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit = %d, want 200: %s", auditRec.Code, auditRec.Body.String())
	}
	entries := decodeAuditList(t, auditRec)
	for _, want := range []string{
		"auth.login.failed",
		"auth.login.success",
		"auth.totp.enrolled",
		"admin.invite.created",
	} {
		if !hasAuditAction(entries, want) {
			t.Fatalf("expected audit action %q in %+v", want, entries)
		}
	}
}

func onboardMember(t *testing.T, handler http.Handler, adminCookie *http.Cookie, username string) *http.Cookie {
	t.Helper()
	invRec := authedJSON(t, handler, http.MethodPost, "/api/admin/invites", map[string]int{"expires_in_hours": 24}, adminCookie)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("create invite = %d: %s", invRec.Code, invRec.Body.String())
	}
	var invBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(invRec.Body.Bytes(), &invBody); err != nil {
		t.Fatalf("decode invite: %v", err)
	}

	accRec := authedJSON(t, handler, http.MethodPost, "/api/invites/"+invBody.Token+"/accept", map[string]string{
		"username": username,
		"password": "member-password-123",
	}, nil)
	if accRec.Code != http.StatusCreated {
		t.Fatalf("accept invite = %d: %s", accRec.Code, accRec.Body.String())
	}
	cookie := findSessionCookie(t, accRec)

	setupRec := authedJSON(t, handler, http.MethodPost, "/api/auth/totp/enroll/setup", nil, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("member totp setup = %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupBody struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupBody); err != nil {
		t.Fatalf("decode member totp setup: %v", err)
	}
	code, err := totp.GenerateCode(setupBody.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate member totp: %v", err)
	}
	verifyRec := authedJSON(t, handler, http.MethodPost, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("member totp verify = %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	if upgraded := findSessionCookie(t, verifyRec); upgraded != nil {
		return upgraded
	}
	return cookie
}

func TestAuditRoleBasedVisibility(t *testing.T) {
	handler := setupTestApp(t)
	adminCookie := enrollAndVerifyAdmin(t, handler)
	// Trigger a failed login for admin so we can verify alice cannot see admin's security events.
	postLogin(t, handler, "admin", "wrong-password")

	aliceCookie := onboardMember(t, handler, adminCookie, "alice")

	// Alice queries /api/audit: sees her own security events, NOT admin's failed login.
	aliceAuditRec := getJSON(t, handler, "/api/audit", aliceCookie)
	if aliceAuditRec.Code != http.StatusOK {
		t.Fatalf("alice GET /api/audit = %d: %s", aliceAuditRec.Code, aliceAuditRec.Body.String())
	}
	aliceEntries := decodeAuditList(t, aliceAuditRec)
	if !hasAuditAction(aliceEntries, "invite.accepted") || !hasAuditAction(aliceEntries, "auth.totp.enrolled") {
		t.Fatalf("expected alice to see invite.accepted and auth.totp.enrolled, got %+v", aliceEntries)
	}
	for _, e := range aliceEntries {
		if e.Category == audit.CategorySecurity && e.ActorUsername != "alice" {
			t.Fatalf("alice saw another member's security event: %+v", e)
		}
	}
}
