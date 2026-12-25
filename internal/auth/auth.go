// Package auth owns Hoshiki's OIDC flows, local owner login and opaque sessions.
package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/authstate"
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

var (
	ErrUnauthenticated = identity.ErrUnauthenticated
	ErrUnavailable     = identity.ErrUnavailable
	ErrCSRF            = identity.ErrCSRF
)

type Identity = identity.Identity

type MemberResolver func(context.Context, string, string, string) (string, error)
type Manager struct {
	db                *sql.DB
	state             authstate.Store
	cfg               config.Config
	client            *http.Client
	keys              map[string]cipher.AEAD
	resolver          MemberResolver
	mu                sync.Mutex
	discovery         *discovery
	discoveryExpires  time.Time
	jwksKeys          []jwk
	jwksExpires       time.Time
	jwksRefreshAt     time.Time
	semaphore         chan struct{}
	locks             [64]sync.Mutex
	introspectFlights sync.Mutex
	inFlight          map[string]*introspectFlight
}

type introspectFlight struct {
	done chan struct{}
	err  error
}

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
	IntrospectionEndpoint string `json:"introspection_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}
type flow struct{ Nonce, Verifier, Return string }
type tokens struct {
	Access           string `json:"access_token"`
	Refresh          string `json:"refresh_token"`
	IDToken          string `json:"id_token"`
	Type             string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	ExpiresAt        int64  `json:"expires_at"`
	RefreshStartedAt int64  `json:"refresh_started_at,omitempty"`
	Email            string `json:"email,omitempty"`
	EmailVerified    bool   `json:"email_verified,omitempty"`
}

func New(db *sql.DB, cfg config.Config) (*Manager, error) {
	state := store.WrapSQL(db, "sqlite")
	if err := state.MigrateAuth(); err != nil {
		return nil, err
	}
	m, err := NewWithStore(state, cfg)
	if m != nil {
		m.db = db
	}
	return m, err
}

func NewWithStore(state authstate.Store, cfg config.Config) (*Manager, error) {
	if state == nil {
		return nil, errors.New("authentication storage is required")
	}
	cfg.PublicURL = strings.TrimSuffix(cfg.PublicURL, "/")
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	m := &Manager{state: state, cfg: cfg, keys: map[string]cipher.AEAD{}, semaphore: make(chan struct{}, 32), client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
	if cfg.AuthEnabled() {
		all := map[string]string{cfg.Secrets.TokenKeyVersion: cfg.Secrets.TokenKey}
		for k, v := range cfg.Secrets.PreviousTokenKeys {
			all[k] = v
		}
		for version, value := range all {
			key, err := config.Key(value)
			if err != nil {
				return nil, err
			}
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			aead, err := cipher.NewGCM(block)
			if err != nil {
				return nil, err
			}
			m.keys[version] = aead
		}
	}
	return m, nil
}
func (m *Manager) SetMemberResolver(fn MemberResolver) { m.resolver = fn }
func (m *Manager) Enabled() bool                       { return m.cfg.AuthEnabled() }
func (m *Manager) Close() error                        { return nil }

func randomToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b), err
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func (m *Manager) seal(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	version := m.cfg.Secrets.TokenKeyVersion
	aead := m.keys[version]
	if aead == nil {
		return "", ErrUnavailable
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	return version + "." + base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, b, []byte(version))), nil
}
func (m *Manager) open(value string, out any) error {
	parts := strings.SplitN(value, ".", 2)
	if len(parts) != 2 {
		return ErrUnauthenticated
	}
	aead := m.keys[parts[0]]
	if aead == nil {
		return ErrUnauthenticated
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(b) < aead.NonceSize() {
		return ErrUnauthenticated
	}
	plain, err := aead.Open(nil, b[:aead.NonceSize()], b[aead.NonceSize():], []byte(parts[0]))
	if err != nil {
		return ErrUnauthenticated
	}
	return json.Unmarshal(plain, out)
}
func (m *Manager) cookieName(suffix string) string {
	if strings.HasPrefix(m.cfg.PublicURL, "https://") {
		return "__Host-hoshiki-" + suffix
	}
	return "hoshiki-" + suffix
}
func (m *Manager) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: m.cookieName(name), Value: value, Path: "/", Secure: strings.HasPrefix(m.cfg.PublicURL, "https://"), HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

// SafeReturn accepts local absolute paths only, including an optional fragment.
func SafeReturn(value string) string {
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "\\\r\n\x00") {
		return "/"
	}
	u, err := url.Parse(value)
	if err != nil || u.Host != "" || u.Scheme != "" || u.Opaque != "" {
		return "/"
	}
	decoded, err := url.PathUnescape(u.Path)
	if err != nil || strings.HasPrefix(decoded, "//") || strings.ContainsAny(decoded, "\\\r\n\x00") {
		return "/"
	}
	return u.String()
}
func (m *Manager) Login(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	private(w)
	if !m.Enabled() {
		http.Error(w, "登入暫時未開放。", 503)
		return
	}
	d, err := m.provider(r.Context())
	if err != nil {
		http.Error(w, "登入服務暫時無法連線，請稍後重試。", 503)
		return
	}
	binding := ""
	if c, e := r.Cookie(m.cookieName("flow")); e == nil && len(c.Value) == 43 {
		binding = c.Value
	}
	if binding == "" {
		binding, err = randomToken()
		if err != nil {
			http.Error(w, "登入暫時無法使用。", 503)
			return
		}
	}
	m.cookie(w, "flow", binding, 600)
	state, err := randomToken()
	if err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	nonce, err := randomToken()
	if err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	verifier, err := randomToken()
	if err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	packed, err := m.seal(flow{nonce, verifier, SafeReturn(r.URL.Query().Get("return"))})
	if err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	now := time.Now().Unix()
	err = m.state.CreateAuthFlow(r.Context(), authstate.Flow{StateHash: digest(state), BindingHash: digest(binding), Ciphertext: packed, Expires: now + 600}, now)
	if errors.Is(err, authstate.ErrRateLimited) {
		http.Error(w, "登入請求過多，請稍後重試。", 429)
		return
	}
	if err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	challenge := sha256.Sum256([]byte(verifier))
	u, _ := url.Parse(d.AuthorizationEndpoint)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", m.cfg.OIDC.ClientID)
	q.Set("redirect_uri", m.cfg.PublicURL+"/auth/callback")
	q.Set("scope", strings.Join(m.cfg.OIDC.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}
func private(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	private(w)
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	if !m.Enabled() {
		http.Error(w, "登入暫時未開放。", 503)
		return
	}
	state := r.URL.Query().Get("state")
	binding, err := r.Cookie(m.cookieName("flow"))
	if err != nil || len(state) != 43 {
		http.Error(w, "登入連結已失效，請重新登入。", 400)
		return
	}
	packed, err := m.state.ConsumeAuthFlow(r.Context(), digest(state), digest(binding.Value), time.Now().Unix())
	var f flow
	if err != nil || m.open(packed, &f) != nil {
		http.Error(w, "登入連結已失效，請重新登入。", 400)
		return
	}
	if r.URL.Query().Get("error") != "" {
		http.Redirect(w, r, addLoginResult(f.Return, "cancelled"), 303)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" || len(code) > 4096 {
		http.Error(w, "登入回應無效。", 400)
		return
	}
	d, err := m.provider(r.Context())
	if err != nil {
		http.Error(w, "登入服務暫時無法連線，請重新登入。", 503)
		return
	}
	t, err := m.exchange(r.Context(), d.TokenEndpoint, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {m.cfg.PublicURL + "/auth/callback"}, "code_verifier": {f.Verifier}})
	if err != nil {
		http.Redirect(w, r, addLoginResult(f.Return, "failed"), 303)
		return
	}
	claims, err := m.verifyID(r.Context(), d, t.IDToken, f.Nonce)
	if err != nil {
		http.Redirect(w, r, addLoginResult(f.Return, "failed"), 303)
		return
	}
	var user userInfo
	if err = m.requestJSON(r.Context(), http.MethodGet, d.UserInfoEndpoint, nil, t.Access, &user); err != nil || user.Sub != claims.Subject {
		http.Redirect(w, r, addLoginResult(f.Return, "failed"), 303)
		return
	}
	if err = m.introspect(r.Context(), d, t.Access, claims.Subject); err != nil {
		http.Redirect(w, r, addLoginResult(f.Return, "failed"), 303)
		return
	}
	if strings.TrimSpace(user.Email) == "" && strings.TrimSpace(claims.Email) != "" {
		user.Email = claims.Email
		user.EmailVerified = claims.EmailVerified
	}
	if err = m.bindSetupAdministrator(r.Context(), user); err != nil {
		http.Error(w, "登入暫時無法使用。", http.StatusServiceUnavailable)
		return
	}
	display := user.Name
	if display == "" {
		display = "使用者"
	}
	t.Email = strings.TrimSpace(user.Email)
	t.EmailVerified = user.EmailVerified
	if err = m.createSession(w, r, m.cfg.OIDC.Issuer, claims.Subject, display, t); err != nil {
		http.Error(w, "登入暫時無法使用。", 503)
		return
	}
	m.cookie(w, "flow", "", -1)
	http.Redirect(w, r, f.Return, 303)
}
func addLoginResult(path, value string) string {
	// A failed or cancelled flow returns to the public retry page, preserving
	// only its validated local destination, never provider error details.
	return "/login?" + url.Values{"return": {SafeReturn(path)}, "login": {value}}.Encode()
}
func (m *Manager) Current(r *http.Request, requireFresh bool) (*Identity, error) {
	if !m.Enabled() {
		return nil, ErrUnauthenticated
	}
	cookie, err := r.Cookie(m.cookieName("session"))
	if err != nil || len(cookie.Value) != 43 {
		return nil, ErrUnauthenticated
	}
	hash := digest(cookie.Value)
	lockIdx := int(hash[0]) % len(m.locks)
	if len(hash) >= 2 {
		if b, err := hex.DecodeString(hash[:2]); err == nil && len(b) == 1 {
			lockIdx = int(b[0]) % len(m.locks)
		}
	}
	lock := &m.locks[lockIdx]
	lock.Lock()
	defer lock.Unlock()
	record, err := m.state.AuthSession(r.Context(), hash)
	if errors.Is(err, authstate.ErrNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	who := Identity{MemberID: record.MemberID, Issuer: record.Issuer, Subject: record.Subject, DisplayName: record.DisplayName, CSRFToken: record.CSRF}
	packed, seen, expires := record.Ciphertext, record.LastSeen, record.Expires
	now := time.Now().Unix()
	if now >= expires || now-seen >= int64(m.cfg.SessionIdleMinutes)*60 {
		m.invalidate(r.Context(), hash)
		return nil, ErrUnauthenticated
	}
	var t tokens
	if who.Issuer != m.cfg.OIDC.Issuer || m.open(packed, &t) != nil || t.Access == "" || !strings.EqualFold(t.Type, "Bearer") {
		m.invalidate(r.Context(), hash)
		return nil, ErrUnauthenticated
	}
	if requireFresh {
		d, err := m.provider(r.Context())
		if err != nil {
			return nil, ErrUnavailable
		}
		if t.ExpiresAt <= now {
			if t.Refresh == "" {
				if t.RefreshStartedAt > now-60 {
					return nil, ErrUnavailable
				}
				m.invalidate(r.Context(), hash)
				return nil, ErrUnauthenticated
			}
			// Persist consumption before exchange. A crash or unknown network result
			// never permits a second exchange of the same rotating refresh token.
			refresh := t.Refresh
			t.Refresh = ""
			t.RefreshStartedAt = now
			consumed, e := m.seal(t)
			if e != nil {
				return nil, ErrUnavailable
			}
			if swapped, e := m.state.SwapAuthCiphertext(r.Context(), hash, packed, consumed); e != nil || !swapped {
				return nil, ErrUnavailable
			}
			updated, e := m.exchange(r.Context(), d.TokenEndpoint, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
			if e != nil {
				m.invalidate(r.Context(), hash)
				return nil, ErrUnauthenticated
			}
			if updated.IDToken != "" {
				claims, e := m.verifyID(r.Context(), d, updated.IDToken, "")
				if e != nil || claims.Subject != who.Subject {
					m.invalidate(r.Context(), hash)
					return nil, ErrUnauthenticated
				}
				if strings.TrimSpace(claims.Email) != "" && claims.EmailVerified {
					updated.Email = strings.TrimSpace(claims.Email)
					updated.EmailVerified = true
				}
			} else {
				// A refresh may omit the ID token. Keep the sign-in one: logout hands
				// it to the provider as the hint that lets the browser come back here.
				updated.IDToken = t.IDToken
			}
			if updated.Email == "" {
				updated.Email = t.Email
				updated.EmailVerified = t.EmailVerified
			}
			t = updated
			sealed, e := m.seal(t)
			if e != nil {
				return nil, ErrUnavailable
			}
			if swapped, e := m.state.SwapAuthCiphertext(r.Context(), hash, consumed, sealed); e != nil || !swapped {
				return nil, ErrUnavailable
			}
			if t.EmailVerified && strings.TrimSpace(t.Email) != "" {
				if syncer, ok := m.state.(store.VerifiedEmailRepository); ok {
					_ = syncer.SyncVerifiedEmail(r.Context(), who.MemberID, t.Email)
				}
			}
		}
		if err = m.introspectCoalesced(r.Context(), hash, d, t.Access, who.Subject); err != nil {
			if errors.Is(err, ErrUnauthenticated) {
				m.invalidate(r.Context(), hash)
			}
			return nil, err
		}
	}
	if alive, err := m.state.TouchAuthSession(r.Context(), hash, now, int64(m.cfg.SessionIdleMinutes)*60); err != nil {
		return nil, ErrUnavailable
	} else if !alive {
		return nil, ErrUnauthenticated
	}
	who.Email = t.Email
	who.EmailVerified = t.EmailVerified
	who.IsAdmin = IsAdministrator(m.cfg.Admins, who.Issuer, who.Subject)
	if !who.IsAdmin {
		who.IsAdmin, err = IsSetupAdministratorWithStore(r.Context(), m.state, m.cfg, who.Issuer, who.Subject)
		if err != nil {
			return nil, err
		}
	}
	return &who, nil
}
func (m *Manager) introspectCoalesced(ctx context.Context, hash string, d *discovery, access, subject string) error {
	m.introspectFlights.Lock()
	if m.inFlight == nil {
		m.inFlight = map[string]*introspectFlight{}
	}
	if flight, ok := m.inFlight[hash]; ok {
		m.introspectFlights.Unlock()
		select {
		case <-flight.done:
			return flight.err
		case <-ctx.Done():
			return ErrUnavailable
		}
	}
	flight := &introspectFlight{done: make(chan struct{})}
	m.inFlight[hash] = flight
	m.introspectFlights.Unlock()
	err := m.introspect(ctx, d, access, subject)
	flight.err = err
	close(flight.done)
	m.introspectFlights.Lock()
	delete(m.inFlight, hash)
	m.introspectFlights.Unlock()
	return err
}

func (m *Manager) invalidate(ctx context.Context, hash string) {
	_ = m.state.DeleteAuthSession(ctx, hash)
}
func (m *Manager) CheckCSRF(r *http.Request, who *Identity) error {
	if who == nil {
		return ErrUnauthenticated
	}
	if r.Header.Get("Origin") != strings.TrimRight(m.cfg.PublicURL, "/") {
		return ErrCSRF
	}
	value := r.Header.Get("X-CSRF-Token")
	if value == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "application/x-www-form-urlencoded") {
		value = r.FormValue("csrf_token")
	}
	if subtle.ConstantTimeCompare([]byte(value), []byte(who.CSRFToken)) != 1 {
		return ErrCSRF
	}
	return nil
}
func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) {
	private(w)
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	who, err := m.Current(r, false)
	if err != nil {
		if errors.Is(err, ErrUnauthenticated) {
			http.Error(w, "請先登入。", 401)
		} else {
			http.Error(w, "暫時無法登出，請稍後重試。", 503)
		}
		return
	}
	if m.CheckCSRF(r, who) != nil {
		http.Error(w, "請求驗證失敗。", 403)
		return
	}
	var request struct {
		Return string `json:"return"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request)
	// The provider tokens leave with the row, so nothing can use them after a
	// failed revocation below.
	var packed string
	if cookie, err := r.Cookie(m.cookieName("session")); err == nil {
		packed, err = m.state.ConsumeAuthSession(r.Context(), digest(cookie.Value))
		if err != nil && !errors.Is(err, authstate.ErrNotFound) {
			http.Error(w, "暫時無法登出，請稍後重試。", 503)
			return
		}
	}
	m.cookie(w, "session", "", -1)
	var t tokens
	if packed == "" || m.open(packed, &t) != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	next := m.endProviderSession(r.Context(), t, SafeReturn(request.Return))
	if next == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(struct {
		EndSessionURL string `json:"end_session_url"`
	}{next})
}

// LoggedOutPath is where the provider returns the browser after ending its
// own session. It is the post-logout redirect URI to register with the
// provider, joined to the public URL.
const LoggedOutPath = "/auth/logged-out"

// endProviderSession revokes the session's provider tokens and returns the URL
// that ends the provider's own session, or "" when logout stays local.
//
// Clearing only this site's cookie is half a logout: the provider's session
// would sign the next person at this browser straight back in. Both steps are
// best effort — the local session is already gone, and an unreachable provider
// must not keep anyone signed in here.
func (m *Manager) endProviderSession(ctx context.Context, t tokens, back string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	d, err := m.provider(ctx)
	if err != nil {
		return ""
	}
	if d.RevocationEndpoint != "" {
		for _, item := range []struct{ token, hint string }{{t.Refresh, "refresh_token"}, {t.Access, "access_token"}} {
			if item.token == "" {
				continue
			}
			if err := m.revoke(ctx, d.RevocationEndpoint, item.token, item.hint); err != nil {
				slog.Warn("provider token revocation failed", "code", "oidc_revocation", "token_type", item.hint)
			}
		}
	}
	if d.EndSessionEndpoint == "" || t.IDToken == "" {
		return ""
	}
	end, err := url.Parse(d.EndSessionEndpoint)
	if err != nil {
		return ""
	}
	query := url.Values{"id_token_hint": {t.IDToken}, "post_logout_redirect_uri": {m.cfg.PublicURL + LoggedOutPath}}
	if back != "/" {
		query.Set("state", back)
	}
	end.RawQuery = query.Encode()
	return end.String()
}

// ClearSessions removes authentication material after a disaster-recovery restore.
func ClearSessions(ctx context.Context, db *sql.DB) error {
	for _, table := range []string{"auth_sessions", "auth_flows"} {
		if _, err := db.ExecContext(ctx, "DELETE FROM "+table); err != nil && !strings.Contains(err.Error(), "no such table") {
			return fmt.Errorf("clear restored authentication state: %w", err)
		}
	}
	return nil
}
