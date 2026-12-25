package database

import (
	"strings"
	"testing"
)

func TestMySQLIndexedWidthsBoundIndexedColumns(t *testing.T) {
	cases := []struct {
		table string
		cols  []string
	}{
		{"entries", []string{"published_revision_id", "working_revision_id", "status", "kind", "updated_at", "author_id"}},
		{"media", []string{"created_at"}},
		{"emotes", []string{"status"}},
	}
	for _, tc := range cases {
		for _, col := range tc.cols {
			lexed, err := lexSQL(col + " TEXT NOT NULL")
			if err != nil {
				t.Fatalf("%s.%s lexSQL error: %v", tc.table, col, err)
			}
			got, _, err := mysqlColumn(tc.table, compact(lexed))
			if err != nil {
				t.Fatalf("%s.%s mysqlColumn error: %v", tc.table, col, err)
			}
			if !strings.Contains(got, "VARCHAR(") || strings.Contains(got, "LONGTEXT") {
				t.Fatalf("%s.%s translated to %q; expected bounded VARCHAR", tc.table, col, got)
			}
		}
	}
}
