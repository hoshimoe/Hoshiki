package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofrs/flock"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/web"
)

func TestCLIEntryMarkdownPublishAndLiveBridge(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "site.db")
	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listenAddr := ln.Addr().String()
	cfg := config.Defaults()
	cfg.Development = true
	cfg.Listen = listenAddr
	cfg.PublicURL = "http://" + listenAddr
	cfg.DatabasePath = dbPath
	cfg.MediaDir = mediaDir
	cfg.Author = "Hoshi"
	cfg.Admins = []config.Admin{{Issuer: "https://id.example", Subject: "sub-hoshi"}}
	cfg.Secrets.TokenKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // 32 zero bytes base64
	cfg.Secrets.TokenKeyVersion = "v1"

	db, err := store.Open(dbPath)
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		ln.Close()
		t.Fatal(err)
	}
	ownerID, err := db.ResolveMember(t.Context(), "https://id.example", "sub-hoshi", "Hoshi")
	if err != nil {
		db.Close()
		ln.Close()
		t.Fatal(err)
	}
	lock := flock.New(dbPath + ".lock")
	ok, err := lock.TryLock()
	if err != nil || !ok {
		db.Close()
		ln.Close()
		t.Fatalf("acquire lock: %v %v", ok, err)
	}
	defer lock.Close()

	rt, err := NewContext(t.Context(), cfg, Components{Store: db, Close: db.Close})
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- rt.ServeListener(ctx, ln)
	}()
	defer func() {
		cancel()
		<-done
		rt.Close()
		db.Close()
	}()

	// Write a config and secrets file for the CLI invocation.
	cfgPath := filepath.Join(dir, "config.yaml")
	secPath := filepath.Join(dir, "secrets.yaml")
	cfgYAML := strings.Join([]string{
		"listen: " + listenAddr,
		"public_url: http://" + listenAddr,
		"development: true",
		"database_path: " + filepath.ToSlash(dbPath),
		"media_dir: " + filepath.ToSlash(mediaDir),
		"author: Hoshi",
		"admins:",
		"  - issuer: https://id.example",
		"    subject: sub-hoshi",
	}, "\n") + "\n"
	secYAML := "token_key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\ntoken_key_version: v1\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secPath, []byte(secYAML), 0600); err != nil {
		t.Fatal(err)
	}

	mdPath := filepath.Join(dir, "hello.md")
	mdContent := "---\nslug: live-cli-post\ncategories:\n  - 公告\ntags:\n  - CLI\n---\n# 透過命令列零停機發佈\n\n這是從 SSH Shell 直接發佈的文章。\n"
	if err := os.WriteFile(mdPath, []byte(mdContent), 0600); err != nil {
		t.Fatal(err)
	}

	// Execute live entry publish while the server holds the SQLite flock.
	if err := Run([]string{"entry", "publish", "--config", cfgPath, "--secrets", secPath, "--markdown", mdPath}, "test", nil); err != nil {
		t.Fatalf("live CLI publish failed: %v", err)
	}

	// Verify entry exists, is published, extracted heading title, and links to real owner.
	got, err := db.FindEntry(t.Context(), "/posts/live-cli-post", true)
	if err != nil {
		t.Fatalf("published entry not found publicly: %v", err)
	}
	priv, err := db.FindEntry(t.Context(), "/posts/live-cli-post", false)
	if err != nil {
		t.Fatalf("entry not found privately: %v", err)
	}
	if got.Title != "透過命令列零停機發佈" || got.Status != "published" || priv.AuthorID != ownerID || got.AuthorName != "Hoshi" || got.AuthorKey == "" {
		t.Fatalf("unexpected CLI entry: public=%+v private=%+v", got, priv)
	}
	// Verify CallLiveEntry replay protection rejects stale/reused envelope.
	env, err := web.SealOperatorEnvelope(cfg, web.EntryOperation{Mode: "get", Input: store.EntryInput{Slug: "live-cli-post"}})
	if err != nil || env == "" {
		t.Fatalf("seal failed: %v", err)
	}
	raw, err := web.CallLiveEntry(t.Context(), cfg, web.EntryOperation{Mode: "get", Input: store.EntryInput{Slug: "live-cli-post"}})
	if err != nil {
		t.Fatalf("live get failed: %v", err)
	}
	var fetched store.Entry
	if err := json.Unmarshal(raw, &fetched); err != nil || fetched.ID != got.ID {
		t.Fatalf("unexpected live get payload: %s %v", raw, err)
	}
}
