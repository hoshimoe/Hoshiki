package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHomepagePageSizeConfigCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("title: Legacy site\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, "")
	if err != nil || cfg.HomePageSize != 7 {
		t.Fatalf("old config default %d %v", cfg.HomePageSize, err)
	}
	for _, raw := range []string{"home_page_size: 0\n", "home_page_size: 31\n"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path, ""); err == nil {
			t.Fatal("invalid page size accepted")
		}
	}
}
