package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"shiphub/internal/adminauth"
	"shiphub/internal/config"
	"shiphub/internal/db"
)

const adminPath = "/admin/api/auth"
const fixturePassword = "fixture admin password"
const fixtureAdminKey = "automation-only-fixture-key"

type authFixture struct {
	t        *testing.T
	server   *httptest.Server
	database *db.DB
	clock    atomic.Int64
	master   []byte
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	f := &authFixture{t: t, database: database, master: bytes.Repeat([]byte{0xAB}, 32)}
	f.clock.Store(1_800_000_001)
	env := config.Env{Dev: true, PublicURL: "https://shiphub.test", AdminKey: fixtureAdminKey,
		AdminPassword: fixturePassword, HMACSecret: f.master}
	if err := adminauth.Bootstrap(ctx, database, env); err != nil {
		t.Fatal(err)
	}
	// Changes to first-run settings must have no effect on an existing account.
	env.AdminUser, env.AdminPassword = "replacement", "another fixture password"
	if err := adminauth.Bootstrap(ctx, database, env); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.Read.QueryRow(`SELECT count(*) FROM admin_users`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unexpected bootstrap account count: %d, %v", count, err)
	}
	s := Server{Env: env, DB: database, Options: Options{Dev: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	router, err := s.Router()
	if err != nil {
		t.Fatal(err)
	}
	s.auth.now = func() time.Time { return time.Unix(f.clock.Load(), 0) }
	f.server = httptest.NewServer(router)
	t.Cleanup(f.server.Close)
	return f
}

type authResponse struct {
	status  int
	headers http.Header
	cookie  *http.Cookie
	data    json.RawMessage
}

func (f *authFixture) send(method, path string, body any, cookie *http.Cookie, headers map[string]string) (authResponse, error) {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return authResponse{}, err
		}
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.server.URL+adminPath+path, input)
	if err != nil {
		return authResponse{}, err
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := f.server.Client().Do(req)
	if err != nil {
		return authResponse{}, err
	}
	defer res.Body.Close()
	var envelope struct {
		Code      int             `json:"code"`
		Message   string          `json:"message"`
		Data      json.RawMessage `json:"data"`
		RequestID string          `json:"request_id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&envelope); err != nil {
		return authResponse{}, err
	}
	if (envelope.Code == 0) != (res.StatusCode == 200) || envelope.Message == "" || envelope.Data == nil ||
		envelope.RequestID == "" || envelope.RequestID != res.Header.Get("X-Request-ID") {
		return authResponse{}, fmt.Errorf("invalid auth envelope: HTTP %d, code %d", res.StatusCode, envelope.Code)
	}
	out := authResponse{status: res.StatusCode, headers: res.Header, data: envelope.Data}
	for _, cookie := range res.Cookies() {
		if cookie.Name == sessionCookie {
			out.cookie = cookie
		}
	}
	return out, nil
}

func (f *authFixture) expect(method, path string, body any, cookie *http.Cookie, status int, headers ...map[string]string) authResponse {
	f.t.Helper()
	var extra map[string]string
	if len(headers) != 0 {
		extra = headers[0]
	}
	result, err := f.send(method, path, body, cookie, extra)
	if err != nil || result.status != status {
		f.t.Fatalf("%s %s: received %d, expected %d, error=%v", method, path, result.status, status, err)
	}
	return result
}

type loginData struct {
	loginResult
	Challenge string `json:"challenge_token"`
}

func parseAuthData[T any](t *testing.T, data json.RawMessage) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func credentials(password string) map[string]string {
	return map[string]string{"username": "admin", "password": password}
}

func (f *authFixture) signIn(password string) *http.Cookie {
	f.t.Helper()
	response := f.expect("POST", "/login", credentials(password), nil, 200)
	data := parseAuthData[loginData](f.t, response.data)
	if !data.Authenticated || data.Requires2FA || data.TOTPEnabled || data.Username != "admin" || data.Mode != modePassword || data.Challenge != "" {
		f.t.Fatal("unexpected password-login response")
	}
	if ck := response.cookie; ck == nil || !ck.HttpOnly || !ck.Secure || ck.Path != "/admin/api" ||
		ck.SameSite != http.SameSiteStrictMode || ck.MaxAge != int(sessionLifetime.Seconds()) {
		f.t.Fatal("password authentication did not issue a secure session cookie")
	}
	return response.cookie
}

func (f *authFixture) challenge() string {
	f.t.Helper()
	res := f.expect("POST", "/login", credentials(fixturePassword), nil, 200)
	data := parseAuthData[loginData](f.t, res.data)
	if data.Authenticated || !data.Requires2FA || data.Challenge == "" || res.headers.Get("Set-Cookie") != "" {
		f.t.Fatal("password login issued a session before the second factor")
	}
	return data.Challenge
}

func verification(token, code string) map[string]string {
	return map[string]string{"challenge_token": token, "code": code}
}

// Generate a code independently of the production verifier.
func testCode(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:])&0x7fffffff)%1000000)
}

func (f *authFixture) enroll(cookie, other *http.Cookie) ([]byte, []string) {
	f.t.Helper()
	result := f.expect("POST", "/2fa/setup", nil, cookie, 200)
	data := parseAuthData[struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
		QR     string `json:"qr_png_base64"`
	}](f.t, result.data)
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(data.Secret)
	if err != nil || len(secret) != 20 {
		f.t.Fatal("invalid Base32 secret")
	}
	uri, err := url.Parse(data.URI)
	if err != nil || uri.Scheme != "otpauth" || uri.Host != "totp" || uri.Path != "/ShipHub:admin" ||
		uri.Query().Get("issuer") != "ShipHub" || uri.Query().Get("secret") != data.Secret {
		f.t.Fatal("invalid authenticator URI")
	}
	image, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data.QR)))
	if err != nil || image.Width != 256 || image.Height != 256 {
		f.t.Fatal("setup did not return a valid QR PNG")
	}
	user, err := f.database.AdminByUsername(context.Background(), "admin")
	if err != nil || user.TOTPEnabled || len(user.TOTPSecret) != 0 {
		f.t.Fatal("unconfirmed setup persisted the enrollment")
	}
	form := map[string]string{"code": testCode(secret, f.clock.Load()/30-1)}
	if other != nil {
		f.expect("POST", "/2fa/enable", form, other, 400)
	}
	f.expect("POST", "/2fa/enable", map[string]string{"code": "no"}, cookie, 403)
	res := f.expect("POST", "/2fa/enable", form, cookie, 200)
	enabled := parseAuthData[struct {
		Enabled bool     `json:"totp_enabled"`
		Codes   []string `json:"recovery_codes"`
	}](f.t, res.data)
	if !enabled.Enabled || len(enabled.Codes) != 8 {
		f.t.Fatal("enrollment did not enable TOTP with eight recovery codes")
	}
	user, err = f.database.AdminByUsername(context.Background(), "admin")
	if err != nil || !user.TOTPEnabled || bytes.Contains(user.TOTPSecret, secret) ||
		bytes.Contains(user.TOTPSecret, []byte(data.Secret)) {
		f.t.Fatal("TOTP secret was not encrypted")
	}
	opened, err := adminauth.DecryptSecret(f.master, user.ID, user.TOTPSecret)
	if err != nil || !bytes.Equal(opened, secret) {
		f.t.Fatal("encrypted enrollment did not round trip")
	}
	for _, code := range enabled.Codes {
		if strings.Contains(user.RecoveryHashes, code) {
			f.t.Fatal("recovery code stored in plaintext")
		}
	}
	return secret, enabled.Codes
}

func TestAdminPasswordAndLegacySignIn(t *testing.T) {
	f := newAuthFixture(t)
	f.expect("GET", "/me", nil, nil, 401)
	for _, header := range []map[string]string{
		{"X-Admin-Key": fixtureAdminKey},
		{"Authorization": "Bearer " + fixtureAdminKey},
	} {
		me := f.expect("GET", "/me", nil, nil, 200, header)
		if parseAuthData[adminProfile](t, me.data).Mode != modeAdminKey {
			t.Fatal("legacy header did not identify an Admin Key client")
		}
		f.expect("POST", "/2fa/setup", nil, nil, 403, header)
	}
	key := f.expect("POST", "/login", map[string]string{"admin_key": fixtureAdminKey}, nil, 200).cookie
	f.expect("GET", "/me", nil, key, 200)
	f.expect("POST", "/login", credentials(fixturePassword), nil, 403, map[string]string{"Origin": "https://untrusted.test"})
	f.expect("POST", "/login", credentials("wrong password"), nil, 401)
	session := f.signIn(fixturePassword)
	old := f.signIn(fixturePassword)
	const newPassword = "changed fixture password"
	passwordForm := func(current, next string) map[string]string {
		return map[string]string{"current_password": current, "new_password": next}
	}
	f.expect("POST", "/password", passwordForm(fixturePassword, newPassword), key, 403)
	f.expect("POST", "/password", passwordForm(fixturePassword, "short"), session, 400)
	f.expect("POST", "/password", passwordForm(newPassword, fixturePassword), session, 403)
	f.expect("POST", "/password", passwordForm(fixturePassword, newPassword), session, 200)
	f.expect("GET", "/me", nil, session, 200)
	f.expect("GET", "/me", nil, old, 401)
	f.expect("GET", "/me", nil, key, 200)
	f.expect("POST", "/login", credentials(fixturePassword), nil, 401)
	newSession := f.signIn(newPassword)
	logout := f.expect("POST", "/logout", nil, newSession, 200)
	if logout.cookie == nil || logout.cookie.MaxAge != -1 {
		t.Fatal("logout did not clear the cookie")
	}
	f.expect("GET", "/me", nil, newSession, 401)
}

func TestAdminTOTPEnrollmentLoginRecoveryAndDisable(t *testing.T) {
	f := newAuthFixture(t)
	first := f.signIn(fixturePassword)
	second := f.signIn(fixturePassword)
	secret, recovery := f.enroll(first, second)
	f.expect("GET", "/me", nil, second, 401)
	me := parseAuthData[adminProfile](t, f.expect("GET", "/me", nil, first, 200).data)
	if !me.Authenticated || !me.TOTPEnabled || me.Username != "admin" || me.Mode != modePassword {
		t.Fatal("incorrect account profile after enrollment")
	}
	f.expect("GET", "/me", nil, nil, 200, map[string]string{"X-Admin-Key": fixtureAdminKey})

	step := f.clock.Load() / 30
	challenge := f.challenge()
	f.expect("GET", "/me", nil, nil, 401)
	f.expect("POST", "/2fa/verify", verification(challenge, testCode(secret, step-1)), nil, 401)
	verified := f.expect("POST", "/2fa/verify", verification(challenge, testCode(secret, step)), nil, 200)
	if verified.cookie == nil || !parseAuthData[adminProfile](t, verified.data).TOTPEnabled {
		t.Fatal("second factor did not issue an account session")
	}
	f.expect("POST", "/2fa/verify", verification(challenge, testCode(secret, step+1)), nil, 401)
	other := f.challenge()
	f.expect("POST", "/2fa/verify", verification(other, testCode(secret, step)), nil, 401)
	recovered := f.expect("POST", "/2fa/verify", verification(other, recovery[0]), nil, 200)
	pending := f.challenge()
	f.expect("POST", "/2fa/verify", verification(pending, recovery[0]), nil, 401)
	f.expect("POST", "/2fa/disable", map[string]string{"code": testCode(secret, step)}, recovered.cookie, 403)
	f.expect("POST", "/2fa/disable", map[string]string{"password": "wrong password"}, recovered.cookie, 403)
	disabled := f.expect("POST", "/2fa/disable", map[string]string{"password": fixturePassword}, recovered.cookie, 200)
	if parseAuthData[adminProfile](t, disabled.data).TOTPEnabled {
		t.Fatal("2FA was not disabled")
	}
	f.expect("POST", "/2fa/verify", verification(pending, recovery[1]), nil, 401)
	f.expect("GET", "/me", nil, recovered.cookie, 200)
	f.expect("GET", "/me", nil, verified.cookie, 401)
	user, err := f.database.AdminByUsername(context.Background(), "admin")
	if err != nil || user.TOTPEnabled || user.TOTPSecret != nil || user.RecoveryHashes != "[]" {
		t.Fatal("2FA credentials were not cleared")
	}
	f.signIn(fixturePassword)
}

func TestAdminChallengeExpirationAndAttempts(t *testing.T) {
	f := newAuthFixture(t)
	cookie := f.signIn(fixturePassword)
	secret, _ := f.enroll(cookie, nil)
	expired := f.challenge()
	f.clock.Add(int64(challengeLifetime / time.Second))
	current := testCode(secret, f.clock.Load()/30)
	f.expect("POST", "/2fa/verify", verification(expired, current), nil, 401)
	locked := f.challenge()
	for range challengeAttempts {
		f.expect("POST", "/2fa/verify", verification(locked, "invalid"), nil, 401)
	}
	f.expect("POST", "/2fa/verify", verification(locked, current), nil, 401)
	fresh := f.challenge()
	// Disabling with a fresh TOTP is also supported for a signed-in account.
	f.expect("POST", "/2fa/disable", map[string]string{"code": current}, cookie, 200)
	f.expect("POST", "/2fa/verify", verification(fresh, current), nil, 401)
}

func TestAdminRecoveryCodeCanOnlySatisfyOneConcurrentChallenge(t *testing.T) {
	f := newAuthFixture(t)
	_, recovery := f.enroll(f.signIn(fixturePassword), nil)
	challenges := []string{f.challenge(), f.challenge()}
	start := make(chan struct{})
	responses := make(chan int, len(challenges))
	var wg sync.WaitGroup
	for _, token := range challenges {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := f.send("POST", "/2fa/verify", verification(token, recovery[0]), nil, nil)
			if err != nil {
				t.Errorf("concurrent verification: %v", err)
			}
			responses <- res.status
		}()
	}
	close(start)
	wg.Wait()
	close(responses)
	var success, denied int
	for status := range responses {
		if status == 200 {
			success++
		} else if status == 401 {
			denied++
		}
	}
	if success != 1 || denied != 1 {
		t.Fatalf("recovery code was not consumed exactly once: success=%d denied=%d", success, denied)
	}
}

func TestAdminAuthRateLimitsUnauthenticatedRequestsPerIP(t *testing.T) {
	f := newAuthFixture(t)
	f.expect("POST", "/login", map[string]string{"username": "unknown", "password": "wrong"}, nil, 401)
	for range 9 {
		f.expect("POST", "/login", map[string]string{"admin_key": "wrong"}, nil, 401)
	}
	limited := f.expect("POST", "/login", credentials(fixturePassword), nil, 429, map[string]string{"X-Forwarded-For": "192.0.2.1"})
	if limited.headers.Get("Retry-After") == "" || limited.cookie != nil {
		t.Fatal("login rate limit omitted retry information or returned a session")
	}
	for range 10 {
		f.expect("POST", "/2fa/verify", verification("unknown", "invalid"), nil, 401)
	}
	f.expect("POST", "/2fa/verify", verification("unknown", "invalid"), nil, 429)
}
