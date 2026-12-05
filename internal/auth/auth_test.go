package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	_ "modernc.org/sqlite"
)

type fixture struct {
	m           *Manager
	issuer      *httptest.Server
	private     *rsa.PrivateKey
	nonce       string
	active      atomic.Bool
	unavailable atomic.Bool
	refreshes   atomic.Int32
	userProfile atomic.Pointer[userInfo]
	// Logout endpoints are advertised only when a test asks for them, so the
	// local-only logout stays the default contract.
	logoutEndpoints atomic.Bool
	foreignLogout   atomic.Bool
	revokeFails     atomic.Bool
	revokedMu       sync.Mutex
	revoked         []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{}
	f.active.Store(true)
	var err error
	f.private, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			d := discovery{Issuer: f.issuer.URL, AuthorizationEndpoint: f.issuer.URL + "/authorize", TokenEndpoint: f.issuer.URL + "/token", UserInfoEndpoint: f.issuer.URL + "/userinfo", IntrospectionEndpoint: f.issuer.URL + "/introspect", JWKSURI: f.issuer.URL + "/jwks"}
			if f.logoutEndpoints.Load() {
				d.RevocationEndpoint, d.EndSessionEndpoint = f.issuer.URL+"/revoke", f.issuer.URL+"/logout"
			}
			if f.foreignLogout.Load() {
				d.RevocationEndpoint, d.EndSessionEndpoint = "https://attacker.invalid/revoke", "https://attacker.invalid/logout"
			}
			write(d)
		case "/revoke":
			id, secret, ok := r.BasicAuth()
			if !ok || id != "hoshiki" || secret != "test-client-secret" {
				t.Error("revocation without client basic auth")
			}
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			f.revokedMu.Lock()
			f.revoked = append(f.revoked, r.PostForm.Get("token_type_hint")+"="+r.PostForm.Get("token"))
			f.revokedMu.Unlock()
			if f.revokeFails.Load() {
				w.WriteHeader(503)
			}
		case "/token":
			id, secret, ok := r.BasicAuth()
			if !ok || id != "hoshiki" || secret != "test-client-secret" {
				t.Error("missing client basic auth")
				w.WriteHeader(401)
				return
			}
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") == "authorization_code" {
				challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
				if r.Form.Get("code") != "test-code" || r.Form.Get("redirect_uri") != "http://localhost:26820/auth/callback" || r.Form.Get("code_verifier") == "" || challenge == [32]byte{} {
					t.Error("wrong code exchange contract")
				}
				write(map[string]any{"access_token": "secret-access", "refresh_token": "secret-refresh", "id_token": f.jwt(t, nil), "token_type": "Bearer", "expires_in": 900})
			} else if r.Form.Get("grant_type") == "refresh_token" {
				if f.refreshes.Add(1) > 1 {
					t.Error("refresh token reused")
				}
				write(map[string]any{"access_token": "secret-access-new", "refresh_token": "secret-refresh-new", "token_type": "Bearer", "expires_in": 900})
			} else {
				w.WriteHeader(400)
			}
		case "/userinfo":
			profile := f.userProfile.Load()
			if profile == nil {
				profile = &userInfo{Sub: "subject-1", Name: "星"}
			}
			write(profile)
		case "/introspect":
			if f.unavailable.Load() {
				w.WriteHeader(503)
				return
			}
			write(map[string]any{"active": f.active.Load(), "sub": "subject-1", "client_id": "hoshiki", "exp": time.Now().Unix() + 900})
		case "/jwks":
			write(map[string]any{"keys": []jwk{{Kty: "RSA", Use: "sig", Alg: "RS256", Kid: "key-1", N: base64.RawURLEncoding.EncodeToString(f.private.N.Bytes()), E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.private.E)).Bytes())}}})
		default:
			w.WriteHeader(404)
		}
	}))
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	cfg := config.Defaults()
	cfg.OIDC = config.OIDC{Issuer: f.issuer.URL, ClientID: "hoshiki", Scopes: []string{"openid", "profile", "offline_access"}}
	cfg.Admins = []config.Admin{{Issuer: f.issuer.URL, Subject: "subject-1"}}
	cfg.Secrets = config.Secrets{OIDCClientSecret: "test-client-secret", TokenKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), TokenKeyVersion: "v1", IPHashKey: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))}
	f.m, err = New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.m.SetMemberResolver(func(ctx context.Context, issuer, subject, name string) (string, error) {
		if issuer != f.issuer.URL || subject != "subject-1" {
			t.Error("wrong identity")
		}
		return "member-1", nil
	})
	t.Cleanup(func() { f.issuer.Close(); db.Close() })
	return f
}

func (f *fixture) jwt(t *testing.T, overrides map[string]any) string {
	t.Helper()
	data := map[string]any{"iss": f.issuer.URL, "sub": "subject-1", "aud": "hoshiki", "iat": time.Now().Unix(), "exp": time.Now().Unix() + 900, "nonce": f.nonce}
	for key, value := range overrides {
		data[key] = value
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "key-1"})
	payload, _ := json.Marshal(data)
	text := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	hash := sha256.Sum256([]byte(text))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.private, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	return text + "." + base64.RawURLEncoding.EncodeToString(sig)
}
func (f *fixture) begin(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	r := httptest.NewRequest("GET", "http://localhost:26820/auth/login?return=%2Farchives%2Fhello%23comments", nil)
	w := httptest.NewRecorder()
	f.m.Login(w, r)
	if w.Code != 303 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	f.nonce = u.Query().Get("nonce")
	if u.Query().Get("code_challenge_method") != "S256" || len(u.Query().Get("code_challenge")) != 43 {
		t.Fatal("missing PKCE")
	}
	return w.Result().Cookies()[0], u.Query().Get("state")
}
func (f *fixture) callback(t *testing.T, binding *http.Cookie, state string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "http://localhost:26820/auth/callback?code=test-code&state="+url.QueryEscape(state), nil)
	r.AddCookie(binding)
	w := httptest.NewRecorder()
	f.m.Callback(w, r)
	return w
}
func (f *fixture) session(t *testing.T) *http.Cookie {
	t.Helper()
	binding, state := f.begin(t)
	w := f.callback(t, binding, state)
	if w.Code != 303 || w.Header().Get("Location") != "/archives/hello#comments" {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == f.m.cookieName("session") {
			return c
		}
	}
	t.Fatal("missing session")
	return nil
}
func requestWithCookie(cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "http://localhost:26820/api/v1/me", nil)
	r.AddCookie(cookie)
	return r
}

func TestLoginFlowBindingReplayEncryptionAndRevocation(t *testing.T) {
	f := newFixture(t)
	binding, state := f.begin(t)
	wrong := *binding
	wrong.Value = "attacker"
	if w := f.callback(t, &wrong, state); w.Code != 400 {
		t.Fatalf("cross-browser accepted %d", w.Code)
	}
	w := f.callback(t, binding, state)
	if w.Code != 303 {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	if w := f.callback(t, binding, state); w.Code != 400 {
		t.Fatalf("replayed flow: %d", w.Code)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == f.m.cookieName("session") {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("wrong cookie")
	}
	var stored, sessionHash string
	if err := f.m.db.QueryRow("SELECT session_hash,ciphertext FROM auth_sessions").Scan(&sessionHash, &stored); err != nil {
		t.Fatal(err)
	}
	if sessionHash == cookie.Value || strings.Contains(stored, "secret-") {
		t.Fatal("stored credentials not protected")
	}
	who, err := f.m.Current(requestWithCookie(cookie), true)
	if err != nil || who.MemberID != "member-1" || !who.IsAdmin {
		t.Fatalf("current: %v %+v", err, who)
	}
	f.m.cfg.Admins = nil
	who, err = f.m.Current(requestWithCookie(cookie), true)
	if err != nil || who.IsAdmin {
		t.Fatal("admin revocation not reflected")
	}
	f.unavailable.Store(true)
	if _, err = f.m.Current(requestWithCookie(cookie), true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("upstream outage %v", err)
	}
	if _, err = f.m.Current(requestWithCookie(cookie), false); err != nil {
		t.Fatalf("outage deleted session %v", err)
	}
	f.unavailable.Store(false)
	f.active.Store(false)
	if _, err = f.m.Current(requestWithCookie(cookie), true); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("inactive %v", err)
	}
	if _, err = f.m.Current(requestWithCookie(cookie), false); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("session not removed")
	}
}

func TestCallbackCancellationReturnsToPublicLogin(t *testing.T) {
	for _, target := range []string{"/admin", "/archives/文章?from=feed#comments", "https://outside.example/", "//outside.example/"} {
		f := newFixture(t)
		begin := httptest.NewRecorder()
		f.m.Login(begin, httptest.NewRequest("GET", "http://localhost:26820/auth/login?return="+url.QueryEscape(target), nil))
		if begin.Code != http.StatusSeeOther {
			t.Fatal("could not start controlled OIDC flow")
		}
		authorize, err := url.Parse(begin.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		state := authorize.Query().Get("state")
		r := httptest.NewRequest("GET", "http://localhost:26820/auth/callback?"+url.Values{
			"state": {state}, "error": {"access_denied"}, "error_description": {"private-provider-account-details"},
		}.Encode(), nil)
		r.AddCookie(begin.Result().Cookies()[0])
		w := httptest.NewRecorder()
		f.m.Callback(w, r)
		location, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusSeeOther || location.Path != "/login" || location.Host != "" || location.Scheme != "" {
			t.Fatal("cancelled flow did not return to the local public login page")
		}
		if location.Query().Get("return") != SafeReturn(target) || location.Query().Get("login") != "cancelled" || len(location.Query()) != 2 {
			t.Fatal("cancelled flow lost its safe return or exposed provider details")
		}
		if strings.Contains(w.Header().Get("Location"), "private-provider-account-details") || strings.Contains(w.Header().Get("Location"), state) || len(w.Result().Cookies()) != 0 || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatal("cancelled flow leaked authentication material or issued a session")
		}
		if replay := f.callback(t, begin.Result().Cookies()[0], state); replay.Code != http.StatusBadRequest {
			t.Fatal("cancelled flow was reusable")
		}
	}
}

func TestRefreshSerializedAndCSRF(t *testing.T) {
	f := newFixture(t)
	cookie := f.session(t)
	var packed string
	if err := f.m.db.QueryRow("SELECT ciphertext FROM auth_sessions").Scan(&packed); err != nil {
		t.Fatal(err)
	}
	var tok tokens
	if err := f.m.open(packed, &tok); err != nil {
		t.Fatal(err)
	}
	tok.ExpiresAt = 1
	packed, err := f.m.seal(tok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.m.db.Exec("UPDATE auth_sessions SET ciphertext=?", packed); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.m.Current(requestWithCookie(cookie), true); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.refreshes.Load() != 1 {
		t.Fatalf("refreshed %d", f.refreshes.Load())
	}
	who, err := f.m.Current(requestWithCookie(cookie), true)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost:26820/auth/logout", nil)
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", who.CSRFToken)
	if f.m.CheckCSRF(r, who) == nil {
		t.Fatal("missing origin accepted")
	}
	r.Header.Set("Origin", "https://attacker.invalid")
	if f.m.CheckCSRF(r, who) == nil {
		t.Fatal("cross origin accepted")
	}
	r.Header.Set("Origin", f.m.cfg.PublicURL)
	if err = f.m.CheckCSRF(r, who); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.m.Logout(w, r)
	if w.Code != 204 {
		t.Fatalf("logout %d", w.Code)
	}
	if _, err = f.m.Current(requestWithCookie(cookie), false); err == nil {
		t.Fatal("logout retained session")
	}
}

func TestIDTokenValidation(t *testing.T) {
	f := newFixture(t)
	d, err := f.m.provider(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.nonce = "nonce"
	for name, claims := range map[string]map[string]any{"issuer": {"iss": "https://attacker.invalid"}, "audience": {"aud": "other"}, "azp": {"aud": []string{"hoshiki", "other"}, "azp": "other"}, "missing azp": {"aud": []string{"hoshiki", "other"}}, "expired": {"exp": 1}, "nonce": {"nonce": "other"}, "future": {"iat": time.Now().Unix() + 1000}} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.m.verifyID(context.Background(), d, f.jwt(t, claims), "nonce"); err == nil {
				t.Fatal("invalid token accepted")
			}
		})
	}
	valid := f.jwt(t, nil)
	parts := strings.Split(valid, ".")
	parts[2] = base64.RawURLEncoding.EncodeToString([]byte("wrong"))
	if _, err = f.m.verifyID(context.Background(), d, strings.Join(parts, "."), "nonce"); err == nil {
		t.Fatal("invalid signature accepted")
	}
	if _, err = f.m.verifyID(context.Background(), d, valid, "nonce"); err != nil {
		t.Fatal(err)
	}
}
func TestSafeReturn(t *testing.T) {
	for _, bad := range []string{"https://attacker.invalid", "//attacker.invalid", "/%2fexample.com", "/\\evil", "/%5cevil", "/\r\nLocation: bad"} {
		if got := SafeReturn(bad); got != "/" {
			t.Errorf("%q => %q", bad, got)
		}
	}
	if SafeReturn("/archives/文章?x=1#comment-3") != "/archives/%E6%96%87%E7%AB%A0?x=1#comment-3" {
		t.Fatal("safe relative URI changed unexpectedly")
	}
}
func TestDisabledAuthenticationAndExpiry(t *testing.T) {
	f := newFixture(t)
	f.m.cfg.OIDC = config.OIDC{}
	w := httptest.NewRecorder()
	f.m.Login(w, httptest.NewRequest("GET", "http://localhost:26820/auth/login", nil))
	if w.Code != 503 {
		t.Fatal("disabled auth accepted")
	}
	if _, err := f.m.Current(httptest.NewRequest("GET", "http://localhost:26820/", nil), true); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("disabled auth identity")
	}
	f.m.cfg.OIDC = config.OIDC{Issuer: f.issuer.URL, ClientID: "hoshiki", Scopes: []string{"openid"}}
	cookie := f.session(t)
	idle := time.Duration(f.m.cfg.SessionIdleMinutes) * time.Minute
	if _, err := f.m.db.Exec("UPDATE auth_sessions SET last_seen=?", time.Now().Add(-idle+time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.Current(requestWithCookie(cookie), false); err != nil {
		t.Fatal("session ended before its idle period", err)
	}
	if _, err := f.m.db.Exec("UPDATE auth_sessions SET last_seen=?", time.Now().Add(-idle-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.Current(requestWithCookie(cookie), false); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("idle expiry ignored")
	}
}

func TestTokenKeyRotation(t *testing.T) {
	f := newFixture(t)
	sealed, err := f.m.seal(tokens{Access: "sensitive-token"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := f.m.cfg
	cfg.Secrets.PreviousTokenKeys = map[string]string{cfg.Secrets.TokenKeyVersion: cfg.Secrets.TokenKey}
	cfg.Secrets.TokenKeyVersion = "v2"
	cfg.Secrets.TokenKey = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("n", 32)))
	rotated, err := New(f.m.db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var decoded tokens
	if err = rotated.open(sealed, &decoded); err != nil || decoded.Access != "sensitive-token" {
		t.Fatalf("previous key cannot be decrypted: %v", err)
	}
	newSealed, err := rotated.seal(decoded)
	if err != nil || !strings.HasPrefix(newSealed, "v2.") {
		t.Fatalf("new key not used: %v", err)
	}
	if err = rotated.open("v3."+strings.SplitN(sealed, ".", 2)[1], &decoded); err == nil {
		t.Fatal("tampered key version accepted")
	}
}

func TestLogoutReportsStorageFailure(t *testing.T) {
	f := newFixture(t)
	cookie := f.session(t)
	who, err := f.m.Current(requestWithCookie(cookie), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.m.db.Exec("CREATE TRIGGER fail_logout BEFORE DELETE ON auth_sessions BEGIN SELECT RAISE(FAIL, 'test storage failure'); END"); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost:26820/auth/logout", nil)
	r.AddCookie(cookie)
	r.Header.Set("Origin", f.m.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", who.CSRFToken)
	w := httptest.NewRecorder()
	f.m.Logout(w, r)
	if w.Code != 503 {
		t.Fatalf("reported successful logout despite retained session: %d", w.Code)
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("cleared cookie without deleting server-side session")
	}
}

func (f *fixture) logout(t *testing.T, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	who, err := f.m.Current(requestWithCookie(cookie), false)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost:26820/auth/logout", strings.NewReader(body))
	r.AddCookie(cookie)
	r.Header.Set("Origin", f.m.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", who.CSRFToken)
	w := httptest.NewRecorder()
	f.m.Logout(w, r)
	return w
}

func (f *fixture) storedTokens(t *testing.T) tokens {
	t.Helper()
	var packed string
	if err := f.m.db.QueryRow("SELECT ciphertext FROM auth_sessions").Scan(&packed); err != nil {
		t.Fatal(err)
	}
	var tok tokens
	if err := f.m.open(packed, &tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

func endSessionURL(t *testing.T, w *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("logout did not hand over the provider logout: %d %q", w.Code, w.Body.String())
	}
	var body struct {
		EndSessionURL string `json:"end_session_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(body.EndSessionURL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLogoutRevokesTokensAndEndsProviderSession(t *testing.T) {
	f := newFixture(t)
	f.logoutEndpoints.Store(true)
	cookie := f.session(t)
	signedIn := f.storedTokens(t)
	w := f.logout(t, cookie, `{"return":"/archives/hello#comments"}`)
	u := endSessionURL(t, w)
	if u.Scheme+"://"+u.Host+u.Path != f.issuer.URL+"/logout" {
		t.Fatalf("provider logout went to %s", u)
	}
	want := url.Values{"id_token_hint": {signedIn.IDToken}, "post_logout_redirect_uri": {"http://localhost:26820" + LoggedOutPath}, "state": {"/archives/hello#comments"}}
	if signedIn.IDToken == "" || u.Query().Encode() != want.Encode() {
		t.Fatalf("provider logout query %q, want %q", u.RawQuery, want.Encode())
	}
	if strings.Join(f.revoked, ",") != "refresh_token=secret-refresh,access_token=secret-access" {
		t.Fatalf("revoked %v", f.revoked)
	}
	cleared := false
	for _, c := range w.Result().Cookies() {
		cleared = cleared || (c.Name == f.m.cookieName("session") && c.MaxAge < 0)
	}
	if !cleared {
		t.Fatal("session cookie not cleared")
	}
	if _, err := f.m.Current(requestWithCookie(cookie), false); err == nil {
		t.Fatal("logout retained session")
	}
}

func TestLogoutReturnStaysLocal(t *testing.T) {
	f := newFixture(t)
	f.logoutEndpoints.Store(true)
	for _, body := range []string{``, `{"return":"https://attacker.invalid/"}`, `{"return":"//attacker.invalid"}`, `not json`} {
		cookie := f.session(t)
		u := endSessionURL(t, f.logout(t, cookie, body))
		if u.Query().Has("state") {
			t.Fatalf("return %q became state %q", body, u.Query().Get("state"))
		}
	}
}

func TestLogoutSurvivesRevocationFailure(t *testing.T) {
	f := newFixture(t)
	f.logoutEndpoints.Store(true)
	f.revokeFails.Store(true)
	cookie := f.session(t)
	u := endSessionURL(t, f.logout(t, cookie, `{}`))
	if u.Query().Get("id_token_hint") == "" {
		t.Fatal("missing ID token hint")
	}
	if len(f.revoked) != 2 {
		t.Fatalf("revocation attempts %v", f.revoked)
	}
	if _, err := f.m.Current(requestWithCookie(cookie), false); err == nil {
		t.Fatal("failed revocation kept the local session")
	}
}

func TestLogoutStaysLocalWithoutProviderLogout(t *testing.T) {
	for name, foreign := range map[string]bool{"not advertised": false, "outside issuer": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.foreignLogout.Store(foreign)
			cookie := f.session(t)
			w := f.logout(t, cookie, `{"return":"/settings"}`)
			if w.Code != 204 || w.Body.Len() != 0 {
				t.Fatalf("local logout answered %d %q", w.Code, w.Body.String())
			}
			if len(f.revoked) != 0 {
				t.Fatalf("revoked at an unadvertised or foreign endpoint: %v", f.revoked)
			}
			if _, err := f.m.Current(requestWithCookie(cookie), false); err == nil {
				t.Fatal("logout retained session")
			}
		})
	}
}

func TestRefreshKeepsSignInIDTokenForLogout(t *testing.T) {
	f := newFixture(t)
	f.logoutEndpoints.Store(true)
	cookie := f.session(t)
	tok := f.storedTokens(t)
	signInID := tok.IDToken
	tok.ExpiresAt = 1
	packed, err := f.m.seal(tok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.m.db.Exec("UPDATE auth_sessions SET ciphertext=?", packed); err != nil {
		t.Fatal(err)
	}
	if _, err = f.m.Current(requestWithCookie(cookie), true); err != nil {
		t.Fatal(err)
	}
	if refreshed := f.storedTokens(t); refreshed.Access != "secret-access-new" || refreshed.IDToken != signInID {
		t.Fatalf("refresh dropped the ID token or did not rotate: %+v", refreshed.Access)
	}
	u := endSessionURL(t, f.logout(t, cookie, `{}`))
	if u.Query().Get("id_token_hint") != signInID {
		t.Fatal("logout lost the ID token hint after a refresh")
	}
	if strings.Join(f.revoked, ",") != "refresh_token=secret-refresh-new,access_token=secret-access-new" {
		t.Fatalf("revoked %v", f.revoked)
	}
}
