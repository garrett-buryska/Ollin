package server_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/pquerna/otp/totp"
)

type virtualAuthenticator struct {
	rpID         string
	origin       string
	credentialID []byte
	privateKey   *ecdsa.PrivateKey
	userHandle   []byte
	signCount    uint32
}

func newVirtualAuthenticator(t *testing.T, rpID, origin string) *virtualAuthenticator {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	credID := make([]byte, 32)
	if _, err := rand.Read(credID); err != nil {
		t.Fatalf("generate credential id: %v", err)
	}
	return &virtualAuthenticator{
		rpID:         rpID,
		origin:       origin,
		credentialID: credID,
		privateKey:   priv,
	}
}

func (v *virtualAuthenticator) makeAttestation(t *testing.T, challengeB64 string, userHandle []byte) map[string]any {
	t.Helper()
	v.userHandle = userHandle

	clientData, err := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": challengeB64,
		"origin":    v.origin,
	})
	if err != nil {
		t.Fatalf("marshal clientData: %v", err)
	}

	coseKey, err := cbor.Marshal(map[int]any{
		1:  2,  // kty: EC2
		3:  -7, // alg: ES256
		-1: 1,  // crv: P-256
		-2: pad32(v.privateKey.PublicKey.X.Bytes()),
		-3: pad32(v.privateKey.PublicKey.Y.Bytes()),
	})
	if err != nil {
		t.Fatalf("marshal cose key: %v", err)
	}

	rpHash := sha256.Sum256([]byte(v.rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(0x45) // UP | UV | AT
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], v.signCount)
	authData.Write(cnt[:])
	authData.Write(make([]byte, 16)) // AAGUID
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(v.credentialID)))
	authData.Write(lenBuf[:])
	authData.Write(v.credentialID)
	authData.Write(coseKey)

	attObj, err := cbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData.Bytes(),
	})
	if err != nil {
		t.Fatalf("marshal attestationObject: %v", err)
	}

	credIDB64 := base64.RawURLEncoding.EncodeToString(v.credentialID)
	return map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attObj),
			"transports":        []string{"internal"},
		},
	}
}

func (v *virtualAuthenticator) makeAssertion(t *testing.T, challengeB64 string) map[string]any {
	t.Helper()
	v.signCount++

	clientData, err := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": challengeB64,
		"origin":    v.origin,
	})
	if err != nil {
		t.Fatalf("marshal clientData: %v", err)
	}

	rpHash := sha256.Sum256([]byte(v.rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(0x05) // UP | UV
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], v.signCount)
	authData.Write(cnt[:])

	clientDataHash := sha256.Sum256(clientData)
	var signed bytes.Buffer
	signed.Write(authData.Bytes())
	signed.Write(clientDataHash[:])
	digest := sha256.Sum256(signed.Bytes())

	sig, err := ecdsa.SignASN1(rand.Reader, v.privateKey, digest[:])
	if err != nil {
		t.Fatalf("sign assertion: %v", err)
	}

	credIDB64 := base64.RawURLEncoding.EncodeToString(v.credentialID)
	return map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData.Bytes()),
			"signature":         base64.RawURLEncoding.EncodeToString(sig),
			"userHandle":        base64.RawURLEncoding.EncodeToString(v.userHandle),
		},
	}
}

func pad32(b []byte) []byte {
	if len(b) >= 32 {
		return b[len(b)-32:]
	}
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func authenticateAdmin(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	rec := postLogin(t, handler, "admin", "correct-horse-battery-staple")
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookie := findSessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("missing session cookie")
	}

	// Complete TOTP enrollment so session reaches authenticated state.
	setupReq := httptest.NewRequest(http.MethodPost, "/api/auth/totp/enroll/setup", nil)
	setupReq.AddCookie(cookie)
	setupRec := httptest.NewRecorder()
	handler.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("totp setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	var setupResp struct {
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(setupRec.Body).Decode(&setupResp); err != nil {
		t.Fatalf("decode totp setup: %v", err)
	}

	code, err := totp.GenerateCode(setupResp.Secret, time.Now())
	if err != nil {
		t.Fatalf("generate totp code: %v", err)
	}
	verifyBody, _ := json.Marshal(map[string]string{"code": code})
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/auth/totp/enroll/verify", bytes.NewReader(verifyBody))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.AddCookie(cookie)
	verifyRec := httptest.NewRecorder()
	handler.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("totp enroll verify failed: %d %s", verifyRec.Code, verifyRec.Body.String())
	}
	if updated := findSessionCookie(t, verifyRec); updated != nil {
		return updated
	}
	return cookie
}

func TestPasskeyRegistrationListAndDelete(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.RPID = "home.example.com"
		cfg.Origin = "https://home.example.com"
	})
	cookie := authenticateAdmin(t, handler)
	authnr := newVirtualAuthenticator(t, "home.example.com", "https://home.example.com")

	// 1. Begin registration
	beginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/begin", nil)
	beginReq.Header.Set("Origin", "https://home.example.com")
	beginReq.AddCookie(cookie)
	beginRec := httptest.NewRecorder()
	handler.ServeHTTP(beginRec, beginReq)
	if beginRec.Code != http.StatusOK {
		t.Fatalf("register/begin expected 200, got %d: %s", beginRec.Code, beginRec.Body.String())
	}

	var beginResp struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
			RP        struct {
				ID string `json:"id"`
			} `json:"rp"`
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.NewDecoder(beginRec.Body).Decode(&beginResp); err != nil {
		t.Fatalf("decode register/begin: %v", err)
	}
	if beginResp.PublicKey.RP.ID != "home.example.com" {
		t.Fatalf("expected RP ID home.example.com, got %q", beginResp.PublicKey.RP.ID)
	}
	userHandle, err := base64.RawURLEncoding.DecodeString(beginResp.PublicKey.User.ID)
	if err != nil {
		t.Fatalf("decode user.id: %v", err)
	}

	// 2. Finish registration with friendly label
	att := authnr.makeAttestation(t, beginResp.PublicKey.Challenge, userHandle)
	finishBody, _ := json.Marshal(map[string]any{
		"challenge_id": beginResp.ChallengeID,
		"label":        "MacBook Touch ID",
		"credential":   att,
	})
	finishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/finish", bytes.NewReader(finishBody))
	finishReq.Header.Set("Content-Type", "application/json")
	finishReq.Header.Set("Origin", "https://home.example.com")
	finishReq.AddCookie(cookie)
	finishRec := httptest.NewRecorder()
	handler.ServeHTTP(finishRec, finishReq)
	if finishRec.Code != http.StatusCreated {
		t.Fatalf("register/finish expected 201, got %d: %s", finishRec.Code, finishRec.Body.String())
	}

	var created struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	if err := json.NewDecoder(finishRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode register/finish: %v", err)
	}
	if created.ID == "" || created.Label != "MacBook Touch ID" {
		t.Fatalf("unexpected created passkey: %+v", created)
	}

	// 3. List passkeys
	listReq := httptest.NewRequest(http.MethodGet, "/api/auth/passkeys", nil)
	listReq.AddCookie(cookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list passkeys expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Passkeys []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"passkeys"`
	}
	if err := json.NewDecoder(listRec.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode list passkeys: %v", err)
	}
	if len(listResp.Passkeys) != 1 || listResp.Passkeys[0].ID != created.ID {
		t.Fatalf("expected 1 passkey %s, got %+v", created.ID, listResp.Passkeys)
	}

	// 4. Delete passkey
	delReq := httptest.NewRequest(http.MethodDelete, "/api/auth/passkeys/"+created.ID, nil)
	delReq.Header.Set("Origin", "https://home.example.com")
	delReq.AddCookie(cookie)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete passkey expected 204, got %d: %s", delRec.Code, delRec.Body.String())
	}

	// 5. Verify list is now empty
	listReq2 := httptest.NewRequest(http.MethodGet, "/api/auth/passkeys", nil)
	listReq2.AddCookie(cookie)
	listRec2 := httptest.NewRecorder()
	handler.ServeHTTP(listRec2, listReq2)
	var listResp2 struct {
		Passkeys []any `json:"passkeys"`
	}
	_ = json.NewDecoder(listRec2.Body).Decode(&listResp2)
	if len(listResp2.Passkeys) != 0 {
		t.Fatalf("expected 0 passkeys after delete, got %d", len(listResp2.Passkeys))
	}
}

func TestPasskeyPasswordlessLoginAndOriginValidation(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.RPID = "home.example.com"
		cfg.Origin = "https://home.example.com"
	})
	cookie := authenticateAdmin(t, handler)
	authnr := newVirtualAuthenticator(t, "home.example.com", "https://home.example.com")

	// Register a passkey first.
	beginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/begin", nil)
	beginReq.Header.Set("Origin", "https://home.example.com")
	beginReq.AddCookie(cookie)
	beginRec := httptest.NewRecorder()
	handler.ServeHTTP(beginRec, beginReq)
	if beginRec.Code != http.StatusOK {
		t.Fatalf("register/begin failed: %d %s", beginRec.Code, beginRec.Body.String())
	}
	var regBegin struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
			User      struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	_ = json.NewDecoder(beginRec.Body).Decode(&regBegin)
	userHandle, _ := base64.RawURLEncoding.DecodeString(regBegin.PublicKey.User.ID)

	att := authnr.makeAttestation(t, regBegin.PublicKey.Challenge, userHandle)
	regFinishBody, _ := json.Marshal(map[string]any{
		"challenge_id": regBegin.ChallengeID,
		"label":        "YubiKey",
		"credential":   att,
	})
	regFinishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/finish", bytes.NewReader(regFinishBody))
	regFinishReq.Header.Set("Content-Type", "application/json")
	regFinishReq.Header.Set("Origin", "https://home.example.com")
	regFinishReq.AddCookie(cookie)
	regFinishRec := httptest.NewRecorder()
	handler.ServeHTTP(regFinishRec, regFinishReq)
	if regFinishRec.Code != http.StatusCreated {
		t.Fatalf("register/finish failed: %d %s", regFinishRec.Code, regFinishRec.Body.String())
	}

	// 1. Begin passwordless login (unauthenticated)
	loginBeginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/begin", nil)
	loginBeginReq.Header.Set("Origin", "https://home.example.com")
	loginBeginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginBeginRec, loginBeginReq)
	if loginBeginRec.Code != http.StatusOK {
		t.Fatalf("login/begin expected 200, got %d: %s", loginBeginRec.Code, loginBeginRec.Body.String())
	}
	var loginBegin struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
		} `json:"publicKey"`
	}
	if err := json.NewDecoder(loginBeginRec.Body).Decode(&loginBegin); err != nil {
		t.Fatalf("decode login/begin: %v", err)
	}
	if loginBegin.PublicKey.RPID != "home.example.com" {
		t.Fatalf("expected rpId home.example.com, got %q", loginBegin.PublicKey.RPID)
	}

	// 2. Finish passwordless login with valid assertion
	assertion := authnr.makeAssertion(t, loginBegin.PublicKey.Challenge)
	loginFinishBody, _ := json.Marshal(map[string]any{
		"challenge_id": loginBegin.ChallengeID,
		"credential":   assertion,
	})
	loginFinishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/finish", bytes.NewReader(loginFinishBody))
	loginFinishReq.Header.Set("Content-Type", "application/json")
	loginFinishReq.Header.Set("Origin", "https://home.example.com")
	loginFinishRec := httptest.NewRecorder()
	handler.ServeHTTP(loginFinishRec, loginFinishReq)
	if loginFinishRec.Code != http.StatusOK {
		t.Fatalf("login/finish expected 200, got %d: %s", loginFinishRec.Code, loginFinishRec.Body.String())
	}

	var loginResp struct {
		Status string `json:"status"`
		Member struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"member"`
	}
	if err := json.NewDecoder(loginFinishRec.Body).Decode(&loginResp); err != nil {
		t.Fatalf("decode login/finish: %v", err)
	}
	if loginResp.Status != "authenticated" || loginResp.Member.Username != "admin" {
		t.Fatalf("unexpected login/finish response: %+v", loginResp)
	}

	newCookie := findSessionCookie(t, loginFinishRec)
	if newCookie == nil {
		t.Fatal("expected ollin_session cookie on passwordless login")
	}

	// 3. Verify /api/auth/me works with the new session cookie
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.AddCookie(newCookie)
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me expected 200, got %d: %s", meRec.Code, meRec.Body.String())
	}

	// 4. Replaying the same challenge_id must fail
	replayReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/finish", bytes.NewReader(loginFinishBody))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("Origin", "https://home.example.com")
	replayRec := httptest.NewRecorder()
	handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on replayed challenge, got %d", replayRec.Code)
	}

	// 5. Mismatched origin in clientDataJSON must fail WebAuthn verification
	badBeginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/begin", nil)
	badBeginReq.Header.Set("Origin", "https://home.example.com")
	badBeginRec := httptest.NewRecorder()
	handler.ServeHTTP(badBeginRec, badBeginReq)
	var badBegin struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	_ = json.NewDecoder(badBeginRec.Body).Decode(&badBegin)

	evilAuthnr := &virtualAuthenticator{
		rpID:         authnr.rpID,
		origin:       "https://evil.example.com",
		credentialID: authnr.credentialID,
		privateKey:   authnr.privateKey,
		userHandle:   authnr.userHandle,
		signCount:    authnr.signCount,
	}
	badAssertion := evilAuthnr.makeAssertion(t, badBegin.PublicKey.Challenge)
	badFinishBody, _ := json.Marshal(map[string]any{
		"challenge_id": badBegin.ChallengeID,
		"credential":   badAssertion,
	})
	badFinishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/finish", bytes.NewReader(badFinishBody))
	badFinishReq.Header.Set("Content-Type", "application/json")
	badFinishReq.Header.Set("Origin", "https://home.example.com")
	badFinishRec := httptest.NewRecorder()
	handler.ServeHTTP(badFinishRec, badFinishReq)
	if badFinishRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on origin mismatch, got %d: %s", badFinishRec.Code, badFinishRec.Body.String())
	}
	if findSessionCookie(t, badFinishRec) != nil {
		t.Fatal("must not issue session cookie on failed WebAuthn assertion")
	}
}

func TestPasskeyMultiOriginSuiteRegistrationAndLogin(t *testing.T) {
	handler := setupTestApp(t, func(cfg *config.Config) {
		cfg.Domain = "example.com"
		cfg.Origin = "https://ollin.example.com"
	})
	cookie := authenticateAdmin(t, handler)

	// 1. Register Passkey from notes.example.com using RP_ID=example.com.
	notesAuthnr := newVirtualAuthenticator(t, "example.com", "https://notes.example.com")
	beginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/begin", nil)
	beginReq.Header.Set("Origin", "https://notes.example.com")
	beginReq.AddCookie(cookie)
	beginRec := httptest.NewRecorder()
	handler.ServeHTTP(beginRec, beginReq)
	if beginRec.Code != http.StatusOK {
		t.Fatalf("register/begin expected 200, got %d: %s", beginRec.Code, beginRec.Body.String())
	}

	var regBegin struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
			RP        struct {
				ID string `json:"id"`
			} `json:"rp"`
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.NewDecoder(beginRec.Body).Decode(&regBegin); err != nil {
		t.Fatalf("decode register/begin: %v", err)
	}
	if regBegin.PublicKey.RP.ID != "example.com" {
		t.Fatalf("expected rp.id example.com, got %q", regBegin.PublicKey.RP.ID)
	}
	userHandle, err := base64.RawURLEncoding.DecodeString(regBegin.PublicKey.User.ID)
	if err != nil {
		t.Fatalf("decode user.id: %v", err)
	}

	attestation := notesAuthnr.makeAttestation(t, regBegin.PublicKey.Challenge, userHandle)
	regFinishBody, _ := json.Marshal(map[string]any{
		"challenge_id": regBegin.ChallengeID,
		"label":        "Suite Key",
		"credential":   attestation,
	})
	regFinishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/register/finish", bytes.NewReader(regFinishBody))
	regFinishReq.Header.Set("Content-Type", "application/json")
	regFinishReq.Header.Set("Origin", "https://notes.example.com")
	regFinishReq.AddCookie(cookie)
	regFinishRec := httptest.NewRecorder()
	handler.ServeHTTP(regFinishRec, regFinishReq)
	if regFinishRec.Code != http.StatusCreated {
		t.Fatalf("register/finish expected 201, got %d: %s", regFinishRec.Code, regFinishRec.Body.String())
	}

	// 2. Log in with that Passkey from calendar.example.com.
	loginBeginReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/begin", nil)
	loginBeginReq.Header.Set("Origin", "https://calendar.example.com")
	loginBeginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginBeginRec, loginBeginReq)
	if loginBeginRec.Code != http.StatusOK {
		t.Fatalf("login/begin expected 200, got %d: %s", loginBeginRec.Code, loginBeginRec.Body.String())
	}
	var loginBegin struct {
		ChallengeID string `json:"challenge_id"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
		} `json:"publicKey"`
	}
	if err := json.NewDecoder(loginBeginRec.Body).Decode(&loginBegin); err != nil {
		t.Fatalf("decode login/begin: %v", err)
	}
	if loginBegin.PublicKey.RPID != "example.com" {
		t.Fatalf("expected rpId example.com, got %q", loginBegin.PublicKey.RPID)
	}

	calendarAuthnr := &virtualAuthenticator{
		rpID:         "example.com",
		origin:       "https://calendar.example.com",
		credentialID: notesAuthnr.credentialID,
		privateKey:   notesAuthnr.privateKey,
		userHandle:   notesAuthnr.userHandle,
		signCount:    notesAuthnr.signCount,
	}
	assertion := calendarAuthnr.makeAssertion(t, loginBegin.PublicKey.Challenge)
	loginFinishBody, _ := json.Marshal(map[string]any{
		"challenge_id": loginBegin.ChallengeID,
		"credential":   assertion,
	})
	loginFinishReq := httptest.NewRequest(http.MethodPost, "/api/auth/passkeys/login/finish", bytes.NewReader(loginFinishBody))
	loginFinishReq.Header.Set("Content-Type", "application/json")
	loginFinishReq.Header.Set("Origin", "https://calendar.example.com")
	loginFinishRec := httptest.NewRecorder()
	handler.ServeHTTP(loginFinishRec, loginFinishReq)
	if loginFinishRec.Code != http.StatusOK {
		t.Fatalf("login/finish expected 200, got %d: %s", loginFinishRec.Code, loginFinishRec.Body.String())
	}

	newCookie := findSessionCookie(t, loginFinishRec)
	if newCookie == nil || newCookie.Domain != "example.com" {
		t.Fatalf("expected session cookie with Domain=example.com, got %+v", newCookie)
	}
}
