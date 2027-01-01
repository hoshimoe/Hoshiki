package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/media"
)

func TestCommandConfigurationChecksAssemblyWithoutOpeningProvider(t *testing.T) {
	rejected := errors.New("assembly configuration rejected")
	validated := false
	options := app.CommandOptions{
		Validate: func(cfg app.Config) error {
			validated = true
			if cfg.Listen == "" {
				t.Fatal("validation did not receive loaded defaults")
			}
			return rejected
		},
		Factory: func(context.Context, app.Config) (app.Components, error) {
			t.Fatal("check-config opened a provider")
			return app.Components{}, nil
		},
	}
	for _, command := range []string{"check-config", "serve", "entry"} {
		validated = false
		if err := app.RunWithOptions([]string{command}, "test", options); !errors.Is(err, rejected) || !validated {
			t.Fatalf("%s bypassed assembly validation: %v", command, err)
		}
	}
	options.Validate = func(app.Config) error { return nil }
	if err := app.RunWithOptions([]string{"check-config"}, "test", options); err != nil {
		t.Fatal(err)
	}
}

func TestCommandLoadsAssemblyFromTheSelectedConfigPair(t *testing.T) {
	for _, command := range []string{"check-config", "serve", "entry"} {
		t.Run(command, func(t *testing.T) {
			loaded, validated := 0, false
			stop := errors.New("validated without opening a provider")
			err := app.RunWithOptions([]string{command, "--config", "candidate.yaml", "--secrets", "secrets.yaml"}, "test", app.CommandOptions{
				LoadConfig: func(configPath, secretsPath string) (app.Config, error) {
					loaded++
					if configPath != "candidate.yaml" || secretsPath != "secrets.yaml" {
						t.Fatalf("wrong selected files: %q %q", configPath, secretsPath)
					}
					cfg := app.Defaults()
					cfg.Title = "Assembly configuration"
					return cfg, nil
				},
				Validate: func(cfg app.Config) error {
					validated = true
					if cfg.Title != "Assembly configuration" {
						t.Fatal("assembly configuration was replaced")
					}
					return stop
				},
				Factory: func(context.Context, app.Config) (app.Components, error) {
					t.Fatal("provider opened before validation")
					return app.Components{}, nil
				},
			})
			if !errors.Is(err, stop) || loaded != 1 || !validated {
				t.Fatalf("load/validation sequence: %d %v %v", loaded, validated, err)
			}
		})
	}
}

func TestAssemblyLoaderCannotBypassCoreValidation(t *testing.T) {
	for _, failedRead := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid-config", true: "read-error"}[failedRead], func(t *testing.T) {
			readError := errors.New("configuration unavailable")
			err := app.RunWithOptions([]string{"check-config"}, "test", app.CommandOptions{
				LoadConfig: func(string, string) (app.Config, error) {
					cfg := app.Defaults()
					cfg.PublicURL = "not-an-origin"
					if failedRead {
						return cfg, readError
					}
					return cfg, nil
				},
				Validate: func(app.Config) error { t.Fatal("invalid core configuration reached assembly validation"); return nil },
				Factory: func(context.Context, app.Config) (app.Components, error) {
					t.Fatal("invalid configuration opened a provider")
					return app.Components{}, nil
				},
			})
			if err == nil || failedRead && !errors.Is(err, readError) {
				t.Fatalf("configuration failure lost: %v", err)
			}
		})
	}
}

// Run the real JSON printer. These tests must remain serial while they
// temporarily redirect process stdout.
func runEntryCLI(t *testing.T, options app.CommandOptions, input string, args ...string) ([]byte, error) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	old := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = old }()
	options.Stdin = strings.NewReader(input)
	runErr := app.RunWithOptions(append([]string{"entry"}, args...), "test", options)
	if _, err = out.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		if len(data) != 0 {
			t.Fatalf("%v wrote %q on error %v", args, data, runErr)
		}
		return nil, runErr
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err = dec.Decode(new(json.RawMessage)); err != nil {
		t.Fatalf("%v: invalid stdout: %v", args, err)
	}
	if err = dec.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("%v: extra stdout: %v", args, err)
	}
	return data, nil
}

func TestEntryArguments(t *testing.T) {
	for _, tc := range []struct{ args, input, want string }{
		{"--mode unknown", "", "mode"},
		{"--mode upsert", "", "--input"},
		{"--mode get", "", "--id or --slug"},
		{"--mode publish", "", "--id or --slug"},
		{"--mode withdraw", "", "--id or --slug"},
		{"--mode trash", "", "--id or --slug"},
		{"--mode restore", "", "--id or --slug"},
		{"--kind invalid", "", "--kind"},
		{"--status invalid", "", "--status"},
		{"--limit 101", "", "--limit"},
		{"--mode upsert --input -", "{", "--input"},
		{"--mode upsert --input -", "{} {}", "--input"},
		{"--mode upsert --input -", "{}" + strings.Repeat(" ", (8<<20)-1), "8 MiB"},
		{"--mode upsert --input -", "", "--input"},
		{"--mode upsert --input -", "null", "JSON object"},
		{"--mode upsert --input -", "[]", "--input"},
		{"--mode upsert --input -", "true", "--input"},
		{"--mode upsert --input -", "{} x", "--input"},
		{"--mode upsert --input -", `{"visiblity":"private"}`, "unknown field"},
		{"--mode upsert --input -", `{"translations":[{"titel":"typo"}]}`, "unknown field"},
		{"--mode upsert --input -", `{"taxonomies":[{"slgu":"typo"}]}`, "unknown field"},
		{"--mode upsert --input - --slug abc", `{"slug":"def"}`, "--slug conflicts"},
		{"--mode upsert --input - --id abc", `{"id":"def"}`, "--id conflicts"},
		{"--mode upsert --input - --kind page", `{"kind":"post"}`, "--kind conflicts"},
		{"--mode upsert --input - --revision 2", `{"revision":3}`, "--revision conflicts"},
		{"--mode upsert --input - --revision=0", `{"revision":3}`, "--revision conflicts"},
		{"--mode upsert --input - --revision=3", `{"revision":0}`, "--revision conflicts"},
		{"--mode upsert --input - --revision=-1", "{}", "--revision"},
		{"--mode upsert --input -", `{"revision":-1}`, "--revision"},
		{"--mode upsert --input - --publish=false", `{"publish":true}`, "--publish conflicts"},
		{"--mode upsert --input - --publish", `{"publish":false}`, "--publish conflicts"},
		{"--mode upsert --input - --id x --idempotency-key=retry-key", "{}", "--revision"},
		{"--mode upsert --input - --idempotency-key=retry-key", `{"id":"x","revision":0}`, "--revision"},
		{"--mode publish --slug x --idempotency-key=retry-key", "", "--revision"},
		{"--mode withdraw --id x --idempotency-key=retry-key", "", "--revision"},
		{"--mode trash --id x --idempotency-key=retry-key", "", "--revision"},
		{"--mode restore --id x --revision=0 --idempotency-key=retry-key", "", "--revision"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			_, err := runEntryCLI(t, app.CommandOptions{
				Factory: func(context.Context, app.Config) (app.Components, error) {
					t.Fatal("invalid arguments opened provider")
					return app.Components{}, nil
				},
			}, tc.input, strings.Fields(tc.args)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestEntryLifecycle(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	var fk int
	if err = db.DB().QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign keys %d: %v", fk, err)
	}
	if _, err = db.DB().Exec("INSERT INTO taxonomies VALUES('faq-id','category','常見問題','faq','parent')"); err != nil {
		t.Fatal(err)
	}

	data := []byte("good")
	m := store.Media{ID: store.ID(), Name: "file.png", MIME: "image/png", StorageKey: "file.png", Size: int64(len(data)), Checksum: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err = db.AddMedia(ctx, "operator", m); err != nil {
		t.Fatal(err)
	}
	blobs := media.LocalDir(dir)
	options := app.CommandOptions{
		LoadConfig: func(string, string) (app.Config, error) { cfg := app.Defaults(); cfg.MediaDir = dir; return cfg, nil },
		Factory:    func(context.Context, app.Config) (app.Components, error) { return app.Components{Store: db}, nil },
	}
	run := func(input string, args ...string) error {
		t.Helper()
		_, err := runEntryCLI(t, options, input, args...)
		return err
	}
	read := func(dst any, input string, args ...string) {
		t.Helper()
		data, err := runEntryCLI(t, options, input, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if err = json.Unmarshal(data, dst); err != nil {
			t.Fatal(err)
		}
	}

	entry := func(input string, args ...string) store.Entry {
		t.Helper()
		var e store.Entry
		read(&e, input, args...)
		return e
	}
	input := fmt.Sprintf(`{"kind":"post","slug":"welcome","language":"zh-Hant","title":"說明","author_name":"Editor",
 "body":"主文","translations":[{"lang":"zh","title":"说明"},{"lang":"en","title":"Help"},{"lang":"ja","title":"案内","body":"![file](/media/%s/file.png)"}],
 "taxonomies":[{"kind":"category","slug":"faq"},{"kind":"tag","slug":"help"}]}`, m.ID)
	file := filepath.Join(dir, "post.json")
	if err = os.WriteFile(file, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	first := entry("", "--mode", "upsert", "--input", file, "--actor", "  ")
	if first.ID == "" || first.Revision != 1 || first.Status != "draft" || first.Language != "zh-Hant" {
		t.Fatalf("first: %+v", first)
	}
	if len(first.Translations) != 3 || len(first.MediaIDs) != 1 || first.MediaIDs[0] != m.ID {
		t.Fatalf("translations: %+v, media: %v", first.Translations, first.MediaIDs)
	}
	if len(first.Taxonomies) != 2 || first.Taxonomies[0].ID != "faq-id" || first.Taxonomies[0].Name != "常見問題" || first.Taxonomies[0].ParentID != "parent" || first.Taxonomies[1].Name != "help" {
		t.Fatalf("taxonomies: %+v", first.Taxonomies)
	}
	for _, selector := range [][]string{{"--slug", "welcome"}, {"--id", first.ID}} {
		got := entry("", append([]string{"--mode", "get"}, selector...)...)
		if got.ID != first.ID || got.Status != "draft" || len(got.Translations) != 3 {
			t.Fatalf("get: %+v", got)
		}
	}
	update := strings.Replace(strings.Replace(input, `"author_name":"Editor",`, "", 1), "說明", "更新", 1)
	saved := entry(update, "--mode", "upsert", "--input", "-")
	if saved.ID != first.ID || saved.Revision != 2 || saved.AuthorName != "Editor" || saved.Title != "更新" {
		t.Fatalf("update: %+v", saved)
	}
	var list struct {
		Items              []store.Entry
		Total, Page, Limit int
	}
	read(&list, "", "--kind", "post", "--status", "draft", "--query", "更新", "--taxonomy", "faq", "--taxonomy-kind", "category")
	if list.Total != 1 || list.Page != 1 || list.Limit != 50 || len(list.Items) != 1 || list.Items[0].ID != first.ID {
		t.Fatalf("list: %+v", list)
	}
	read(&list, "", "--status", "published", "--page", "2", "--limit", "3")
	if list.Total != 0 || list.Page != 2 || list.Limit != 3 || list.Items == nil {
		t.Fatalf("filtered list: %+v", list)
	}
	if err = run(update, "--mode", "upsert", "--input", "-", "--revision", "1"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	if err = run("", "--mode", "publish", "--id", first.ID, "--revision", "1"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale publish: %v", err)
	}
	var missing *store.MediaMissingError
	if err = run("", "--mode", "publish", "--slug", "welcome"); !errors.As(err, &missing) {
		t.Fatalf("missing blob: %v", err)
	}
	for _, bad := range []string{"size!", "oops"} {
		if err = os.WriteFile(filepath.Join(dir, m.StorageKey), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err = run("", "--mode", "publish", "--id", first.ID); !errors.As(err, &missing) {
			t.Fatalf("bad blob: %v", err)
		}
	}
	if err = blobs.Put(ctx, m.StorageKey, data); err != nil {
		t.Fatal(err)
	}
	published := entry(update, "--mode", "upsert", "--input", "-", "--id", first.ID, "--revision", "2", "--publish", "--idempotency-key", "entry-key")
	if published.Status != "published" || published.Revision != 4 {
		t.Fatalf("publish: %+v", published)
	}
	for _, step := range []struct{ mode, status string }{{"withdraw", "draft"}, {"publish", "published"}, {"withdraw", "draft"}, {"trash", "trash"}, {"restore", "draft"}} {
		got := entry("", "--mode", step.mode, "--slug", "welcome")
		if got.ID != first.ID || got.Status != step.status {
			t.Fatalf("%s: %+v", step.mode, got)
		}
	}
	var count int
	for operation, want := range map[string]int{"create": 1, "save": 2, "publish": 2, "state": 4} {
		err = db.DB().QueryRow("SELECT count(*) FROM audit WHERE actor='operator' AND target=? AND operation=?", first.ID, "entry."+operation).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("audit %s: %d, %v", operation, count, err)
		}
	}
	for query, want := range map[string]int{
		"SELECT count(*) FROM members WHERE id='operator'":                                     0,
		"SELECT count(*) FROM entries":                                                         1,
		"SELECT count(*) FROM idempotency WHERE key IN ('entry-key:save','entry-key:publish')": 2,
	} {
		if err = db.DB().QueryRow(query).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: %d, %v", query, count, err)
		}
	}

	// A provider-supplied store must take precedence over the configured directory.
	options.Factory = func(context.Context, app.Config) (app.Components, error) {
		return app.Components{Store: db, Media: blobs}, nil
	}
	options.LoadConfig = func(string, string) (app.Config, error) {
		cfg := app.Defaults()
		cfg.MediaDir = t.TempDir()
		return cfg, nil
	}
	payload := fmt.Sprintf(`{"id":%q,"revision":9,"publish":true,"title":"Final","body":"![file](/media/%s/file.png)"}`, first.ID, m.ID)
	final := entry(payload, "--mode", "upsert", "--input", "-")
	if final.ID != first.ID || final.Status != "published" || final.Revision != 11 || final.Slug != "welcome" {
		t.Fatalf("JSON publish: %+v", final)
	}
	if err = run(payload, "--mode", "upsert", "--input", "-"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale JSON revision: %v", err)
	}
}

func TestEntryModeFlags(t *testing.T) {
	options := app.CommandOptions{Factory: func(context.Context, app.Config) (app.Components, error) {
		t.Fatal("incompatible flags opened provider")
		return app.Components{}, nil
	}}
	listFlags := "--status=active --query=q --taxonomy=t --taxonomy-kind=tag --page=1 --limit=50"
	for mode, bad := range map[string]string{
		"":         "--id=x --slug=x --revision=0 --input=- --publish=false --actor=x --idempotency-key=retry-key",
		"get":      "--revision=0 --input=- --publish=false --actor=x --idempotency-key=retry-key " + listFlags,
		"upsert":   listFlags,
		"publish":  "--input=- --publish=false " + listFlags,
		"withdraw": "--input=- --publish=false " + listFlags,
		"trash":    "--input=- --publish=false " + listFlags,
		"restore":  "--input=- --publish=false " + listFlags,
	} {
		for _, arg := range strings.Fields(bad) {
			args := []string{arg}
			if mode != "" {
				args = append(args, "--mode", mode)
			}
			_, err := runEntryCLI(t, options, "{}", args...)
			name, _, _ := strings.Cut(arg, "=")
			if err == nil || !strings.Contains(err.Error(), "does not accept "+name) {
				t.Fatalf("%v: %v", args, err)
			}
		}
	}
}

func TestEntryInputBoundaries(t *testing.T) {
	opened := errors.New("opened provider")
	options := app.CommandOptions{Factory: func(context.Context, app.Config) (app.Components, error) { return app.Components{}, opened }}
	for _, tc := range []struct {
		key, actor, input string
		valid             bool
	}{
		{"   ", "", "{}", false},
		{"", "", "{}", false},
		{"abc", "", `{"publish":true}`, false},
		{" 1234567 ", "", "{}", false},
		{" 12345678 ", "", "{}", true},
		{strings.Repeat("x", 152), "", `{"publish":true}`, true},
		{strings.Repeat("x", 153), "", `{"publish":true}`, false},
		{strings.Repeat("x", 160), "", "{}", true},
		{strings.Repeat("x", 161), "", "{}", false},
		{"retry-key", " " + strings.Repeat("x", 160) + " ", "{}", true},
		{"retry-key", strings.Repeat("字", 54), "{}", false},
		{"retry-key", "", "{}" + strings.Repeat(" ", (8<<20)-2), true},
	} {
		_, err := runEntryCLI(t, options, tc.input, "--mode", "upsert", "--input", "-", "--actor", tc.actor, "--idempotency-key", tc.key)
		if err == nil || errors.Is(err, opened) != tc.valid {
			t.Fatalf("key=%d actor=%d input=%d: %v", len(tc.key), len(tc.actor), len(tc.input), err)
		}
	}
}

func TestEntryReplay(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	blobs := media.LocalDir(dir)
	opts := app.CommandOptions{Factory: func(context.Context, app.Config) (app.Components, error) {
		return app.Components{Store: db, Media: blobs}, nil
	}}
	check := func(entries, revisions, audits int) {
		t.Helper()
		var e, r, a int
		if err := db.DB().QueryRow("SELECT (SELECT count(*) FROM entries),(SELECT count(*) FROM entry_revisions),(SELECT count(*) FROM audit)").Scan(&e, &r, &a); err != nil {
			t.Fatal(err)
		}
		if e != entries || r != revisions || a != audits {
			t.Fatalf("entries/revisions/audits = %d/%d/%d, want %d/%d/%d", e, r, a, entries, revisions, audits)
		}
	}
	replay := func(input string, revision int64, args ...string) store.Entry {
		t.Helper()
		first, err := runEntryCLI(t, opts, input, args...)
		if err != nil {
			t.Fatalf("first %v: %v", args, err)
		}
		second, err := runEntryCLI(t, opts, input, args...)
		if err != nil || !bytes.Equal(first, second) {
			t.Fatalf("retry %v: %v, %s vs %s", args, err, first, second)
		}
		var e store.Entry
		if err = json.Unmarshal(second, &e); err != nil || e.Revision != revision {
			t.Fatalf("revision %d: %v %s", revision, err, second)
		}
		return e
	}
	create := []string{"--mode", "upsert", "--input", "-", "--publish", "--idempotency-key", " create-key "}
	input := `{"slug":"private-post","title":"Private","visibility":"private","author_name":"A","published_at":"2025-01-01T00:00:00Z","taxonomies":[{"slug":"sample"}]}`
	first := replay(input, 2, create...)
	check(1, 1, 2)
	if _, err = runEntryCLI(t, opts, strings.Replace(input, "Private", "Changed", 1), create...); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("key reused: %v", err)
	}
	if _, err = runEntryCLI(t, opts, input, "--mode", "upsert", "--input", "-", "--idempotency-key", "other-key"); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "--revision") {
		t.Fatalf("slug taken: %v", err)
	}
	check(1, 1, 2)
	saved := replay(`{"title":"Edit","revision":2,"publish":true}`, 4, "--mode", "upsert", "--id", first.ID, "--input", "-", "--idempotency-key", "edit-key")
	if saved.Visibility != "private" || saved.Slug != first.Slug || saved.AuthorName != "A" || !saved.PublishedAt.Equal(first.PublishedAt) || len(saved.Taxonomies) != 0 {
		t.Fatalf("unexpected replacement: %+v", saved)
	}
	if _, err = db.Entry(ctx, first.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("private entry became public: %v", err)
	}
	check(1, 2, 4)
	replay(`{"title":"Slug edit","visibility":"  "}`, 5, "--mode", "upsert", "--input", "-", "--slug", first.Slug, "--revision", "4", "--idempotency-key", "slug-key")
	for i, mode := range []string{"withdraw", "trash", "restore", "publish"} {
		replay("", int64(6+i), "--mode", mode, "--slug", first.Slug, "--revision", fmt.Sprint(5+i), "--idempotency-key", "retry-"+mode)
	}
	check(1, 3, 9)
	replay(`{"title":"Rename","slug":"new-slug"}`, 10, "--mode", "upsert", "--id", first.ID, "--input", "-", "--revision", "9", "--idempotency-key", "rename-key")
	for _, payload := range []string{`{"title":"Test"}`, `{"slug":"missing","title":"Test"}`, `{"slug":"private-post","title":"Test"}`} {
		for _, key := range [][]string{nil, {"--idempotency-key", "missing-key"}} {
			args := append([]string{"--mode", "upsert", "--input", "-", "--revision", "10"}, key...)
			if _, err = runEntryCLI(t, opts, payload, args...); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("missing target %s: %v", payload, err)
			}
		}
	}
	check(1, 4, 10)

	data := []byte("repaired")
	m := store.Media{ID: store.ID(), Name: "image.png", StorageKey: "image.png", MIME: "image/png", Size: int64(len(data)), Checksum: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err = db.AddMedia(ctx, "operator", m); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"title":"Auto slug","body":"![file](/media/%s/image.png)","taxonomies":[{"slug":"new-term"}]}`, m.ID)
	args := []string{"--mode", "upsert", "--input", "-", "--publish", "--idempotency-key", "repair-key"}
	var missing *store.MediaMissingError
	if _, err = runEntryCLI(t, opts, payload, args...); !errors.As(err, &missing) {
		t.Fatalf("missing media: %v", err)
	}
	check(2, 5, 11)
	if err = blobs.Put(ctx, m.StorageKey, data); err != nil {
		t.Fatal(err)
	}
	repaired := replay(payload, 2, args...)
	if repaired.Status != "published" {
		t.Fatalf("repair: %+v", repaired)
	}
	check(2, 5, 12)
}
