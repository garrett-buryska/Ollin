package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
)

func enrollMemberTOTP(t *testing.T, handler http.Handler, cookie *http.Cookie) *http.Cookie {
	t.Helper()
	setupReq := httptest.NewRequest(http.MethodPost, "/api/auth/totp/enroll/setup", nil)
	setupReq.AddCookie(cookie)
	setupRec := httptest.NewRecorder()
	handler.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("totp enroll setup status = %d, want 200: %s", setupRec.Code, setupRec.Body.String())
	}

	var setupResp struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupResp); err != nil {
		t.Fatalf("decode setup: %v", err)
	}

	code, err := totp.GenerateCode(setupResp.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate totp: %v", err)
	}

	verifyBody, _ := json.Marshal(map[string]string{"code": code})
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/auth/totp/enroll/verify", bytes.NewReader(verifyBody))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.AddCookie(cookie)
	verifyRec := httptest.NewRecorder()
	handler.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("totp enroll verify status = %d, want 200: %s", verifyRec.Code, verifyRec.Body.String())
	}

	if upgraded := findSessionCookie(t, verifyRec); upgraded != nil {
		return upgraded
	}
	return cookie
}

func loginAndEnrollAdmin(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	rec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	cookie := findSessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("missing admin session cookie")
	}
	return enrollMemberTOTP(t, handler, cookie)
}

func TestAdminInviteLifecycle(t *testing.T) {
	handler := setupTestApp(t)
	adminCookie := loginAndEnrollAdmin(t, handler)

	// Create invite
	createBody, _ := json.Marshal(map[string]any{"expires_in_hours": 48})
	createReq := httptest.NewRequest(http.MethodPost, "/api/admin/invites", bytes.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.AddCookie(adminCookie)
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create invite status = %d, want 201: %s", createRec.Code, createRec.Body.String())
	}

	var created struct {
		Token  string `json:"token"`
		Invite struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"invite"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created invite: %v", err)
	}
	if created.Token == "" || created.Invite.ID == "" {
		t.Fatalf("expected non-empty token and invite id, got %+v", created)
	}
	if created.Invite.Status != "pending" {
		t.Fatalf("invite status = %q, want pending", created.Invite.Status)
	}

	// List invites
	listReq := httptest.NewRequest(http.MethodGet, "/api/admin/invites", nil)
	listReq.AddCookie(adminCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list invites status = %d, want 200: %s", listRec.Code, listRec.Body.String())
	}

	var listResp struct {
		Invites []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"invites"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list invites: %v", err)
	}
	if len(listResp.Invites) != 1 || listResp.Invites[0].ID != created.Invite.ID {
		t.Fatalf("unexpected invites list: %+v", listResp.Invites)
	}

	// Revoke invite
	revokeReq := httptest.NewRequest(http.MethodDelete, "/api/admin/invites/"+created.Invite.ID, nil)
	revokeReq.AddCookie(adminCookie)
	revokeRec := httptest.NewRecorder()
	handler.ServeHTTP(revokeRec, revokeReq)
	if revokeRec.Code != http.StatusNoContent {
		t.Fatalf("revoke invite status = %d, want 204: %s", revokeRec.Code, revokeRec.Body.String())
	}

	// Verify list shows revoked
	listRec2 := httptest.NewRecorder()
	handler.ServeHTTP(listRec2, listReq)
	if err := json.Unmarshal(listRec2.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list invites after revoke: %v", err)
	}
	if listResp.Invites[0].Status != "revoked" {
		t.Fatalf("invite status after revoke = %q, want revoked", listResp.Invites[0].Status)
	}
}

func TestInviteOnboardingAndAuthorization(t *testing.T) {
	handler := setupTestApp(t)
	adminCookie := loginAndEnrollAdmin(t, handler)

	createInvite := func(hours int) (string, string) {
		body, _ := json.Marshal(map[string]any{"expires_in_hours": hours})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/invites", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create invite status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Token  string `json:"token"`
			Invite struct {
				ID string `json:"id"`
			} `json:"invite"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode invite: %v", err)
		}
		return resp.Token, resp.Invite.ID
	}

	// 1. Revoked invite is rejected
	revokedToken, revokedID := createInvite(24)
	revReq := httptest.NewRequest(http.MethodDelete, "/api/admin/invites/"+revokedID, nil)
	revReq.AddCookie(adminCookie)
	revRec := httptest.NewRecorder()
	handler.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d, want 204", revRec.Code)
	}

	checkRevoked := httptest.NewRequest(http.MethodGet, "/api/invites/"+revokedToken, nil)
	checkRevokedRec := httptest.NewRecorder()
	handler.ServeHTTP(checkRevokedRec, checkRevoked)
	if checkRevokedRec.Code != http.StatusGone {
		t.Fatalf("GET revoked invite status = %d, want 410: %s", checkRevokedRec.Code, checkRevokedRec.Body.String())
	}

	// 2. Valid invite can be inspected and accepted once
	validToken, _ := createInvite(24)
	checkValid := httptest.NewRequest(http.MethodGet, "/api/invites/"+validToken, nil)
	checkValidRec := httptest.NewRecorder()
	handler.ServeHTTP(checkValidRec, checkValid)
	if checkValidRec.Code != http.StatusOK {
		t.Fatalf("GET valid invite status = %d, want 200: %s", checkValidRec.Code, checkValidRec.Body.String())
	}

	acceptBody, _ := json.Marshal(map[string]string{
		"username": "alice",
		"password": "alice-strong-password",
	})
	acceptReq := httptest.NewRequest(http.MethodPost, "/api/invites/"+validToken+"/accept", bytes.NewReader(acceptBody))
	acceptReq.Header.Set("Content-Type", "application/json")
	acceptRec := httptest.NewRecorder()
	handler.ServeHTTP(acceptRec, acceptReq)
	if acceptRec.Code != http.StatusCreated {
		t.Fatalf("accept invite status = %d, want 201: %s", acceptRec.Code, acceptRec.Body.String())
	}

	var acceptResp struct {
		Status string `json:"status"`
		Member struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"member"`
	}
	if err := json.Unmarshal(acceptRec.Body.Bytes(), &acceptResp); err != nil {
		t.Fatalf("decode accept resp: %v", err)
	}
	if acceptResp.Status != "totp_enroll_required" || acceptResp.Member.Username != "alice" || acceptResp.Member.Role != "member" {
		t.Fatalf("unexpected accept resp: %+v", acceptResp)
	}

	aliceCookie := findSessionCookie(t, acceptRec)
	if aliceCookie == nil {
		t.Fatal("missing session cookie after invite accept")
	}

	// 3. Reusing the same invite is rejected
	reuseBody, _ := json.Marshal(map[string]string{
		"username": "bob",
		"password": "bob-strong-password",
	})
	reuseReq := httptest.NewRequest(http.MethodPost, "/api/invites/"+validToken+"/accept", bytes.NewReader(reuseBody))
	reuseReq.Header.Set("Content-Type", "application/json")
	reuseRec := httptest.NewRecorder()
	handler.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusGone {
		t.Fatalf("reuse invite status = %d, want 410: %s", reuseRec.Code, reuseRec.Body.String())
	}

	// 4. Alice enrolls TOTP, then cannot access admin routes (403)
	aliceCookie = enrollMemberTOTP(t, handler, aliceCookie)

	adminListReq := httptest.NewRequest(http.MethodGet, "/api/admin/invites", nil)
	adminListReq.AddCookie(aliceCookie)
	adminListRec := httptest.NewRecorder()
	handler.ServeHTTP(adminListRec, adminListReq)
	if adminListRec.Code != http.StatusForbidden {
		t.Fatalf("non-admin GET /api/admin/invites = %d, want 403", adminListRec.Code)
	}
}

func TestAdminMemberManagement(t *testing.T) {
	handler := setupTestApp(t)
	adminCookie := loginAndEnrollAdmin(t, handler)

	// Onboard Alice
	invBody, _ := json.Marshal(map[string]any{"expires_in_hours": 24})
	invReq := httptest.NewRequest(http.MethodPost, "/api/admin/invites", bytes.NewReader(invBody))
	invReq.Header.Set("Content-Type", "application/json")
	invReq.AddCookie(adminCookie)
	invRec := httptest.NewRecorder()
	handler.ServeHTTP(invRec, invReq)
	var invResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &invResp)

	accBody, _ := json.Marshal(map[string]string{"username": "alice", "password": "alice-strong-password"})
	accReq := httptest.NewRequest(http.MethodPost, "/api/invites/"+invResp.Token+"/accept", bytes.NewReader(accBody))
	accReq.Header.Set("Content-Type", "application/json")
	accRec := httptest.NewRecorder()
	handler.ServeHTTP(accRec, accReq)
	var accResp struct {
		Member struct {
			ID string `json:"id"`
		} `json:"member"`
	}
	_ = json.Unmarshal(accRec.Body.Bytes(), &accResp)
	aliceCookie := findSessionCookie(t, accRec)

	// Enroll Alice TOTP
	aliceCookie = enrollMemberTOTP(t, handler, aliceCookie)

	// 1. List members
	listReq := httptest.NewRequest(http.MethodGet, "/api/admin/members", nil)
	listReq.AddCookie(adminCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/members = %d, want 200: %s", listRec.Code, listRec.Body.String())
	}
	var membersResp struct {
		Members []struct {
			ID           string `json:"id"`
			Username     string `json:"username"`
			Role         string `json:"role"`
			TotpEnrolled bool   `json:"totp_enrolled"`
		} `json:"members"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &membersResp); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	if len(membersResp.Members) != 2 {
		t.Fatalf("members count = %d, want 2", len(membersResp.Members))
	}

	var adminID string
	for _, m := range membersResp.Members {
		if m.Role == "admin" {
			adminID = m.ID
		}
		if m.Username == "alice" && !m.TotpEnrolled {
			t.Fatal("expected alice totp_enrolled = true")
		}
	}

	// 2. Reset Alice's 2FA/Passkeys
	resetReq := httptest.NewRequest(http.MethodPost, "/api/admin/members/"+accResp.Member.ID+"/reset-auth", nil)
	resetReq.AddCookie(adminCookie)
	resetRec := httptest.NewRecorder()
	handler.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusNoContent {
		t.Fatalf("reset-auth status = %d, want 204: %s", resetRec.Code, resetRec.Body.String())
	}

	// Alice's session should be revoked
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.AddCookie(aliceCookie)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("alice /api/auth/me after reset-auth = %d, want 401", meRec.Code)
	}

	// Alice logs in again -> totp_enroll_required
	reloginRec := postLogin(t, handler, "alice", "alice-strong-password")
	if reloginRec.Code != http.StatusOK {
		t.Fatalf("alice relogin status = %d, want 200", reloginRec.Code)
	}
	var reloginResp struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(reloginRec.Body.Bytes(), &reloginResp)
	if reloginResp.Status != "totp_enroll_required" {
		t.Fatalf("alice relogin status = %q, want totp_enroll_required", reloginResp.Status)
	}
	aliceCookie = findSessionCookie(t, reloginRec)

	// 3. Disable Alice -> revokes session and blocks login; cannot disable self
	selfDisReq := httptest.NewRequest(http.MethodPost, "/api/admin/members/"+adminID+"/disable", nil)
	selfDisReq.AddCookie(adminCookie)
	selfDisRec := httptest.NewRecorder()
	handler.ServeHTTP(selfDisRec, selfDisReq)
	if selfDisRec.Code != http.StatusBadRequest {
		t.Fatalf("self disable status = %d, want 400", selfDisRec.Code)
	}

	disReq := httptest.NewRequest(http.MethodPost, "/api/admin/members/"+accResp.Member.ID+"/disable", nil)
	disReq.AddCookie(adminCookie)
	disRec := httptest.NewRecorder()
	handler.ServeHTTP(disRec, disReq)
	if disRec.Code != http.StatusNoContent {
		t.Fatalf("disable alice status = %d, want 204", disRec.Code)
	}

	meRec2 := httptest.NewRecorder()
	meReq2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq2.AddCookie(aliceCookie)
	handler.ServeHTTP(meRec2, meReq2)
	if meRec2.Code != http.StatusUnauthorized {
		t.Fatalf("alice /api/auth/me after disable = %d, want 401", meRec2.Code)
	}

	disabledLoginRec := postLogin(t, handler, "alice", "alice-strong-password")
	if disabledLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled alice login = %d, want 401", disabledLoginRec.Code)
	}

	// 4. Enable then delete Alice
	enReq := httptest.NewRequest(http.MethodPost, "/api/admin/members/"+accResp.Member.ID+"/enable", nil)
	enReq.AddCookie(adminCookie)
	enRec := httptest.NewRecorder()
	handler.ServeHTTP(enRec, enReq)
	if enRec.Code != http.StatusNoContent {
		t.Fatalf("enable alice status = %d, want 204", enRec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/admin/members/"+accResp.Member.ID, nil)
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete alice status = %d, want 204", delRec.Code)
	}

	listRec2 := httptest.NewRecorder()
	handler.ServeHTTP(listRec2, listReq)
	_ = json.Unmarshal(listRec2.Body.Bytes(), &membersResp)
	if len(membersResp.Members) != 1 {
		t.Fatalf("members count after delete = %d, want 1", len(membersResp.Members))
	}
}

func TestExpiredInviteRejected(t *testing.T) {
	handler := setupTestApp(t)
	adminCookie := loginAndEnrollAdmin(t, handler)

	createReq := httptest.NewRequest(http.MethodPost, "/api/admin/invites", nil)
	createReq.AddCookie(adminCookie)
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create invite = %d, want 201", createRec.Code)
	}
	var created struct {
		Token  string `json:"token"`
		Invite struct {
			ID string `json:"id"`
		} `json:"invite"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://localhost:5432/ollin_test?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()

	if _, err := pool.Exec(context.Background(), `UPDATE invites SET expires_at = now() - interval '1 hour' WHERE id = $1`, created.Invite.ID); err != nil {
		t.Fatalf("expire invite: %v", err)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/invites/"+created.Token, nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusGone {
		t.Fatalf("GET expired invite = %d, want 410: %s", getRec.Code, getRec.Body.String())
	}

	accBody, _ := json.Marshal(map[string]string{"username": "carol", "password": "carol-strong-password"})
	accReq := httptest.NewRequest(http.MethodPost, "/api/invites/"+created.Token+"/accept", bytes.NewReader(accBody))
	accReq.Header.Set("Content-Type", "application/json")
	accRec := httptest.NewRecorder()
	handler.ServeHTTP(accRec, accReq)
	if accRec.Code != http.StatusGone {
		t.Fatalf("accept expired invite = %d, want 410: %s", accRec.Code, accRec.Body.String())
	}

	revReq := httptest.NewRequest(http.MethodDelete, "/api/admin/invites/"+created.Invite.ID, nil)
	revReq.AddCookie(adminCookie)
	revRec := httptest.NewRecorder()
	handler.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusNotFound {
		t.Fatalf("revoke expired invite = %d, want 404", revRec.Code)
	}
}
