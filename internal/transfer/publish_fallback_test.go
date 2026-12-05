//go:build !windows

package transfer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The fallback must keep the contract of the atomic renames: never replace an
// existing destination, and keep the stage when it refuses.
func TestRenameIfAbsentRefusesExistingDestinations(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	emptyDirectory := filepath.Join(root, "empty")
	if err := os.Mkdir(emptyDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, destination := range []string{emptyDirectory, file} {
		if err := renameIfAbsent(stage, destination); !errors.Is(err, os.ErrExist) {
			t.Fatalf("replaced %s: %v", filepath.Base(destination), err)
		}
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatal("existing file changed", err)
	}
	published := filepath.Join(root, "published")
	if err := renameIfAbsent(stage, published); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(published, "manifest.json")); err != nil {
		t.Fatal("stage contents not published", err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stage left behind after publishing", err)
	}
}
