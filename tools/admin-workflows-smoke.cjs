// Real rendered admin fixtures: replacements for the former single-page
// media/friends/reading/layout/access tests. Shell, comments and editor races
// live in their dedicated suites; these drive the remaining section scripts.
const assert = require("node:assert/strict");
const { boot, run, failure, deferred, settle, ALL_PERMISSIONS } = require("./admin-harness.cjs");
const READING = {
  home_page_size: 7, open_external_new_tab: false, allow_external_target_override: true,
  gravatar_enabled: true, default_cover_media_id: "", archive_sort: "date", archive_direction: "desc",
  comment_order: "oldest", allowed_comment_orders: ["oldest", "newest"], comment_page_size: 20, show_comment_time: false, show_exact_comment_time: true, comment_external_link_hint: true,
  links_page_size: 24, links_sort: "name", links_direction: "asc", allowed_links_sorts: ["name", "created", "category", "random"],
  allow_links_direction_override: true, allow_links_category_filter: true,
  post_url_prefix: "posts", post_slug_mode: "date_id",
};
const media = n => ({ id: "m" + n, name: "Media " + n, url: "/media/m" + n + "/picture.png", mime: "image/png", size: 1024, created_at: "2026-11-30T00:00:00Z" });
const friend = (id, extra = {}) => ({ id, revision: 1, name: "Friend " + id, url: "https://example.org/" + id, category: "Friends", description: "Description", avatar_url: "", icon_url: "", preview_url: "", rss_url: "https://example.org/feed.xml", card_template: "", sort_order: 1, visible: true, ...extra });
const button = (root, label) => [...root.querySelectorAll("button")].find(node => node.textContent.trim() === label);
const send = (h, form) => form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
// The media dropzone takes files from the chooser (change) or from a drop.
const chooseFiles = (h, files) => {
  const input = h.$("#admin-media-upload-form").elements.namedItem("file");
  Object.defineProperty(input, "files", { configurable: true, value: files });
  input.dispatchEvent(new h.w.Event("change", { bubbles: true }));
};
const dropFiles = (h, files, types = ["Files"]) => {
  const event = new h.w.Event("drop", { bubbles: true, cancelable: true });
  event.dataTransfer = { types, files };
  h.$("#admin-media-upload-form").dispatchEvent(event);
  return event;
};
// One permission checkbox of a role column of the role matrix; `card` is the
// column header ([data-role-card]) that holds the role's name, ID and default box.
const permissionBox = (h, card, permission) => h.$$('[data-role-matrix] input[name="permission"]').find(node => node.dataset.roleColumn === card.dataset.roleColumn && node.value === permission);
const picture = (h, name, size) => {
  const file = new h.w.File(["png"], name, { type: "image/png" });
  if (size !== undefined) Object.defineProperty(file, "size", { value: size });
  return file;
};

async function mediaPagingFiltersUploadAndSafeLinks() {
  const rows = Array.from({ length: 26 }, (_, n) => media(n));
  let upload;
  const h = await boot({ classic: true, hash: "#/media/library", routes(api) {
    api.on("GET", "/api/v1/admin/media", r => {
      const page = Number(r.query.get("page")); const limit = Number(r.query.get("limit"));
      const list = rows.filter(row => !r.query.get("q") || row.name.includes(r.query.get("q")));
      return { items: list.slice((page - 1) * limit, page * limit), total: list.length, page, limit };
    });
    api.on("POST", "/api/v1/admin/media", r => { upload = r; rows.unshift(media(99)); return rows[0]; });
  } });
  try {
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 24);
    h.click("#admin-media-more"); await settle();
    assert.deepEqual(h.$$("#admin-media-items [data-media-id]").map(n => n.dataset.mediaId), ["m24", "m25"]);
    h.click("#admin-media-prev"); await settle();
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 24, "pages replace tiles rather than append");
    const filters = h.$("#admin-media-filters");
    h.type(filters.elements.namedItem("q"), "Media 25"); send(h, filters); await settle();
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 1);
    assert.equal(h.api.last("GET", "/api/v1/admin/media").query.get("page"), "1");
    const older = deferred(); h.api.once("GET", "/api/v1/admin/media", () => older.promise);
    filters.elements.namedItem("q").value = "old"; send(h, filters); await settle();
    h.api.once("GET", "/api/v1/admin/media", () => ({ items: [media(77)], total: 1, page: 1, limit: 24 }));
    filters.elements.namedItem("q").value = "new"; send(h, filters); await settle();
    older.resolve({ items: [media(88)], total: 1, page: 1, limit: 24 }); await settle();
    assert.equal(h.$("#admin-media-items [data-media-id]").dataset.mediaId, "m77", "late filter results do not replace current media");
    // Choosing a file uploads it at once; there is no separate upload button.
    const form = h.$("#admin-media-upload-form");
    assert.equal(form.querySelector('[type="submit"]'), null);
    const reads = h.api.calls("GET", "/api/v1/admin/media").length;
    chooseFiles(h, [new h.w.File(["png"], "fresh.png", { type: "image/png" })]); await settle();
    assert.equal(upload.body.get("file").name, "fresh.png");
    assert.equal(upload.headers["x-csrf-token"], "fixture-csrf");
    assert.equal(upload.headers["content-type"], undefined, "browser supplies the multipart boundary");
    assert.equal(h.api.calls("GET", "/api/v1/admin/media").length, reads + 1, "the library is read once after the upload");
    assert.equal(h.api.last("GET", "/api/v1/admin/media").query.get("page"), "1");
    assert.equal(form.elements.namedItem("file").value, "", "the field is cleared so the same file can be chosen again");
    assert.equal(h.text("#admin-media-status"), "已上傳 1 個檔案。");
    h.api.once("GET", "/api/v1/admin/media", () => ({ items: [{ ...media(1), url: "javascript:alert(1)", name: "<img src=x onerror=alert(1)>" }], total: 1, page: 1, limit: 24 }));
    h.click("#admin-media-refresh"); await settle();
    assert.equal(h.$("#admin-media-items a"), null);
    assert.equal(h.$("#admin-media-items img[onerror]"), null);
    assert.match(h.text("#admin-media-items"), /<img src=x/);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

// A library whose uploads the test steers: on(name) answers one file's POST.
async function bootMediaUploads(on = () => undefined) {
  const rows = [media(1)];
  const h = await boot({ classic: true, hash: "#/media/library", routes(api) {
    api.on("GET", "/api/v1/admin/media", r => ({ items: rows, total: rows.length, page: Number(r.query.get("page")), limit: 24 }));
    api.on("POST", "/api/v1/admin/media", r => {
      const name = r.body.get("file").name;
      const answer = on(name);
      if (answer !== undefined) return answer;
      rows.unshift({ ...media(rows.length + 1), id: "up-" + name, name });
      return rows[0];
    });
  } });
  h.uploads = () => h.api.calls("POST", "/api/v1/admin/media").map(r => r.body.get("file").name);
  h.reads = () => h.api.calls("GET", "/api/v1/admin/media").length;
  return h;
}

async function severalFilesUploadOneByOneWithProgressAndOneSummary() {
  const second = deferred();
  const h = await bootMediaUploads(name => (name === "b.png" ? second.promise : undefined));
  try {
    const form = h.$("#admin-media-upload-form"); const input = form.elements.namedItem("file");
    const choose = h.$("[data-dropzone-choose]");
    assert.equal(input.multiple, true, "the chooser takes several files");
    assert.equal(input.required, false); assert.equal(choose.type, "button"); assert.equal(choose.textContent.trim(), "選擇檔案");
    // 選擇檔案 opens the chooser; the dropzone label itself stays clickable.
    let opened = 0; input.click = () => { opened++; };
    h.click(choose); assert.equal(opened, 1);
    const readsBefore = h.reads();

    chooseFiles(h, [picture(h, "a.png"), picture(h, "b.png"), picture(h, "c.png")]); await settle();
    assert.deepEqual(h.uploads(), ["a.png", "b.png"], "files go one after another; c waits for b");
    assert.equal(h.text("#admin-media-status"), "正在上傳 2/3：b.png");
    assert.equal(h.text("[data-dropzone-file]"), "正在上傳 2/3：b.png", "the progress is repeated beside the button");
    assert.equal(h.$("#admin-media-status").dataset.state, "saving");
    assert.equal(choose.disabled, true); assert.equal(input.disabled, true);
    assert.equal(form.getAttribute("aria-busy"), "true");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), true, "leaving the page while files wait is confirmed");
    assert.equal(h.reads(), readsBefore, "the library is not read between files");
    h.click(choose); assert.equal(opened, 1, "a disabled chooser does not open");

    // New drops are ignored while a batch runs, but the browser must not open the file.
    const ignored = dropFiles(h, [picture(h, "late.png")]); await settle();
    assert.equal(ignored.defaultPrevented, true);
    assert.deepEqual(h.uploads(), ["a.png", "b.png"]);
    assert.ok(h.toasts().some(text => text.startsWith("正在上傳檔案，請等這一批完成後再加入。")));
    assert.equal(h.text("#admin-media-status"), "正在上傳 2/3：b.png", "the progress line is not replaced");

    second.resolve({ ...media(50), id: "up-b", name: "b.png" }); await settle(10);
    assert.deepEqual(h.uploads(), ["a.png", "b.png", "c.png"]);
    assert.equal(h.text("#admin-media-status"), "已上傳 3 個檔案。");
    assert.equal(h.$("#admin-media-status").dataset.state, "saved");
    assert.equal(h.text("[data-dropzone-file]"), "");
    assert.ok(h.toasts().some(text => text.startsWith("已上傳 3 個檔案。")));
    assert.equal(h.reads(), readsBefore + 1, "page 1 is read once, at the end");
    assert.equal(h.api.last("GET", "/api/v1/admin/media").query.get("page"), "1");
    assert.equal(choose.disabled, false); assert.equal(input.disabled, false);
    assert.equal(form.hasAttribute("aria-busy"), false);
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function oversizeFilesAreSkippedAndServerErrorsDoNotStopTheBatch() {
  const h = await bootMediaUploads(name => (name === "bad.png" ? failure(422, "invalid") : name === "down.png" ? failure(503, "storage offline") : undefined));
  try {
    const readsBefore = h.reads();
    chooseFiles(h, [picture(h, "one.png"), picture(h, "huge.png", 10 * 1024 * 1024 + 1), picture(h, "bad.png"), picture(h, "down.png"), picture(h, "two.png")]); await settle(12);
    assert.deepEqual(h.uploads(), ["one.png", "bad.png", "down.png", "two.png"], "the oversize file is never sent; a failure does not stop the rest");
    assert.equal(h.text("#admin-media-status"), "已上傳 2 個檔案，3 個失敗：huge.png（超過 10 MB，已略過）、bad.png（檔案格式不支援或內容無效）、down.png（storage offline）。");
    assert.equal(h.$("#admin-media-status").dataset.state, "error");
    assert.ok(h.toasts().some(text => text.startsWith("已上傳 2 個檔案，3 個失敗：huge.png、bad.png、down.png。")), "the toast names the failures");
    assert.equal(h.$("[data-admin-toasts] .hk-toast--error") !== null, true);
    assert.equal(h.reads(), readsBefore + 1, "one reload for the whole batch");
    assert.equal(h.$("#admin-media-upload-form").elements.namedItem("file").disabled, false);

    // With many failures only the first few are named.
    chooseFiles(h, ["p", "q", "r", "s", "t"].map(n => picture(h, n + ".png", 11 * 1024 * 1024))); await settle();
    assert.equal(h.text("#admin-media-status"), "沒有檔案上傳成功，5 個失敗：p.png（超過 10 MB，已略過）、q.png（超過 10 MB，已略過）、r.png（超過 10 MB，已略過），另有 2 個。");
    assert.equal(h.uploads().length, 4, "nothing was sent");
    assert.equal(h.reads(), readsBefore + 1, "nothing uploaded, so nothing to reload");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function droppedFilesUploadAtOnceAndOtherDragsAreLeftAlone() {
  const h = await bootMediaUploads();
  try {
    const form = h.$("#admin-media-upload-form");
    const enter = (types) => { const event = new h.w.Event("dragenter", { bubbles: true, cancelable: true }); event.dataTransfer = { types }; form.dispatchEvent(event); return event; };
    assert.equal(enter(["text/plain"]).defaultPrevented, false, "dragging text is not a file drop");
    assert.equal(form.dataset.dragover, undefined);
    assert.equal(enter(["Files"]).defaultPrevented, true);
    assert.equal(form.dataset.dragover, "true");
    const text = dropFiles(h, [], ["text/plain"]); await settle();
    assert.equal(text.defaultPrevented, false); assert.deepEqual(h.uploads(), []);

    const drop = dropFiles(h, [picture(h, "one.png"), picture(h, "two.png")]); await settle(10);
    assert.equal(drop.defaultPrevented, true);
    assert.equal(form.dataset.dragover, undefined, "the highlight ends with the drop");
    assert.deepEqual(h.uploads(), ["one.png", "two.png"], "no confirmation step, no one-file limit");
    assert.equal(h.text("#admin-media-status"), "已上傳 2 個檔案。");
    assert.ok(!h.toasts().some(message => message.includes("一次只能上傳一個檔案")));
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function anEndedSessionStopsTheBatchAndSaysSo() {
  const h = await bootMediaUploads(name => (name === "two.png" ? failure(401, "expired") : undefined));
  try {
    chooseFiles(h, [picture(h, "one.png"), picture(h, "two.png"), picture(h, "three.png"), picture(h, "four.png")]); await settle(10);
    assert.deepEqual(h.uploads(), ["one.png", "two.png"], "every later file would fail the same way");
    assert.equal(h.text("#admin-media-status"), "已上傳 1 個檔案，1 個失敗：two.png（登入狀態已過期，請重新登入。）。另有 2 個檔案尚未上傳，請重新登入後再試。");
    assert.equal(h.$("[data-session-banner]").hidden, false, "the shared expiry banner is shown");
    assert.equal(h.$("[data-dropzone-choose]").disabled, false, "the chooser comes back for a later try");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function friendsCRUDConflictsAndUnknownOutcomeRetry() {
  const records = [friend("a")]; let failCreate = true; let failUpdate = false;
  const h = await boot({ classic: true, hash: "#/links/list", routes(api) {
    api.on("GET", "/api/v1/admin/links", () => ({ items: records, total: records.length, page: 1, limit: 20 }));
    api.on("GET", "/api/v1/admin/links/:id", (_r,p) => records.find(r => r.id === p.id));
    api.on("PUT", "/api/v1/admin/links/:id", (r,p) => failUpdate ? failure(409, "conflict") : Object.assign(records.find(v => v.id === p.id), r.body, { revision: r.body.revision + 1 }));
    api.on("POST", "/api/v1/admin/links", r => { if (failCreate) return new Error("connection lost"); const item = friend("new", r.body); records.push(item); return item; });
    api.on("DELETE", "/api/v1/admin/links/:id", (_r,p) => { records.splice(records.findIndex(v => v.id === p.id),1); return {}; });
  } });
  try {
    const form = h.$("#admin-link-form"); const field = name => form.elements.namedItem(name);
    h.click("#admin-links-list .hk-cell-title"); await settle();
    assert.equal(field("rss_url").value, "https://example.org/feed.xml");
    h.type(field("name"), "Updated"); h.type(field("rss_url"), "https://example.org/new.xml");
    failUpdate = true; send(h, form); await settle();
    assert.equal(field("name").value, "Updated"); assert.match(h.text("#admin-link-status"), /輸入已保留/);
    assert.equal(h.$("#admin-link-dialog").open, true);
    failUpdate = false; send(h, form); await settle();
    assert.equal(records[0].name, "Updated"); assert.equal(records[0].rss_url, "https://example.org/new.xml");
    assert.equal(records[0].revision, 2); assert.equal(h.$("#admin-link-dialog").open, false);
    h.click("#admin-link-new"); h.type(field("name"), "New friend"); h.type(field("url"), "https://new.example/");
    h.type(field("card_template"), ""); send(h, form); await settle();
    const first = h.api.last("POST", "/api/v1/admin/links");
    assert.match(h.text("#admin-link-status"), /無法確認保存結果/);
    assert.equal(field("name").disabled, true, "uncertain outcome locks the payload");
    await h.go("settings/tools", { wait: false }); await settle(); assert.equal(h.route().route, "links/list", "cannot abandon an uncertain create");
    failCreate = false; send(h, form); await settle();
    const retry = h.api.last("POST", "/api/v1/admin/links");
    assert.equal(retry.headers["idempotency-key"], first.headers["idempotency-key"]); assert.deepEqual(retry.body, first.body);
    assert.equal(records.length, 2); assert.equal(h.$("#admin-link-dialog").open, false);
    h.click(h.$('[data-link-id="new"] .hk-cell-title')); await settle(); h.click("#admin-link-delete"); await settle();
    assert.deepEqual(h.api.last("DELETE", "/api/v1/admin/links/new").body, { revision: 1 }); assert.equal(records.length, 1);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function friendExpiredSessionOffersAnAccessibleReturn() {
  const h = await boot({ classic: true, hash: "#/links/list", me: { permissions: ["admin.access", "links.manage"] }, routes(api) {
    api.on("GET", "/api/v1/admin/links", () => ({ items: [], total: 0, page: 1, limit: 20 }));
    api.on("POST", "/api/v1/admin/links", () => failure(401, "expired"));
  } });
  try {
    h.click("#admin-link-new"); const form = h.$("#admin-link-form");
    h.type(form.elements.namedItem("name"), "Friend"); h.type(form.elements.namedItem("url"), "https://example.org/");
    send(h, form); await settle();
    const link = h.$("#admin-link-status a"); assert.ok(link); assert.equal(link.target, "_blank");
    assert.equal(new URL(link.href).searchParams.get("return"), "/admin#/links/list");
    assert.equal(form.elements.namedItem("name").value, "Friend");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function settingsCardsRetryKeepScopesAndDirtyInput() {
  let reading = { ...READING }; let readFails = true;
  const h = await boot({ classic: true, hash: "#/settings/reading", routes(api) {
    api.on("GET", "/api/v1/admin/reading-settings", () => readFails ? failure(503, "offline") : reading);
    api.on("PUT", "/api/v1/admin/reading-settings", r => (reading = { ...reading, ...r.body }));
    api.on("GET", "/api/v1/admin/site-layout", () => ({ layout: { revision: 1, header_enabled: true, header_title: "Blog", header_links: [], footer_enabled: false, footer_text: "", footer_links: [], home_page_id: "" } }));
    api.on("GET", "/api/v1/admin/page-options", () => ({ items: [], total: 0, page: 1, limit: 20 }));
  } });
  try {
    const form = h.$("#admin-reading-policy"); const field = name => form.elements.namedItem(name);
    assert.equal(field("gravatar_enabled").disabled, true);
    readFails = false; h.click(form.querySelector("[data-settings-retry]")); await settle();
    assert.equal(field("gravatar_enabled").disabled, false);
    h.type(field("open_external_new_tab"), true); await h.go("settings/home"); await h.go("settings/reading");
    assert.equal(field("open_external_new_tab").checked, true, "visiting another settings card keeps edits");
    h.type(field("post_url_prefix"), "admin"); send(h, form); await settle();
    assert.match(h.text("#admin-reading-policy-status"), /保留路徑/);
    assert.equal(h.api.calls("PUT", "/api/v1/admin/reading-settings").length, 0, "reserved prefix rejected client-side");
    h.type(field("post_url_prefix"), "/Blog/Posts/");
    send(h, form); await settle();
    assert.deepEqual(Object.keys(h.api.last("PUT", "/api/v1/admin/reading-settings").body).sort(), ["allow_external_target_override", "archive_direction", "archive_sort", "future_publish_policy", "gravatar_enabled", "open_external_new_tab", "post_slug_mode", "post_url_prefix"]);
    assert.equal(reading.post_url_prefix, "blog/posts");
    assert.equal(h.document.body.dataset.postUrlPrefix, "blog/posts");
    assert.equal(reading.home_page_size, 7); assert.equal(reading.comment_page_size, 20);
    await h.go("settings/home"); h.type("#home-page-size", "31"); h.click("#reading-settings-save"); await settle();
    assert.match(h.text("#reading-settings-status"), /1.*30/); assert.equal(reading.home_page_size, 7);
    h.type("#home-page-size", "11"); h.click("#reading-settings-save"); await settle();
    assert.deepEqual(h.api.last("PUT", "/api/v1/admin/reading-settings").body, { home_page_size: 11 });
    await h.go("links/settings"); const links = h.$("#admin-links-display");
    h.type(links.elements.namedItem("links_page_size"), "40"); send(h, links); await settle();
    assert.equal(reading.links_page_size, 40); assert.equal(reading.home_page_size, 11);
    assert.deepEqual(Object.keys(h.api.last("PUT", "/api/v1/admin/reading-settings").body).sort(), ["allow_links_category_filter", "allow_links_direction_override", "allowed_links_sorts", "links_direction", "links_page_size", "links_sort"]);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function layoutValidationOrderingConflictAndPageReferences() {
  let conflict = true;
  const layout = { revision: 4, header_enabled: true, header_title: "Blog", header_links: [{ label: "Archives", url: "/archives/", group: "Read" }], footer_enabled: true, footer_text: "Footer", footer_links: [], home_page_id: "draft" };
  const h = await boot({ classic: true, hash: "#/settings/home", routes(api) {
    api.on("GET", "/api/v1/admin/reading-settings", () => READING);
    api.on("GET", "/api/v1/admin/site-layout", () => ({ layout }));
    api.on("GET", "/api/v1/admin/page-options", () => ({ items: [{ id: "draft", title: "Home draft", path: "/home/", published: false }], total: 1, page: 1, limit: 20 }));
    api.on("PUT", "/api/v1/admin/site-layout", r => conflict ? failure(409, "changed") : { layout: { ...r.body, revision: 5 } });
  } });
  try {
    assert.equal(h.$("#site-layout-home-page").value, "draft"); assert.match(h.text("#site-layout-home-hint"), /草稿|撤下/);
    h.click("#site-layout-add-header-link"); const row = h.$$("#site-layout-header-links .hk-nav-item").at(-1);
    h.type(row.querySelector("[data-link-label]"), "Unsafe"); h.type(row.querySelector("[data-link-url]"), "javascript:alert(1)");
    const form = h.$("#admin-site-layout-form"); send(h, form); await settle();
    assert.equal(h.api.calls("PUT", "/api/v1/admin/site-layout").length, 0);
    h.type(row.querySelector("[data-link-url]"), "https://safe.example/"); h.type(row.querySelector("[data-link-group]"), "Read");
    h.click(row.querySelector("[data-link-up]")); send(h, form); await settle();
    assert.match(h.text("#site-layout-status"), /編輯內容已保留/);
    assert.equal(h.$("#site-layout-header-links [data-link-label]").value, "Unsafe");
    conflict = false; send(h, form); await settle();
    const saved = h.api.last("PUT", "/api/v1/admin/site-layout").body;
    assert.equal(saved.revision, 4); assert.equal(saved.home_page_id, "draft");
    assert.deepEqual(saved.header_links.map(v => v.label), ["Unsafe", "Archives"]);
    assert.equal(saved.header_links[0].group, "Read"); assert.equal(h.$("#site-layout-dirty").hidden, true);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function roleValidationCASAndConflictPreservesDraft() {
  let conflict = true; const policy = { revision: 8, roles: [{ id: "admin", name: "Administrator", permissions: ["admin.access", "roles.manage"] }], default_role_ids: [] };
  const h = await boot({ classic: true, hash: "#/roles/groups", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy, permissions: ["admin.access", "roles.manage", "comments.reply"] }));
    api.on("PUT", "/api/v1/admin/roles", r => conflict ? failure(409, "changed") : { policy: { ...r.body, revision: 9 } });
  } });
  try {
    h.click("#role-add"); const card = h.$$("[data-role-card]").at(-1); const form = h.$("#role-form");
    h.type(card.querySelector('[name="name"]'), "Replies"); h.type(card.querySelector('[name="id"]'), "admin");
    send(h, form); await settle(); assert.match(h.text("#role-status"), /重複/); assert.equal(h.api.calls("PUT", "/api/v1/admin/roles").length, 0);
    h.type(card.querySelector('[name="id"]'), "replier"); h.type(permissionBox(h, card, "comments.reply"), true);
    h.type(card.querySelector('[name="default"]'), true); send(h, form); await settle();
    assert.equal(card.querySelector('[name="name"]').value, "Replies"); assert.match(h.text("#role-status"), /重新整理/);
    conflict = false; send(h, form); await settle();
    const write = h.api.last("PUT", "/api/v1/admin/roles");
    assert.equal(write.body.revision, 8); assert.deepEqual(write.body.default_role_ids, ["replier"]);
    assert.deepEqual(write.body.roles[1].permissions, ["comments.reply"]); assert.equal(write.headers["x-csrf-token"], "fixture-csrf");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false); h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

// ----- The role matrix: role groups are columns, permissions are rows -----

const CATALOG_ORDER = ["entries.create", "entries.edit_own", "entries.edit_all", "entries.publish", "comments.create", "comments.reply", "comments.moderate", "members.restrict", "media.manage", "emotes.manage", "links.manage", "settings.manage", "admin.access", "roles.manage", "data.export"];
const matrixPolicy = () => ({ revision: 3, default_role_ids: ["member"], roles: [
  { id: "admin", name: "管理員", permissions: ALL_PERMISSIONS.slice() },
  { id: "editor", name: "編輯", permissions: ["admin.access", "entries.create", "entries.edit_own", "media.manage"] },
  { id: "member", name: "一般成員", permissions: ["comments.create", "comments.reply"] },
] });
async function bootRoles(policy, { permissions = ALL_PERMISSIONS, save } = {}) {
  return boot({ classic: true, hash: "#/roles/groups", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy, permissions }));
    api.on("PUT", "/api/v1/admin/roles", r => (save ? save(r) : { policy: { ...r.body, revision: r.body.revision + 1 } }));
  } });
}
const heads = h => h.$$("[data-role-matrix] [data-role-card]");
const cellsOf = (h, card) => h.$$('[data-role-matrix] input[name="permission"]').filter(node => node.dataset.roleColumn === card.dataset.roleColumn);
const rolePuts = h => h.api.calls("PUT", "/api/v1/admin/roles");

async function permissionsAreRowsInCategoriesAndRolesAreColumns() {
  const h = await bootRoles(matrixPolicy());
  try {
    const table = h.$("[data-role-matrix]");
    assert.equal(table.classList.contains("hk-table"), false, "the narrow-screen card layout of the data tables must not apply");
    assert.equal(table.closest(".hk-matrix-wrap").getAttribute("role"), "region");
    assert.equal(table.closest(".hk-matrix-wrap").getAttribute("aria-label"), "角色組與權限對照表");
    assert.match(h.text(table.querySelector("caption")), /每一欄是一個角色組，每一列是一項權限/);
    assert.equal(h.text(table.querySelector(".hk-matrix__corner")), "權限");

    // Rows: the categories in their order, each permission with its label and key.
    assert.deepEqual(h.$$("tbody th[scope='rowgroup']", table).map(node => h.text(node)), ["內容", "留言與成員", "媒體", "網站", "後臺與系統"]);
    assert.deepEqual(h.$$("tbody tr[data-permission]", table).map(row => row.dataset.permission), CATALOG_ORDER);
    const first = h.$("tr[data-permission='entries.create'] th", table);
    assert.equal(first.scope, "row"); assert.equal(h.text(first), "建立文章"); assert.equal(first.title, "entries.create");
    assert.ok(h.$$("tr[data-permission]", table).every(row => row.querySelectorAll("input[name='permission']").length === 3), "one box per role in every row");

    // Columns: name, ID, default and remove live in the column header.
    const cards = heads(h);
    assert.deepEqual(cards.map(card => card.querySelector('[name="name"]').value), ["管理員", "編輯", "一般成員"]);
    assert.deepEqual(cards.map(card => card.querySelector('[name="id"]').value), ["admin", "editor", "member"]);
    assert.deepEqual(cards.map(card => card.querySelector('[name="default"]').checked), [false, false, true]);
    assert.deepEqual(cards.map(card => h.text(card.querySelector("[data-role-remove]"))), ["移除此角色組", "移除此角色組", "移除此角色組"]);
    assert.deepEqual([...cards[0].querySelectorAll("label")].map(node => h.text(node.querySelector("span"))), ["顯示名稱", "角色 ID", "新成員預設加入"]);
    assert.ok(cards.every(card => card.querySelector('[name="id"]').readOnly), "a saved role keeps its ID");
    assert.match(cards[0].querySelector('[name="id"]').title, /不能修改/);
    assert.ok(cards.every(card => card.scope === "col"));

    // The boxes show each role's permissions and are named after role and permission.
    const granted = card => cellsOf(h, card).filter(box => box.checked).map(box => box.value);
    assert.deepEqual(granted(cards[0]), CATALOG_ORDER);
    assert.deepEqual(granted(cards[1]), ["entries.create", "entries.edit_own", "media.manage", "admin.access"]);
    assert.deepEqual(granted(cards[2]), ["comments.create", "comments.reply"]);
    assert.equal(permissionBox(h, cards[1], "entries.create").getAttribute("aria-label"), "編輯：建立文章");
    assert.equal(cards[1].getAttribute("aria-label"), "角色組：編輯");
    assert.equal(cards[1].querySelector("[data-role-remove]").getAttribute("aria-label"), "移除角色組：編輯");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function aNewRoleIsEditableAndTheMatrixFollowsIt() {
  const h = await bootRoles(matrixPolicy());
  try {
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);
    h.click("#role-add");
    const cards = heads(h); const card = cards.at(-1);
    assert.equal(cards.length, 4);
    assert.equal(card.querySelector('[name="id"]').readOnly, false, "only a new role's ID can be typed");
    assert.equal(h.document.activeElement, card.querySelector('[name="name"]'), "focus goes to the new column's name");
    assert.equal(cellsOf(h, card).length, 15); assert.ok(cellsOf(h, card).every(box => !box.checked));
    assert.ok(h.$$("[data-role-matrix] .hk-matrix__fill").every(fill => fill.colSpan === 4), "category rows span the new column");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), true); assert.equal(h.$("#role-form").dataset.dirty, "true");
    assert.equal(h.text("#role-status"), "角色組有尚未保存的變更。");
    // The names for assistive technology follow what is typed.
    assert.equal(card.getAttribute("aria-label"), "角色組：新角色組");
    h.type(card.querySelector('[name="name"]'), "Replies");
    assert.equal(card.getAttribute("aria-label"), "角色組：Replies");
    assert.equal(permissionBox(h, card, "comments.reply").getAttribute("aria-label"), "Replies：回覆留言");
    assert.equal(card.querySelector("[data-role-remove]").getAttribute("aria-label"), "移除角色組：Replies");
    h.assertNoErrors();
  } finally { h.close(); }
}

async function unknownPermissionsAndArbitraryRoleIDsRoundTrip() {
  const odd = 'ops "night" [x] \\ ; 値班';
  const policy = { revision: 5, default_role_ids: [odd], roles: [
    { id: odd, name: "值班", permissions: ["admin.access", "roles.manage", "reports.view"] },
    { id: "日本語 ID", name: "日本語", permissions: ["comments.create"] },
  ] };
  const h = await bootRoles(policy, { permissions: [...ALL_PERMISSIONS, "reports.view"] });
  try {
    const table = h.$("[data-role-matrix]");
    assert.deepEqual(h.$$("tbody th[scope='rowgroup']", table).map(node => h.text(node)), ["內容", "留言與成員", "媒體", "網站", "後臺與系統", "其他"], "permissions the page does not know are listed last");
    assert.equal(h.text(h.$("tr[data-permission='reports.view'] th", table)), "reports.view");
    const [first, second] = heads(h);
    assert.equal(first.querySelector('[name="id"]').value, odd);
    assert.equal(first.querySelector('[name="default"]').checked, true);
    assert.equal(permissionBox(h, first, "reports.view").checked, true);

    // Saving untouched sends every ID exactly as it came.
    send(h, h.$("#role-form")); await settle();
    const body = rolePuts(h).at(-1).body;
    assert.equal(body.revision, 5);
    assert.deepEqual(body.roles.map(role => role.id), [odd, "日本語 ID"]);
    assert.deepEqual(body.roles[0].permissions, ["admin.access", "roles.manage", "reports.view"]);
    assert.deepEqual(body.default_role_ids, [odd]);

    // A new role may not reuse such an ID; surrounding spaces never count.
    h.click("#role-add"); const added = heads(h).at(-1);
    h.type(added.querySelector('[name="name"]'), "Copy"); h.type(added.querySelector('[name="id"]'), "  " + odd + "  ");
    send(h, h.$("#role-form")); await settle();
    assert.equal(h.text("#role-status"), `角色 ID「${odd}」重複，請改用不同的 ID。`);
    assert.equal(h.document.activeElement, added.querySelector('[name="id"]'), "focus goes to the ID that needs changing");
    h.type(added.querySelector('[name="id"]'), "  spaced  "); send(h, h.$("#role-form")); await settle();
    assert.deepEqual(rolePuts(h).at(-1).body.roles.map(role => role.id), [odd, "日本語 ID", "spaced"]);
    assert.equal(rolePuts(h).at(-1).body.revision, 6, "the revision of the last answer guards the next save");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function removingRoleColumnsAndSavingAnEmptyPolicy() {
  const h = await bootRoles(matrixPolicy());
  try {
    const [, editor, member] = heads(h);
    h.dialogs.answers.push(false);
    h.click(member.querySelector("[data-role-remove]"));
    await settle();
    assert.equal(heads(h).length, 3, "declining keeps the column");
    assert.equal(h.dialogs.confirms.at(-1), "移除角色？仍被成員使用的角色無法移除。");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);

    h.click(member.querySelector("[data-role-remove]"));
    await settle();
    assert.equal(heads(h).length, 2); assert.equal(h.$$('[data-role-matrix] input[name="permission"]').length, 30, "its whole column of boxes is gone");
    assert.ok(h.$$("tr[data-permission]").every(row => row.querySelectorAll("input[name='permission']").length === 2));
    assert.ok(h.$$("[data-role-matrix] .hk-matrix__fill").every(fill => fill.colSpan === 2));
    assert.equal(h.document.activeElement, editor.querySelector('[name="name"]'), "focus moves to the column before it");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), true);
    send(h, h.$("#role-form")); await settle();
    assert.deepEqual(rolePuts(h).at(-1).body.roles.map(role => role.id), ["admin", "editor"]);
    assert.deepEqual(rolePuts(h).at(-1).body.default_role_ids, [], "the removed role is not left behind as a default");
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);

    // Removing the last column leaves a hint; nothing can be saved until a role exists.
    for (const card of heads(h)) {
      h.click(card.querySelector("[data-role-remove]"));
      await settle();
    }
    assert.equal(heads(h).length, 0);
    assert.equal(h.$(".hk-matrix-wrap").hidden, true);
    assert.equal(h.text("[data-role-empty]"), "目前沒有角色組，請先新增一個。");
    assert.equal(h.document.activeElement, h.$("#role-add"));
    const puts = rolePuts(h).length;
    send(h, h.$("#role-form")); await settle();
    assert.equal(h.text("#role-status"), "至少需要保留一個角色組。"); assert.equal(rolePuts(h).length, puts);
    h.click("#role-add");
    assert.equal(h.$("[data-role-empty]"), null); assert.equal(h.$(".hk-matrix-wrap").hidden, false); assert.equal(heads(h).length, 1);
    h.assertNoErrors();
  } finally { h.close(); }
}

async function matrixGuardsDefaultsAndSavingState() {
  const hold = deferred();
  const h = await bootRoles(matrixPolicy(), { save: r => hold.promise.then(() => ({ policy: { ...r.body, revision: r.body.revision + 1 } })) });
  try {
    const [admin, editor, member] = heads(h); const form = h.$("#role-form");
    // Nobody could manage the back office without admin.access and roles.manage.
    h.type(permissionBox(h, admin, "roles.manage"), false);
    send(h, form); await settle();
    assert.match(h.text("#role-status"), /至少要有角色組擁有「進入後臺」與「管理角色與成員」權限/);
    assert.equal(rolePuts(h).length, 0);
    h.type(permissionBox(h, editor, "roles.manage"), true);
    // Several roles can be defaults; the order follows the columns.
    h.type(editor.querySelector('[name="default"]'), true);
    send(h, form); await settle(2);
    assert.equal(h.text("#role-status"), "正在保存角色與權限…");
    assert.ok(h.$$("[data-role-matrix] input, [data-role-matrix] button").every(node => node.disabled), "the whole matrix is locked while saving");
    assert.equal(h.$("#role-save").disabled, true); assert.equal(h.$("#role-add").disabled, true);
    hold.resolve(); await settle(10);
    const body = rolePuts(h).at(-1).body;
    assert.equal(body.revision, 3); assert.deepEqual(body.default_role_ids, ["editor", "member"]);
    assert.equal(body.roles[1].permissions.includes("roles.manage"), true);
    assert.equal(body.roles[0].permissions.includes("roles.manage"), false);
    assert.equal(h.text("#role-status"), "角色權限已保存，下次請求即套用。");
    assert.ok(h.toasts().some(text => text.startsWith("角色權限已保存，下次請求即套用。")));
    assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);
    assert.ok(h.$$("[data-role-matrix] input").every(node => !node.disabled));
    // The matrix was drawn again from the answer: still read-only IDs, the new revision next time.
    assert.ok(heads(h).every(card => card.querySelector('[name="id"]').readOnly));
    h.type(permissionBox(h, heads(h)[2], "comments.moderate"), true); send(h, form); await settle(10);
    assert.equal(rolePuts(h).at(-1).body.revision, 4);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

// Module-declared permissions are rows of their own (with the title the module
// gave them); grants of a module that is switched off stay in the matrix as
// locked boxes, kept by every save but never newly given.
async function modulePermissionsAndDormantGrantsInTheMatrix() {
  const policy = { revision: 4, default_role_ids: [], roles: [
    { id: "admin", name: "管理員", permissions: [...ALL_PERMISSIONS, "notes.read", "oldnotes.read"] },
    { id: "member", name: "成員", permissions: ["comments.create", "oldnotes.read"] },
  ] };
  const h = await boot({ classic: true, hash: "#/roles/groups", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy, permissions: [...ALL_PERMISSIONS, "notes.read", "constructor"], permission_definitions: [{ id: "notes.read", title: "閱讀模組筆記" }, { id: "constructor", title: "" }], inactive_permissions: ["oldnotes.read"] }));
    api.on("PUT", "/api/v1/admin/roles", r => ({ policy: { ...r.body, revision: 5 } }));
  } });
  try {
    const table = h.$("[data-role-matrix]");
    assert.deepEqual(h.$$("tbody th[scope='rowgroup']", table).map(node => h.text(node)), ["內容", "留言與成員", "媒體", "網站", "後臺與系統", "其他", "未啟用模組（保留原授權）"]);
    assert.equal(h.text(h.$("tr[data-permission='notes.read'] th", table)), "閱讀模組筆記", "a module permission carries the title its module declared");
    assert.equal(h.text(h.$("tr[data-permission='constructor'] th", table)), "constructor", "labels never come from the prototype chain");
    assert.equal(h.text(h.$("tr[data-permission='oldnotes.read'] th", table)), "oldnotes.read");
    const [admin, member] = heads(h);
    assert.equal(permissionBox(h, admin, "notes.read").checked, true);
    assert.equal(permissionBox(h, admin, "notes.read").getAttribute("aria-label"), "管理員：閱讀模組筆記");

    // A module permission is given like any other; a dormant grant is locked on.
    h.type(permissionBox(h, member, "notes.read"), true);
    const dormant = permissionBox(h, member, "oldnotes.read");
    assert.ok(dormant.checked && dormant.disabled && dormant.hasAttribute("data-inactive-permission"));
    assert.ok(!permissionBox(h, member, "notes.read").disabled);
    h.click("#role-add"); const added = heads(h).at(-1);
    assert.ok(permissionBox(h, added, "oldnotes.read").disabled && !permissionBox(h, added, "oldnotes.read").checked, "a new role cannot receive a dormant permission");
    assert.ok(!permissionBox(h, added, "notes.read").disabled);
    h.click(added.querySelector("[data-role-remove]"));
    await settle();

    send(h, h.$("#role-form")); await settle();
    const body = h.api.last("PUT", "/api/v1/admin/roles").body;
    assert.deepEqual(body.roles.find(role => role.id === "member").permissions, ["comments.create", "notes.read", "oldnotes.read"], "the dormant grant is sent back with the rest");
    assert.ok(body.roles.find(role => role.id === "admin").permissions.includes("oldnotes.read"));
    // The matrix drawn from the answer keeps them locked.
    assert.ok(permissionBox(h, heads(h)[1], "oldnotes.read").disabled && permissionBox(h, heads(h)[1], "oldnotes.read").checked);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function themeFailureAndDefaultCoverSelection() {
  let reading = { ...READING }; let failTheme = true;
  const h = await boot({ classic: true, hash: "#/settings/appearance", routes(api) {
    api.on("GET", "/api/v1/admin/themes", () => ({ items: [{ id: "paper", name: "Paper" }, { id: "other", name: "Other" }], selected: "paper" }));
    api.on("PUT", "/api/v1/admin/theme", r => failTheme ? failure(503, "offline") : r.body);
    api.on("GET", "/api/v1/admin/reading-settings", () => reading);
    api.on("PUT", "/api/v1/admin/reading-settings", r => (reading = { ...reading, ...r.body }));
    api.on("GET", "/api/v1/admin/media", () => ({ items: [media(1)], total: 1, page: 1, limit: 24 }));
  } });
  try {
    h.type("#theme-select", "other"); await settle(); assert.equal(h.$("#theme-select").value, "paper", "failed immediate selection returns to the applied theme");
    failTheme = false; h.type("#theme-select", "other"); await settle(); assert.equal(h.$("#theme-select").value, "other");
    h.click("#default-cover-library-open"); await settle();
    assert.equal(h.$("#media-library").open, true);
    h.click(button(h.$("#media-library-items"), "設為預設封面")); await settle();
    assert.equal(h.$("#media-library").open, false); assert.equal(reading.default_cover_media_id, "m1");
    assert.deepEqual(h.api.last("PUT", "/api/v1/admin/reading-settings").body, { default_cover_media_id: "m1" });
    h.click("#default-cover-clear"); await settle(); assert.equal(reading.default_cover_media_id, "");
    assert.equal(h.$("#default-cover-preview").hidden, true); h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function memberRoleEditDuring(phase) {
  const saving = deferred(), reloading = deferred(), lifting = deferred();
  const waitingForList = phase === "reload" || phase === "lift";
  const members = ["a", "b"].map(id => ({
    member: { id, display_name: id.toUpperCase() }, role_ids: ["member"],
    revision: 1, policy_revision: 3, restricted: id === "a" && phase === "lift",
  }));
  let reads = 0;
  const h = await boot({ classic: true, hash: "#/roles/members", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy: matrixPolicy(), permissions: ALL_PERMISSIONS }));
    api.on("GET", "/api/v1/admin/members", async () => {
      const list = members.map(item => ({ ...item }));
      if (++reads === 2 && waitingForList) await reloading.promise;
      return { items: list, total: list.length, page: 1, page_size: 20 };
    });
    api.on("PUT", "/api/v1/admin/members/:id/roles", async (request, params) => {
      if (params.id === "a") {
        await saving.promise;
        if (phase === "failure") return failure(409, "Revision changed");
      }
      const item = members.find(item => item.member.id === params.id);
      item.role_ids = request.body.role_ids;
      item.revision++;
      return { ...item };
    });
    api.on("DELETE", "/api/v1/admin/members/a/restriction", async () => {
      await lifting.promise;
      members[0].restricted = false;
      return { restricted: false };
    });
  } });
  const row = id => h.$(`tr[data-member-id="${id}"]`);
  const editor = id => h.$('input[value="editor"]', row(id));
  const save = id => button(row(id), "保存");
  try {
    if (phase === "lift") {
      h.click(button(row("a"), "解除禁言")); await settle();
      assert.equal(h.api.calls("DELETE", "/api/v1/admin/members/a/restriction").length, 1);
    }
    h.click(editor("a"));
    if (phase === "before") h.click(editor("b"));
    h.click(save("a")); await settle();
    assert.equal(h.api.calls("PUT", "/api/v1/admin/members/a/roles").length, 1);
    if (waitingForList) {
      saving.resolve(); await settle();
      assert.equal(reads, 2, "the refresh is pending");
    }
    const edited = editor("b");
    edited.focus();
    if (phase !== "before") h.click(edited);
    if (phase === "lift") { lifting.resolve(); await settle(); }
    saving.resolve(); reloading.resolve(); await settle();

    assert.equal(editor("b").checked, true, "the other member's new selection survives");
    assert.equal(h.document.activeElement, editor("b"), "focus stays on the edited role");
    assert.equal(row("b").dataset.dirty, "true");
    assert.equal(save("b").disabled, false, "the outstanding edit can now be saved");
    assert.equal(save("a").disabled, phase !== "failure", "a failed save remains retryable");
    if (phase === "lift") assert.equal(button(row("a"), "解除禁言"), undefined);

    h.click(save("b")); await settle();
    const written = h.api.calls("PUT", "/api/v1/admin/members/b/roles");
    assert.equal(written.length, 1);
    assert.equal(written[0].body.revision, 1);
    assert.deepEqual([...written[0].body.role_ids].sort(), ["editor", "member"]);
    assert.equal(editor("b").checked, true);
    assert.equal(save("b").disabled, true);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function earlierMemberList(phase) {
  const reading = deferred(), writing = deferred();
  const retry = phase.startsWith("retry");
  const paging = phase === "page" || phase === "retry-page";
  let failed = false;
  const a = { member: { id: "a", display_name: "A" }, role_ids: ["member"], revision: 1, policy_revision: 3 };
  const b = { ...a, member: { id: "b", display_name: "B" } };
  const h = await boot({ classic: true, hash: "#/roles/members", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy: matrixPolicy(), permissions: ALL_PERMISSIONS }));
    api.on("GET", "/api/v1/admin/members", async request => {
      const page = Number(request.query.get("page"));
      if (page === 2 || request.query.get("q")) {
        if (retry && !failed) { failed = true; return failure(503, "List unavailable"); }
        const items = page === 2 ? [{ ...a, member: { id: "c", display_name: "C" } }] : [a];
        await reading.promise;
        return { items, page, page_size: 2, total: page === 2 ? 3 : 1 };
      }
      return { items: [a, b], page: 1, page_size: 2, total: 3 };
    });
    api.on("PUT", "/api/v1/admin/members/a/roles", async request => {
      await writing.promise;
      return { ...a, role_ids: request.body.role_ids, revision: request.body.revision + 1 };
    });
  } });
  const editor = id => h.$(`tr[data-member-id="${id}"] input[value="editor"]`);
  const save = id => button(h.$(`tr[data-member-id="${id}"]`), "保存");
  try {
    const query = h.$('#member-filters [name="q"]');
    const initial = h.text("#member-page");
    if (phase === "discard" || phase === "later" || phase === "retry-dirty") h.click(editor("b"));
    if (paging) h.click("#member-next");
    else { query.value = "A"; send(h, h.$("#member-filters")); }
    await settle();
    assert.equal(h.api.calls("GET", "/api/v1/admin/members").length, 2);
    if (retry) {
      const again = h.$("#member-status + [data-people-retry]");
      assert.equal(again.hidden, false, "list failure offers a retry");
      h.click(again); await settle();
      const calls = h.api.calls("GET", "/api/v1/admin/members");
      assert.equal(calls.length, 3, "a confirmed discard can be retried");
      assert.equal(calls[2].url, calls[1].url, "retry the requested page and filter");
    }
    if (phase === "discard" || (retry && phase !== "retry-edit")) {
      reading.resolve(); await settle();
      assert.ok(!editor("b"), "the filter applies after an explicit discard");
      assert.equal(query.value, paging ? "" : "A");
      assert.ok(editor(paging ? "c" : "a"));
      assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);
      h.assertNoErrors(); h.api.assertNoUnexpected();
      return;
    }
    h.click(editor("a")); h.click(save("a")); await settle();
    if (phase !== "later") h.click(editor("b"));
    editor("b").focus();
    if (phase === "early") { reading.resolve(); await settle(); }
    writing.resolve(); await settle();
    reading.resolve(); await settle();

    assert.equal(query.value, "", "the old filter still describes the visible list");
    assert.equal(h.text("#member-page"), initial, "the old page is still visible");
    assert.equal(editor("a")?.checked, true, "the older read did not undo A's save");
    assert.equal(editor("b")?.checked, true, "B's selection remains visible");
    assert.equal(h.document.activeElement, editor("b"));
    assert.equal(save("b").disabled, false);
    h.click(editor("a")); h.click(save("a")); await settle();
    assert.equal(h.api.last("PUT", "/api/v1/admin/members/a/roles").body.revision, 2);
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

const memberRoleEdits = {
  retryFailedMemberFilter: () => earlierMemberList("retry"),
  retryFailedMemberPage: () => earlierMemberList("retry-page"),
  retryAfterConfirmedDiscard: () => earlierMemberList("retry-dirty"),
  keepMemberChangesMadeAfterRetry: () => earlierMemberList("retry-edit"),
  memberFilterReturnsBeforeSave: () => earlierMemberList("early"),
  memberPageReturnsAfterSave: () => earlierMemberList("page"),
  confirmedFilterDiscardsPendingRoles: () => earlierMemberList("discard"),
  editsAfterConfirmingAFilterSurvive: () => earlierMemberList("later"),
  editBeforeSavingAnotherMember: () => memberRoleEditDuring("before"),
  editWhileSavingAnotherMember: () => memberRoleEditDuring("save"),
  editWhileReloadingAfterSaving: () => memberRoleEditDuring("reload"),
  editDuringSaveAndRestrictionRemoval: () => memberRoleEditDuring("lift"),
  editWhileAnotherSaveFails: () => memberRoleEditDuring("failure"),
};

async function liftingARestrictionSlowlyKeepsLaterWork() {
  const members = () => ["a", "b"].map(id => ({ member: { id, display_name: id.toUpperCase() }, role_ids: ["member"], revision: 1, policy_revision: 3, restricted: id === "a" }));
  const listed = items => ({ items, total: items.length, page: 1, page_size: 20 });
  let answer; let list = () => listed(members());
  const h = await boot({ classic: true, hash: "#/roles/members", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy: matrixPolicy(), permissions: ALL_PERMISSIONS }));
    api.on("GET", "/api/v1/admin/members", () => list());
    api.on("PUT", "/api/v1/admin/members/:id/roles", (r, p) => ({ ...members().find(item => item.member.id === p.id), role_ids: r.body.role_ids, revision: 2 }));
    api.on("DELETE", "/api/v1/admin/members/:id/restriction", () => new Promise(resolve => { answer = resolve; }));
  } });
  const row = id => h.$(`tr[data-member-id="${id}"]`);
  const role = (id, value) => h.$(`input[value="${value}"]`, row(id));
  const lift = async () => { answer = null; h.click(button(row("a"), "解除禁言")); await settle(); assert.ok(answer, "the request is on its way"); };
  const assertLifted = () => {
    assert.equal(button(row("a"), "解除禁言"), undefined, "the action is gone");
    assert.doesNotMatch(h.text(row("a")), /禁言中/);
    assert.equal(button(row("a"), "刪除").disabled, false);
  };
  try {
    // Roles saved and the focus moved on before the answer arrives.
    await lift();
    h.click(role("a", "editor")); h.click(role("b", "editor"));
    h.click(button(row("a"), "保存")); await settle();
    role("b", "editor").focus();
    answer({ restricted: false }); await settle();
    assertLifted();
    assert.equal(h.document.activeElement, role("b", "editor"), "the focus stays where the user moved it");
    assert.equal(role("a", "editor").checked, true, "the saved roles stay");
    assert.equal(role("b", "editor").checked, true, "another row's unsaved role stays");

    // A list read before the answer, but delivered after it, does not undo it.
    h.click(role("b", "editor"));
    send(h, h.$("#member-filters")); await settle();
    await lift();
    const lists = []; list = () => new Promise(resolve => lists.push(resolve));
    send(h, h.$("#member-filters")); await settle();
    answer({ restricted: false }); await settle();
    assert.equal(lists.length, 2, "the list is read again");
    lists[1](listed(members().map(item => ({ ...item, restricted: false })))); await settle();
    lists[0](listed(members())); await settle();
    assertLifted();
    assert.equal(h.text("#member-status"), "已解除禁言。");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

async function mediaDeleteRemovesTileAndReportsInUse() {
  let rows = [media(1), media(2)];
  const h = await boot({ classic: true, hash: "#/media/library", routes(api) {
    api.on("GET", "/api/v1/admin/media", () => ({ items: rows, total: rows.length, page: 1, limit: 24 }));
    api.on("DELETE", "/api/v1/admin/media/:id", (_r, p) => {
      if (p.id === "m1") return failure(409, "這個檔案仍在使用中，無法刪除：1 篇文章／頁面", "media_in_use");
      rows = rows.filter(item => item.id !== p.id);
      return { deleted: true, id: p.id };
    });
  } });
  try {
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 2);
    const tile1 = h.$('#admin-media-items [data-media-id="m1"]');
    h.click(button(tile1, "刪除")); await settle();
    assert.equal(h.toasts().some(t => t.includes("仍在使用中")), true, "409 in-use message shown");
    assert.equal(h.$$("#admin-media-items [data-media-id]").length, 2, "in-use tile remains");
    const tile2 = h.$('#admin-media-items [data-media-id="m2"]');
    h.click(button(tile2, "刪除")); await settle();
    assert.deepEqual(h.$$("#admin-media-items [data-media-id]").map(n => n.dataset.mediaId), ["m1"]);
    assert.equal(h.toasts().some(t => t.includes("已刪除「Media 2」")), true);
    h.assertNoErrors();
    h.api.assertNoUnexpected();
  } finally { h.close(); }
}

run({ mediaPagingFiltersUploadAndSafeLinks, ...memberRoleEdits, liftingARestrictionSlowlyKeepsLaterWork, mediaDeleteRemovesTileAndReportsInUse, severalFilesUploadOneByOneWithProgressAndOneSummary, oversizeFilesAreSkippedAndServerErrorsDoNotStopTheBatch, droppedFilesUploadAtOnceAndOtherDragsAreLeftAlone, anEndedSessionStopsTheBatchAndSaysSo, friendsCRUDConflictsAndUnknownOutcomeRetry, friendExpiredSessionOffersAnAccessibleReturn, settingsCardsRetryKeepScopesAndDirtyInput, layoutValidationOrderingConflictAndPageReferences, roleValidationCASAndConflictPreservesDraft, permissionsAreRowsInCategoriesAndRolesAreColumns, aNewRoleIsEditableAndTheMatrixFollowsIt, unknownPermissionsAndArbitraryRoleIDsRoundTrip, removingRoleColumnsAndSavingAnEmptyPolicy, matrixGuardsDefaultsAndSavingState, modulePermissionsAndDormantGrantsInTheMatrix, themeFailureAndDefaultCoverSelection });
