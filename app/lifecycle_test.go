package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/notify"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/notification"
)

type lifecycleNotifications struct{}

func (lifecycleNotifications) NotificationsReady(context.Context) error { return nil }
func (lifecycleNotifications) ConfigureNotifications(context.Context, bool, string) error {
	return nil
}
func (lifecycleNotifications) CleanNotifications(context.Context) error { return nil }
func (lifecycleNotifications) ClaimNotification(context.Context, int, int) (*store.NotificationJob, error) {
	return nil, nil
}
func (lifecycleNotifications) FinishNotification(context.Context, store.NotificationJob, string, bool, int) error {
	return nil
}

func lifecycleRuntime(t *testing.T, handler http.Handler) *Runtime {
	t.Helper()
	worker, err := notify.NewWithSender(lifecycleNotifications{}, Defaults(), notification.SenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{handler: handler, worker: worker}
	t.Cleanup(func() { _ = runtime.Close() })
	return runtime
}

type failedAcceptListener struct {
	net.Listener
	accepted atomic.Bool
	fail     chan struct{}
	failed   chan struct{}
	closed   chan struct{}
	once     sync.Once
	err      error
}

func (l *failedAcceptListener) Accept() (net.Conn, error) {
	if l.accepted.Load() {
		select {
		case <-l.fail:
			close(l.failed)
			return nil, l.err
		case <-l.closed:
			return nil, net.ErrClosed
		}
	}
	connection, err := l.Listener.Accept()
	if err == nil {
		l.accepted.Store(true)
	}
	return connection, err
}

func (l *failedAcceptListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

func lifecycleRequest(t *testing.T, address string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	go func() {
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		response, err := client.Get("http://" + address + "/")
		if err == nil {
			_, err = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				err = errors.New("request did not complete successfully")
			}
		}
		done <- err
	}()
	return done
}

func awaitLifecycle(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal(description)
	}
}

func TestListenerFailureDrainsActiveRequests(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("listener failed")
	failed := &failedAcceptListener{Listener: listener, fail: make(chan struct{}), failed: make(chan struct{}), closed: make(chan struct{}), err: failure}
	t.Cleanup(func() { _ = failed.Close() })
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	runtime := lifecycleRuntime(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	done := make(chan error, 1)
	go func() { done <- runtime.ServeListener(t.Context(), failed) }()
	requestDone := lifecycleRequest(t, listener.Addr().String())
	awaitLifecycle(t, entered, "request did not enter handler")
	close(failed.fail)
	awaitLifecycle(t, failed.failed, "listener did not report failure")
	select {
	case err := <-done:
		t.Fatalf("listener failure released providers while a handler was active: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	unblock()
	select {
	case err := <-done:
		if !errors.Is(err, failure) {
			t.Fatalf("listener error lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not finish draining")
	}
	if err := <-requestDone; err != nil {
		t.Fatalf("active request was abandoned: %v", err)
	}
}

func TestForcedShutdownWaitsForProviderUsers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	runtime := lifecycleRuntime(t, http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(entered)
		<-request.Context().Done()
		close(canceled)
		<-release
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runtime.serveListener(ctx, listener, 25*time.Millisecond) }()
	requestDone := lifecycleRequest(t, listener.Addr().String())
	awaitLifecycle(t, entered, "request did not enter handler")
	cancel()
	awaitLifecycle(t, canceled, "forced shutdown did not cancel the request")
	select {
	case err := <-done:
		t.Fatalf("forced shutdown released providers before their handler stopped: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown deadline lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not finish after the handler stopped")
	}
	<-requestDone // Closing the connection is expected on the forced path.
}
