package app_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/storage"
)

var errStartupTestReleased = errors.New("startup fixture released for cleanup")

type serveStartupRepository struct {
	storage.Repository
	stage       string
	entered     chan context.Context
	fallback    chan struct{}
	active      atomic.Int32
	readyCalls  atomic.Int32
	notifyCalls atomic.Int32
	configCalls atomic.Int32
	closeCalls  atomic.Int32
}

func (r *serveStartupRepository) block(ctx context.Context) error {
	r.active.Add(1)
	defer r.active.Add(-1)
	r.entered <- ctx
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.fallback:
		return errStartupTestReleased
	}
}

func (r *serveStartupRepository) Ready(ctx context.Context) error {
	r.readyCalls.Add(1)
	if r.stage == "repository-ready" {
		return r.block(ctx)
	}
	return nil
}

func (r *serveStartupRepository) NotificationsReady(ctx context.Context) error {
	r.notifyCalls.Add(1)
	if r.stage == "notification-ready" {
		return r.block(ctx)
	}
	if r.stage == "already-canceled" {
		// Even an unfixed Serve must stop before it can open a listener.
		return errStartupTestReleased
	}
	return nil
}

func (r *serveStartupRepository) ConfigureNotifications(ctx context.Context, _ bool, _ string) error {
	r.configCalls.Add(1)
	if r.stage == "notification-configure" {
		return r.block(ctx)
	}
	return errors.New("initialization continued after the canceled startup stage")
}

func (r *serveStartupRepository) Close() error {
	r.closeCalls.Add(1)
	if r.active.Load() != 0 {
		return errors.New("provider closed while startup was still using it")
	}
	return nil
}

func TestServeStartupUsesCallerCancellationBeforeProviderRelease(t *testing.T) {
	for _, stage := range []string{"repository-ready", "notification-ready", "notification-configure"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			repository := &serveStartupRepository{stage: stage, entered: make(chan context.Context, 1), fallback: make(chan struct{})}
			components := app.Components{Store: repository, Close: repository.Close}
			done := make(chan error, 1)
			returned := make(chan struct{})
			var unblock sync.Once
			// The fallback always returns an error, including on the old code, so
			// this regression never starts a listener or leaves a goroutine behind.
			t.Cleanup(func() {
				unblock.Do(func() { close(repository.fallback) })
				select {
				case <-returned:
				case <-time.After(5 * time.Second):
					t.Error("startup fixture did not exit")
					return
				}
				if repository.closeCalls.Load() == 0 {
					if err := components.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			go func() {
				defer close(returned)
				cfg := app.Defaults()
				cfg.SearchMode = "server" // Only the selected provider startup stage is under test.
				done <- app.Serve(ctx, cfg, components, "test")
			}()
			var startupContext context.Context
			select {
			case startupContext = <-repository.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("startup did not reach the selected provider operation")
			}

			cancel()
			// Cancellation closes Done synchronously. No sleep or scheduling race
			// is needed to prove that Serve supplied the caller's context.
			if !errors.Is(startupContext.Err(), context.Canceled) {
				t.Fatalf("Serve discarded caller cancellation at %s: %v", stage, startupContext.Err())
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("startup cancellation was lost: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Serve did not return after startup cancellation")
			}
			if repository.active.Load() != 0 || repository.closeCalls.Load() != 0 {
				t.Fatalf("provider ownership returned incorrectly: active=%d closes=%d", repository.active.Load(), repository.closeCalls.Load())
			}
			// RunWithOptions owns this close in the CLI. A direct Serve caller
			// retains the same responsibility and may now safely release it.
			if err := components.Close(); err != nil {
				t.Fatal(err)
			}
			if repository.closeCalls.Load() != 1 {
				t.Fatal("caller-owned provider was not closed exactly once")
			}
		})
	}
}

func TestServeAlreadyCanceledDoesNotInitializeProviders(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	repository := &serveStartupRepository{stage: "already-canceled"}
	err := app.Serve(ctx, app.Defaults(), app.Components{Store: repository, Close: repository.Close}, "test")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("already-canceled Serve returned %v", err)
	}
	if repository.readyCalls.Load() != 0 || repository.notifyCalls.Load() != 0 || repository.configCalls.Load() != 0 || repository.closeCalls.Load() != 0 {
		t.Fatalf("canceled startup touched providers: ready=%d notifications=%d configure=%d closes=%d",
			repository.readyCalls.Load(), repository.notifyCalls.Load(), repository.configCalls.Load(), repository.closeCalls.Load())
	}
}
