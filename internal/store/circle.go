package store

import (
	"context"

	"github.com/hoshimoe/hoshiki/modules/circle"
)

// MigrateCircleModule initializes the built-in friend RSS circle module namespace.
func (s *Store) MigrateCircleModule(ctx context.Context) error {
	return s.MigrateModule(ctx, circle.Definition(), nil)
}
