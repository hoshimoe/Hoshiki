package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
)

const OperatorEntryPath = "/api/v1/operator/entry"

type OperatorEnvelope struct {
	Timestamp int64          `json:"timestamp"`
	Nonce     string         `json:"nonce"`
	Operation EntryOperation `json:"operation"`
}

func operatorKeys(cfg config.Config) (map[string]cipher.AEAD, string, error) {
	if strings.TrimSpace(cfg.Secrets.TokenKey) == "" {
		return nil, "", errors.New("live operator command requires token_key in secrets; stop the service for offline execution")
	}
	version := cfg.Secrets.TokenKeyVersion
	if version == "" {
		version = "v1"
	}
	all := map[string]string{version: cfg.Secrets.TokenKey}
	for k, v := range cfg.Secrets.PreviousTokenKeys {
		all[k] = v
	}
	keys := make(map[string]cipher.AEAD, len(all))
	for ver, raw := range all {
		decoded, err := config.Key(raw)
		if err != nil {
			return nil, "", err
		}
		block, err := aes.NewCipher(decoded)
		if err != nil {
			return nil, "", err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, "", err
		}
		keys[ver] = aead
	}
	return keys, version, nil
}

// SealOperatorEnvelope encrypts an operator entry request using the site's
// shared token_key so only a local trusted caller with secrets access can invoke it.
func SealOperatorEnvelope(cfg config.Config, op EntryOperation) (string, error) {
	keys, version, err := operatorKeys(cfg)
	if err != nil {
		return "", err
	}
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", err
	}
	env := OperatorEnvelope{
		Timestamp: time.Now().Unix(),
		Nonce:     base64.RawURLEncoding.EncodeToString(nonceBytes),
		Operation: op,
	}
	plain, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	aead := keys[version]
	iv := make([]byte, aead.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := aead.Seal(iv, iv, plain, []byte("hoshiki-operator:"+version))
	return version + "." + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func openOperatorEnvelope(cfg config.Config, token string) (OperatorEnvelope, error) {
	var env OperatorEnvelope
	keys, _, err := operatorKeys(cfg)
	if err != nil {
		return env, err
	}
	version, encoded, ok := strings.Cut(token, ".")
	if !ok {
		return env, errors.New("invalid operator token")
	}
	aead := keys[version]
	if aead == nil {
		return env, errors.New("unknown operator key version")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) < aead.NonceSize() {
		return env, errors.New("invalid operator payload")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte("hoshiki-operator:"+version))
	if err != nil {
		return env, errors.New("operator authentication failed")
	}
	if err := json.Unmarshal(plain, &env); err != nil {
		return env, errors.New("invalid operator request")
	}
	return env, nil
}

func operatorEndpoint(cfg config.Config) (targetURL, hostHeader string, err error) {
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return "", "", fmt.Errorf("invalid listen address %q: %w", cfg.Listen, err)
	}
	connectHost := host
	if connectHost == "" || connectHost == "0.0.0.0" {
		connectHost = "127.0.0.1"
	} else if connectHost == "::" {
		connectHost = "::1"
	}
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Host == "" {
		return "", "", errors.New("invalid public_url")
	}
	return "http://" + net.JoinHostPort(connectHost, port) + OperatorEntryPath, u.Host, nil
}

// CallLiveEntry sends a sealed entry command to a running local Hoshiki server
// over loopback so CLI publishing works with zero downtime and updates caches.
func CallLiveEntry(ctx context.Context, cfg config.Config, op EntryOperation) (json.RawMessage, error) {
	if err := op.ValidateOperator(); err != nil {
		return nil, err
	}
	endpoint, hostHeader, err := operatorEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	token, err := SealOperatorEnvelope(cfg, op)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(struct {
		Envelope string `json:"envelope"`
	}{Envelope: token})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = hostHeader
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("live server unreachable at %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &apiErr) == nil && (apiErr.Message != "" || apiErr.Code != "") {
			return nil, fmt.Errorf("live server rejected entry operation (%d %s): %s", resp.StatusCode, apiErr.Code, apiErr.Message)
		}
		return nil, fmt.Errorf("live server rejected entry operation (%d)", resp.StatusCode)
	}
	return json.RawMessage(raw), nil
}

type operatorNonceCache struct {
	mu   sync.Mutex
	seen map[string]int64
}

func (c *operatorNonceCache) accept(nonce string, now int64) bool {
	if len(nonce) < 16 || len(nonce) > 128 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string]int64{}
	}
	for k, exp := range c.seen {
		if exp <= now {
			delete(c.seen, k)
		}
	}
	if _, exists := c.seen[nonce]; exists {
		return false
	}
	c.seen[nonce] = now + 180
	return true
}

func isLoopbackRemoteAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) operatorEntry(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemoteAddr(r.RemoteAddr) {
		s.fail(w, r, http.StatusForbidden, "forbidden")
		return
	}
	if s.publicOnly {
		s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	var payload struct {
		Envelope string `json:"envelope"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.fail(w, r, http.StatusRequestEntityTooLarge, "upload_too_large")
			return
		}
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	if strings.TrimSpace(payload.Envelope) == "" {
		s.fail(w, r, http.StatusUnauthorized, "unauthorized")
		return
	}
	env, err := openOperatorEnvelope(s.cfg, payload.Envelope)
	if err != nil {
		s.fail(w, r, http.StatusUnauthorized, "unauthorized")
		return
	}
	now := time.Now().Unix()
	if env.Timestamp < now-60 || env.Timestamp > now+60 {
		s.fail(w, r, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !s.operatorNonces.accept(env.Nonce, now) {
		s.fail(w, r, http.StatusConflict, "replay_detected")
		return
	}
	var result any
	op := env.Operation
	if op.Mode == "upsert" || op.Mode == "publish" || op.Mode == "withdraw" || op.Mode == "trash" || op.Mode == "restore" {
		if s.clientSearch() {
			s.search.mu.Lock()
			result, err = RunEntry(r.Context(), s.cfg, s.db, s.blobs, op)
			if rebuildErr := s.rebuildPublicSearchLocked(r.Context()); rebuildErr != nil {
				// Keep authoritative entry outcome.
			}
			s.search.mu.Unlock()
		} else {
			result, err = RunEntry(r.Context(), s.cfg, s.db, s.blobs, op)
		}
	} else {
		result, err = RunEntry(r.Context(), s.cfg, s.db, s.blobs, op)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}
