package notify

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/notification"
)

type senderFunc func(context.Context, Message) error

func (f senderFunc) Send(ctx context.Context, m Message) error { return f(ctx, m) }

func TestDeliveryFailureDoesNotBlockComment(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Notify = config.Notify{Enabled: true, OwnerEmail: "owner@example.test", FromEmail: "from@example.test", SMTPHost: "localhost", SMTPPort: 465, SMTPTLS: "tls"}
	worker, err := New(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Stop()
	worker.sender = senderFunc(func(context.Context, Message) error { return errors.New("private-user@example.test secret-password") })
	entry, err := db.CreateEntry(context.Background(), "owner", store.EntryInput{Slug: "post", Title: "Post", Body: "Body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(context.Background(), "owner", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	comment, err := db.AddComment(context.Background(), "reader", store.CommentInput{EntryID: entry.ID, Body: "Accepted comment"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	worked, err := worker.DeliverOne(context.Background())
	if err != nil || !worked {
		t.Fatal(worked, err)
	}
	if saved, err := db.Comment(context.Background(), comment.ID); err != nil || saved.Body != "Accepted comment" {
		t.Fatal("delivery affected saved comment", err)
	}
	var status, detail string
	var attempts int
	if err = db.DB().QueryRow("SELECT status,last_error,attempts FROM notification_outbox").Scan(&status, &detail, &attempts); err != nil || status != "pending" || detail != "smtp_delivery" || attempts != 1 {
		t.Fatalf("retry state %s %s %d %v", status, detail, attempts, err)
	}
	if strings.Contains(logs.String(), "private-user@example.test") || strings.Contains(logs.String(), "secret-password") {
		t.Fatal("delivery log leaked provider data")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestDisabledNotificationsDoNotSend(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	worker, err := New(db, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Stop()
	worker.sender = senderFunc(func(context.Context, Message) error { t.Fatal("disabled worker tried to send"); return nil })
	if worked, err := worker.DeliverOne(context.Background()); worked || err != nil {
		t.Fatal(worked, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = worker.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMissingNotificationSchemaFailsBeforeWorker(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().Exec("DROP TABLE notification_requests"); err != nil {
		t.Fatal(err)
	}
	if _, err = New(db, config.Defaults()); err == nil || !strings.Contains(err.Error(), "run init") {
		t.Fatalf("missing notification migration was accepted: %v", err)
	}
}

func externalNotificationStore(t *testing.T) (*store.Store, config.Config) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Notify = config.Notify{Enabled: true, Transport: config.TransportExternal, OwnerEmail: "owner@example.test"}
	return db, cfg
}

func queueOwnerNotification(t *testing.T, db *store.Store) {
	t.Helper()
	ctx := context.Background()
	entry, err := db.CreateEntry(ctx, "owner", store.EntryInput{Slug: "notification", Title: "Post", Body: "Body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(ctx, "owner", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddComment(ctx, "reader", store.CommentInput{EntryID: entry.ID, Body: "Queued comment"}, store.ID()); err != nil {
		t.Fatal(err)
	}
}

func TestExternalSenderWithoutSMTPConfiguration(t *testing.T) {
	db, cfg := externalNotificationStore(t)
	var received notification.Message
	worker, err := NewWithSender(db, cfg, notification.SenderOptions{Sender: senderFunc(func(ctx context.Context, message notification.Message) error {
		received = message
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 45*time.Second {
			t.Error("external delivery did not receive a bounded deadline")
		}
		return nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Stop()
	queueOwnerNotification(t, db)
	if worked, err := worker.DeliverOne(context.Background()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if received.ID == "" || received.To != cfg.Notify.OwnerEmail || !strings.Contains(received.Text, "Queued comment") {
		t.Fatalf("external sender received unexpected message: %#v", received)
	}
	var status, recipient string
	if err = db.DB().QueryRow("SELECT status,recipient FROM notification_outbox WHERE id=?", received.ID).Scan(&status, &recipient); err != nil || status != "sent" || recipient != "" {
		t.Fatalf("accepted delivery state %q %q: %v", status, recipient, err)
	}
}

func TestExternalSenderFailureClassificationAndPrivacy(t *testing.T) {
	for _, test := range []struct {
		name, code, status string
		err                error
	}{
		{name: "retryable", err: &notification.DeliveryError{Code: notification.CodeUnavailable}, code: notification.CodeUnavailable, status: "pending"},
		{name: "permanent", err: &notification.DeliveryError{Code: notification.CodeRecipient, Permanent: true}, code: notification.CodeRecipient, status: "failed"},
		{name: "unknown code", err: &notification.DeliveryError{Code: "private-provider secret@example.test", Permanent: true}, code: notification.CodeFailed, status: "failed"},
		{name: "untyped error", err: errors.New("private-provider secret@example.test"), code: notification.CodeFailed, status: "pending"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previousLogger) })
			db, cfg := externalNotificationStore(t)
			worker, err := NewWithSender(db, cfg, notification.SenderOptions{Sender: senderFunc(func(context.Context, notification.Message) error { return test.err })})
			if err != nil {
				t.Fatal(err)
			}
			defer worker.Stop()
			queueOwnerNotification(t, db)
			if worked, err := worker.DeliverOne(context.Background()); !worked || err != nil {
				t.Fatal(worked, err)
			}
			var status, code string
			var lease int64
			if err = db.DB().QueryRow("SELECT status,last_error,lease_until FROM notification_outbox").Scan(&status, &code, &lease); err != nil || status != test.status || code != test.code || lease != 0 {
				t.Fatalf("delivery state %q %q %d: %v", status, code, lease, err)
			}
			if strings.Contains(logs.String(), "private-provider") || strings.Contains(logs.String(), "secret@example.test") {
				t.Fatal("external sender details leaked to logs")
			}
		})
	}
}

func TestExternalSenderConfigurationFailsBeforeEnablingQueue(t *testing.T) {
	for _, test := range []struct {
		name    string
		options notification.SenderOptions
	}{
		{name: "missing sender"},
		{name: "negative timeout", options: notification.SenderOptions{Sender: senderFunc(func(context.Context, Message) error { return nil }), Timeout: -time.Second}},
		{name: "timeout exceeds lease budget", options: notification.SenderOptions{Sender: senderFunc(func(context.Context, Message) error { return nil }), Timeout: time.Minute}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, cfg := externalNotificationStore(t)
			if _, err := NewWithSender(db, cfg, test.options); err == nil {
				t.Fatal("invalid external sender configuration accepted")
			}
			var enabled bool
			if err := db.DB().QueryRow("SELECT enabled FROM notification_runtime WHERE id=1").Scan(&enabled); err != nil || enabled {
				t.Fatalf("invalid sender enabled queue: %v %v", enabled, err)
			}
		})
	}
}

func TestWorkerCancellationStopsExternalDeliveryAndReleasesLease(t *testing.T) {
	for _, mode := range []string{"stop direct delivery", "stop run", "cancel run context", "delivery timeout"} {
		t.Run(mode, func(t *testing.T) {
			db, cfg := externalNotificationStore(t)
			started := make(chan struct{})
			options := notification.SenderOptions{Sender: senderFunc(func(ctx context.Context, _ Message) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			})}
			if mode == "delivery timeout" {
				options.Timeout = 20 * time.Millisecond
			}
			worker, err := NewWithSender(db, cfg, options)
			if err != nil {
				t.Fatal(err)
			}
			defer worker.Stop()
			queueOwnerNotification(t, db)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if mode == "stop direct delivery" || mode == "delivery timeout" {
					_, err := worker.DeliverOne(ctx)
					done <- err
					return
				}
				done <- worker.Run(ctx)
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("external delivery did not start")
			}
			if mode == "cancel run context" {
				cancel()
			} else if mode != "delivery timeout" {
				worker.Stop()
			}
			select {
			case err = <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("external delivery did not stop")
			}
			var status, code string
			var lease int64
			if err = db.DB().QueryRow("SELECT status,last_error,lease_until FROM notification_outbox").Scan(&status, &code, &lease); err != nil || status != "pending" || code != notification.CodeFailed || lease != 0 {
				t.Fatalf("cancelled delivery state %q %q %d: %v", status, code, lease, err)
			}
			if mode != "delivery timeout" {
				if worked, err := worker.DeliverOne(context.Background()); worked || !errors.Is(err, context.Canceled) {
					t.Fatalf("stopped worker remained usable: %v %v", worked, err)
				}
			}
		})
	}
}

func TestMultiWorkerConcurrentClaimDeliversOnce(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.SingleNode = false
	cfg.Notify = config.Notify{Enabled: true, Transport: config.TransportExternal, OwnerEmail: "owner@example.test", RatePerMinute: 30}

	var delivered sync.Map
	var totalSent atomic.Int64
	sender := senderFunc(func(_ context.Context, m Message) error {
		if _, dup := delivered.LoadOrStore(m.ID, true); dup {
			t.Errorf("duplicate delivery for job %s", m.ID)
		}
		totalSent.Add(1)
		return nil
	})

	workers := make([]*Worker, 4)
	for i := range workers {
		w, err := NewWithSender(db, cfg, notification.SenderOptions{Sender: sender})
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		workers[i] = w
	}

	const jobs = 8
	for i := range jobs {
		memberID := "member-" + string(rune('a'+i))
		email := memberID + "@example.test"
		if _, err := db.SetNotificationPreferences(context.Background(), memberID, email, true, store.ID(), true); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(worker *Worker) {
			defer wg.Done()
			for {
				worked, err := worker.DeliverOne(context.Background())
				if err != nil {
					t.Errorf("DeliverOne error: %v", err)
					return
				}
				if !worked {
					return
				}
			}
		}(w)
	}
	wg.Wait()

	if got := totalSent.Load(); got != jobs {
		t.Fatalf("expected %d total deliveries across 4 workers, got %d", jobs, got)
	}

	for range 32 {
		d := randomDuration(5*time.Second, 25*time.Second)
		if d < 5*time.Second || d > 25*time.Second {
			t.Fatalf("randomDuration out of bounds: %v", d)
		}
	}
}
