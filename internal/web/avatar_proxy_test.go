package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type avatarRoundTrip func(*http.Request) (*http.Response, error)

func (f avatarRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAvatarProxyCacheAndFixedOrigin(t *testing.T) {
	c := newAvatarCache()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewNRGBA(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	c.client.Transport = avatarRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host != "www.gravatar.com" || r.URL.Scheme != "https" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("avatar source or credentials escaped boundary")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw.Bytes()))}, nil
	})
	hash := strings.Repeat("a", 64)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if len(c.get(context.Background(), hash)) == 0 {
				t.Error("avatar missing")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("duplicate upstream requests: %d", calls.Load())
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(c.get(context.Background(), hash)))
	if err != nil || config.Width != 80 || config.Height != 80 {
		t.Fatal("avatar not bounded", config, err)
	}
	if value := localAvatarURL("https://www.gravatar.com/avatar/" + hash + "?s=80"); value != "/avatars/"+hash {
		t.Fatal(value)
	}
}

func TestAvatarProxyRejectsInvalidSourceAndCachesMiss(t *testing.T) {
	s, db, _ := fixture(t)
	if err := db.SyncVerifiedEmail(t.Context(), "reader", "avatar-miss@example.test"); err != nil {
		t.Fatal(err)
	}
	prefs, err := db.AvatarPreferences(t.Context(), "reader")
	if err != nil || prefs.AvatarURL == "" {
		t.Fatalf("avatar preferences = %+v, err=%v", prefs, err)
	}
	opaquePath := s.avatars.localURL(prefs.AvatarURL)
	if !strings.HasPrefix(opaquePath, "/avatars/") || strings.Contains(opaquePath, strings.TrimPrefix(prefs.AvatarURL, "https://www.gravatar.com/avatar/")) {
		t.Fatalf("expected opaque avatar token URL, got %q", opaquePath)
	}
	var calls atomic.Int32
	s.avatars.client.Transport = avatarRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"http://127.0.0.1/private"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	for _, path := range []string{"/avatars/localhost", "/avatars/" + strings.Repeat("a", 64), opaquePath, opaquePath} {
		if got := request(s, "GET", path, ""); got.Code != 404 {
			t.Fatal(path, got.Code)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("invalid/unregistered hash fetched or failed fetch not cached", calls.Load())
	}
}
