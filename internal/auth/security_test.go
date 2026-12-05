package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The CSRF check needs this site's Origin and the session's own token, which
// a same-origin script sends as a header and a native form as a field.
func TestCSRFRequiresSessionTokenFromHeaderOrForm(t *testing.T) {
	f := newFixture(t)
	who := &Identity{MemberID: "member", CSRFToken: "session-csrf-token"}
	if err := f.m.CheckCSRF(httptest.NewRequest("POST", "/", nil), nil); err != ErrUnauthenticated {
		t.Fatal("request without an identity", err)
	}
	post := func(body string, header string) error {
		r := httptest.NewRequest("POST", "http://localhost:26820/api/v1/example", strings.NewReader(body))
		r.Header.Set("Origin", f.m.cfg.PublicURL)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if header != "" {
			r.Header.Set("X-CSRF-Token", header)
		}
		return f.m.CheckCSRF(r, who)
	}
	if err := post("", ""); err != ErrCSRF {
		t.Fatal("same-origin request without any token accepted", err)
	}
	if err := post("", "another-session-token"); err != ErrCSRF {
		t.Fatal("token of another session accepted", err)
	}
	if err := post("csrf_token=another-session-token", ""); err != ErrCSRF {
		t.Fatal("form token of another session accepted", err)
	}
	if err := post("csrf_token=session-csrf-token", ""); err != nil {
		t.Fatal("native form token rejected", err)
	}
	if err := post("", "session-csrf-token"); err != nil {
		t.Fatal("header token rejected", err)
	}
	// A header takes precedence: a wrong header is not rescued by a form field.
	if err := post("csrf_token=session-csrf-token", "wrong"); err != ErrCSRF {
		t.Fatal("wrong header token overridden by the form field", err)
	}
	r := httptest.NewRequest("POST", "http://localhost:26820/api/v1/example", nil)
	r.Header.Set("Origin", f.m.cfg.PublicURL+"/")
	r.Header.Set("X-CSRF-Token", "session-csrf-token")
	if f.m.CheckCSRF(r, who) != ErrCSRF {
		t.Fatal("origin with a path accepted")
	}
	r.Header.Set("Origin", "null")
	if f.m.CheckCSRF(r, who) != ErrCSRF {
		t.Fatal("opaque origin accepted")
	}
}

// signedToken builds an ID token with an arbitrary header so tests can try
// the classic JWT header attacks against verifyID.
func (f *fixture) signedToken(t *testing.T, header map[string]any, claims map[string]any) string {
	t.Helper()
	data := map[string]any{"iss": f.issuer.URL, "sub": "subject-1", "aud": "hoshiki", "iat": time.Now().Unix(), "exp": time.Now().Unix() + 900, "nonce": "nonce"}
	for key, value := range claims {
		data[key] = value
	}
	h, _ := json.Marshal(header)
	p, _ := json.Marshal(data)
	text := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	hash := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(rand.Reader, f.private, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	return text + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestIDTokenRejectsHeaderAndStructureTampering(t *testing.T) {
	f := newFixture(t)
	d, err := f.m.provider(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	valid := f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, nil)
	if _, err := f.m.verifyID(context.Background(), d, valid, "nonce"); err != nil {
		t.Fatal("valid token rejected", err)
	}
	parts := strings.Split(valid, ".")
	cases := map[string]string{
		"alg none":         f.signedToken(t, map[string]any{"alg": "none", "kid": "key-1"}, nil),
		"alg HS256":        f.signedToken(t, map[string]any{"alg": "HS256", "kid": "key-1"}, nil),
		"alg PS256":        f.signedToken(t, map[string]any{"alg": "PS256", "kid": "key-1"}, nil),
		"unknown kid":      f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-2"}, nil),
		"critical header":  f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1", "crit": []string{"exp"}}, nil),
		"empty subject":    f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, map[string]any{"sub": ""}),
		"long subject":     f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, map[string]any{"sub": strings.Repeat("s", 513)}),
		"not yet valid":    f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, map[string]any{"nbf": time.Now().Unix() + 3600}),
		"missing iat":      f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, map[string]any{"iat": 0}),
		"empty audience":   f.signedToken(t, map[string]any{"alg": "RS256", "kid": "key-1"}, map[string]any{"aud": []string{}}),
		"stripped sig":     parts[0] + "." + parts[1] + ".",
		"two parts":        parts[0] + "." + parts[1],
		"four parts":       valid + ".extra",
		"bad header b64":   "!!!." + parts[1] + "." + parts[2],
		"bad payload b64":  parts[0] + ".!!!." + parts[2],
		"swapped payload":  parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"`+f.issuer.URL+`","sub":"attacker","aud":"hoshiki","iat":1,"exp":9999999999,"nonce":"nonce"}`)) + "." + parts[2],
		"oversized token":  valid + strings.Repeat("A", 32768),
		"payload not json": parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte("[]")) + "." + parts[2],
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := f.m.verifyID(context.Background(), d, token, "nonce"); err == nil {
				t.Fatal("tampered token accepted")
			}
		})
	}
}

func TestJWKRejectsWeakOrForeignKeys(t *testing.T) {
	strong, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	modulus := base64.RawURLEncoding.EncodeToString(strong.N.Bytes())
	exponent := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(strong.E)).Bytes())
	if key, err := keyFromJWK(jwk{Kty: "RSA", Use: "sig", Alg: "RS256", N: modulus, E: exponent}); err != nil || key.N.Cmp(strong.N) != 0 || key.E != strong.E {
		t.Fatal("valid signing key rejected", err)
	}
	weak, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for name, k := range map[string]jwk{
		"EC key":             {Kty: "EC", N: modulus, E: exponent},
		"encryption key":     {Kty: "RSA", Use: "enc", N: modulus, E: exponent},
		"other algorithm":    {Kty: "RSA", Alg: "RS512", N: modulus, E: exponent},
		"1024-bit modulus":   {Kty: "RSA", N: base64.RawURLEncoding.EncodeToString(weak.N.Bytes()), E: exponent},
		"even exponent":      {Kty: "RSA", N: modulus, E: base64.RawURLEncoding.EncodeToString([]byte{1, 0, 0})},
		"exponent one":       {Kty: "RSA", N: modulus, E: base64.RawURLEncoding.EncodeToString([]byte{1})},
		"empty exponent":     {Kty: "RSA", N: modulus, E: ""},
		"oversized exponent": {Kty: "RSA", N: modulus, E: base64.RawURLEncoding.EncodeToString([]byte{1, 0, 0, 0, 1})},
		"bad modulus":        {Kty: "RSA", N: "***", E: exponent},
	} {
		if _, err := keyFromJWK(k); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// Browsers repair a surprising range of malformed locations; none may leave
// the site.
func TestSafeReturnRejectsBrowserNormalizedEscapes(t *testing.T) {
	for _, bad := range []string{
		"", "javascript:alert(1)", "data:text/html,x", "evil.example", "\\\\evil.example", "/\t/evil.example",
		"/\n/evil.example", "/%2F%2Fevil.example", "/%252f%252fevil.example", "/%5C%5Cevil.example", "/\x00/evil",
		"https:/evil.example", "//evil.example/%2e%2e", "/%0d%0aSet-Cookie:x=1",
	} {
		if got := SafeReturn(bad); got != "/" {
			t.Errorf("%q => %q", bad, got)
		}
	}
	for value, want := range map[string]string{
		"/":                       "/",
		"/settings":               "/settings",
		"/search?q=a%20b#results": "/search?q=a%20b#results",
		"/archives/1/#comment-2":  "/archives/1/#comment-2",
	} {
		if got := SafeReturn(value); got != want {
			t.Errorf("%q => %q, want %q", value, got, want)
		}
	}
	// Whatever SafeReturn keeps stays on this origin when a browser resolves it.
	base, _ := url.Parse("https://blog.example.test/login")
	for _, value := range []string{"/..//evil.example", "/./%2e/evil", "/a/../../evil.example", "/%E3%80%80/x"} {
		kept := SafeReturn(value)
		resolved, err := base.Parse(kept)
		if err != nil || resolved.Host != base.Host || resolved.Scheme != base.Scheme {
			t.Errorf("%q kept as %q leaves the site: %v", value, kept, resolved)
		}
	}
}
