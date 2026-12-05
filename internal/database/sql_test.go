package database

import "testing"

func TestSQLCompilationPreservesLiteralsCommentsAndDollarQuotes(t *testing.T) {
	input := "SELECT key, '? key', 'escaped '' ? key', \"? key\", $$? key$$, $body$?; key$body$, ? /* ? key */ -- ? key\n FROM settings WHERE key=? AND value<>''"
	want := "SELECT \"key\", '? key', 'escaped '' ? key', \"? key\", $$? key$$, $body$?; key$body$, $1 /* ? key */ -- ? key\n FROM settings WHERE \"key\"=$2 AND value<>''"
	got, err := compileSQL(input, "postgres")
	if err != nil || got != want {
		t.Fatalf("compiled SQL: %q; %v", got, err)
	}
}

func TestSQLStatementSplittingPreservesEmbeddedSemicolons(t *testing.T) {
	statements, err := splitSQL("SELECT ';'; SELECT 'it''s;valid' /* ; */; SELECT $body$;$body$;")
	if err != nil || len(statements) != 3 {
		t.Fatalf("split %#v: %v", statements, err)
	}
	for _, query := range []string{"SELECT 'unfinished", "SELECT /* unfinished", "SELECT $tag$unfinished"} {
		if _, err = lexSQL(query); err == nil {
			t.Fatalf("accepted malformed SQL %q", query)
		}
	}
}
