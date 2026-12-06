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

	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/notes"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func setupNotesTestApp(t *testing.T) (http.Handler, *pgxpool.Pool) {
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

	if _, err := pool.Exec(ctx, "TRUNCATE TABLE notes, webauthn_challenges, sessions, members RESTART IDENTITY CASCADE"); err != nil {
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

	return server.New(pool, cfg), pool
}

func TestNotesRequireAuthenticationAndCreateListPrivateNote(t *testing.T) {
	handler, _ := setupNotesTestApp(t)

	// Unauthenticated request is rejected.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/notes", nil)
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauthRec.Code)
	}

	// Pending 2FA session is rejected.
	pendingRec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	pendingCookie := findSessionCookie(t, pendingRec)
	pendingReq := httptest.NewRequest(http.MethodGet, "/api/notes", nil)
	pendingReq.AddCookie(pendingCookie)
	pendingNotesRec := httptest.NewRecorder()
	handler.ServeHTTP(pendingNotesRec, pendingReq)
	if pendingNotesRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for pending 2FA session, got %d", pendingNotesRec.Code)
	}

	// Authenticate admin completely.
	cookie := authenticateAdmin(t, handler)

	// Create a Private Note.
	createRec := postJSONWithCookie(t, handler, "/api/notes", map[string]string{
		"title": "Grocery List",
		"body":  "- [ ] Milk\n- [ ] Eggs",
	}, cookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var createResp struct {
		Note notes.Note `json:"note"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if createResp.Note.ID == "" {
		t.Errorf("expected note ID to be set")
	}
	if createResp.Note.Title != "Grocery List" {
		t.Errorf("expected title 'Grocery List', got %q", createResp.Note.Title)
	}
	if createResp.Note.Body != "- [ ] Milk\n- [ ] Eggs" {
		t.Errorf("expected markdown body preserved, got %q", createResp.Note.Body)
	}
	if createResp.Note.Visibility != "private" {
		t.Errorf("expected default visibility 'private', got %q", createResp.Note.Visibility)
	}

	// List notes returns the created note.
	listReq := httptest.NewRequest(http.MethodGet, "/api/notes", nil)
	listReq.AddCookie(cookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", listRec.Code, listRec.Body.String())
	}

	var listResp struct {
		Notes []notes.Note `json:"notes"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listResp.Notes) != 1 || listResp.Notes[0].ID != createResp.Note.ID {
		t.Fatalf("expected 1 note matching created ID, got %+v", listResp.Notes)
	}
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

	loginRec := postLogin(t, handler, username, password)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login %s failed: %d %s", username, loginRec.Code, loginRec.Body.String())
	}
	cookie := findSessionCookie(t, loginRec)
	setupRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/setup", nil, cookie)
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
	verifyRec := postJSONWithCookie(t, handler, "/api/auth/totp/enroll/verify", map[string]string{"code": code}, cookie)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("totp verify %s failed: %d", username, verifyRec.Code)
	}
	if upgraded := findSessionCookie(t, verifyRec); upgraded != nil {
		return upgraded
	}
	return cookie
}

func TestNotesGetUpdateDeleteAndOwnerIsolation(t *testing.T) {
	handler, pool := setupNotesTestApp(t)
	adminCookie := authenticateAdmin(t, handler)
	bobCookie := createAuthenticatedMember(t, handler, pool, "bob")

	// Empty title is rejected.
	badRec := postJSONWithCookie(t, handler, "/api/notes", map[string]string{
		"title": "   ",
		"body":  "No title",
	}, adminCookie)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty title, got %d", badRec.Code)
	}

	// Admin creates a Private Note.
	createRec := postJSONWithCookie(t, handler, "/api/notes", map[string]string{
		"title": "Admin Journal",
		"body":  "# Day 1\n\nInitial thoughts.",
	}, adminCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Note notes.Note `json:"note"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	noteID := created.Note.ID

	// Admin can GET the Note by ID.
	getReq := httptest.NewRequest(http.MethodGet, "/api/notes/"+noteID, nil)
	getReq.AddCookie(adminCookie)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET note, got %d: %s", getRec.Code, getRec.Body.String())
	}

	// Admin can PUT to update title and Markdown body.
	updateBody, _ := json.Marshal(map[string]string{
		"title": "Admin Journal (Edited)",
		"body":  "# Day 1\n\n**Updated** thoughts with [link](https://example.com).",
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/notes/"+noteID, bytes.NewReader(updateBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(adminCookie)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT note, got %d: %s", putRec.Code, putRec.Body.String())
	}
	var updated struct {
		Note notes.Note `json:"note"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if updated.Note.Title != "Admin Journal (Edited)" || updated.Note.Visibility != "private" {
		t.Errorf("unexpected updated note: %+v", updated.Note)
	}

	// Bob cannot see Admin's Private Note in list, GET, PUT, or DELETE.
	bobListReq := httptest.NewRequest(http.MethodGet, "/api/notes", nil)
	bobListReq.AddCookie(bobCookie)
	bobListRec := httptest.NewRecorder()
	handler.ServeHTTP(bobListRec, bobListReq)
	if bobListRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on bob list, got %d", bobListRec.Code)
	}
	var bobList struct {
		Notes []notes.Note `json:"notes"`
	}
	_ = json.Unmarshal(bobListRec.Body.Bytes(), &bobList)
	if len(bobList.Notes) != 0 {
		t.Fatalf("expected 0 notes for bob, got %d", len(bobList.Notes))
	}

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		var rBody *bytes.Reader
		if method == http.MethodPut {
			rBody = bytes.NewReader(updateBody)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "/api/notes/"+noteID, rBody)
		if method == http.MethodPut {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(bobCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404 for bob %s on admin's private note, got %d", method, rec.Code)
		}
	}

	// Admin can DELETE the Note, and subsequent GET returns 404.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/notes/"+noteID, nil)
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on DELETE note, got %d: %s", delRec.Code, delRec.Body.String())
	}

	afterReq := httptest.NewRequest(http.MethodGet, "/api/notes/"+noteID, nil)
	afterReq.AddCookie(adminCookie)
	afterRec := httptest.NewRecorder()
	handler.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", afterRec.Code)
	}
}

func doJSONWithCookie(t *testing.T, handler http.Handler, method, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(bodyBytes))
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestNotesVisibilityPermissionMatrix(t *testing.T) {
	handler, pool := setupNotesTestApp(t)
	adminCookie := authenticateAdmin(t, handler)
	bobCookie := createAuthenticatedMember(t, handler, pool, "bob")
	carolCookie := createAuthenticatedMember(t, handler, pool, "carol")

	// Invalid visibility is rejected.
	badVisRec := doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Bad Vis",
		"body":       "nope",
		"visibility": "public",
	}, bobCookie)
	if badVisRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid visibility, got %d: %s", badVisRec.Code, badVisRec.Body.String())
	}

	createNote := func(cookie *http.Cookie, title, vis string) notes.Note {
		rec := doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
			"title":      title,
			"body":       "body for " + title,
			"visibility": vis,
		}, cookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s (%s) failed: %d %s", title, vis, rec.Code, rec.Body.String())
		}
		var resp struct {
			Note notes.Note `json:"note"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode note: %v", err)
		}
		return resp.Note
	}

	privNote := createNote(bobCookie, "Bob Private", "private")
	viewNote := createNote(bobCookie, "Bob Household View", "household_view")
	editNote := createNote(bobCookie, "Bob Household Edit", "household_edit")

	if viewNote.OwnerUsername != "bob" {
		t.Errorf("expected owner_username 'bob', got %q", viewNote.OwnerUsername)
	}

	// Carol sees household_view and household_edit, but not Bob's private note.
	carolListRec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes", nil, carolCookie)
	if carolListRec.Code != http.StatusOK {
		t.Fatalf("carol list failed: %d", carolListRec.Code)
	}
	var carolList struct {
		Notes []notes.Note `json:"notes"`
	}
	if err := json.Unmarshal(carolListRec.Body.Bytes(), &carolList); err != nil {
		t.Fatalf("decode carol list: %v", err)
	}
	if len(carolList.Notes) != 2 {
		t.Fatalf("expected 2 notes visible to carol, got %d", len(carolList.Notes))
	}

	// Carol can GET household_view and household_edit, gets 404 for private.
	if rec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes/"+privNote.ID, nil, carolCookie); rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for carol GET private note, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes/"+viewNote.ID, nil, carolCookie); rec.Code != http.StatusOK {
		t.Errorf("expected 200 for carol GET household_view note, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes/"+editNote.ID, nil, carolCookie); rec.Code != http.StatusOK {
		t.Errorf("expected 200 for carol GET household_edit note, got %d", rec.Code)
	}

	// Carol cannot PUT household_view (403), but CAN PUT household_edit (200).
	if rec := doJSONWithCookie(t, handler, http.MethodPut, "/api/notes/"+viewNote.ID, map[string]any{
		"title": "Hacked",
		"body":  "nope",
	}, carolCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for carol PUT household_view, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodPut, "/api/notes/"+editNote.ID, map[string]any{
		"title": "Bob Household Edit (Carol)",
		"body":  "collaborative edit",
	}, carolCookie); rec.Code != http.StatusOK {
		t.Errorf("expected 200 for carol PUT household_edit, got %d: %s", rec.Code, rec.Body.String())
	} else {
		var updated struct {
			Note struct {
				LastEditedByUsername string `json:"last_edited_by_username"`
			} `json:"note"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
			t.Fatalf("decode updated note: %v", err)
		}
		if updated.Note.LastEditedByUsername != "carol" {
			t.Errorf("expected last_edited_by_username = carol, got %q", updated.Note.LastEditedByUsername)
		}
	}

	// Carol cannot change visibility or delete Bob's household_edit or household_view notes (403).
	if rec := doJSONWithCookie(t, handler, http.MethodPatch, "/api/notes/"+editNote.ID+"/visibility", map[string]any{
		"visibility": "private",
	}, carolCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for carol PATCH visibility on household_edit, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodDelete, "/api/notes/"+editNote.ID, nil, carolCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for carol DELETE household_edit, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodDelete, "/api/notes/"+viewNote.ID, nil, carolCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for carol DELETE household_view, got %d", rec.Code)
	}

	// Admin cannot access Bob's private note (404).
	if rec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes/"+privNote.ID, nil, adminCookie); rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for admin GET bob private note, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodDelete, "/api/notes/"+privNote.ID, nil, adminCookie); rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for admin DELETE bob private note, got %d", rec.Code)
	}

	// Admin cannot edit body, change visibility, or delete Bob's household_view note (403),
	// but CAN change visibility and delete household_edit notes.
	if rec := doJSONWithCookie(t, handler, http.MethodPut, "/api/notes/"+viewNote.ID, map[string]any{
		"title": "Admin Edit",
		"body":  "nope",
	}, adminCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for admin PUT household_view, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodPatch, "/api/notes/"+viewNote.ID+"/visibility", map[string]any{
		"visibility": "private",
	}, adminCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for admin PATCH visibility on household_view, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodDelete, "/api/notes/"+viewNote.ID, nil, adminCookie); rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for admin DELETE household_view, got %d", rec.Code)
	}
	if rec := doJSONWithCookie(t, handler, http.MethodPatch, "/api/notes/"+editNote.ID+"/visibility", map[string]any{
		"visibility": "household_view",
	}, adminCookie); rec.Code != http.StatusOK {
		t.Errorf("expected 200 for admin PATCH visibility on household_edit, got %d: %s", rec.Code, rec.Body.String())
	}

	// Owner (Bob) can change his own note's visibility back to private.
	if rec := doJSONWithCookie(t, handler, http.MethodPatch, "/api/notes/"+editNote.ID+"/visibility", map[string]any{
		"visibility": "private",
	}, bobCookie); rec.Code != http.StatusOK {
		t.Errorf("expected 200 for owner PATCH visibility, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestNotesTagsAndFiltering(t *testing.T) {
	handler, pool := setupNotesTestApp(t)
	bobCookie := createAuthenticatedMember(t, handler, pool, "bob")
	carolCookie := createAuthenticatedMember(t, handler, pool, "carol")

	// Create note with unnormalized/duplicate tags.
	rec1 := doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Shopping",
		"body":       "Milk, Eggs",
		"visibility": "household_view",
		"tags":       []string{" Groceries ", "Weekly", "groceries", "  "},
	}, bobCookie)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("create note 1 failed: %d %s", rec1.Code, rec1.Body.String())
	}
	var resp1 struct {
		Note notes.Note `json:"note"`
	}
	_ = json.Unmarshal(rec1.Body.Bytes(), &resp1)
	if len(resp1.Note.Tags) != 2 || resp1.Note.Tags[0] != "groceries" || resp1.Note.Tags[1] != "weekly" {
		t.Fatalf("expected normalized tags [groceries weekly], got %v", resp1.Note.Tags)
	}

	// Create a private note with tag "secret" and a household_edit note with tag "weekly".
	doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Bob Secret",
		"body":       "hidden",
		"visibility": "private",
		"tags":       []string{"secret"},
	}, bobCookie)
	recEdit := doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Chores",
		"body":       "Dishes",
		"visibility": "household_edit",
		"tags":       []string{"weekly"},
	}, bobCookie)
	var respEdit struct {
		Note notes.Note `json:"note"`
	}
	_ = json.Unmarshal(recEdit.Body.Bytes(), &respEdit)

	// Carol filters by ?tag=weekly -> sees 2 notes.
	listWeekly := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes?tag=Weekly", nil, carolCookie)
	if listWeekly.Code != http.StatusOK {
		t.Fatalf("list by tag failed: %d", listWeekly.Code)
	}
	var weeklyResp struct {
		Notes []notes.Note `json:"notes"`
	}
	_ = json.Unmarshal(listWeekly.Body.Bytes(), &weeklyResp)
	if len(weeklyResp.Notes) != 2 {
		t.Fatalf("expected 2 notes for tag weekly, got %d", len(weeklyResp.Notes))
	}

	// Carol filters by ?tag=secret -> sees 0 notes.
	listSecret := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes?tag=secret", nil, carolCookie)
	var secretResp struct {
		Notes []notes.Note `json:"notes"`
	}
	_ = json.Unmarshal(listSecret.Body.Bytes(), &secretResp)
	if len(secretResp.Notes) != 0 {
		t.Fatalf("expected 0 notes for tag secret, got %d", len(secretResp.Notes))
	}

	// Carol updates tags on household_edit note.
	updRec := doJSONWithCookie(t, handler, http.MethodPut, "/api/notes/"+respEdit.Note.ID, map[string]any{
		"title": "Chores",
		"body":  "Dishes and laundry",
		"tags":  []string{"weekly", "chores"},
	}, carolCookie)
	if updRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating household_edit tags, got %d: %s", updRec.Code, updRec.Body.String())
	}
	var updResp struct {
		Note notes.Note `json:"note"`
	}
	_ = json.Unmarshal(updRec.Body.Bytes(), &updResp)
	if len(updResp.Note.Tags) != 2 || updResp.Note.Tags[1] != "chores" {
		t.Fatalf("expected tags [weekly chores], got %v", updResp.Note.Tags)
	}
}

func TestNotesFullTextSearchAndIsolation(t *testing.T) {
	handler, pool := setupNotesTestApp(t)
	bobCookie := createAuthenticatedMember(t, handler, pool, "bob")
	carolCookie := createAuthenticatedMember(t, handler, pool, "carol")

	doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Secret Vacation Plan",
		"body":       "Booking flights to Tokyo",
		"visibility": "private",
	}, bobCookie)
	doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Weekly Groceries",
		"body":       "Apples, bananas, sourdough bread",
		"visibility": "household_view",
		"tags":       []string{"food"},
	}, bobCookie)
	doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Sourdough Starter Guide",
		"body":       "Feed flour and water daily",
		"visibility": "household_edit",
		"tags":       []string{"baking"},
	}, bobCookie)
	doJSONWithCookie(t, handler, http.MethodPost, "/api/notes", map[string]any{
		"title":      "Carol Tokyo Notes",
		"body":       "Sushi spots",
		"visibility": "private",
	}, carolCookie)

	search := func(cookie *http.Cookie, query string) []notes.Note {
		rec := doJSONWithCookie(t, handler, http.MethodGet, "/api/notes"+query, nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("search %s failed: %d %s", query, rec.Code, rec.Body.String())
		}
		var resp struct {
			Notes []notes.Note `json:"notes"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp.Notes
	}

	// Search isolation: Carol only sees her own private Tokyo note; Bob only sees his.
	carolTokyo := search(carolCookie, "?q=tokyo")
	if len(carolTokyo) != 1 || carolTokyo[0].Title != "Carol Tokyo Notes" {
		t.Fatalf("expected only Carol Tokyo Notes, got %+v", carolTokyo)
	}
	bobTokyo := search(bobCookie, "?q=tokyo")
	if len(bobTokyo) != 1 || bobTokyo[0].Title != "Secret Vacation Plan" {
		t.Fatalf("expected only Secret Vacation Plan, got %+v", bobTokyo)
	}

	// Title match (weight A) ranks above body match (weight B).
	sourdough := search(carolCookie, "?q=sourdough")
	if len(sourdough) != 2 {
		t.Fatalf("expected 2 sourdough notes, got %d", len(sourdough))
	}
	if sourdough[0].Title != "Sourdough Starter Guide" {
		t.Errorf("expected title match first, got %q", sourdough[0].Title)
	}

	// Combined search + tag filter.
	combined := search(carolCookie, "?q=sourdough&tag=food")
	if len(combined) != 1 || combined[0].Title != "Weekly Groceries" {
		t.Fatalf("expected only Weekly Groceries for q=sourdough&tag=food, got %+v", combined)
	}
}
