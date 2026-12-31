// Current editor regressions, replacing the old site.js single-page admin tests.
const assert = require("node:assert/strict");
const { run, failure, settle } = require("./admin-harness.cjs");
const { openAdmin, FIXED_TIME } = require("./admin-entries-backend.cjs");
const button = (root, name) => [...root.querySelectorAll("button")].find(node => node.textContent.trim() === name);

async function autosaveSerializesEditsAndRetriesTheSameRequest() {
  const h = await openAdmin({ hash: "#/entries/edit/a", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha", body: "old" }] } });
  try {
    const gate = h.backend.gate("PUT", "/api/v1/admin/entries/:id", h.backend.handlers.save);
    h.edit("body", "first edit");
    await h.clock.advance(2000);
    assert.equal(gate.size, 1);
    h.edit("body", "second edit while saving");
    await h.clock.advance(2000);
    assert.equal(gate.size, 1, "only one save may be in flight");
    const first = gate.next();
    await first.release();
    assert.equal(gate.size, 1, "later typing is saved after the first request completes");
    const second = gate.next();
    assert.equal(second.request.body.body, "second edit while saving");
    assert.equal(second.request.body.revision, 2);
    await second.fail();
    assert.equal(h.field("body").value, "second edit while saving");
    assert.equal(h.saveState(), "error");
    h.submit(h.form); await settle();
    const retry = gate.next();
    assert.equal(retry.request.headers["idempotency-key"], second.request.headers["idempotency-key"]);
    assert.deepEqual(retry.request.body, second.request.body);
    await retry.release();
    assert.equal(h.saveState(), "saved");
    assert.equal(h.backend.entries[0].body, "second edit while saving");
    assert.equal(h.w.sessionStorage.getItem(h.draftKey("a")), null);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function newPageWorkflowCategoriesMarkdownAndSafePreview() {
  const h = await openAdmin({ hash: "#/entries/new/page", data: { categories: [{ id: "cat", name: "Guides", slug: "guides" }] } });
  try {
    h.edit("title", "Guides hub"); h.edit("slug", "guides-hub");
    h.type(h.field("page_template"), "builtin-section");
    h.click("#publish"); await settle();
    assert.match(h.status().textContent, /必須選擇一個分類/);
    assert.equal(h.api.calls("POST", "/api/v1/admin/entries").length, 0);
    h.type(h.$("#editor-page-category"), "cat");
    h.edit("body", "Heading"); h.field("body").setSelectionRange(7, 7);
    h.click(button(h.form.querySelector(".markdown-toolbar"), "副標題"));
    assert.equal(h.field("body").value, "## Heading");
    h.field("body").value = "code ``` code"; h.field("body").select();
    h.click(button(h.form.querySelector(".markdown-toolbar"), "程式碼"));
    assert.ok(h.field("body").value.startsWith("````\n"));
    h.api.on("POST", "/api/v1/admin/preview/session", () => failure(404, "not_found", "not_found"));
    h.api.on("POST", "/api/v1/admin/preview", () => ({ html: '<section data-page-template="builtin-section"><form><input value="preview"><button>save</button></form></section>' }));
    h.click('[data-editor-mode="preview"]'); await settle();
    const preview = h.$("#preview-content");
    assert.equal(preview.querySelector("form"), null);
    assert.equal(preview.querySelector("input").disabled, true);
    h.click('[data-editor-mode="write"]');
    h.submit(h.form); await settle();
    assert.equal(h.backend.entries.length, 1);
    const saved = h.backend.entries[0];
    assert.equal(saved.kind, "page"); assert.equal(saved.page_template, "builtin-section");
    assert.equal(saved.taxonomies[0].id, "cat");
    h.click("#publish"); await settle();
    assert.equal(saved.status, "published");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function revisionPagingKeepsDraftAndRejectsLateResponses() {
  const h = await openAdmin({ data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }, { id: "b", title: "Beta", slug: "beta" }] } });
  try {
    h.backend.revisions.set("a", Array.from({ length: 205 }, (_, n) => ({ id: "r" + n, entry_id: "a", title: "Revision " + n, created_at: FIXED_TIME })));
    await h.visit("entries/edit/a");
    assert.match(h.$('[data-editor-summary="revisions"]').textContent, /205/);
    h.edit("body", "unsaved while paging");
    const gate = h.backend.gate("GET", "/api/v1/admin/entries/:id/revisions", h.backend.handlers.revisions);
    h.click(button(h.$("#revisions"), "較早修訂")); await settle();
    await gate.next().release();
    assert.equal(h.field("body").value, "unsaved while paging");
    assert.match(h.$("#revisions").textContent, /Revision 20/);
    h.click(button(h.$("#revisions"), "較早修訂")); await settle();
    const stale = gate.next();
    h.click(button(h.$("#revisions"), "較新修訂")); await settle();
    await gate.next().release(); await stale.release();
    assert.match(h.$("#revisions").textContent, /Revision 0/);
    assert.doesNotMatch(h.$("#revisions").textContent, /Revision 40/);
    h.click(button(h.$("#revisions"), "較早修訂")); await settle();
    await gate.next().release(failure(503, "History offline"));
    assert.match(h.$("#revisions").textContent, /再按分頁重試/);
    assert.equal(h.$("#revisions").hasAttribute("aria-busy"), false);
    h.click(button(h.$("#revisions"), "較早修訂")); await settle();
    const previousEntry = gate.next();
    await h.visit("entries/edit/b"); await previousEntry.release();
    assert.equal(h.field("title").value, "Beta");
    assert.doesNotMatch(h.$("#revisions").textContent, /Revision 20/);
    h.assertNoErrors();
  } finally { h.close(); }
}

async function publicationSuccessRemainsSuccessWhenRefreshFails() {
  const h = await openAdmin({ hash: "#/entries/edit/a", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }] } });
  try {
    h.api.on("GET", "/api/v1/admin/entries/:id", () => failure(503, "refresh offline"));
    h.click("#publish"); await settle();
    assert.equal(h.backend.entries[0].status, "published");
    assert.equal(h.api.calls("POST", "/api/v1/admin/entries/a/publish").length, 1);
    assert.equal(h.saveState(), "saved");
    assert.match(h.status().textContent, /完成/);
    assert.doesNotMatch(h.status().textContent, /發佈失敗/);
    h.assertNoErrors();
  } finally { h.close(); }
}

async function conflictsAndSlowLoadsPreserveCurrentInput() {
  const h = await openAdmin({ hash: "#/entries/edit/a", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }, { id: "b", title: "Beta", slug: "beta" }] } });
  try {
    h.edit("body", "keep during conflict");
    h.backend.entries[0].revision++;
    h.submit(h.form); await settle();
    assert.equal(h.saveState(), "error"); assert.equal(h.field("body").value, "keep during conflict");
    assert.match(h.status().textContent, /衝突/);
    assert.ok(h.draft(h.draftKey("a")));
    const gate = h.backend.gate("GET", "/api/v1/admin/entries/:id", h.backend.handlers.detail);
    h.w.HoshikiAdmin.navigate("entries/edit/b"); await settle();
    const late = gate.next();
    h.w.HoshikiAdmin.navigate("entries/new/post"); await settle();
    await late.release();
    assert.equal(h.field("title").value, "");
    assert.notEqual(h.field("title").value, "Beta");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function mediaPickerAndLibraryApplyToTheCurrentEditor() {
  const h = await openAdmin({ hash: "#/entries/edit/a", data: {
    entries: [{ id: "a", title: "Alpha", slug: "alpha", body: "" }],
    media: [{ id: "picture", name: "Photo", mime: "image/png", url: "/media/picture/photo.png" }, { id: "document", name: "Notes", mime: "text/plain", url: "/media/document/notes.txt" }],
  } });
  try {
    h.click("#media-library-open"); await settle();
    const first = h.$('[data-media-id="picture"]');
    h.click(button(first, "插入正文")); await settle();
    assert.match(h.field("body").value, /!\[Photo\]\(\/media\/picture\/photo\.png\)/);
    assert.equal(h.$("#media-library").open, false);
    h.click("#media-library-open"); await settle();
    h.click(button(h.$('[data-media-id="picture"]'), "設為封面")); await settle();
    assert.equal(h.field("cover_media_id").value, "picture");
    h.click("#cover-remove"); assert.equal(h.field("cover_media_id").value, "");
    await h.visit("media/library");
    h.click(button(h.$('#admin-media-items [data-media-id="document"]'), "插入目前文章的下載連結")); await settle();
    assert.equal(h.w.HoshikiAdmin.currentRoute().route, "entries/editor");
    assert.match(h.field("body").value, /\[Notes\]\(\/media\/document\/notes\.txt\)/);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

// An address that names a deleted entry must not look like a new draft: the
// editor is replaced by an explanation with a way out; network errors keep the
// editor with its retry.
async function aMissingEntryShowsNotFoundInsteadOfABlankDraft() {
  const h = await openAdmin({ hash: "#/entries/edit/gone", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }] } });
  try {
    const missing = h.$("[data-editor-missing]");
    assert.equal(missing.hidden, false);
    assert.equal(h.text(missing.querySelector(".hk-empty__text")), "找不到這篇內容，可能已被刪除或沒有權限。");
    assert.equal(h.form.hidden, true, "no editable blank draft is offered for this address");
    assert.equal(h.w.HoshikiAdmin.editor.active(), false, "nothing is open, so the library offers no insert-into-editor buttons");
    assert.equal(h.document.activeElement, missing.querySelector(".hk-page__title"), "focus lands on the explanation");
    assert.ok(h.toasts().some(text => text.includes("找不到這篇內容，可能已被刪除或沒有權限。")));
    const back = missing.querySelector("[data-editor-missing-back]");
    const add = missing.querySelector("[data-editor-missing-new]");
    assert.equal(back.textContent.trim(), "回到列表"); assert.equal(back.getAttribute("href"), "#/entries/posts");
    assert.equal(add.textContent.trim(), "新增文章"); assert.equal(add.getAttribute("href"), "#/entries/new/post");
    assert.equal(add.hidden, false, "an owner may create entries");

    // Typing into the form that is not shown starts nothing: no autosave, no unsaved marker.
    h.edit("title", "typed anyway"); await h.clock.advance(2500);
    assert.equal(h.api.calls("POST", "/api/v1/admin/entries").length, 0, "no new post is created behind the panel");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);
    assert.equal(h.w.location.hash, "#/entries/edit/gone", "the address keeps naming the missing entry");

    // 新增文章 starts a real new draft and brings the editor back.
    h.click(add); await settle(10);
    assert.equal(h.w.location.hash, "#/entries/new/post");
    assert.equal(h.form.hidden, false); assert.equal(missing.hidden, true);
    assert.equal(h.field("title").value, "", "a new draft starts empty");
    assert.equal(h.$("#editor-state-badge").textContent, "未保存新稿");
    assert.equal(h.w.HoshikiAdmin.editor.active(), true);

    // Something is open now (even a new draft), so a missing address is refused
    // instead and the open text is kept, as before.
    await h.visit("entries/edit/gone");
    assert.equal(missing.hidden, true, "no panel over an open draft");
    assert.equal(h.form.hidden, false);
    h.assertNoErrors();
  } finally { h.close(); }
}

async function anExistingEntryReplacesTheNotFoundPanel() {
  const h = await openAdmin({ hash: "#/entries/edit/gone", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }] } });
  try {
    const missing = h.$("[data-editor-missing]");
    assert.equal(missing.hidden, false); assert.equal(h.form.hidden, true);
    await h.visit("entries/edit/a");
    assert.equal(missing.hidden, true); assert.equal(h.form.hidden, false);
    assert.equal(h.field("title").value, "Alpha");
    assert.equal(h.w.HoshikiAdmin.editor.active(), true);

    // With an entry open, a missing one is refused: the open text stays and the address goes back.
    h.edit("body", "unsaved text");
    await h.visit("entries/edit/gone");
    assert.equal(missing.hidden, true, "no panel over an open entry");
    assert.equal(h.field("body").value, "unsaved text");
    assert.equal(h.w.location.hash, "#/entries/edit/a");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function theNotFoundPanelOffersOnlyWhatTheMemberMayDo() {
  const h = await openAdmin({ identity: "author", me: { permissions: ["admin.access", "entries.edit_own"] }, hash: "#/entries/edit/gone", data: { entries: [] } });
  try {
    const missing = h.$("[data-editor-missing]");
    assert.equal(missing.hidden, false);
    assert.equal(h.$("[data-editor-missing-back]").hidden, false);
    assert.equal(h.$("[data-editor-missing-new]").hidden, true, "without entries.create there is no 新增文章");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function networkErrorsKeepTheEditorAndItsRetry() {
  let down = true;
  const h = await openAdmin({ hash: "#/entries/edit/a", data: { entries: [{ id: "a", title: "Alpha", slug: "alpha" }] }, routes(api, w, backend) {
    api.on("GET", "/api/v1/admin/entries/:id", (request, params) => (down ? failure(503, "offline") : backend.handlers.detail(request, params)));
  } });
  try {
    assert.equal(h.$("[data-editor-missing]").hidden, true, "an outage is not a missing entry");
    assert.equal(h.form.hidden, false, "the editor stays, as before");
    assert.match(h.status().textContent, /無法載入內容：offline/);
    const retry = button(h.status(), "重試");
    assert.ok(retry, "the retry button is offered");
    down = false; h.click(retry); await settle(10);
    assert.equal(h.field("title").value, "Alpha");
    assert.equal(h.form.hidden, false); assert.equal(h.$("[data-editor-missing]").hidden, true);
    h.assertNoErrors();
  } finally { h.close(); }
}

async function unpublishedChangesAndErrorRecovery() {
  let failSave = true;
  const h = await openAdmin({
    identity: "owner",
    hash: "#/entries/post",
    data: {
      entries: [
        { id: "pub-mod", title: "Login guide", slug: "login-guide", status: "published", body: "working body", working_revision_id: "rev-2", published_revision_id: "rev-1" },
        { id: "locked", title: "Restricted guide", slug: "restricted-guide", status: "draft" },
      ],
    },
    routes(api, w, backend) {
      api.on("GET", "/api/v1/admin/entries/:id", (request, params) => (params.id === "locked" ? failure(403, "沒有編輯權限") : backend.handlers.detail(request, params)));
      api.on("PUT", "/api/v1/admin/entries/:id", (request, params) => (failSave && params.id === "pub-mod" ? failure(503, "offline") : backend.handlers.save(request, params)));
    },
  });
  try {
    const badge = h.$('tr[data-entry-id="pub-mod"] .hk-badge--warn');
    assert.ok(badge && badge.textContent === "有未發佈修改", "list distinguishes published entries with unpublished working edits");

    await h.visit("entries/edit/pub-mod");
    assert.equal(h.$("#editor-state-badge").textContent, "已發佈 · 有未發佈修改");
    assert.equal(h.$("#editor-state-badge").dataset.unpublished, "true");
    assert.equal(h.$("#editor-save").textContent, "保存工作稿");

    h.edit("body", "updated working body");
    h.click("#editor-save"); await settle(10);
    assert.equal(h.saveState(), "error");
    assert.equal(h.field("body").value, "updated working body");
    const retrySave = button(h.status(), "重試保存");
    assert.ok(retrySave, "failed save offers an inline retry button");
    failSave = false;
    h.click(retrySave); await settle(10);
    assert.equal(h.saveState(), "saved");
    assert.match(h.status().textContent, /已保存工作稿/);

    h.click("#publish"); await settle(10);
    assert.equal(h.$("#editor-state-badge").textContent, "已發佈");
    assert.equal(h.$("#editor-state-badge").dataset.unpublished, undefined);

    let failPublish401 = true;
    const h401 = await openAdmin({
      hash: "#/entries/edit/pub-mod",
      data: { entries: [{ id: "pub-mod", title: "Login guide", slug: "login-guide", status: "draft", body: "body" }] },
      routes(api, w, backend) {
        api.on("POST", "/api/v1/admin/entries/:id/publish", (request, params) => (failPublish401 ? failure(401, "expired") : backend.handlers.action(request, params)));
      },
    });
    try {
      h401.click("#publish"); await settle(10);
      const relogin = h401.status().querySelector('a[href^="/login?"]');
      assert.ok(relogin && relogin.textContent === "在新分頁重新登入", "401 on entry action offers inline relogin link");
      failPublish401 = false;
      h401.click("#publish"); await settle(10);
      h401.assertNoErrors();
    } finally { h401.close(); }

    const h403 = await openAdmin({
      hash: "#/entries/edit/locked",
      routes(api) { api.on("GET", "/api/v1/admin/entries/:id", () => failure(403, "forbidden")); },
    });
    try {
      assert.equal(h403.$("[data-editor-missing]").hidden, false);
      assert.equal(h403.$("[data-editor-missing] .hk-page__title").textContent, "沒有編輯權限");
      h403.assertNoErrors();
    } finally { h403.close(); }
    h.assertNoErrors();
  } finally { h.close(); }
}

async function editorWorkspaceChromeTogglesAndToolbarPlugins() {
  const h = await openAdmin({
    hash: "#/entries/new/page",
    data: { categories: [{ id: "cat", name: "Guides", slug: "guides" }] },
  });
  try {
    // Plugin shortcodes mount inside the markdown toolbar instead of consuming a bottom row.
    assert.ok(h.form.querySelector(".markdown-toolbar #editor-plugins"), "plugin shortcodes should mount in the formatting toolbar");

    // Sidebar toggle hides and restores the inspector panel and persists preference.
    const sideToggle = h.$("[data-editor-side-toggle]");
    assert.equal(h.form.dataset.sideCollapsed, "false");
    assert.equal(sideToggle.getAttribute("aria-pressed"), "true");
    h.click(sideToggle);
    assert.equal(h.form.dataset.sideCollapsed, "true");
    assert.equal(sideToggle.getAttribute("aria-pressed"), "false");
    assert.equal(h.w.localStorage.getItem("hoshiki:admin:editor-side-collapsed"), "1");

    // Validation pointing to a sidebar field automatically re-opens a collapsed sidebar.
    h.edit("title", "Section page");
    h.edit("slug", "section-page");
    h.type(h.field("page_template"), "builtin-section");
    h.click("#publish");
    await settle();
    assert.equal(h.form.dataset.sideCollapsed, "false", "validation in the sidebar should re-open it");

    // Focus mode hides global topbar/sidebar and exits automatically when leaving the editor.
    const focusToggle = h.$("[data-editor-focus-toggle]");
    assert.ok(focusToggle.querySelector(".hk-icon--expand") && focusToggle.querySelector(".hk-icon--compress"), "focus toggle uses visual expand/compress icons");
    assert.equal(h.document.body.dataset.editorFocus, undefined);
    h.click(focusToggle);
    assert.equal(h.document.body.dataset.editorFocus, "true");
    assert.equal(focusToggle.getAttribute("aria-pressed"), "true");
    assert.match(focusToggle.getAttribute("aria-label") || "", /專注/);
    await h.visit("entries/posts");
    assert.equal(h.document.body.dataset.editorFocus, undefined, "leaving the editor must exit focus mode");

    // Multilingual band flag reflects whether translations are present.
    await h.visit("entries/new/post");
    const headBand = h.$("[data-editor-head-band]");
    assert.equal(headBand.dataset.multilingual, "false");
    const addSelect = h.$("[data-editor-lang-add]");
    addSelect.value = "en";
    addSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    assert.equal(headBand.dataset.multilingual, "true");
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

async function ctrlEnterConfirmTaxonomyPickersSchedulingAndPublicPreview() {
  const h = await openAdmin({
    hash: "#/entries/new/post",
    data: {
      categories: [{ id: "cat-1", name: "筆記", slug: "notes", count: 3 }],
      tags: [{ id: "tag-1", name: "Golang", slug: "golang", count: 5 }, { id: "tag-2", name: "Hoshiki", slug: "hoshiki", count: 2 }],
    },
  });
  try {
    h.edit("title", "編輯體驗升級測試");
    h.edit("body", "第一行\n第二行");

    // 1. Existing categories & tags are directly clickable and tags autocomplete on input.
    const catPoolBtn = [...h.$$('[data-taxonomy-picker="category"] .hk-tax-pool-chip')].find((b) => b.textContent.includes("筆記"));
    assert.ok(catPoolBtn, "existing category chip should be visible");
    h.click(catPoolBtn);
    assert.equal(h.field("categories").value, "筆記");

    const tagInput = h.$('[data-taxonomy-picker="tag"] .hk-tax-picker__input');
    tagInput.focus();
    tagInput.value = "Go";
    tagInput.dispatchEvent(new h.w.Event("input", { bubbles: true }));
    const suggestion = h.$('[data-taxonomy-picker="tag"] .hk-tax-picker__option');
    assert.ok(suggestion && suggestion.textContent.includes("Golang"), "tag autocomplete should suggest Golang");
    tagInput.dispatchEvent(new h.w.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    assert.equal(h.field("tags").value, "Golang");

    // 2. Real public preview session loads #preview-frame.
    h.click('[data-editor-mode="preview"]');
    await settle();
    const frame = h.$("#preview-frame");
    assert.equal(frame.hidden, false, "real public preview iframe should be visible");
    assert.match(frame.getAttribute("src") || "", /^\/admin\/preview\/prev-\d+\?embed=1$/);
    h.click('[data-editor-mode="write"]');

    // 3. Date + Time preset (+1h) enables scheduled publishing.
    h.click('[data-published-preset="+1h"]');
    assert.ok(h.$("[data-published-date]").value && h.$("[data-published-time]").value, "date and time inputs should both be populated");
    assert.equal(h.$("#schedule").hidden, false, "schedule button should appear for future timestamp");
    h.click("#schedule");
    await settle();
    assert.equal(h.backend.entries.length, 1);
    assert.equal(h.backend.entries[0].status, "scheduled");
    assert.ok(h.dialogs.confirms.some((m) => m.includes("定時發佈")), "schedule should ask for confirmation");

    // 4. Ctrl+Enter triggers publish with confirmation.
    const priorConfirms = h.dialogs.confirms.length;
    h.field("body").dispatchEvent(new h.w.KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true, cancelable: true }));
    await settle();
    assert.ok(h.dialogs.confirms.length > priorConfirms, "Ctrl+Enter must ask for confirmation before publishing");
    assert.equal(h.backend.entries[0].status, "published");
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally {
    h.close();
  }
}

run({ autosaveSerializesEditsAndRetriesTheSameRequest, newPageWorkflowCategoriesMarkdownAndSafePreview, revisionPagingKeepsDraftAndRejectsLateResponses, publicationSuccessRemainsSuccessWhenRefreshFails, conflictsAndSlowLoadsPreserveCurrentInput, mediaPickerAndLibraryApplyToTheCurrentEditor, aMissingEntryShowsNotFoundInsteadOfABlankDraft, anExistingEntryReplacesTheNotFoundPanel, theNotFoundPanelOffersOnlyWhatTheMemberMayDo, networkErrorsKeepTheEditorAndItsRetry, unpublishedChangesAndErrorRecovery, editorWorkspaceChromeTogglesAndToolbarPlugins, ctrlEnterConfirmTaxonomyPickersSchedulingAndPublicPreview });
