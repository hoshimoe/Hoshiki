package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/image/draw"
)

var avatarHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type cachedAvatar struct {
	data             []byte
	expires, touched time.Time
}
type avatarCache struct {
	mu      sync.Mutex
	items   map[string]cachedAvatar
	flights map[string]chan struct{}
	client  *http.Client
	limit   chan struct{}
}

func newAvatarCache() *avatarCache {
	return &avatarCache{items: map[string]cachedAvatar{}, flights: map[string]chan struct{}{}, limit: make(chan struct{}, 4), client: &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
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

func localizeCommentAvatars(comments []store.Comment) {
	for index := range comments {
		comments[index].AvatarURL = localAvatarURL(comments[index].AvatarURL)
	}
}

func (s *Server) avatarProxy(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !avatarHashPattern.MatchString(hash) {
		http.NotFound(w, r)
		return
	}
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil || !policy.GravatarEnabled {
		http.NotFound(w, r)
		return
	}
	data := s.avatars.get(r.Context(), hash)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(data)
}

func (c *avatarCache) get(ctx context.Context, hash string) []byte {
	c.mu.Lock()
	if item, ok := c.items[hash]; ok && time.Now().Before(item.expires) {
		item.touched = time.Now()
		c.items[hash] = item
		c.mu.Unlock()
		return item.data
	}
	if wait, ok := c.flights[hash]; ok {
		c.mu.Unlock()
		select {
		case <-wait:
			return c.get(ctx, hash)
		case <-ctx.Done():
			return nil
		}
	}
	select {
	case c.limit <- struct{}{}:
	default:
		c.mu.Unlock()
		return nil
	}
	wait := make(chan struct{})
	c.flights[hash] = wait
	c.mu.Unlock()
	defer func() { <-c.limit; c.mu.Lock(); delete(c.flights, hash); close(wait); c.mu.Unlock() }()
	data := c.fetch(ctx, hash)
	ttl := time.Hour
	if len(data) > 0 {
		ttl = 24 * time.Hour
	}
	c.mu.Lock()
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
	c.items[hash] = cachedAvatar{data: data, expires: time.Now().Add(ttl), touched: time.Now()}
	c.mu.Unlock()
	return data
}

func (c *avatarCache) fetch(ctx context.Context, hash string) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.gravatar.com/avatar/"+hash+"?s=80&d=404", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif")
	response, err := c.client.Do(req)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (256<<10)+1))
	if err != nil || len(raw) > 256<<10 {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 512 || config.Height > 512 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	thumbnail := image.NewNRGBA(image.Rect(0, 0, 80, 80))
	draw.CatmullRom.Scale(thumbnail, thumbnail.Bounds(), img, img.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if png.Encode(&out, thumbnail) != nil || out.Len() > 32<<10 {
		return nil
	}
	return out.Bytes()
}
