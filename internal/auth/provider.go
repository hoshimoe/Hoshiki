package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (m *Manager) requestJSON(ctx context.Context, method, address string, form url.Values, bearer string, out any) error {
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case m.semaphore <- struct{}{}:
		defer func() { <-m.semaphore }()
	case <-waitCtx.Done():
		return ErrUnavailable
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return ErrUnavailable
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(m.cfg.OIDC.ClientID, m.cfg.Secrets.OIDCClientSecret)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return ErrUnavailable
	}
	if json.Unmarshal(raw, out) != nil {
		return ErrUnavailable
	}
	return nil
}

func (m *Manager) provider(ctx context.Context) (*discovery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.discovery != nil && time.Now().Before(m.discoveryExpires) {
		return m.discovery, nil
	}
	var d discovery
	if err := m.requestJSON(ctx, http.MethodGet, m.cfg.OIDC.Issuer+"/.well-known/openid-configuration", nil, "", &d); err != nil {
		if m.discovery != nil {
			return m.discovery, nil
		}
		return nil, err
	}
	if d.Issuer != m.cfg.OIDC.Issuer {
		return nil, ErrUnavailable
	}
	issuer, err := url.Parse(m.cfg.OIDC.Issuer)
	if err != nil {
		return nil, ErrUnavailable
	}
	for _, raw := range []string{d.AuthorizationEndpoint, d.TokenEndpoint, d.UserInfoEndpoint, d.IntrospectionEndpoint, d.JWKSURI} {
		if !issuerEndpoint(issuer, raw) {
			return nil, ErrUnavailable
		}
	}
	// Logout endpoints are optional: a provider without them still signs people
	// in, and logout then stays local. One advertised elsewhere is dropped rather
	// than followed, since logout sends both the browser and the client secret to
	// it.
	if d.RevocationEndpoint != "" && !issuerEndpoint(issuer, d.RevocationEndpoint) {
		slog.Warn("ignoring revocation endpoint outside the issuer", "code", "oidc_discovery")
		d.RevocationEndpoint = ""
	}
	if d.EndSessionEndpoint != "" && !issuerEndpoint(issuer, d.EndSessionEndpoint) {
		slog.Warn("ignoring end-session endpoint outside the issuer", "code", "oidc_discovery")
		d.EndSessionEndpoint = ""
	}
	m.discovery = &d
	m.discoveryExpires = time.Now().Add(time.Hour)
	return m.discovery, nil
}

// issuerEndpoint accepts only a plain endpoint on the issuer's own scheme and host.
func issuerEndpoint(issuer *url.URL, raw string) bool {
	endpoint, err := url.Parse(raw)
	return err == nil && endpoint.Scheme == issuer.Scheme && endpoint.Host == issuer.Host && endpoint.User == nil && endpoint.Fragment == "" && endpoint.RawQuery == "" && endpoint.Path != ""
}

// revoke asks the provider to invalidate one token (RFC 7009). The provider
// answers 200 whether or not it knew the token, so any other status is a
// failure to revoke, not an answer about the token.
func (m *Manager) revoke(ctx context.Context, address, token, hint string) error {
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case m.semaphore <- struct{}{}:
		defer func() { <-m.semaphore }()
	case <-waitCtx.Done():
		return ErrUnavailable
	}
	form := url.Values{"token": {token}, "token_type_hint": {hint}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(m.cfg.OIDC.ClientID, m.cfg.Secrets.OIDCClientSecret)
	resp, err := m.client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return ErrUnavailable
	}
	return nil
}

func (m *Manager) exchange(ctx context.Context, address string, form url.Values) (tokens, error) {
	var t tokens
	if err := m.requestJSON(ctx, http.MethodPost, address, form, "", &t); err != nil {
		return t, err
	}
	if t.Access == "" || !strings.EqualFold(t.Type, "Bearer") || t.ExpiresIn < 1 || t.ExpiresIn > 86400 {
		return t, ErrUnauthenticated
	}
	t.ExpiresAt = time.Now().Unix() + t.ExpiresIn
	return t, nil
}

type claims struct {
	Issuer          string          `json:"iss"`
	Subject         string          `json:"sub"`
	Audience        json.RawMessage `json:"aud"`
	AuthorizedParty string          `json:"azp"`
	Expires         int64           `json:"exp"`
	Issued          int64           `json:"iat"`
	NotBefore       int64           `json:"nbf"`
	Nonce           string          `json:"nonce"`
	Email           string          `json:"email"`
	EmailVerified   bool            `json:"email_verified"`
}
type jwk struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func audience(raw json.RawMessage, clientID string) (bool, bool) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text == clientID, false
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return false, false
	}
	match := false
	for _, item := range list {
		if item == clientID {
			match = true
		}
	}
	return match, len(list) > 1
}
func keyFromJWK(k jwk) (*rsa.PublicKey, error) {
	if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
		return nil, ErrUnauthenticated
	}
	n, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, err
	}
	e, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil || len(e) > 4 || len(e) == 0 {
		return nil, ErrUnauthenticated
	}
	modulus := new(big.Int).SetBytes(n)
	if modulus.BitLen() < 2048 || modulus.BitLen() > 8192 {
		return nil, ErrUnauthenticated
	}
	exponent := 0
	for _, b := range e {
		exponent = exponent*256 + int(b)
	}
	if exponent < 3 || exponent%2 == 0 {
		return nil, ErrUnauthenticated
	}
	return &rsa.PublicKey{N: modulus, E: exponent}, nil
}

func (m *Manager) loadJWKS(ctx context.Context, d *discovery, force bool) ([]jwk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if !force && len(m.jwksKeys) > 0 && now.Before(m.jwksExpires) {
		return m.jwksKeys, nil
	}
	if force && len(m.jwksKeys) > 0 && now.Before(m.jwksRefreshAt) {
		return m.jwksKeys, nil
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := m.requestJSON(ctx, http.MethodGet, d.JWKSURI, nil, "", &set); err != nil {
		return nil, err
	}
	if len(set.Keys) == 0 || len(set.Keys) > 64 {
		return nil, ErrUnauthenticated
	}
	m.jwksKeys = set.Keys
	m.jwksExpires = now.Add(15 * time.Minute)
	m.jwksRefreshAt = now.Add(30 * time.Second)
	return m.jwksKeys, nil
}

func selectJWK(keys []jwk, kid string) *rsa.PublicKey {
	var key *rsa.PublicKey
	for _, k := range keys {
		if k.Kid == kid && (k.Kid != "" || len(keys) == 1) {
			candidate, e := keyFromJWK(k)
			if e != nil {
				continue
			}
			if key != nil {
				return nil
			}
			key = candidate
		}
	}
	return key
}

func (m *Manager) verifyID(ctx context.Context, d *discovery, token, nonce string) (claims, error) {
	var c claims
	if len(token) > 32768 {
		return c, ErrUnauthenticated
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, ErrUnauthenticated
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return c, ErrUnauthenticated
	}
	var header struct {
		Alg  string   `json:"alg"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if json.Unmarshal(headerBytes, &header) != nil || header.Alg != "RS256" || len(header.Crit) > 0 {
		return c, ErrUnauthenticated
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return c, ErrUnauthenticated
	}
	match, multiple := audience(c.Audience, m.cfg.OIDC.ClientID)
	now := time.Now().Unix()
	if c.Issuer != m.cfg.OIDC.Issuer || c.Subject == "" || len(c.Subject) > 512 || !match || c.Expires <= now || c.Issued <= 0 || c.Issued > now+30 || c.NotBefore > now+30 {
		return c, ErrUnauthenticated
	}
	if (multiple && c.AuthorizedParty != m.cfg.OIDC.ClientID) || (c.AuthorizedParty != "" && c.AuthorizedParty != m.cfg.OIDC.ClientID) {
		return c, ErrUnauthenticated
	}
	if nonce != "" && c.Nonce != nonce {
		return c, ErrUnauthenticated
	}
	keys, err := m.loadJWKS(ctx, d, false)
	if err != nil {
		return c, err
	}
	key := selectJWK(keys, header.Kid)
	if key == nil {
		refreshed, err := m.loadJWKS(ctx, d, true)
		if err != nil {
			return c, err
		}
		key = selectJWK(refreshed, header.Kid)
	}
	if key == nil {
		return c, ErrUnauthenticated
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return c, ErrUnauthenticated
	}
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], signature) != nil {
		return c, ErrUnauthenticated
	}
	return c, nil
}

func (m *Manager) introspect(ctx context.Context, d *discovery, access, subject string) error {
	var result struct {
		Active   bool   `json:"active"`
		Subject  string `json:"sub"`
		ClientID string `json:"client_id"`
		Expires  int64  `json:"exp"`
	}
	if err := m.requestJSON(ctx, http.MethodPost, d.IntrospectionEndpoint, url.Values{"token": {access}, "token_type_hint": {"access_token"}}, "", &result); err != nil {
		return err
	}
	if !result.Active || result.Subject != subject || result.ClientID != m.cfg.OIDC.ClientID || result.Expires <= time.Now().Unix() {
		return ErrUnauthenticated
	}
	return nil
}

func IsUnavailable(err error) bool { return errors.Is(err, ErrUnavailable) }
