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

async function siteLayoutTaglineHeroButtonsAndI18nOverrides() {
  const h = await boot({
    classic: true,
    hash: "#/settings/home",
    routes(api) {
      api.on("GET", "/api/v1/admin/reading-settings", () => ({
        home_page_size: 7,
        archive_sort: "date",
        archive_direction: "desc",
        links_page_size: 24,
        open_external_new_tab: false,
        allow_external_target_override: true,
        comment_order: "oldest",
        allowed_comment_orders: ["oldest", "newest"],
        links_sort: "name",
        links_direction: "asc",
        allowed_links_sorts: ["name"],
        allow_links_direction_override: true,
        allow_links_category_filter: true,
        gravatar_enabled: false,
      }));
      api.on("GET", "/api/v1/admin/page-options", () => ({ items: [], total: 0, page: 1, page_size: 30 }));
      api.on("GET", "/api/v1/admin/site-layout", () => ({
        layout: {
          revision: 5,
          header_enabled: true,
          header_title: "Hoshiki",
          header_links: [{ label: "文章", url: "/" }],
          footer_enabled: true,
          footer_text: "© Hoshiki",
          footer_links: [],
          hero_links: [
            { label: "搜尋", url: "/search", icon: "search" },
            { label: "歸檔", url: "/archives/", icon: "archive" },
          ],
        },
        defaults: {
          site_title: "Hoshiki",
          site_tagline: "",
          site_description: "清夜澄明，以筆觀星。隨手記下程式、生活與一些想法。",
          friends_enabled: true,
        },
        ui_catalog: [
          { key: "sort_priority", group: "列表與排序篩選", label: "排序「置頂與優先級」", defaults: { "zh-Hant": "置頂與優先級", en: "Pinned & priority" } },
          { key: "toc_title", group: "文章閱讀與目錄", label: "目錄標題「文章目錄」", defaults: { "zh-Hant": "文章目錄", en: "Table of Contents" } },
        ],
        taxonomies: [{ id: "t1", kind: "category", slug: "tech", name: "技術" }],
        common_labels: { 歸檔: { en: "Archives", ja: "アーカイブ" }, 技術: { en: "Tech", ja: "技術" } },
        languages: ["zh-Hant", "zh", "en", "ja", "ko"],
      }));
      api.on("PUT", "/api/v1/admin/site-layout", (r) => ({ layout: { ...r.body, revision: 6 } }));
    },
  });
  try {
    const form = h.$("#admin-site-layout-form");
    assert.ok(form, "site layout form should exist");
    const descField = form.elements.namedItem("site_description");
    assert.match(descField.placeholder, /清夜澄明/, "config description should appear as placeholder");

    // Edit homepage description/slogan and English copy translation.
    h.type(descField, "新的站點標語：記錄想法與靈感。");
    const enCopyDesc = form.querySelector('[data-copy-tr-field="site_description"][data-copy-tr-lang="en"]');
    assert.ok(enCopyDesc, "English copy description input should exist");
    h.type(enCopyDesc, "New English slogan for notes.");

    // Click quick-add preset button (+ 關於) for hero links and add custom English label.
    const aboutPreset = form.querySelector('[data-hero-preset="about"]');
    assert.ok(aboutPreset, "hero preset button for about should exist");
    h.click(aboutPreset);
    const heroRows = h.$$("#site-layout-hero-links .hk-nav-item");
    assert.equal(heroRows.length, 3, "hero links should have 3 rows after preset click");
    const aboutEnLabel = heroRows[2].querySelector('[data-link-label-lang="en"]');
    h.type(aboutEnLabel, "About Me");

    // Override UI label (sort_priority) and category name (tech) in English.
    const sortInput = form.querySelector('[data-ui-label-key="sort_priority"][data-ui-label-lang="en"]');
    assert.ok(sortInput, "UI label override input for sort_priority should exist");
    h.type(sortInput, "Featured First");
    const taxInput = form.querySelector('[data-tax-slug="tech"][data-tax-lang="en"]');
    assert.ok(taxInput, "Taxonomy translation input for tech should exist");
    h.type(taxInput, "Engineering");

    h.submit(form);
    await settle();

    const saved = h.api.last("PUT", "/api/v1/admin/site-layout").body;
    assert.equal(saved.site_description, "新的站點標語：記錄想法與靈感。");
    assert.equal(saved.hero_links_enabled, true);
    assert.equal(saved.hero_links.length, 3);
    assert.equal(saved.hero_links[2].url, "/about/");
    assert.equal(saved.hero_links[2].icon, "about");
    assert.equal(saved.hero_links[2].labels.en, "About Me");
    assert.equal(saved.translations.en.site_description, "New English slogan for notes.");
    assert.equal(saved.ui_labels.en.sort_priority, "Featured First");
    assert.equal(saved.taxonomy_labels.tech.en, "Engineering");
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally {
    h.close();
  }
}

async function trashListAndEditorPermanentDelete() {
  const entries = [
    { id: "e-trash-1", kind: "post", slug: "test-trash-1", title: "Trash One", body: "Body 1", status: "trash", visibility: "public", revision: 2, author_id: "owner", author_name: "Owner", updated_at: "2026-12-26T00:00:00Z" },
    { id: "e-trash-2", kind: "post", slug: "test-trash-2", title: "Trash Two", body: "Body 2", status: "trash", visibility: "public", revision: 3, author_id: "owner", author_name: "Owner", updated_at: "2026-12-26T00:00:00Z" },
  ];
  const deleted = [];
  const restored = [];
  const h = await openAdmin({
    hash: "#/entries/posts",
    routes(api) {
      api.on("GET", "/api/v1/admin/entries", (r) => {
        const st = r.query.get("status") || "active";
        const items = st === "trash" ? entries.filter((e) => e.status === "trash") : entries.filter((e) => e.status !== "trash");
        return {
          items,
          total: items.length,
          page: 1,
          page_size: 20,
          scope: "all",
          can_view_all: true,
          taxonomies: [],
          counts: { active: entries.filter((e) => e.status !== "trash").length, published: 0, draft: 0, trash: entries.filter((e) => e.status === "trash").length },
        };
      });
      api.on("GET", /^\/api\/v1\/admin\/entries\/[^/]+$/, (r) => {
        const id = decodeURIComponent(r.path.split("/").pop());
        const found = entries.find((e) => e.id === id);
        return found ? { entry: found, revisions: [] } : { status: 404, body: { error: { code: "hoshiki.not_found" } } };
      });
      api.on("POST", /^\/api\/v1\/admin\/entries\/[^/]+\/restore$/, (r) => {
        const id = decodeURIComponent(r.path.split("/")[5]);
        const found = entries.find((e) => e.id === id);
        if (found) { found.status = "draft"; found.revision++; restored.push(id); }
        return found;
      });
      api.on("DELETE", /^\/api\/v1\/admin\/entries\/[^/]+$/, (r) => {
        const id = decodeURIComponent(r.path.split("/").pop());
        const idx = entries.findIndex((e) => e.id === id);
        if (idx >= 0) entries.splice(idx, 1);
        deleted.push(id);
        return { deleted: true, id };
      });
    },
  });
  try {
    h.click('[data-entry-status-tabs] [data-status="trash"]');
    await settle();
    const row1 = h.$('tr[data-entry-id="e-trash-1"]');
    assert.ok(row1, "trash row should render");
    const btnTexts = [...row1.querySelectorAll(".hk-row-actions button, .hk-row-actions a")].map((n) => n.textContent.trim());
    assert.deepEqual(btnTexts, ["還原", "編輯", "永久刪除"]);

    // Click Restore on row 1.
    const restoreBtn = [...row1.querySelectorAll("button")].find((b) => b.textContent.trim() === "還原");
    h.click(restoreBtn);
    await settle();
    assert.deepEqual(restored, ["e-trash-1"]);

    // Open row 2 in editor and confirm both permanent delete buttons are visible.
    h.click(h.$('tr[data-entry-id="e-trash-2"] .hk-cell-title'));
    await settle();
    assert.equal(h.$("#editor-delete-permanent").hidden, false, "bar permanent delete button should be visible for trashed entry");
    assert.equal(h.$("#delete-permanent").hidden, false, "menu permanent delete button should be visible for trashed entry");

    // Trigger permanent delete from editor bar and verify confirm dialog fired.
    h.click("#editor-delete-permanent");
    await settle();
    assert.ok(h.dialogs.confirms.some((m) => m.includes("Trash Two") && m.includes("無法復原")), "confirm dialog should be recorded for permanent delete");
    assert.deepEqual(deleted, ["e-trash-2"]);
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally {
    h.close();
  }
}

run({
  editorPasteUploadsAtCursorAndMultilingualAutoSlug,
  mediaGroupsAndMultiPackStickersAndDisabledModules,
  siteLayoutTaglineHeroButtonsAndI18nOverrides,
  trashListAndEditorPermanentDelete,
});
