package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublicSearchModeDefaultsAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.yaml")
	for _, mode := range []string{"", "client", "server", "remote"} {
		input := "title: Existing site\n"
		if mode != "" {
			input += "search_mode: " + mode + "\n"
		}
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path, "")
		if mode == "remote" {
			if err == nil {
				t.Fatal("unknown public search mode accepted")
			}
			continue
		}
		want := mode
		if want == "" {
			want = "client"
		}
		if err != nil || cfg.SearchMode != want {
			t.Fatalf("mode %q: got %q, %v", mode, cfg.SearchMode, err)
		}
	}
}
