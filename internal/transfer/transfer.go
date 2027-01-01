// Package transfer creates verified, portable content exports and offline backups.
package transfer

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	hmedia "github.com/hoshimoe/hoshiki/media"
)

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Version   int       `json:"version"`
	Kind      string    `json:"kind"`
	Scope     string    `json:"scope"`
	CreatedAt time.Time `json:"created_at"`
	Entries   int       `json:"entries"`
	Comments  int       `json:"comments"`
	Media     int       `json:"media"`
	Files     []File    `json:"files"`
}

// Create exports one consistent snapshot. Native backups retain the database format.
// Media objects are immutable and are verified against the captured database.
func Create(ctx context.Context, db store.Repository, cfg config.Config, destination, kind, scope string) (Manifest, error) {
	return CreateWithMedia(ctx, db, cfg, nil, destination, kind, scope)
}

// CreateWithMedia exports one consistent snapshot using an optional media BlobStore.
// When blobs is nil, media files are read directly from cfg.MediaDir.
func CreateWithMedia(ctx context.Context, db store.Repository, cfg config.Config, blobs hmedia.BlobStore, destination, kind, scope string) (Manifest, error) {
	m := Manifest{Version: 1, Kind: kind, Scope: scope, CreatedAt: time.Now().UTC()}
	if kind != "backup" && kind != "export" || scope != "public" && scope != "private" || kind == "backup" && scope != "private" {
		return m, errors.New("invalid transfer kind or scope")
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return m, errors.New("destination must not exist")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return m, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".hoshiki-transfer-")
	if err != nil {
		return m, err
	}
	defer os.RemoveAll(stage)
	var snapshot store.Snapshot
	if kind == "export" {
		snapshot, err = db.ExportSnapshot(ctx, scope == "public")
		if err != nil {
			return m, err
		}
	} else {
		native, ok := db.(interface {
			Backup(context.Context, string) error
		})
		if !ok {
			return m, errors.New("this backend requires its native backup service; use export for portable content")
		}
		database := filepath.Join(stage, "hoshiki.db")
		if err = native.Backup(ctx, database); err != nil {
			return m, err
		}
		snapshotDB, err := store.Open(database)
		if err != nil {
			return m, err
		}
		if err = auth.ClearSessions(ctx, snapshotDB.DB()); err == nil {
			_, err = snapshotDB.DB().ExecContext(ctx, "VACUUM")
		}
		if err == nil {
			snapshot, err = store.BackupInventory(ctx, snapshotDB)
		}
		closeErr := snapshotDB.Close()
		if err != nil {
			return m, err
		}
		if closeErr != nil {
			return m, closeErr
		}
	}
	m.Entries, m.Comments, m.Media = len(snapshot.Entries), len(snapshot.Comments), len(snapshot.Media)
	if kind == "export" {
		if err = writeJSON(filepath.Join(stage, "content.json"), snapshot); err != nil {
			return m, err
		}
	} else {
		// Secret values and administrator subjects remain in separately protected configuration.
		settings := map[string]any{"public_url": cfg.PublicURL, "title": cfg.Title, "author": cfg.Author, "description": cfg.Description, "timezone": cfg.Timezone, "home_page_size": cfg.HomePageSize, "single_node": true}
		if err = writeJSON(filepath.Join(stage, "site.json"), settings); err != nil {
			return m, err
		}
	}
	if err = os.Mkdir(filepath.Join(stage, "media"), 0700); err != nil {
		return m, err
	}
	if len(snapshot.Media) > 0 && blobs == nil {
		if err = regularDirectory(cfg.MediaDir); err != nil {
			return m, err
		}
	}
	mediaStore := blobs
	if mediaStore == nil {
		mediaStore = hmedia.LocalDir(cfg.MediaDir)
	}
	for _, media := range snapshot.Media {
		if err = ctx.Err(); err != nil {
			return m, err
		}
		if !safeKey(media.StorageKey) {
			return m, errors.New("invalid media storage key")
		}
		file, err := copyMediaBlob(ctx, mediaStore, media.StorageKey, filepath.Join(stage, "media", media.StorageKey))
		if err != nil {
			return m, err
		}
		if file.SHA256 != media.Checksum || file.Size != media.Size {
			return m, fmt.Errorf("media verification failed: %s", media.ID)
		}
	}
	err = filepath.WalkDir(stage, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		file, err := describe(path)
		if err != nil {
			return err
		}
		file.Path, err = filepath.Rel(stage, path)
		file.Path = filepath.ToSlash(file.Path)
		m.Files = append(m.Files, file)
		return err
	})
	if err != nil {
		return m, err
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	if err = writeJSON(filepath.Join(stage, "manifest.json"), m); err != nil {
		return m, err
	}
	return m, publishDirectory(stage, destination)
}

func regularDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("transfer directory must be a regular directory")
	}
	return nil
}

func copyMediaBlob(ctx context.Context, blobs hmedia.BlobStore, key, destination string) (File, error) {
	rc, _, err := blobs.Open(ctx, key)
	if err != nil {
		return File{}, err
	}
	defer rc.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return File{}, err
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(out, hash), rc)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return File{}, copyErr
	}
	if syncErr != nil {
		return File{}, syncErr
	}
	if closeErr != nil {
		return File{}, closeErr
	}
	return File{Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func safeKey(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, "/\\:")
}

func describe(path string) (File, error) {
	var result File
	info, err := os.Lstat(path)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, errors.New("transfer requires regular files")
	}
	f, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	h := sha256.New()
	result.Size, err = io.Copy(h, f)
	result.SHA256 = hex.EncodeToString(h.Sum(nil))
	return result, err
}

func copyFile(source, destination string) (File, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, errors.New("source is not a regular file")
	}
	in, err := os.Open(source)
	if err != nil {
		return File{}, err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return File{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	return File{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, err
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

// Restore only creates a new isolated directory. Existing sites are never overwritten.
func Restore(ctx context.Context, source, destination string) (Manifest, error) {
	var m Manifest
	if err := regularDirectory(source); err != nil {
		return m, err
	}
	if info, err := os.Lstat(filepath.Join(source, "manifest.json")); err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return m, errors.New("backup manifest must be a regular file")
	}
	f, err := os.Open(filepath.Join(source, "manifest.json"))
	if err != nil {
		return m, err
	}
	decoder := json.NewDecoder(io.LimitReader(f, (16<<20)+1))
	err = decoder.Decode(&m)
	if err == nil {
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			err = errors.New("backup manifest must contain one JSON document")
		}
	}
	f.Close()
	if err != nil {
		return m, err
	}
	if m.Version != 1 || m.Kind != "backup" || m.Scope != "private" {
		return m, errors.New("not a supported private backup")
	}
	if _, err = os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return m, errors.New("restore destination must not exist")
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return m, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".hoshiki-restore-")
	if err != nil {
		return m, err
	}
	defer os.RemoveAll(stage)
	if err = os.Mkdir(filepath.Join(stage, "media"), 0700); err != nil {
		return m, err
	}
	seen := map[string]bool{}
	for _, file := range m.Files {
		if err = ctx.Err(); err != nil {
			return m, err
		}
		valid := file.Path == "hoshiki.db" || file.Path == "site.json" || strings.HasPrefix(file.Path, "media/") && safeKey(strings.TrimPrefix(file.Path, "media/"))
		if !valid || seen[file.Path] || file.Size < 0 || len(file.SHA256) != 64 {
			return m, errors.New("invalid backup manifest path")
		}
		if strings.HasPrefix(file.Path, "media/") {
			if err = regularDirectory(filepath.Join(source, "media")); err != nil {
				return m, err
			}
		}
		seen[file.Path] = true
		actual, err := copyFile(filepath.Join(source, filepath.FromSlash(file.Path)), filepath.Join(stage, filepath.FromSlash(file.Path)))
		if err != nil {
			return m, err
		}
		if actual.Size != file.Size || actual.SHA256 != file.SHA256 {
			return m, fmt.Errorf("backup checksum mismatch: %s", file.Path)
		}
	}
	if !seen["hoshiki.db"] || !seen["site.json"] {
		return m, errors.New("backup database or site configuration is missing")
	}
	db, err := store.Open(filepath.Join(stage, "hoshiki.db"))
	if err != nil {
		return m, err
	}
	err = db.Migrate()
	if err == nil {
		err = db.Ready(ctx)
	}
	if err == nil {
		err = auth.ClearSessions(ctx, db.DB())
	}
	if err == nil {
		err = db.CancelRestoredNotifications(ctx)
	}
	if err == nil {
		_, err = db.DB().ExecContext(ctx, "VACUUM")
	}
	if err == nil {
		var snapshot store.Snapshot
		snapshot, err = store.BackupInventory(ctx, db)
		if err == nil {
			for _, media := range snapshot.Media {
				if !safeKey(media.StorageKey) {
					err = errors.New("invalid restored media key")
					break
				}
				actual, e := describe(filepath.Join(stage, "media", media.StorageKey))
				if e != nil {
					err = e
					break
				}
				if actual.Size != media.Size || actual.SHA256 != media.Checksum {
					err = errors.New("restored media differs from database")
					break
				}
			}
		}
	}
	closeErr := db.Close()
	if err != nil {
		return m, err
	}
	if closeErr != nil {
		return m, closeErr
	}
	return m, publishDirectory(stage, destination)
}

func Archive(ctx context.Context, root string, out io.Writer) error {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("unexpected nonregular archive entry")
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(name)
		if err = tw.WriteHeader(header); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		f.Close()
		return err
	})
	closeTar := tw.Close()
	closeGzip := gz.Close()
	if err != nil {
		return err
	}
	if closeTar != nil {
		return closeTar
	}
	return closeGzip
}
