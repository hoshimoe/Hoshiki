// Package media defines pluggable blob storage for uploaded site media and emotes.
// Standalone sites use LocalDir; multi-endpoint assemblies may inject shared
// object storage while keeping thumbnails as rebuildable local caches.
package media

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotFound reports that no media object exists for the requested storage key.
var ErrNotFound = errors.New("media object not found")

// ErrInvalidKey reports an unsafe or malformed media storage key.
var ErrInvalidKey = errors.New("invalid media storage key")

// ObjectInfo describes a stored media object's metadata.
type ObjectInfo struct {
	Size    int64
	ModTime time.Time
}

// BlobStore persists and retrieves immutable uploaded media objects by storage key.
type BlobStore interface {
	Put(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

// ValidateKey ensures a storage key is a single safe filename without path
// separators, traversal segments, drive/colon qualifiers, NUL bytes, or leading dots.
func ValidateKey(key string) error {
	if key == "" || len(key) > 255 || key == "." || key == ".." || strings.HasPrefix(key, ".") || strings.ContainsAny(key, "/\\:\x00") {
		return ErrInvalidKey
	}
	return nil
}

type localDir struct {
	dir string
}

// LocalDir returns a BlobStore backed by regular files inside dir.
// Symbolic links and non-regular files are rejected.
func LocalDir(dir string) BlobStore {
	return &localDir{dir: dir}
}

func (l *localDir) pathFor(key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	if l.dir == "" {
		return "", ErrNotFound
	}
	return filepath.Join(l.dir, key), nil
}

func (l *localDir) Put(ctx context.Context, key string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := l.pathFor(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(l.dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(l.dir, ".blob-")
	if err != nil {
		return err
	}
	temporary := temp.Name()
	defer os.Remove(temporary)
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = os.Rename(temporary, target)
	}
	return err
}

func (l *localDir) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	full, err := l.pathFor(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return ObjectInfo{}, ErrNotFound
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	if !info.Mode().IsRegular() {
		return ObjectInfo{}, ErrNotFound
	}
	return ObjectInfo{Size: info.Size(), ModTime: info.ModTime()}, nil
}

func (l *localDir) Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error) {
	info, err := l.Stat(ctx, key)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	full, err := l.pathFor(key)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	file, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ObjectInfo{}, ErrNotFound
	}
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	return file, info, nil
}

func (l *localDir) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	full, err := l.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
