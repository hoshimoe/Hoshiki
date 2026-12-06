// Smoke coverage for Hoshiki core UX upgrades:
// 1. Direct clipboard image paste at cursor without blocking prompts
// 2. Optional auto-slug on posts + multilingual version tabs
// 3. Media library groups filter & creation via custom HoshikiUI dialog
// 4. Multi-group sticker packs + 1-click sticker use
// 5. Settings/modules showing both active and disabled modules
const assert = require("node:assert/strict");
const { boot, run, settle } = require("./admin-harness.cjs");
const { openAdmin } = require("./admin-entries-backend.cjs");

async function editorPasteUploadsAtCursorAndMultilingualAutoSlug() {
  const h = await openAdmin({
    hash: "#/entries/new/post",
    routes(api) {
      api.on("POST", "/api/v1/admin/media", () => ({
        id: "m-paste-1",
        name: "pasted.png",
        url: "/media/m-paste-1/pasted.png",
        mime: "image/png",
        size: 128,
        created_at: "2026-12-06T00:00:00Z",
      }));
    },
  });
  try {
    // 1. Post slug is optional (not required) and body format dropdown is removed.
    assert.equal(h.field("slug").required, false, "post slug must be optional");
    assert.equal(h.field("format").tagName, "INPUT", "format selector should be hidden input");

    // 2. Direct clipboard image paste inserts Markdown at cursor without any native prompt.
    const body = h.field("body");
    h.edit("title", "多語言支援中心指南");
    h.edit("body", "開頭文字\n\n結尾文字");
    body.selectionStart = 5;
    body.selectionEnd = 5;
    const pngFile = new h.w.File(["png"], "image.png", { type: "image/png" });
    const pasteEvent = new h.w.Event("paste", { bubbles: true, cancelable: true });
    pasteEvent.clipboardData = {
      files: [pngFile],
      items: [{ kind: "file", type: "image/png", getAsFile: () => pngFile }],
    };
    body.dispatchEvent(pasteEvent);
    assert.equal(pasteEvent.defaultPrevented, true, "image paste should be intercepted");
    await settle();
    assert.equal(h.api.calls("POST", "/api/v1/admin/media").length, 1);
    assert.match(body.value, /!\[[^\]]*\]\(\/media\/m-paste-1\/pasted\.png\)/);

    // 3. Multilingual version tabs: add English version and save post with empty slug.
    h.type(h.field("language"), "zh-Hant");
    const addSelect = h.$("[data-editor-lang-add]");
    addSelect.value = "en";
    addSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    await settle();
    h.edit("title", "Multilingual Help Guide");
    h.edit("body", "English body content.");
    h.submit(h.form);
    await settle();

    const createReq = h.api.last("POST", "/api/v1/admin/entries");
    assert.ok(createReq, "expected POST /api/v1/admin/entries");
    assert.equal(createReq.body.slug, "", "empty slug should be allowed for auto-generation");
    assert.equal(createReq.body.language, "zh-Hant");
    assert.equal(createReq.body.title, "多語言支援中心指南");
    assert.equal(createReq.body.translations.length, 1);
    assert.equal(createReq.body.translations[0].lang, "en");
    assert.equal(createReq.body.translations[0].title, "Multilingual Help Guide");
    assert.equal(createReq.body.translations[0].body, "English body content.");
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally {
    h.close();
  }
}

async function mediaGroupsAndMultiPackStickersAndDisabledModules() {
  const groups = [{ id: "g1", name: "教學截圖", count: 1 }];
  const items = [
    { id: "m1", name: "guide.png", url: "/media/m1/guide.png", mime: "image/png", size: 512, group_id: "g1", group_name: "教學截圖", created_at: "2026-12-06T00:00:00Z" },
    { id: "m2", name: "misc.png", url: "/media/m2/misc.png", mime: "image/png", size: 512, group_id: "", group_name: "", created_at: "2026-12-06T00:00:00Z" },
  ];
  const packs = [
    { id: "default", name: "本站貼圖", is_default: true, count: 1 },
    { id: "p2", name: "星穹貼圖組", is_default: false, count: 1 },
  ];
  const emotesByPack = {
    default: [{ id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", label: "Smile", url: "/media/e1/s.png" }],
    p2: [{ id: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", label: "Wave", url: "/media/e2/w.png" }],
  };
  let copied = "";
  const h = await boot({
    classic: true,
    hash: "#/media/library",
    routes(api) {
      api.on("GET", "/api/v1/admin/media", (r) => {
        const g = r.query.get("group_id") || "";
        const filtered = g === "ungrouped" ? items.filter((x) => !x.group_id) : g ? items.filter((x) => x.group_id === g) : items;
        return { items: filtered, total: filtered.length, page: 1, limit: 24, groups, ungrouped: 1, groups_supported: true };
      });
      api.on("POST", "/api/v1/admin/media-groups", (r) => {
        const created = { id: "g2", name: r.body.name, count: 0 };
        groups.push(created);
        return created;
      });
      api.on("GET", "/api/v1/emotes/pack", (r) => {
        const pid = r.query.get("pack_id") || "default";
        const pack = packs.find((p) => p.id === pid) || packs[0];
        return {
          pack_id: pack.id,
          name: pack.name,
          is_default: pack.is_default,
          items: emotesByPack[pack.id] || [],
          total: (emotesByPack[pack.id] || []).length,
          page: 1,
          limit: 60,
          packs,
          multi_pack: true,
        };
      });
      api.on("GET", "/api/v1/admin/modules", () => ({
        storage: "external",
        items: [{ id: "notices", name: "公告通知", version: "1.0.0", description: "站點公告", collections: [] }],
        disabled: [{ id: "friends", name: "友情鏈接", version: "1.0.0", description: "友情鏈接模組", collections: [] }],
      }));
    },
  });
  try {
    h.w.navigator.clipboard = { writeText: async (txt) => { copied = txt; } };
    // Media library groups filter & create via HoshikiUI.prompt
    const groupBar = h.$("[data-media-groups]");
    assert.equal(groupBar.hidden, false, "media group bar should be visible");
    const g1Btn = [...groupBar.querySelectorAll("[data-media-group-tabs] button")].find((b) => b.textContent.includes("教學截圖"));
    assert.ok(g1Btn, "expected 教學截圖 filter button");
    h.click(g1Btn);
    await settle();
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 1);

    // Create a new media group using the custom <dialog data-hoshiki-dialog> prompt!
    h.dialogs.answers.push("公告配圖");
    const addGroupBtn = groupBar.querySelector("[data-media-group-add]");
    assert.ok(addGroupBtn, "expected + 新增分組 button");
    h.click(addGroupBtn);
    await settle();
    assert.equal(h.api.last("POST", "/api/v1/admin/media-groups").body.name, "公告配圖");

    // Multi-pack stickers & 1-click sticker use
    await h.go("media/stickers");
    const stickerRoot = h.$('[data-admin-view="media/stickers"]');
    const packBtn = [...stickerRoot.querySelectorAll("[data-emote-packs] button")].find((b) => b.textContent.includes("星穹貼圖組"));
    assert.ok(packBtn, "expected 星穹貼圖組 pack button");
    h.click(packBtn);
    await settle();
    const stickerUseBtn = stickerRoot.querySelector(".hk-sticker__pick");
    assert.ok(stickerUseBtn, "expected 1-click sticker button");
    h.click(stickerUseBtn);
    await settle();
    assert.equal(copied, ":emote_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:");

    // Modules view renders both enabled and disabled modules cleanly
    await h.go("settings/modules");
    const modView = h.$('[data-admin-view="settings/modules"]');
    assert.match(modView.textContent, /公告通知/);
    assert.match(modView.textContent, /友情鏈接/);
    assert.match(modView.textContent, /已停用/);
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally {
    h.close();
  }
}

run({
  editorPasteUploadsAtCursorAndMultilingualAutoSlug,
  mediaGroupsAndMultiPackStickersAndDisabledModules,
});
