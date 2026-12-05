package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestUnknownCommandDoesNotCreateDatabase(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "uncreated", "site.db")
	configPath := filepath.Join(root, "site.yaml")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf("database_path: %q\n", filepath.ToSlash(dbPath))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"unknown", "--config", configPath}); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("unexpected error %v", err)
	}
	if _, err := os.Stat(filepath.Dir(dbPath)); !os.IsNotExist(err) {
		t.Fatal("unknown command created database directory")
	}
}

func TestOfflineThemeSelectionValidatesBeforeChanging(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "site.db")
	themesDir := filepath.Join(root, "themes")
	brokenDir := filepath.Join(themesDir, "broken")
	if err := os.MkdirAll(filepath.Join(brokenDir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"theme.json":  `{"id":"broken","name":"Broken","version":"1","styles":[]}`,
		"page.gohtml": `{{.MissingField}}`,
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(brokenDir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "site.yaml")
	config := fmt.Sprintf("database_path: %q\nmedia_dir: %q\nthemes_dir: %q\n", filepath.ToSlash(dbPath), filepath.ToSlash(filepath.Join(root, "media")), filepath.ToSlash(themesDir))
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"init", "--config", configPath}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"theme", "--config", configPath}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"theme", "--config", configPath, "--mode", "set", "--theme", "midnight"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"missing", "broken"} {
		if err := run([]string{"theme", "--config", configPath, "--mode", "set", "--theme", id}); err == nil {
			t.Fatalf("invalid theme %s accepted", id)
		}
	}
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	selected, err := s.Theme(context.Background())
	if err != nil || selected != "midnight" {
		t.Fatalf("failed theme replaced active selection: %q %v", selected, err)
	}
}
