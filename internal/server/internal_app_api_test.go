package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/server"
)

func TestInternalAppAPI_TokenInjectionAndMembers(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, pool, _ := setupTestAppsServer(t, docker, caddy)
	ctx := context.Background()

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	// Create an active member and a disabled member to verify active-only filtering.
	_ = createAndLoginMember(t, handler, pool, adminCookie, "alice", "alice-password-123")
	_ = createAndLoginMember(t, handler, pool, adminCookie, "bob", "bob-password-123")

	var aliceID, bobID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM members WHERE username = 'alice'`).Scan(&aliceID); err != nil {
		t.Fatalf("lookup alice id: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM members WHERE username = 'bob'`).Scan(&bobID); err != nil {
		t.Fatalf("lookup bob id: %v", err)
	}

	disableReq := httptest.NewRequest(http.MethodPost, "/api/admin/members/"+bobID+"/disable", nil)
	disableReq.AddCookie(adminCookie)
	disableRec := httptest.NewRecorder()
	handler.ServeHTTP(disableRec, disableReq)
	if disableRec.Code != http.StatusNoContent {
		t.Fatalf("disable bob status = %d: %s", disableRec.Code, disableRec.Body.String())
	}

	// Attach an App and verify OLLIN_CORE_URL + OLLIN_APP_TOKEN injection and hash persistence.
	notesManifestURL := serveManifestURL(t, `{
		"slug": "notes",
		"name": "Notes",
		"version": "0.1.0",
		"image": "ghcr.io/garrett-buryska/ollin-notes:latest",
		"port": 3000,
		"env": {
			"OLLIN_APP_TOKEN": { "default": "spoofed" }
		}
	}`)
	attachPayload, _ := json.Marshal(map[string]any{
		"source_type":  "manifest",
		"manifest_url": notesManifestURL,
		"env":          map[string]string{"OLLIN_APP_TOKEN": "spoofed"},
	})
	attachReq := httptest.NewRequest(http.MethodPost, "/api/admin/apps", bytes.NewReader(attachPayload))
	attachReq.Header.Set("Content-Type", "application/json")
	attachReq.AddCookie(adminCookie)
	attachRec := httptest.NewRecorder()
	handler.ServeHTTP(attachRec, attachReq)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach status = %d, body = %s", attachRec.Code, attachRec.Body.String())
	}

	var attached struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(attachRec.Body.Bytes(), &attached); err != nil {
		t.Fatalf("decode attach response: %v", err)
	}

	if len(docker.createdSpecs) != 1 {
		t.Fatalf("createdSpecs len = %d, want 1", len(docker.createdSpecs))
	}
	spec := docker.createdSpecs[0]
	coreURL := findContainerEnv(spec, "OLLIN_CORE_URL")
	appToken := findContainerEnv(spec, "OLLIN_APP_TOKEN")
	if coreURL != "http://host.docker.internal:8080" {
		t.Fatalf("OLLIN_CORE_URL = %q, want http://host.docker.internal:8080", coreURL)
	}
	if appToken == "" || appToken == "spoofed" {
		t.Fatalf("OLLIN_APP_TOKEN = %q, expected generated secret token", appToken)
	}

	var storedHash string
	if err := pool.QueryRow(ctx, `SELECT app_token_hash FROM installed_apps WHERE id = $1`, attached.App.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query app_token_hash: %v", err)
	}
	if storedHash == "" || storedHash == appToken {
		t.Fatalf("app_token_hash = %q, expected non-empty hash distinct from plaintext token", storedHash)
	}

	// Construct a fresh root handler via server.New against the real PostgreSQL pool.
	coreHandler := server.New(pool, config.Config{
		Addr:          ":8080",
		DatabaseURL:   "postgres://localhost:5432/ollin_test?sslmode=disable",
		Domain:        "example.com",
		Origin:        "https://ollin.example.com",
		RPID:          "example.com",
		TrustProxy:    true,
		AdminUsername: "admin",
		AdminPassword: "correct-horse-battery-staple",
	})

	// Unauthenticated or invalid token requests must return 401.
	for _, authHeader := range []string{"", "Basic abc", "Bearer ", "Bearer wrong-token"} {
		req := httptest.NewRequest(http.MethodGet, "/api/internal/members", nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		coreHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /api/internal/members (%q) status = %d, want 401", authHeader, rec.Code)
		}
	}

	// Valid token returns active Household Members only (admin and alice, not disabled bob).
	membersReq := httptest.NewRequest(http.MethodGet, "/api/internal/members", nil)
	membersReq.Header.Set("Authorization", "Bearer "+appToken)
	membersRec := httptest.NewRecorder()
	coreHandler.ServeHTTP(membersRec, membersReq)
	if membersRec.Code != http.StatusOK {
		t.Fatalf("GET /api/internal/members status = %d, body = %s", membersRec.Code, membersRec.Body.String())
	}
	var membersResp struct {
		Members []apps.InternalMember `json:"members"`
	}
	if err := json.Unmarshal(membersRec.Body.Bytes(), &membersResp); err != nil {
		t.Fatalf("decode members response: %v", err)
	}
	if len(membersResp.Members) != 2 {
		t.Fatalf("active members len = %d, want 2: %+v", len(membersResp.Members), membersResp.Members)
	}
	if membersResp.Members[0].Username != "admin" || membersResp.Members[0].Role != "admin" {
		t.Fatalf("first member = %+v, want admin", membersResp.Members[0])
	}
	if membersResp.Members[1].ID != aliceID || membersResp.Members[1].Username != "alice" || membersResp.Members[1].Role != "member" {
		t.Fatalf("second member = %+v, want alice (%s)", membersResp.Members[1], aliceID)
	}

	// Detaching the App invalidates its token.
	detachReq := httptest.NewRequest(http.MethodDelete, "/api/admin/apps/"+attached.App.ID, nil)
	detachReq.AddCookie(adminCookie)
	detachRec := httptest.NewRecorder()
	handler.ServeHTTP(detachRec, detachReq)
	if detachRec.Code != http.StatusOK {
		t.Fatalf("detach status = %d: %s", detachRec.Code, detachRec.Body.String())
	}

	revokedReq := httptest.NewRequest(http.MethodGet, "/api/internal/members", nil)
	revokedReq.Header.Set("Authorization", "Bearer "+appToken)
	revokedRec := httptest.NewRecorder()
	coreHandler.ServeHTTP(revokedRec, revokedReq)
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/internal/members after detach status = %d, want 401", revokedRec.Code)
	}
}
