package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidateKey(t *testing.T) {
	for _, valid := range []string{"abc123.png", "deadbeef.jpg", "file_name-1.webp"} {
		if err := ValidateKey(valid); err != nil {
			t.Fatalf("expected valid key %q, got %v", valid, err)
		}
	}
	for _, invalid := range []string{"", ".", "..", ".hidden", ".thumbnails", "a/b.png", `a\b.png`, "c:file.png", "bad\x00key", strings.Repeat("a", 256)} {
		if err := ValidateKey(invalid); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for %q, got %v", invalid, err)
		}
	}
}

func TestLocalDirLifecycleAndSafety(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "media")
	store := LocalDir(dir)

	if _, err := store.Stat(ctx, "missing.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing file, got %v", err)
	}
	if err := store.Delete(ctx, "missing.png"); err != nil {
		t.Fatalf("delete missing file should be idempotent, got %v", err)
	}

	payload := []byte("hello-media-blob")
	if err := store.Put(ctx, "item1.txt", payload); err != nil {
		t.Fatalf("put failed: %v", err)
	}
	info, err := store.Stat(ctx, "item1.txt")
	if err != nil || info.Size != int64(len(payload)) {
		t.Fatalf("stat mismatch: info=%+v err=%v", info, err)
	}
	rc, openInfo, err := store.Open(ctx, "item1.txt")
	if err != nil {
		t.Fatalf("open failed: %v", err)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		rc.Close()
		t.Fatalf("read failed: %v", err)
	}
	if _, err := rc.Seek(0, io.SeekStart); err != nil {
		rc.Close()
		t.Fatalf("seek failed: %v", err)
	}
	rc.Close()
	if !bytes.Equal(data, payload) || openInfo.Size != int64(len(payload)) {
		t.Fatalf("content mismatch: got %q", data)
	}

	// Subdirectory must not be treated as a regular media object.
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "subdir"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for directory, got %v", err)
	}

	// Symlinks must be rejected on platforms where symlink creation is permitted.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err == nil {
		if _, err := store.Stat(ctx, "link.txt"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound for symlink, got %v", err)
		}
		if _, _, err := store.Open(ctx, "link.txt"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound on open symlink, got %v", err)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("symlink setup failed: %v", err)
	}

	// Canceled context fails cleanly.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Put(canceled, "canceled.txt", payload); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if err := store.Delete(ctx, "item1.txt"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if _, err := store.Stat(ctx, "item1.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
