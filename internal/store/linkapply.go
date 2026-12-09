package store

import (
	"context"

	"github.com/hoshimoe/hoshiki/modules/linkapply"
)

// MigrateLinkApplyModule initializes the built-in self-service friend-link
// application module namespace.
func (s *Store) MigrateLinkApplyModule(ctx context.Context) error {
	return s.MigrateModule(ctx, linkapply.Definition(), nil)
}
