package web

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
			if data, _ := c.get(context.Background(), hash); len(data) == 0 {
				t.Error("avatar missing")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("duplicate upstream requests: %d", calls.Load())
	}
	data, _ := c.get(context.Background(), hash)
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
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

func TestAvatarProxyQueuesAPageOfAvatars(t *testing.T) {
	c := newAvatarCache()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewNRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	var running, peak atomic.Int32
	c.client.Transport = avatarRoundTrip(func(*http.Request) (*http.Response, error) {
		now := running.Add(1)
		defer running.Add(-1)
		for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw.Bytes()))}, nil
	})
	var wg sync.WaitGroup
	for index := range 24 {
		wg.Go(func() {
			if data, ok := c.get(t.Context(), fmt.Sprintf("%064x", index)); !ok || len(data) == 0 {
				t.Errorf("avatar %d missing", index)
			}
		})
	}
	wg.Wait()
	if peak.Load() > 4 {
		t.Fatalf("upstream concurrency = %d", peak.Load())
	}
}

func TestAvatarFailureIsNotKept(t *testing.T) {
	s, db, _ := fixture(t)
	if err := db.SyncVerifiedEmail(t.Context(), "reader", "avatar-fail@example.test"); err != nil {
		t.Fatal(err)
	}
	prefs, err := db.AvatarPreferences(t.Context(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	path := s.avatars.localURL(prefs.AvatarURL)
	hash := s.avatars.lookupHash(strings.TrimPrefix(path, "/avatars/"))
	for name, reply := range map[string]avatarRoundTrip{
		"unreachable": func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF },
		"overloaded": func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		},
		"panic": func(*http.Request) (*http.Response, error) { panic("bad image") },
	} {
		s.avatars.client.Transport = reply
		got := request(s, "GET", path, "")
		if got.Code != http.StatusServiceUnavailable || got.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q", name, got.Code, got.Header().Get("Cache-Control"))
		}
		s.avatars.mu.Lock()
		if left := time.Until(s.avatars.items[hash].expires); left > avatarFailureTTL {
			t.Errorf("%s: failure kept for %v", name, left)
		}
		delete(s.avatars.items, hash)
		s.avatars.failures = 0
		s.avatars.mu.Unlock()
	}

	// A visitor who leaves early does not decide the answer for the next one.
	started, release := make(chan struct{}), make(chan struct{})
	s.avatars.client.Transport = avatarRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return &http.Response{StatusCode: 404, Body: http.NoBody}, r.Context().Err()
	})
	ctx, leave := context.WithCancel(t.Context())
	left := make(chan bool)
	go func() { _, ok := s.avatars.get(ctx, hash); left <- ok }()
	<-started
	leave()
	if <-left {
		t.Error("a cancelled request got an answer")
	}
	close(release)
	if data, ok := s.avatars.get(t.Context(), hash); !ok || len(data) != 0 {
		t.Error("the avatar lookup stopped with the first visitor")
	}
}

func TestAvatarProxyStopsAskingDuringAnOutage(t *testing.T) {
	c := newAvatarCache()
	old := fmt.Sprintf("%064x", 1)
	c.items[old] = cachedAvatar{data: []byte("old"), expires: time.Now().Add(-time.Minute)}
	var calls atomic.Int32
	c.client.Transport = avatarRoundTrip(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, io.ErrUnexpectedEOF
	})
	if data, ok := c.get(t.Context(), old); !ok || string(data) != "old" {
		t.Error("an avatar already here was lost to a failed refresh")
	}
	for index := range 20 {
		if _, ok := c.get(t.Context(), fmt.Sprintf("%064x", index+2)); ok {
			t.Error("an answer without a source")
		}
	}
	c.items[old] = cachedAvatar{data: []byte("old"), expires: time.Now().Add(-time.Minute)}
	if data, ok := c.get(t.Context(), old); !ok || string(data) != "old" {
		t.Error("an avatar already here was withheld during the outage")
	}
	if calls.Load() != avatarOutage {
		t.Errorf("asked %d times during the outage", calls.Load())
	}
	c.retryAt = time.Now()
	c.client.Transport = avatarRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
	})
	if _, ok := c.get(t.Context(), fmt.Sprintf("%064x", 99)); !ok || c.failures != 0 {
		t.Error("did not recover after the outage")
	}
}
