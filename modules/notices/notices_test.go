package notices_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

func openNoticesTestRepo(t *testing.T) (*store.Store, *notices.Repository, *modules.Runtime) {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateModule(t.Context(), notices.Definition(), nil); err != nil {
		t.Fatal(err)
	}
	reg, err := modules.New(modules.Registration{
		Manifest:   modules.Manifest{ID: notices.ModuleID, Name: "通知與公告", Version: "1.0.0", Data: notices.Definition()},
		Operations: notices.Operations(),
		Events:     &moduleapi.Access{Admin: true, Permission: "settings.manage"},
		Admin:      notices.Administration(),
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := reg.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	repo, err := notices.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return db, repo, rt
}

func TestValidateAndMatchingRules(t *testing.T) {
	in := notices.Input{
		Kind:  notices.KindHero,
		Title: "首屏公告",
		Body:  "詳見[隱私說明](/privacy)",
	}
	if err := notices.Validate(&in); err != nil {
		t.Fatalf("valid hero notice rejected: %v", err)
	}
	if in.Tone != notices.ToneInfo || in.Scope != notices.ScopeHome {
		t.Fatalf("unexpected defaults: tone=%q scope=%q", in.Tone, in.Scope)
	}

	fs := notices.Input{Kind: notices.KindFullscreen, Body: "缺標題"}
	if err := notices.Validate(&fs); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatalf("fullscreen without title accepted: %v", err)
	}
	fs.Title = "重要確認"
	if err := notices.Validate(&fs); err != nil {
		t.Fatalf("valid fullscreen rejected: %v", err)
	}
	if fs.ConfirmLabel != notices.DefaultConfirmLabel {
		t.Fatalf("confirm label = %q, want %q", fs.ConfirmLabel, notices.DefaultConfirmLabel)
	}

	badAction := notices.Input{Kind: notices.KindBanner, Title: "x", ActionLabel: "查看", ActionURL: "javascript:alert(1)"}
	if err := notices.Validate(&badAction); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatalf("javascript action_url accepted: %v", err)
	}
	halfAction := notices.Input{Kind: notices.KindBanner, Title: "x", ActionLabel: "查看"}
	if err := notices.Validate(&halfAction); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatalf("action_label without url accepted: %v", err)
	}

	scoped := notices.Notice{Input: notices.Input{Kind: notices.KindBanner, Scope: notices.ScopePaths, Paths: []string{"/docs", "/links"}}}
	if !scoped.MatchesPath("/docs", false) || !scoped.MatchesPath("/docs/guide", false) || scoped.MatchesPath("/docs2", false) || scoped.MatchesPath("/about", false) {
		t.Fatalf("unexpected path matching behavior")
	}

	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)
	scheduled := notices.Notice{Input: notices.Input{Enabled: true, StartAt: &past, EndAt: &future}}
	if !scheduled.ActiveAt(now) {
		t.Fatal("active window not active")
	}
	if scheduled.ActiveAt(past.Add(-time.Second)) || scheduled.ActiveAt(future) {
		t.Fatal("outside schedule window treated as active")
	}
}

func TestRepositoryCRUDRepromptEventsAndOperations(t *testing.T) {
	_, repo, rt := openNoticesTestRepo(t)
	ctx := t.Context()

	created, err := repo.Create(ctx, "owner", notices.Input{
		Title:       "維護公告",
		Body:        "請查看https://status.example.test/live，或閱讀[隱私](/privacy)。",
		Kind:        notices.KindFullscreen,
		Tone:        notices.ToneWarning,
		ActionLabel: "前往狀態頁",
		ActionURL:   "https://status.example.test/live",
		Enabled:     true,
	}, "create-notice-1")
	if err != nil {
		t.Fatal(err)
	}
	if created.AckVersion != 1 || created.Revision != 1 || created.ConfirmLabel != notices.DefaultConfirmLabel {
		t.Fatalf("unexpected created notice: %+v", created)
	}

	// Idempotent replay returns identical notice.
	replay, err := repo.Create(ctx, "owner", notices.Input{
		Title:       "維護公告",
		Body:        "請查看https://status.example.test/live，或閱讀[隱私](/privacy)。",
		Kind:        notices.KindFullscreen,
		Tone:        notices.ToneWarning,
		ActionLabel: "前往狀態頁",
		ActionURL:   "https://status.example.test/live",
		Enabled:     true,
	}, "create-notice-1")
	if err != nil || replay.ID != created.ID {
		t.Fatalf("idempotent replay failed: %+v %v", replay, err)
	}

	// Update with reprompt bumps AckVersion.
	updated, err := repo.Update(ctx, "owner", created.ID, created.Revision, notices.Input{
		Title:       "維護公告（更新）",
		Body:        "請查看https://status.example.test/v2。",
		Kind:        notices.KindFullscreen,
		Tone:        notices.ToneDanger,
		ActionLabel: "查看詳情",
		ActionURL:   "/about",
		Enabled:     true,
	}, true, "update-notice-1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 || updated.AckVersion != 2 {
		t.Fatalf("reprompt update did not advance revision/ack: %+v", updated)
	}

	// Stale revision conflicts.
	if _, err := repo.Update(ctx, "owner", created.ID, 1, updated.Input, false, "update-stale-1"); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatalf("expected conflict on stale revision, got %v", err)
	}

	// Public active query renders links properly.
	activeRaw, err := rt.Call(ctx, notices.ModuleID, "active", moduleapi.Principal{}, json.RawMessage(`{"path":"/","is_home":true}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var activeResp struct {
		Items []struct {
			HTML string `json:"html"`
		} `json:"items"`
	}
	if err := json.Unmarshal(activeRaw, &activeResp); err != nil {
		t.Fatal(err)
	}
	if len(activeResp.Items) != 1 || !strings.Contains(activeResp.Items[0].HTML, `<a href="https://status.example.test/v2"`) {
		t.Fatalf("active query did not render link: %s", activeRaw)
	}

	// Admin preview query renders links safely.
	admin := moduleapi.Principal{MemberID: "owner", CanAdmin: true, Permissions: []string{"settings.manage"}}
	previewRaw, err := rt.Call(ctx, notices.ModuleID, "preview", admin, json.RawMessage(`{"title":"測試","body":"詳見https://example.test/p，並參考[關於](/about)。","kind":"banner","tone":"accent"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var previewResp struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(previewRaw, &previewResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(previewResp.HTML, `<a href="https://example.test/p"`) || !strings.Contains(previewResp.HTML, `<a href="/about"`) {
		t.Fatalf("preview did not render links: %s", previewRaw)
	}

	// Delete emits event and removes from active list.
	if err := repo.Delete(ctx, "owner", updated.ID, updated.Revision, "delete-notice-1"); err != nil {
		t.Fatal(err)
	}
	active, err := repo.Active(ctx, time.Now().UTC())
	if err != nil || len(active) != 0 {
		t.Fatalf("deleted notice still active: %+v %v", active, err)
	}
	events, err := rt.Events(ctx, notices.ModuleID, admin, 0, 10)
	if err != nil || len(events.Items) != 3 {
		t.Fatalf("expected 3 events (create/update/delete), got %+v %v", events, err)
	}
}
