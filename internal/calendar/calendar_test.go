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

func TestCalendarRecurrenceValidationAndDefaults(t *testing.T) {
	handler, _ := setupCalendarTestApp(t)
	cookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")

	// Omitting recurrence defaults to "none".
	defaultRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":    "One-off",
		"start_at": "2026-12-01T10:00:00Z",
		"end_at":   "2026-12-01T11:00:00Z",
	}, cookie)
	if defaultRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", defaultRec.Code, defaultRec.Body.String())
	}
	var defaultResp struct {
		Event struct {
			Recurrence string `json:"recurrence"`
		} `json:"event"`
	}
	if err := json.Unmarshal(defaultRec.Body.Bytes(), &defaultResp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if defaultResp.Event.Recurrence != "none" {
		t.Fatalf("expected default recurrence 'none', got %q", defaultResp.Event.Recurrence)
	}

	// Valid rules are accepted and persisted.
	for _, rule := range []string{"none", "daily", "weekly", "monthly", "yearly"} {
		rec := postJSON(t, handler, "/api/events", map[string]any{
			"title":      "Rule " + rule,
			"start_at":   "2026-12-01T10:00:00Z",
			"end_at":     "2026-12-01T11:00:00Z",
			"recurrence": rule,
		}, cookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 for recurrence %q, got %d: %s", rule, rec.Code, rec.Body.String())
		}
		var resp struct {
			Event struct {
				ID         string `json:"id"`
				Recurrence string `json:"recurrence"`
			} `json:"event"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Event.Recurrence != rule {
			t.Fatalf("expected recurrence %q, got %q", rule, resp.Event.Recurrence)
		}

		getReq := httptest.NewRequest(http.MethodGet, "/api/events/"+resp.Event.ID, nil)
		getReq.AddCookie(cookie)
		getRec := httptest.NewRecorder()
		handler.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("expected 200 on GET, got %d", getRec.Code)
		}
		var getResp struct {
			Event struct {
				Recurrence string `json:"recurrence"`
			} `json:"event"`
		}
		if err := json.Unmarshal(getRec.Body.Bytes(), &getResp); err != nil {
			t.Fatalf("decode GET response: %v", err)
		}
		if getResp.Event.Recurrence != rule {
			t.Fatalf("expected persisted recurrence %q, got %q", rule, getResp.Event.Recurrence)
		}
	}

	// Invalid recurrence rule returns 400.
	badRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Bad Rule",
		"start_at":   "2026-12-01T10:00:00Z",
		"end_at":     "2026-12-01T11:00:00Z",
		"recurrence": "hourly",
	}, cookie)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid recurrence, got %d: %s", badRec.Code, badRec.Body.String())
	}
}

func TestCalendarRecurrenceExpansionAndDSTBoundaries(t *testing.T) {
	handler, _ := setupCalendarTestApp(t)
	cookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")

	// 1. Daily timed event across US Spring Forward DST boundary (2026-03-08 in America/New_York).
	// Starts 2026-03-06 09:00 EST (14:00Z), before the queried window (2026-03-07..2026-03-09).
	dailyRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Morning Standup",
		"start_at":   "2026-03-06T14:00:00Z",
		"end_at":     "2026-03-06T15:00:00Z",
		"all_day":    false,
		"timezone":   "America/New_York",
		"recurrence": "daily",
	}, cookie)
	if dailyRec.Code != http.StatusCreated {
		t.Fatalf("create daily event: %d %s", dailyRec.Code, dailyRec.Body.String())
	}

	// 2. Weekly all-day event starting 2026-03-01.
	weeklyRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Sunday Reset",
		"start_at":   "2026-03-01T00:00:00Z",
		"end_at":     "2026-03-01T23:59:59Z",
		"all_day":    true,
		"timezone":   "America/New_York",
		"recurrence": "weekly",
	}, cookie)
	if weeklyRec.Code != http.StatusCreated {
		t.Fatalf("create weekly all-day event: %d %s", weeklyRec.Code, weeklyRec.Body.String())
	}

	// 3. Monthly event starting 2026-01-15.
	monthlyRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Pay Rent",
		"start_at":   "2026-01-15T12:00:00Z",
		"end_at":     "2026-01-15T12:30:00Z",
		"all_day":    false,
		"timezone":   "UTC",
		"recurrence": "monthly",
	}, cookie)
	if monthlyRec.Code != http.StatusCreated {
		t.Fatalf("create monthly event: %d %s", monthlyRec.Code, monthlyRec.Body.String())
	}

	// 4. Yearly event starting 2025-03-10.
	yearlyRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Anniversary",
		"start_at":   "2025-03-10T00:00:00Z",
		"end_at":     "2025-03-10T23:59:59Z",
		"all_day":    true,
		"timezone":   "UTC",
		"recurrence": "yearly",
	}, cookie)
	if yearlyRec.Code != http.StatusCreated {
		t.Fatalf("create yearly event: %d %s", yearlyRec.Code, yearlyRec.Body.String())
	}

	// Query 2026-03-07T00:00:00Z .. 2026-03-15T23:59:59Z.
	req := httptest.NewRequest(http.MethodGet, "/api/events?start=2026-03-07T00:00:00Z&end=2026-03-15T23:59:59Z", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list events: %d %s", rec.Code, rec.Body.String())
	}

	var listResp struct {
		Events []struct {
			ID            string    `json:"id"`
			Title         string    `json:"title"`
			StartAt       time.Time `json:"start_at"`
			EndAt         time.Time `json:"end_at"`
			SeriesStartAt time.Time `json:"series_start_at"`
			SeriesEndAt   time.Time `json:"series_end_at"`
		} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}

	var standupStarts []string
	var sundayStarts []string
	var rentCount, annivCount int
	for _, ev := range listResp.Events {
		switch ev.Title {
		case "Morning Standup":
			standupStarts = append(standupStarts, ev.StartAt.UTC().Format(time.RFC3339))
			if ev.SeriesStartAt.UTC().Format(time.RFC3339) != "2026-03-06T14:00:00Z" {
				t.Fatalf("expected series_start_at 2026-03-06T14:00:00Z, got %s", ev.SeriesStartAt.UTC().Format(time.RFC3339))
			}
		case "Sunday Reset":
			sundayStarts = append(sundayStarts, ev.StartAt.UTC().Format(time.RFC3339))
		case "Pay Rent":
			rentCount++
			if ev.StartAt.UTC().Format(time.RFC3339) != "2026-03-15T12:00:00Z" {
				t.Fatalf("expected Pay Rent on 2026-03-15T12:00:00Z, got %s", ev.StartAt.UTC().Format(time.RFC3339))
			}
		case "Anniversary":
			annivCount++
			if ev.StartAt.UTC().Format(time.RFC3339) != "2026-03-10T00:00:00Z" {
				t.Fatalf("expected Anniversary on 2026-03-10T00:00:00Z, got %s", ev.StartAt.UTC().Format(time.RFC3339))
			}
		}
	}

	// Standup: 9 days (Mar 7..15). Mar 7 is 14:00Z (EST), Mar 8..15 are 13:00Z (EDT).
	if len(standupStarts) != 9 {
		t.Fatalf("expected 9 standup occurrences, got %d: %v", len(standupStarts), standupStarts)
	}
	if standupStarts[0] != "2026-03-07T14:00:00Z" {
		t.Fatalf("expected Mar 7 standup at 14:00:00Z (EST), got %s", standupStarts[0])
	}
	if standupStarts[1] != "2026-03-08T13:00:00Z" {
		t.Fatalf("expected Mar 8 standup at 13:00:00Z (EDT), got %s", standupStarts[1])
	}

	// Sunday Reset: Mar 8 and Mar 15 (Mar 1 is before range).
	if len(sundayStarts) != 2 || sundayStarts[0] != "2026-03-08T00:00:00Z" || sundayStarts[1] != "2026-03-15T00:00:00Z" {
		t.Fatalf("expected Sunday Reset on Mar 8 and Mar 15, got %v", sundayStarts)
	}
	if rentCount != 1 {
		t.Fatalf("expected 1 Pay Rent occurrence, got %d", rentCount)
	}
	if annivCount != 1 {
		t.Fatalf("expected 1 Anniversary occurrence, got %d", annivCount)
	}

	// 5. Month-end clamping: Jan 31 monthly event clamps to Feb 28 in non-leap year 2026.
	monthEndRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Month End",
		"start_at":   "2026-01-31T10:00:00Z",
		"end_at":     "2026-01-31T11:00:00Z",
		"timezone":   "UTC",
		"recurrence": "monthly",
	}, cookie)
	if monthEndRec.Code != http.StatusCreated {
		t.Fatalf("create month-end event: %d %s", monthEndRec.Code, monthEndRec.Body.String())
	}
	febReq := httptest.NewRequest(http.MethodGet, "/api/events?start=2026-02-01T00:00:00Z&end=2026-02-28T23:59:59Z", nil)
	febReq.AddCookie(cookie)
	febRec := httptest.NewRecorder()
	handler.ServeHTTP(febRec, febReq)
	if febRec.Code != http.StatusOK {
		t.Fatalf("list feb events: %d", febRec.Code)
	}
	var febResp struct {
		Events []struct {
			Title   string    `json:"title"`
			StartAt time.Time `json:"start_at"`
		} `json:"events"`
	}
	if err := json.Unmarshal(febRec.Body.Bytes(), &febResp); err != nil {
		t.Fatalf("decode feb list: %v", err)
	}
	foundFeb28 := false
	for _, ev := range febResp.Events {
		if ev.Title == "Month End" {
			if ev.StartAt.UTC().Format(time.RFC3339) != "2026-02-28T10:00:00Z" {
				t.Fatalf("expected Month End clamped to 2026-02-28T10:00:00Z, got %s", ev.StartAt.UTC().Format(time.RFC3339))
			}
			foundFeb28 = true
		}
	}
	if !foundFeb28 {
		t.Fatalf("expected Month End occurrence in Feb 2026")
	}
}

func TestCalendarRecurringSeriesEditAndDelete(t *testing.T) {
	handler, pool := setupCalendarTestApp(t)
	ownerCookie := authenticateMember(t, handler, "admin", "correct-horse-battery-staple")
	memberCookie := createAuthenticatedMember(t, handler, pool, "bob")

	createRec := postJSON(t, handler, "/api/events", map[string]any{
		"title":      "Trash Day",
		"start_at":   "2026-04-01T08:00:00Z",
		"end_at":     "2026-04-01T09:00:00Z",
		"timezone":   "UTC",
		"visibility": "household_view",
		"recurrence": "weekly",
	}, ownerCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create recurring event: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Event struct {
			ID string `json:"id"`
		} `json:"event"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	seriesID := created.Event.ID

	// Non-owner cannot edit a household_view recurring series.
	forbiddenBody, _ := json.Marshal(map[string]any{
		"title":      "Hacked",
		"start_at":   "2026-04-01T08:00:00Z",
		"end_at":     "2026-04-01T09:00:00Z",
		"timezone":   "UTC",
		"visibility": "household_view",
		"recurrence": "daily",
	})
	forbiddenReq := httptest.NewRequest(http.MethodPut, "/api/events/"+seriesID, bytes.NewReader(forbiddenBody))
	forbiddenReq.Header.Set("Content-Type", "application/json")
	forbiddenReq.AddCookie(memberCookie)
	forbiddenRec := httptest.NewRecorder()
	handler.ServeHTTP(forbiddenRec, forbiddenReq)
	if forbiddenRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner PUT on household_view series, got %d", forbiddenRec.Code)
	}

	// Owner updates the entire series from weekly to daily with a new title.
	updateBody, _ := json.Marshal(map[string]any{
		"title":      "Recycling & Trash",
		"start_at":   "2026-04-01T07:30:00Z",
		"end_at":     "2026-04-01T08:30:00Z",
		"timezone":   "UTC",
		"visibility": "household_view",
		"recurrence": "daily",
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/events/"+seriesID, bytes.NewReader(updateBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(ownerCookie)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on series PUT, got %d: %s", putRec.Code, putRec.Body.String())
	}

	// Querying 2026-04-01..2026-04-03 now returns 3 daily occurrences with updated title/time.
	listReq := httptest.NewRequest(http.MethodGet, "/api/events?start=2026-04-01T00:00:00Z&end=2026-04-03T23:59:59Z", nil)
	listReq.AddCookie(memberCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list after update: %d", listRec.Code)
	}
	var listResp struct {
		Events []struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			Recurrence string `json:"recurrence"`
		} `json:"events"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Events) != 3 {
		t.Fatalf("expected 3 updated daily occurrences, got %d", len(listResp.Events))
	}
	for _, ev := range listResp.Events {
		if ev.ID != seriesID || ev.Title != "Recycling & Trash" || ev.Recurrence != "daily" {
			t.Fatalf("unexpected occurrence after series edit: %+v", ev)
		}
	}

	// Owner deletes the entire series.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/events/"+seriesID, nil)
	delReq.AddCookie(ownerCookie)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on series DELETE, got %d", delRec.Code)
	}

	// Subsequent range query returns 0 occurrences.
	afterReq := httptest.NewRequest(http.MethodGet, "/api/events?start=2026-04-01T00:00:00Z&end=2026-04-03T23:59:59Z", nil)
	afterReq.AddCookie(ownerCookie)
	afterRec := httptest.NewRecorder()
	handler.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusOK {
		t.Fatalf("list after delete: %d", afterRec.Code)
	}
	if err := json.Unmarshal(afterRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode after delete: %v", err)
	}
	if len(listResp.Events) != 0 {
		t.Fatalf("expected 0 occurrences after series delete, got %d", len(listResp.Events))
	}
}
