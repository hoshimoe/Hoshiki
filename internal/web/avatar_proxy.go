package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/image/draw"
)

var avatarHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// cachedAvatar without data is an avatar that does not exist, or with failed set
// one that could not be fetched just now.
type cachedAvatar struct {
	data             []byte
	failed           bool
	expires, touched time.Time
}

// A page can show dozens of avatars at once while only four are fetched at a
// time, so the rest wait their turn. Giving up is not an answer about the
// avatar: neither the browser nor this cache may keep it for long.
const (
	avatarQueueWait  = 5 * time.Second
	avatarFailureTTL = 30 * time.Second
	// This many failures in a row mean the source is down. Asking it again for
	// every avatar would hold the visitor's connections until each one times out.
	avatarOutage = 4
)

type avatarCache struct {
	mu           sync.Mutex
	secret       []byte
	items        map[string]cachedAvatar
	tokenToHash  map[string]string
	missedTokens map[string]time.Time
	flights      map[string]chan struct{}
	client       *http.Client
	limit        chan struct{}
	failures     int
	retryAt      time.Time
}

func deriveAvatarSecret(cfg config.Config) []byte {
	if raw := strings.TrimSpace(cfg.Secrets.IPHashKey); raw != "" {
		if decoded, err := config.Key(raw); err == nil {
			sum := sha256.Sum256(append([]byte("hoshiki-avatar-v1\x00"), decoded...))
			return sum[:]
		}
	}
	if raw := strings.TrimSpace(cfg.Secrets.TokenKey); raw != "" {
		if decoded, err := config.Key(raw); err == nil {
			sum := sha256.Sum256(append([]byte("hoshiki-avatar-v1\x00"), decoded...))
			return sum[:]
		}
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

func newAvatarCache() *avatarCache {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return newAvatarCacheWithSecret(key)
}

func newAvatarCacheWithConfig(cfg config.Config) *avatarCache {
	return newAvatarCacheWithSecret(deriveAvatarSecret(cfg))
}

func newAvatarCacheWithSecret(secret []byte) *avatarCache {
	return &avatarCache{
		secret:      secret,
		items:       map[string]cachedAvatar{},
		tokenToHash: map[string]string{},
		flights:     map[string]chan struct{}{},
		limit:       make(chan struct{}, 4),
		client:      &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (c *avatarCache) tokenForHash(emailHash string) string {
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte("gravatar:"))
	mac.Write([]byte(emailHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *avatarCache) registerHash(emailHash string) string {
	token := c.tokenForHash(emailHash)
	c.mu.Lock()
	if len(c.tokenToHash) >= 4096 {
		clear(c.tokenToHash)
	}
	c.tokenToHash[token] = emailHash
	c.mu.Unlock()
	return token
}

func (c *avatarCache) lookupHash(token string) string {
	c.mu.Lock()
	hash := c.tokenToHash[token]
	c.mu.Unlock()
	return hash
}

func (c *avatarCache) localURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host != "www.gravatar.com" {
		return value
	}
	hash := strings.TrimPrefix(u.Path, "/avatar/")
	if !avatarHashPattern.MatchString(hash) {
		return ""
	}
	return "/avatars/" + c.registerHash(hash)
}

func (s *Server) localizeCommentAvatars(comments []store.Comment) {
	for index := range comments {
		comments[index].AvatarURL = s.avatars.localURL(comments[index].AvatarURL)
	}
}

func localAvatarURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host != "www.gravatar.com" {
		return value
	}
	hash := strings.TrimPrefix(u.Path, "/avatar/")
	if !avatarHashPattern.MatchString(hash) {
		return ""
	}
	return "/avatars/" + hash
}

func (s *Server) avatarProxy(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("hash")
	if !avatarHashPattern.MatchString(token) {
		http.NotFound(w, r)
		return
	}
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil || !policy.GravatarEnabled {
		http.NotFound(w, r)
		return
	}
	hash := s.avatars.lookupHash(token)
	if hash == "" {
		if !s.attemptScoped(r, "avatar-proxy", 120) {
			s.fail(w, r, http.StatusTooManyRequests, "rate_limited")
			return
		}
		now := time.Now()
		s.avatars.mu.Lock()
		missExp, isMissed := s.avatars.missedTokens[token]
		s.avatars.mu.Unlock()
		if isMissed && missExp.After(now) {
			http.NotFound(w, r)
			return
		}
		if resolver, ok := s.db.(store.AvatarTokenRepository); ok {
			resolved, err := resolver.ResolveAvatarEmailHash(r.Context(), token, func(candidate string) bool {
				return hmac.Equal([]byte(s.avatars.tokenForHash(candidate)), []byte(token))
			})
			if err != nil || !avatarHashPattern.MatchString(resolved) {
				s.avatars.mu.Lock()
				if s.avatars.missedTokens == nil {
					s.avatars.missedTokens = map[string]time.Time{}
				}
				if len(s.avatars.missedTokens) >= 4096 {
					clear(s.avatars.missedTokens)
				}
				s.avatars.missedTokens[token] = now.Add(5 * time.Minute)
				s.avatars.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			hash = resolved
			s.avatars.mu.Lock()
			if len(s.avatars.tokenToHash) >= 4096 {
				clear(s.avatars.tokenToHash)
			}
			s.avatars.tokenToHash[token] = hash
			delete(s.avatars.missedTokens, token)
			s.avatars.mu.Unlock()
		} else {
			http.NotFound(w, r)
			return
		}
	}
	data, ok := s.avatars.get(r.Context(), hash)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "avatar temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(data)
}

// get returns the avatar, or no data when there is none. ok is false when it
// could not be found out this time.
func (c *avatarCache) get(ctx context.Context, hash string) (data []byte, ok bool) {
	for {
		c.mu.Lock()
		if item, cached := c.items[hash]; cached && time.Now().Before(item.expires) {
			item.touched = time.Now()
			c.items[hash] = item
			c.mu.Unlock()
			return item.data, !item.failed
		}
		wait, running := c.flights[hash]
		if !running && c.down() {
			old := c.items[hash].data
			c.mu.Unlock()
			return old, len(old) > 0
		}
		if !running {
			wait = make(chan struct{})
			c.flights[hash] = wait
			// Others may be waiting for this avatar, so it does not stop with
			// the request that happened to ask first.
			go c.load(context.WithoutCancel(ctx), hash, wait)
		}
		c.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, false
		}
	}
}

// down reports whether to stop asking the source for now. Call it with mu held.
func (c *avatarCache) down() bool {
	return c.failures >= avatarOutage && time.Now().Before(c.retryAt)
}

func (c *avatarCache) load(ctx context.Context, hash string, done chan struct{}) {
	var data []byte
	ok, asked := false, false
	defer func() {
		// Nothing above this goroutine recovers, and it decodes images from
		// outside: a panic here would take the whole site down.
		if value := recover(); value != nil {
			slog.Error("avatar decode panicked", "panic", value)
			data, ok = nil, false
		}
		c.store(hash, data, ok, asked)
		close(done)
	}()
	timer := time.NewTimer(avatarQueueWait)
	defer timer.Stop()
	select {
	case c.limit <- struct{}{}:
		defer func() { <-c.limit }()
		c.mu.Lock()
		asked = !c.down() // it may have gone down while this one waited
		c.mu.Unlock()
		if asked {
			data, ok = c.fetch(ctx, hash)
		}
	case <-timer.C:
	}
}

func (c *avatarCache) store(hash string, data []byte, ok, asked bool) {
	ttl := avatarFailureTTL
	if ok {
		ttl = time.Hour
	}
	if len(data) > 0 {
		ttl = 24 * time.Hour
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flights, hash)
	if ok {
		c.failures = 0
	} else {
		// Waiting too long for a turn says nothing about the source.
		if asked {
			c.failures++
			c.retryAt = time.Now().Add(avatarFailureTTL)
		}
		// An outdated avatar is better than none.
		data = c.items[hash].data
	}
	if len(c.items) >= 256 {
		var oldest string
		var touched time.Time
		for key, item := range c.items {
			if oldest == "" || item.touched.Before(touched) {
				oldest, touched = key, item.touched
			}
		}
		delete(c.items, oldest)
	}
	c.items[hash] = cachedAvatar{data: data, failed: !ok && len(data) == 0, expires: time.Now().Add(ttl), touched: time.Now()}
}

func (c *avatarCache) fetch(ctx context.Context, hash string) (data []byte, ok bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.gravatar.com/avatar/"+hash+"?s=80&d=404", nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif")
	response, err := c.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
		return nil, false
	}
	if response.StatusCode != http.StatusOK {
		return nil, true
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (256<<10)+1))
	if err != nil {
		return nil, false
	}
	if len(raw) > 256<<10 {
		return nil, true
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 512 || config.Height > 512 {
		return nil, true
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, true
	}
	thumbnail := image.NewNRGBA(image.Rect(0, 0, 80, 80))
	draw.CatmullRom.Scale(thumbnail, thumbnail.Bounds(), img, img.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if png.Encode(&out, thumbnail) != nil || out.Len() > 32<<10 {
		return nil, true
	}
	return out.Bytes(), true
}
