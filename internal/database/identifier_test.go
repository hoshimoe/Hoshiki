package database

import (
	"strings"
	"testing"
)

// Table and column names reach SQL text through quote only. Anything outside
// a plain ASCII identifier panics instead of being quoted, so a value such as
// a closing quote can never become SQL syntax.
func TestQuoteAcceptsOnlyPlainIdentifiers(t *testing.T) {
	for value, want := range map[string][2]string{
		"settings":    {`"settings"`, "`settings`"},
		"_module_2":   {`"_module_2"`, "`_module_2`"},
		"RecordIndex": {`"RecordIndex"`, "`RecordIndex`"},
	} {
		if got := quote(value, "postgres"); got != want[0] {
			t.Errorf("postgres %q => %q", value, got)
		}
		if got := quote(value, "mysql"); got != want[1] {
			t.Errorf("mysql %q => %q", value, got)
		}
	}
	for _, bad := range []string{"", "1table", "a-b", "a b", "a;b", `a"b`, "a`b", "a.b", "a'b", "a\x00b", "表", "a\nb", strings.Repeat("x", 3) + "/*"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("quote accepted %q", bad)
				}
			}()
			quote(bad, "postgres")
		}()
		if identifier(bad) {
			t.Errorf("identifier accepted %q", bad)
		}
	}
}

func TestPlaceholderCompilationPerDialect(t *testing.T) {
	query := "SELECT ? , '?' FROM t WHERE key=? AND v=?"
	for dialect, want := range map[string]string{
		"postgres": `SELECT $1 , '?' FROM t WHERE "key"=$2 AND v=$3`,
		"mysql":    "SELECT ? , '?' FROM t WHERE `key`=? AND v=?",
		"sqlite":   `SELECT ? , '?' FROM t WHERE "key"=? AND v=?`,
	} {
		got, err := compileSQL(query, dialect)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", dialect, got, err)
		}
	}
	// A column merely starting with "key" is not the reserved word.
	if got, _ := compileSQL("SELECT keyring, key_id FROM t", "mysql"); got != "SELECT keyring, key_id FROM t" {
		t.Fatal("identifier prefix rewritten", got)
	}
	if got := compact([]token{{"SELECT", 'w'}, {" ", 's'}, {"/* c */", 'c'}, {"1", 'n'}}); len(got) != 2 || got[0].text != "SELECT" || got[1].text != "1" {
		t.Fatal("compact kept whitespace or comments", got)
	}
}
