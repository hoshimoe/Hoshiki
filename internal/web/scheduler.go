package web

import (
	"context"
	"log/slog"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

// PublishDueScheduledEntries promotes any scheduled entries whose PublishedAt
// timestamp has arrived and refreshes the client search index when needed.
func (s *Server) PublishDueScheduledEntries(ctx context.Context) (int, error) {
	if s.publicOnly {
		return 0, nil
	}
	repo, ok := s.db.(store.ScheduledEntryRepository)
	if !ok {
		return 0, nil
	}
	if tallyRepo, ok := s.db.(store.AdminEntryTallyRepository); ok {
		if tally, err := tallyRepo.AdminEntryTally(ctx, "", ""); err == nil && tally.Scheduled == 0 {
			return 0, nil
		}
	}
	published, err := repo.PublishDueScheduledEntries(ctx, time.Now().UTC(), 20)
	if len(published) > 0 {
		if s.clientSearch() {
			if rebuildErr := s.RebuildPublicSearch(ctx); rebuildErr != nil {
				slog.Warn("rebuild public search after scheduled publish failed", "error", rebuildErr)
			}
		}
		slog.Info("published scheduled entries", "count", len(published))
	}
	return len(published), err
}

// RunEntryScheduler periodically publishes scheduled entries whose scheduled
// time has arrived. It stops cleanly when ctx or the server background context
// is cancelled.
func (s *Server) RunEntryScheduler(ctx context.Context) {
	if s.publicOnly {
		return
	}
	if _, ok := s.db.(store.ScheduledEntryRepository); !ok {
		return
	}
	startupTimer := time.NewTimer(2 * time.Second)
	select {
	case <-ctx.Done():
		startupTimer.Stop()
		return
	case <-s.circleBgCtx.Done():
		startupTimer.Stop()
		return
	case <-startupTimer.C:
	}

	runPass := func() {
		passCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if _, err := s.PublishDueScheduledEntries(passCtx); err != nil && ctx.Err() == nil {
			slog.Warn("scheduled entry publish pass failed", "error", err)
		}
	}

	runPass()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.circleBgCtx.Done():
			return
		case <-ticker.C:
			runPass()
		}
	}
}
