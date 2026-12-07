package server_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/garrett-buryska/ollin/internal/apps"
)

func TestManifestAttachAndIconPathOrURL(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	relManifestURL := serveManifestURL(t, `{
		"slug": "relapp",
		"name": "RelApp",
		"version": "0.1.0",
		"image": "traefik/whoami:latest",
		"port": 80,
		"icon": "/assets/logo.png"
	}`)
	relRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "manifest",
		"manifest_url": relManifestURL,
	}, adminCookie)
	if relRec.Code != http.StatusCreated {
		t.Fatalf("attach relapp status = %d, body = %s", relRec.Code, relRec.Body.String())
	}

	urlManifestURL := serveManifestURL(t, `{
		"slug": "urlapp",
		"name": "UrlApp",
		"version": "0.1.0",
		"image": "traefik/whoami:latest",
		"port": 80
	}`)
	urlRec := postJSONWithCookie(t, handler, "/api/admin/apps", map[string]any{
		"source_type":  "manifest",
		"manifest_url": urlManifestURL,
	}, adminCookie)
	if urlRec.Code != http.StatusCreated {
		t.Fatalf("attach urlapp status = %d, body = %s", urlRec.Code, urlRec.Body.String())
	}
	var urlAttach struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(urlRec.Body.Bytes(), &urlAttach); err != nil {
		t.Fatalf("decode urlapp: %v", err)
	}

	// Invalid icon values on PUT /api/admin/apps/{id}/icon must be rejected with 400.
	for _, badIcon := range []string{
		"javascript:alert(1)",
		"//evil.example.com/icon.png",
		"/../secret.png",
		"ftp://example.com/icon.png",
	} {
		putBody, _ := json.Marshal(map[string]string{"icon": badIcon})
		req := httptest.NewRequest(http.MethodPut, "/api/admin/apps/"+urlAttach.App.ID+"/icon", bytes.NewReader(putBody))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("icon %q: status = %d, want 400 (body=%s)", badIcon, rec.Code, rec.Body.String())
		}
	}

	// Full HTTPS URL icon via PUT /api/admin/apps/{id}/icon.
	putBody, _ := json.Marshal(map[string]string{"icon": "https://cdn.example.com/icon.webp"})
	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/apps/"+urlAttach.App.ID+"/icon", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(adminCookie)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("update urlapp icon status = %d, body = %s", putRec.Code, putRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Apps []apps.App `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET /api/apps: %v", err)
	}

	bySub := map[string]apps.App{}
	for _, a := range resp.Apps {
		bySub[a.Subdomain] = a
	}

	if got := bySub["relapp"].IconURL; got != "https://relapp.example.com/assets/logo.png" {
		t.Fatalf("relapp.IconURL = %q, want https://relapp.example.com/assets/logo.png", got)
	}
	if got := bySub["urlapp"].IconURL; got != "https://cdn.example.com/icon.webp" {
		t.Fatalf("urlapp.IconURL = %q, want https://cdn.example.com/icon.webp", got)
	}
}

func uploadIconRequest(t *testing.T, handler http.Handler, appID, filename string, data []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("icon", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/admin/apps/"+appID+"/icon", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestRawOCIIconUploadServingAndClear(t *testing.T) {
	docker := &fakeDockerClient{}
	caddy := &fakeCaddyClient{}
	handler, _, _ := setupTestAppsServer(t, docker, caddy)

	_, _, adminCookie := enrollAdminTOTP(t, handler)

	// Attach a Manifest App without an icon.
	whoamiRec := postManifestAttach(t, handler, adminCookie, map[string]any{
		"slug":  "whoami",
		"name":  "Whoami",
		"image": "traefik/whoami:latest",
		"port":  80,
	})
	if whoamiRec.Code != http.StatusCreated {
		t.Fatalf("attach manifest app status = %d, body = %s", whoamiRec.Code, whoamiRec.Body.String())
	}
	var attachResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(whoamiRec.Body.Bytes(), &attachResp); err != nil {
		t.Fatalf("decode attach resp: %v", err)
	}
	appID := attachResp.App.ID

	// Reject unsupported file types and oversized payloads.
	badRec := uploadIconRequest(t, handler, appID, "bad.txt", []byte("not an image"), adminCookie)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid file status = %d, want 400 (body=%s)", badRec.Code, badRec.Body.String())
	}

	scriptSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	xssRec := uploadIconRequest(t, handler, appID, "xss.svg", scriptSVG, adminCookie)
	if xssRec.Code != http.StatusBadRequest {
		t.Fatalf("script svg status = %d, want 400 (body=%s)", xssRec.Code, xssRec.Body.String())
	}

	oversized := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("a"), 1<<20)...)
	bigRec := uploadIconRequest(t, handler, appID, "big.png", oversized, adminCookie)
	if bigRec.Code != http.StatusBadRequest {
		t.Fatalf("oversized png status = %d, want 400 (body=%s)", bigRec.Code, bigRec.Body.String())
	}

	// Upload valid PNG.
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	pngRec := uploadIconRequest(t, handler, appID, "logo.png", pngBytes, adminCookie)
	if pngRec.Code != http.StatusOK {
		t.Fatalf("upload png status = %d, body = %s", pngRec.Code, pngRec.Body.String())
	}

	// Upload valid WebP.
	webpBytes := []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")
	webpRec := uploadIconRequest(t, handler, appID, "logo.webp", webpBytes, adminCookie)
	if webpRec.Code != http.StatusOK {
		t.Fatalf("upload webp status = %d, body = %s", webpRec.Code, webpRec.Body.String())
	}

	// Upload valid SVG.
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>`)
	svgRec := uploadIconRequest(t, handler, appID, "logo.svg", svgBytes, adminCookie)
	if svgRec.Code != http.StatusOK {
		t.Fatalf("upload svg status = %d, body = %s", svgRec.Code, svgRec.Body.String())
	}

	// GET /api/apps returns Ollin Core served icon_url.
	listReq := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	listReq.AddCookie(adminCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps status = %d", listRec.Code)
	}
	var listResp struct {
		Apps []apps.App `json:"apps"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode GET /api/apps: %v", err)
	}
	if len(listResp.Apps) != 1 {
		t.Fatalf("expected 1 app, got %d", len(listResp.Apps))
	}
	gotURL := listResp.Apps[0].IconURL
	wantPrefix := "https://ollin.example.com/api/apps/" + appID + "/icon"
	if !strings.HasPrefix(gotURL, wantPrefix) {
		t.Fatalf("IconURL = %q, want prefix %q", gotURL, wantPrefix)
	}

	// Unauthenticated GET /api/apps/{id}/icon is rejected.
	parsedIconURL, err := url.Parse(gotURL)
	if err != nil {
		t.Fatalf("parse icon_url: %v", err)
	}
	unauthReq := httptest.NewRequest(http.MethodGet, parsedIconURL.RequestURI(), nil)
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated icon GET status = %d, want 401", unauthRec.Code)
	}

	// Authenticated GET /api/apps/{id}/icon serves SVG bytes with safe headers.
	iconReq := httptest.NewRequest(http.MethodGet, parsedIconURL.RequestURI(), nil)
	iconReq.AddCookie(adminCookie)
	iconRec := httptest.NewRecorder()
	handler.ServeHTTP(iconRec, iconReq)
	if iconRec.Code != http.StatusOK {
		t.Fatalf("GET icon status = %d, body = %s", iconRec.Code, iconRec.Body.String())
	}
	if ct := iconRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Fatalf("Content-Type = %q, want image/svg+xml", ct)
	}
	if nosniff := iconRec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if csp := iconRec.Header().Get("Content-Security-Policy"); csp == "" {
		t.Fatalf("expected Content-Security-Policy header for SVG")
	}
	if !bytes.Equal(iconRec.Body.Bytes(), svgBytes) {
		t.Fatalf("served icon bytes mismatch")
	}

	// Update icon via JSON path/URL replaces stored icon_data.
	jsonBody, _ := json.Marshal(map[string]string{"icon": "/custom.png"})
	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/apps/"+appID+"/icon", bytes.NewReader(jsonBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(adminCookie)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT JSON icon status = %d, body = %s", putRec.Code, putRec.Body.String())
	}
	var putResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("decode putResp: %v", err)
	}
	if putResp.App.IconURL != "https://whoami.example.com/custom.png" {
		t.Fatalf("after JSON update IconURL = %q, want https://whoami.example.com/custom.png", putResp.App.IconURL)
	}

	// Stored icon endpoint now returns 404.
	goneReq := httptest.NewRequest(http.MethodGet, "/api/apps/"+appID+"/icon", nil)
	goneReq.AddCookie(adminCookie)
	goneRec := httptest.NewRecorder()
	handler.ServeHTTP(goneRec, goneReq)
	if goneRec.Code != http.StatusNotFound {
		t.Fatalf("cleared stored icon GET status = %d, want 404", goneRec.Code)
	}

	// DELETE /api/admin/apps/{id}/icon clears icon completely.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/admin/apps/"+appID+"/icon", nil)
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE icon status = %d, body = %s", delRec.Code, delRec.Body.String())
	}
	var delResp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &delResp); err != nil {
		t.Fatalf("decode delResp: %v", err)
	}
	if delResp.App.Icon != "" || delResp.App.IconURL != "" {
		t.Fatalf("expected empty icon/icon_url after DELETE, got icon=%q icon_url=%q", delResp.App.Icon, delResp.App.IconURL)
	}
}
