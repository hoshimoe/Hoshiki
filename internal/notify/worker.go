package notify

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"log/slog"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/notification"
)

type Store interface {
	NotificationsReady(context.Context) error
	ConfigureNotifications(context.Context, bool, string) error
	CleanNotifications(context.Context) error
	ClaimNotification(context.Context, int, int) (*store.NotificationJob, error)
	FinishNotification(context.Context, store.NotificationJob, string, bool, int) error
}

type Worker struct {
	db      Store
	cfg     config.Config
	sender  Sender
	timeout time.Duration
	ctx     context.Context
	cancel  context.CancelFunc
}

func New(db Store, cfg config.Config) (*Worker, error) {
	return NewWithSender(db, cfg, notification.SenderOptions{})
}

func NewWithSender(db Store, cfg config.Config, options notification.SenderOptions) (*Worker, error) {
	return NewWithSenderContext(context.Background(), db, cfg, options)
}

func NewWithSenderContext(startup context.Context, db Store, cfg config.Config, options notification.SenderOptions) (*Worker, error) {
	if err := cfg.Notify.Validate(cfg.Secrets); err != nil {
		return nil, err
	}
	if options.Timeout < 0 || options.Timeout > 45*time.Second {
		return nil, errors.New("notification delivery timeout must be between zero and 45 seconds")
	}
	external := cfg.Notify.Transport == config.TransportExternal
	if external && cfg.Notify.Enabled && options.Sender == nil {
		return nil, errors.New("external notification transport requires a sender")
	}
	if !external && options.Sender != nil {
		return nil, errors.New("notification sender requires external transport")
	}
	if err := db.NotificationsReady(startup); err != nil {
		return nil, err
	}
	if err := db.ConfigureNotifications(startup, cfg.Notify.Enabled, cfg.Notify.OwnerEmail); err != nil {
		return nil, err
	}
	var sender Sender = &SMTPSender{Config: cfg}
	timeout := 25 * time.Second
	if external {
		sender = options.Sender
		timeout = 45 * time.Second
	}
	if options.Timeout > 0 {
		timeout = options.Timeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{db: db, cfg: cfg, sender: sender, timeout: timeout, ctx: ctx, cancel: cancel}, nil
}

func (w *Worker) Stop() { w.cancel() }

func (w *Worker) Run(ctx context.Context) error {
	defer w.cancel()
	if ctx.Err() != nil {
		return nil
	}
	stop := context.AfterFunc(ctx, w.cancel)
	defer stop()
	interval := 5 * time.Second
	if !w.cfg.Notify.Enabled {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastCleanup time.Time
	cleanupInterval := time.Minute
	if !w.cfg.SingleNode {
		// Stagger initial cleanup and cycle interval across multi-endpoint
		// instances so peer nodes do not contend on CleanNotifications at once.
		stagger := randomDuration(5*time.Second, 25*time.Second)
		cleanupInterval = time.Minute + randomDuration(0, 15*time.Second)
		lastCleanup = time.Now().Add(-cleanupInterval + stagger)
	}
	for {
		if w.ctx.Err() != nil {
			return nil
		}
		if lastCleanup.IsZero() || time.Since(lastCleanup) >= cleanupInterval {
			if err := w.db.CleanNotifications(w.ctx); err != nil && w.ctx.Err() == nil {
				slog.Error("notification cleanup failed", "code", "notification_storage")
			}
			lastCleanup = time.Now()
			if !w.cfg.SingleNode {
				cleanupInterval = time.Minute + randomDuration(0, 15*time.Second)
			}
		}
		for range 10 {
			worked, err := w.DeliverOne(w.ctx)
			if err != nil {
				if w.ctx.Err() != nil {
					return nil
				}
				slog.Error("notification worker failed", "code", "notification_storage")
				break
			}
			if !worked {
				break
			}
		}
		select {
		case <-w.ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *Worker) DeliverOne(ctx context.Context) (bool, error) {
	if !w.cfg.Notify.Enabled {
		return false, nil
	}
	ctx, cancelWork := context.WithCancel(ctx)
	stop := context.AfterFunc(w.ctx, cancelWork)
	defer stop()
	defer cancelWork()
	if w.ctx.Err() != nil {
		cancelWork()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	job, err := w.db.ClaimNotification(ctx, w.cfg.Notify.Rate(), w.cfg.Notify.Attempts())
	if err != nil || job == nil {
		return false, err
	}
	deliveryCtx, cancel := context.WithTimeout(ctx, w.timeout)
	err = w.sender.Send(deliveryCtx, messageFor(w.cfg, *job))
	cancel()
	code, permanent := "", false
	if err != nil {
		code = "smtp_delivery"
		if w.cfg.Notify.Transport == config.TransportExternal {
			code = notification.CodeFailed
		}
		var failure *DeliveryError
		if errors.As(err, &failure) && failure != nil {
			permanent = failure.Permanent
			switch failure.Code {
			case notification.CodeConfiguration, notification.CodeMessageInvalid,
				notification.CodeConnect, notification.CodeProtocol, notification.CodeAuthentication,
				notification.CodeRecipient, notification.CodeUnavailable, notification.CodeFailed:
				code = failure.Code
			case "smtp_configuration", "smtp_connect", "smtp_protocol", "smtp_tls_required",
				"smtp_tls", "smtp_auth", "smtp_envelope", "smtp_recipient", "smtp_data", "smtp_delivery":
				if w.cfg.Notify.Transport != config.TransportExternal {
					code = failure.Code
				}
			}
		}
		slog.Warn("notification delivery deferred", "code", code, "attempt", job.Attempts)
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	if err = w.db.FinishNotification(finishCtx, *job, code, permanent, w.cfg.Notify.Attempts()); err != nil {
		return true, err
	}
	return true, nil
}

func randomDuration(minDelay, maxDelay time.Duration) time.Duration {
	if maxDelay <= minDelay {
		return minDelay
	}
	span := uint64(maxDelay - minDelay)
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return minDelay
	}
	return minDelay + time.Duration(binary.LittleEndian.Uint64(b[:])%(span+1))
}
