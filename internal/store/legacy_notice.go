package store

import "context"

func (s *Store) LegacyNotice(ctx context.Context) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='legacy_notice'").Scan(&value)
	return value, notFound(err)
}
