package calendar_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/calendar"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func setupCalendarTestApp(t *testing.T) (http.Handler, *pgxpool.Pool) {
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

	if _, err := pool.Exec(ctx, "TRUNCATE TABLE events, webauthn_challenges, sessions, members RESTART IDENTITY CASCADE"); err != nil {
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

	if err := db.SeedAdmin(ctx, pool, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	authHandler := auth.NewHandler(pool, cfg)
	calHandler := calendar.NewHandler(pool, authHandler)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", authHandler.Login)
	mux.HandleFunc("POST /api/auth/totp/enroll/setup", authHandler.TOTPEnrollSetup)
	mux.HandleFunc("POST /api/auth/totp/enroll/verify", authHandler.TOTPEnrollVerify)
	mux.HandleFunc("GET /api/events", calHandler.List)
	mux.HandleFunc("POST /api/events", calHandler.Create)
	mux.HandleFunc("GET /api/events/{id}", calHandler.Get)
	mux.HandleFunc("PUT /api/events/{id}", calHandler.Update)
	mux.HandleFunc("DELETE /api/events/{id}", calHandler.Delete)

	return mux, pool
}

func postJSON(t *testing.T, handler http.Handler, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func findCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == "ollin_session" {
			return c
		}
	}
	return nil
}

func authenticateMember(t *testing.T, handler http.Handler, username, password string) *http.Cookie {
	t.Helper()
	loginRec := postJSON(t, handler, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login %s failed: %d %s", username, loginRec.Code, loginRec.Body.String())
	}
	cookie := findCookie(t, loginRec)
	setupRec := postJSON(t, handler, "/api/auth/totp/enroll/setup", nil, cookie)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("totp setup %s failed: %d", username, setupRec.Code)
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
	verifyRec := postJSON(t, handler, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("totp verify %s failed: %d", username, verifyRec.Code)
	}
	if upgraded := findCookie(t, verifyRec); upgraded != nil {
		return upgraded
	}
	return cookie
}

func createAuthenticatedMember(t *testing.T, handler http.Handler, pool *pgxpool.Pool, username string) *http.Cookie {
	t.Helper()
	password := "member-password-123"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO members (username, password_hash, role)
		VALUES ($1, $2, 'member')
	`, username, string(hash)); err != nil {
		t.Fatalf("insert member %s: %v", username, err)
	}
	return authenticateMember(t, handler, username, password)
}

func TestCalendarRequireAuthAndCreateListPrivateEvent(t *testing.T) {
	handler, _ := setupCalendarTestApp(t)

	// Unauthenticated request is rejected.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauthRec.Code)
	}

	// Pending 2FA session is rejected.
	pendingRec := postJSON(t, handler, "/api/auth/login", map[string]string{
		"username": "admin",
		"password": "correct-horse-battery-staple",
	}, nil)
	pendingCookie := findCookie(t, pendingRec)
	pendingReq := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	pendingReq.AddCookie(pendingCookie)
	pendingCalRec := httptest.NewRecorder()
	handler.ServeHTTP(pendingCalRec, pendingReq)
	if pendingCalRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for pending 2FA session, got %d", pendingCalRec.Code)
	}

	// Authenticate admin completely.
	cookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")

	start := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 16, 30, 0, 0, time.UTC)

	createRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":       "Dentist Appointment",
		"description": "Routine cleaning",
		"start_at":    start.Format(time.RFC3339),
		"end_at":      end.Format(time.RFC3339),
		"all_day":     false,
		"timezone":    "America/Chicago",
	}, cookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var createResp struct {
		Event calendar.Event `json:"event"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if createResp.Event.ID == "" {
		t.Errorf("expected event ID to be set")
	}
	if createResp.Event.Title != "Dentist Appointment" {
		t.Errorf("expected title 'Dentist Appointment', got %q", createResp.Event.Title)
	}
	if createResp.Event.Visibility != "private" {
		t.Errorf("expected default visibility 'private', got %q", createResp.Event.Visibility)
	}
	if createResp.Event.Timezone != "America/Chicago" {
		t.Errorf("expected timezone 'America/Chicago', got %q", createResp.Event.Timezone)
	}
	if !createResp.Event.StartAt.Equal(start) || !createResp.Event.EndAt.Equal(end) {
		t.Errorf("expected start/end %v..%v, got %v..%v", start, end, createResp.Event.StartAt, createResp.Event.EndAt)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	listReq.AddCookie(cookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Events []calendar.Event `json:"events"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listResp.Events) != 1 || listResp.Events[0].ID != createResp.Event.ID {
		t.Fatalf("expected 1 listed event with ID %s, got %+v", createResp.Event.ID, listResp.Events)
	}
}

func TestCalendarAllDayTimezoneValidationAndRangeFilter(t *testing.T) {
	handler, _ := setupCalendarTestApp(t)
	cookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")

	// Invalid timezone is rejected.
	badTZ := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "Bad TZ",
		"start_at": "2026-12-10T10:00:00Z",
		"end_at":   "2026-12-10T11:00:00Z",
		"timezone": "Mars/Olympus_Mons",
	}, cookie)
	if badTZ.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid timezone, got %d", badTZ.Code)
	}

	// end_at before start_at is rejected.
	badRange := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "Backwards",
		"start_at": "2026-12-10T12:00:00Z",
		"end_at":   "2026-12-10T11:00:00Z",
		"timezone": "UTC",
	}, cookie)
	if badRange.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for end_at < start_at, got %d", badRange.Code)
	}

	// Create an all-day event on Dec 15 and a timed event on Dec 20.
	dec15 := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "Anniversary",
		"start_at": "2026-12-15T00:00:00Z",
		"end_at":   "2026-12-15T23:59:59Z",
		"all_day":  true,
		"timezone": "America/New_York",
	}, cookie)
	if dec15.Code != http.StatusCreated {
		t.Fatalf("expected 201 for all-day event, got %d: %s", dec15.Code, dec15.Body.String())
	}

	dec20 := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "Flight",
		"start_at": "2026-12-20T14:00:00Z",
		"end_at":   "2026-12-20T17:00:00Z",
		"all_day":  false,
		"timezone": "UTC",
	}, cookie)
	if dec20.Code != http.StatusCreated {
		t.Fatalf("expected 201 for Dec 20 event, got %d", dec20.Code)
	}

	// Range query for Dec 14..Dec 16 returns only Anniversary.
	rangeReq := httptest.NewRequest(http.MethodGet, "/api/events?start=2026-12-14T00:00:00Z&end=2026-12-16T23:59:59Z", nil)
	rangeReq.AddCookie(cookie)
	rangeRec := httptest.NewRecorder()
	handler.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for range query, got %d", rangeRec.Code)
	}
	var rangeResp struct {
		Events []calendar.Event `json:"events"`
	}
	if err := json.Unmarshal(rangeRec.Body.Bytes(), &rangeResp); err != nil {
		t.Fatalf("decode range response: %v", err)
	}
	if len(rangeResp.Events) != 1 || rangeResp.Events[0].Title != "Anniversary" || !rangeResp.Events[0].AllDay {
		t.Fatalf("expected only all-day Anniversary event, got %+v", rangeResp.Events)
	}
}

func TestCalendarThreeWayVisibilityMatrixAndDelete(t *testing.T) {
	handler, pool := setupCalendarTestApp(t)
	adminCookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")
	bobCookie := createAuthenticatedMember(t, handler, pool, "bob")

	// 1. Bob creates a Private event.
	createRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "Bob Private Event",
		"start_at": "2026-12-12T09:00:00Z",
		"end_at":   "2026-12-12T10:00:00Z",
		"timezone": "UTC",
	}, bobCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Event calendar.Event `json:"event"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	eventID := created.Event.ID

	// Admin cannot see Bob's Private event in GET/PUT/DELETE (404).
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		var body []byte
		if method == http.MethodPut {
			body, _ = json.Marshal(map[string]any{
				"title":    "Hijack",
				"start_at": "2026-12-12T09:00:00Z",
				"end_at":   "2026-12-12T10:00:00Z",
				"timezone": "UTC",
			})
		}
		req := httptest.NewRequest(method, "/api/events/"+eventID, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404 for admin %s on bob's private event, got %d", method, rec.Code)
		}
	}

	// 2. Bob switches event to household_view.
	updatePayload, _ := json.Marshal(map[string]any{
		"title":       "Family Dinner",
		"description": "At grandma's",
		"start_at":    "2026-12-12T18:00:00Z",
		"end_at":      "2026-12-12T20:00:00Z",
		"all_day":     false,
		"timezone":    "America/Chicago",
		"visibility":  "household_view",
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/events/"+eventID, bytes.NewReader(updatePayload))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(bobCookie)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on bob PUT household_view, got %d: %s", putRec.Code, putRec.Body.String())
	}

	// Admin can GET it, but cannot PUT or DELETE a household_view event owned by Bob.
	getAdmin := httptest.NewRequest(http.MethodGet, "/api/events/"+eventID, nil)
	getAdmin.AddCookie(adminCookie)
	getAdminRec := httptest.NewRecorder()
	handler.ServeHTTP(getAdminRec, getAdmin)
	if getAdminRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin GET household_view, got %d", getAdminRec.Code)
	}

	putAdmin := httptest.NewRequest(http.MethodPut, "/api/events/"+eventID, bytes.NewReader(updatePayload))
	putAdmin.Header.Set("Content-Type", "application/json")
	putAdmin.AddCookie(adminCookie)
	putAdminRec := httptest.NewRecorder()
	handler.ServeHTTP(putAdminRec, putAdmin)
	if putAdminRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for admin PUT household_view owned by bob, got %d", putAdminRec.Code)
	}

	delAdminView := httptest.NewRequest(http.MethodDelete, "/api/events/"+eventID, nil)
	delAdminView.AddCookie(adminCookie)
	delAdminViewRec := httptest.NewRecorder()
	handler.ServeHTTP(delAdminViewRec, delAdminView)
	if delAdminViewRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for admin DELETE household_view owned by bob, got %d", delAdminViewRec.Code)
	}

	// 3. Bob switches event to household_edit.
	editPayload, _ := json.Marshal(map[string]any{
		"title":       "Family Dinner",
		"description": "At grandma's",
		"start_at":    "2026-12-12T18:00:00Z",
		"end_at":      "2026-12-12T20:00:00Z",
		"all_day":     false,
		"timezone":    "America/Chicago",
		"visibility":  "household_edit",
	})
	putEditReq := httptest.NewRequest(http.MethodPut, "/api/events/"+eventID, bytes.NewReader(editPayload))
	putEditReq.Header.Set("Content-Type", "application/json")
	putEditReq.AddCookie(bobCookie)
	putEditRec := httptest.NewRecorder()
	handler.ServeHTTP(putEditRec, putEditReq)
	if putEditRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on bob PUT household_edit, got %d", putEditRec.Code)
	}

	// Seed a third member (alice) to test non-owner, non-admin behavior on household_edit.
	aliceCookie := createAuthenticatedMember(t, handler, pool, "alice")

	// Alice can update content of household_edit event while keeping visibility.
	aliceUpdate, _ := json.Marshal(map[string]any{
		"title":       "Family Dinner + Dessert",
		"description": "Bring pie",
		"start_at":    "2026-12-12T18:00:00Z",
		"end_at":      "2026-12-12T20:30:00Z",
		"all_day":     false,
		"timezone":    "America/Chicago",
		"visibility":  "household_edit",
	})
	alicePut := httptest.NewRequest(http.MethodPut, "/api/events/"+eventID, bytes.NewReader(aliceUpdate))
	alicePut.Header.Set("Content-Type", "application/json")
	alicePut.AddCookie(aliceCookie)
	alicePutRec := httptest.NewRecorder()
	handler.ServeHTTP(alicePutRec, alicePut)
	if alicePutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for alice PUT on household_edit, got %d: %s", alicePutRec.Code, alicePutRec.Body.String())
	}

	// Alice cannot change visibility or DELETE Bob's household_edit event.
	aliceChangeVis, _ := json.Marshal(map[string]any{
		"title":      "Family Dinner + Dessert",
		"start_at":   "2026-12-12T18:00:00Z",
		"end_at":     "2026-12-12T20:30:00Z",
		"timezone":   "America/Chicago",
		"visibility": "private",
	})
	aliceVisReq := httptest.NewRequest(http.MethodPut, "/api/events/"+eventID, bytes.NewReader(aliceChangeVis))
	aliceVisReq.Header.Set("Content-Type", "application/json")
	aliceVisReq.AddCookie(aliceCookie)
	aliceVisRec := httptest.NewRecorder()
	handler.ServeHTTP(aliceVisRec, aliceVisReq)
	if aliceVisRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for alice changing visibility on household_edit, got %d", aliceVisRec.Code)
	}

	aliceDel := httptest.NewRequest(http.MethodDelete, "/api/events/"+eventID, nil)
	aliceDel.AddCookie(aliceCookie)
	aliceDelRec := httptest.NewRecorder()
	handler.ServeHTTP(aliceDelRec, aliceDel)
	if aliceDelRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for alice DELETE on household_edit, got %d", aliceDelRec.Code)
	}

	// Admin CAN delete Bob's household_edit event, and subsequent GET returns 404.
	adminDel := httptest.NewRequest(http.MethodDelete, "/api/events/"+eventID, nil)
	adminDel.AddCookie(adminCookie)
	adminDelRec := httptest.NewRecorder()
	handler.ServeHTTP(adminDelRec, adminDel)
	if adminDelRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for admin DELETE on household_edit, got %d: %s", adminDelRec.Code, adminDelRec.Body.String())
	}

	afterReq := httptest.NewRequest(http.MethodGet, "/api/events/"+eventID, nil)
	afterReq.AddCookie(bobCookie)
	afterRec := httptest.NewRecorder()
	handler.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", afterRec.Code)
	}
}
