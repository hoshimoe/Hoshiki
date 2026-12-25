// Browser tests for the admin comment screens: the moderation list (留言列表) and
// the comment settings (留言設定). They load the admin page the Go server renders
// for an identity (tools/fixtures), run admin.js and admin-comments.js against a
// fake API and drive the real DOM.
//
// Ported from tools/frontend-smoke.cjs: testModerationPagination,
// testAdminCommentPageSize and testAdminPoliciesAndHideOnBan.
const assert = require("node:assert/strict");
const { boot, run, reply, failure, deferred, settle, tick } = require("./admin-harness.cjs");

// ----- Fake API --------------------------------------------------------------

const ISO = (offsetMs) => new Date(Date.now() + offsetMs).toISOString();

function makeComment(n, extra = {}) {
  return {
    id: "c" + n,
    entry_id: "e1",
    member_id: "m" + n,
    author_name: "Reader " + n,
    body: "Message " + n,
    status: "pending",
    revision: 1,
    created_at: "2026-11-29T10:00:00Z",
    updated_at: "2026-11-29T10:00:00Z",
    can_withdraw: false,
    ...extra,
  };
}

const SECURITY = {
  comment_min_interval_seconds: 15,
  comment_window_minutes: 10,
  comment_window_limit: 10,
  comment_daily_limit: 50,
  comments_paused: false,
  moderation_required: false,
  allow_comment_links: false,
  global_comments_enabled: true,
};

const READING = {
  home_page_size: 7,
  open_external_new_tab: false,
  allow_external_target_override: true,
  comment_order: "oldest",
  comment_page_size: 20,
  show_comment_time: false,
  show_exact_comment_time: true,
  comment_external_link_hint: true,
  show_profile_comments: false,
  allowed_comment_orders: ["oldest", "newest"],
  links_sort: "name",
  links_direction: "asc",
  allowed_links_sorts: ["name", "created", "category", "random"],
  allow_links_direction_override: true,
  allow_links_category_filter: true,
  links_page_size: 24,
  gravatar_enabled: true,
  default_cover_media_id: "",
  archive_sort: "date",
  archive_direction: "desc",
};

// world is the state behind the fake server; tests change it between requests.
function makeWorld(options = {}) {
  return {
    comments: options.comments || [makeComment(1), makeComment(2), makeComment(3)],
    entries: options.entries || { e1: { title: "第一篇文章", url: "/posts/first", kind: "post" } },
    // Without `members` the answer looks like an older server's.
    legacy: !!options.legacy,
    restrictions: new Map(options.restrictions || []),
    security: { ...SECURITY, ...options.security },
    reading: { ...READING, ...options.reading },
    securityWrites: [],
    readingWrites: [],
    restrictionWrites: [],
    moderated: [],
  };
}

function install(api, world) {
  api.on("GET", "/api/v1/admin/comments", (request) => {
    const query = request.query;
    const asked = Number(query.get("limit"));
    // Like the real handler: a limit outside 1..100 falls back to 20.
    const limit = asked >= 1 && asked <= 100 ? asked : 20;
    const page = Math.max(1, Number(query.get("page")) || 1);
    const needle = (query.get("q") || "").toLowerCase();
    let rows = world.comments.filter((row) => (!query.get("status") || row.status === query.get("status"))
      && (!query.get("entry") || row.entry_id === query.get("entry"))
      && (!needle || row.author_name.toLowerCase().includes(needle) || row.body.toLowerCase().includes(needle)));
    const total = rows.length;
    rows = rows.slice((page - 1) * limit, page * limit);
    const body = { items: rows.map((row) => ({ ...row })), total, page, page_size: limit, entries: {} };
    for (const row of rows) {
      if (world.entries[row.entry_id]) body.entries[row.entry_id] = world.entries[row.entry_id];
    }
    if (!world.legacy) {
      body.members = {};
      for (const row of rows) {
        if (!row.member_id || body.members[row.member_id]) continue;
        const restriction = world.restrictions.get(row.member_id);
        body.members[row.member_id] = restriction
          ? { restricted: true, ...(restriction.until ? { until: restriction.until } : {}), ...(restriction.reason ? { reason: restriction.reason } : {}) }
          : { restricted: false };
      }
    }
    return body;
  });
  api.on("POST", "/api/v1/admin/comments", (request) => {
    world.moderated.push(request.body);
    const results = request.body.ids.map((id) => {
      const idx = world.comments.findIndex((candidate) => candidate.id === id);
      if (idx < 0) return { id, ok: false, error: "not found" };
      if (request.body.state === "deleted") {
        world.comments.splice(idx, 1);
      } else {
        world.comments[idx].status = request.body.state;
        world.comments[idx].revision++;
      }
      return { id, ok: true };
    });
    return { results };
  });
  api.on("PUT", "/api/v1/admin/members/:id/restriction", (request, params) => {
    world.restrictionWrites.push({ member: params.id, body: request.body, key: request.headers["idempotency-key"], csrf: request.headers["x-csrf-token"] });
    world.restrictions.set(params.id, { until: request.body.until || "", reason: request.body.reason || "" });
    let hidden = 0;
    if (request.body.hide_comments) {
      for (const row of world.comments) {
        if (row.member_id === params.id && row.status !== "hidden") { row.status = "hidden"; hidden++; }
      }
    }
    return { ok: true, hidden_comments: hidden };
  });
  api.on("DELETE", "/api/v1/admin/members/:id/restriction", (request, params) => {
    world.restrictionWrites.push({ member: params.id, method: "DELETE" });
    world.restrictions.delete(params.id);
    return { ok: true, hidden_comments: 0 };
  });
  api.on("GET", "/api/v1/admin/security-policy", () => ({ ...world.security }));
  api.on("PUT", "/api/v1/admin/security-policy", (request) => {
    world.securityWrites.push({ body: request.body, headers: request.headers });
    world.security = { ...world.security, ...request.body };
    return { ...world.security };
  });
  api.on("GET", "/api/v1/admin/reading-settings", () => ({ ...world.reading, allowed_comment_orders: [...world.reading.allowed_comment_orders] }));
  api.on("PUT", "/api/v1/admin/reading-settings", (request) => {
    world.readingWrites.push({ body: request.body, headers: request.headers });
    world.reading = { ...world.reading, ...request.body };
    return { ...world.reading };
  });
}

async function openList(world, options = {}) {
  return boot({
    identity: options.identity || "owner",
    hash: options.hash || "#/comments/list",
    me: options.me,
    routes(api, w) {
      install(api, world);
      options.routes?.(api, w);
    },
  });
}

async function openSettings(world, options = {}) {
  return boot({
    identity: "owner",
    hash: "#/comments/settings",
    me: options.me,
    routes(api, w) {
      install(api, world);
      options.routes?.(api, w);
    },
  });
}

const rows = (h) => h.$$("#moderation > .hk-comment");
const rowOf = (h, id) => h.$(`#moderation > .hk-comment[data-comment-id="${id}"]`);
const authors = (h) => rows(h).map((row) => h.text(row.querySelector(".hk-comment__author")));
const listCalls = (h) => h.api.calls("GET", "/api/v1/admin/comments");
const actionLabels = (row) => [...row.querySelectorAll(".hk-comment__actions button")].map((node) => node.textContent);
const pager = (h) => h.$("[data-comment-pager]");
const status = (h) => h.$("#admin-comments-status");
const action = (row, name) => row.querySelector(`[data-comment-action="${name}"]`);
const policyStrip = (h) => h.$("[data-comment-policy-strip]");
// Text of the first match inside root, whitespace normalised.
const t = (h, selector, root) => h.text(h.$(selector, root));
// The dialogs the script appends to <body> (the restriction dialog); the shared media
// picker is a body child too but belongs to the shell.
const bodyDialogs = (h) => h.$$("body > dialog:not(#media-library)");
const restrictionDialog = (h) => bodyDialogs(h).find((node) => node.open);
const norm = (value) => String(value).replace(/\s+/g, " ").trim();

// ----- Moderation list ---------------------------------------------------------

// Ported from testModerationPagination: pages beyond the first 100 comments stay
// reachable, and the pager follows the server's total.
async function testModerationPagination() {
  const world = makeWorld({ comments: Array.from({ length: 101 }, (_, i) => makeComment(i + 1)) });
  const h = await openList(world);
  assert.deepEqual(listCalls(h).map((call) => call.query.get("page")), ["1"]);
  assert.equal(listCalls(h)[0].query.get("limit"), "20");
  assert.equal(rows(h).length, 20);
  assert.equal(t(h, ".hk-pager__info", pager(h)), "第 1 / 6 頁 · 共 101 則");
  assert.equal(pager(h).hidden, false);
  assert.equal(h.$("[data-comment-prev]").disabled, true);
  assert.equal(h.$("[data-comment-next]").disabled, false);
  assert.equal(h.$("#moderation").dataset.page, "1");

  h.click("[data-comment-next]");
  await h.settle();
  assert.deepEqual(listCalls(h).map((call) => call.query.get("page")), ["1", "2"]);
  assert.equal(h.$("#moderation").dataset.page, "2");
  assert.match(h.$("#moderation").textContent, /Reader 21/);
  assert.doesNotMatch(h.$("#moderation").textContent, /Reader 1\b/);
  assert.equal(t(h, ".hk-pager__info", pager(h)), "第 2 / 6 頁 · 共 101 則");
  assert.equal(h.$("[data-comment-prev]").disabled, false, "the previous page is reachable");

  for (let page = 3; page <= 6; page++) {
    h.click("[data-comment-next]");
    await h.settle();
  }
  assert.equal(h.$("#moderation").dataset.page, "6");
  assert.deepEqual(authors(h), ["Reader 101"], "the 101st comment sits on the last page");
  assert.equal(h.$("[data-comment-next]").disabled, true);
  h.click("[data-comment-prev]");
  await h.settle();
  assert.equal(h.$("#moderation").dataset.page, "5");

  // The page size select shows 100 at once and the 101st comment is one page away.
  h.type('#admin-comment-filters [name="limit"]', "100");
  await h.settle();
  const last = listCalls(h).at(-1);
  assert.equal(last.query.get("limit"), "100");
  assert.equal(last.query.get("page"), "1", "a new page size starts on page 1");
  assert.equal(rows(h).length, 100);
  assert.equal(t(h, ".hk-pager__info", pager(h)), "第 1 / 2 頁 · 共 101 則");
  h.click("[data-comment-next]");
  await h.settle();
  assert.deepEqual(authors(h), ["Reader 101"]);
  h.assertNoErrors();
  h.api.assertNoUnexpected();
  h.close();
}

// A page emptied by moderation steps back to the last page that still exists, and
// an inconsistent answer (an empty page the total claims exists) cannot loop.
async function testEmptiedPageStepsBack() {
  const world = makeWorld({ comments: Array.from({ length: 41 }, (_, i) => makeComment(i + 1)) });
  const h = await openList(world);
  // Under a status filter a moderated comment leaves the list.
  h.click(h.$('[data-comment-status-tabs] [data-status="pending"]'));
  await h.settle();
  h.click("[data-comment-next]");
  await h.settle();
  h.click("[data-comment-next]");
  await h.settle();
  assert.equal(h.$("#moderation").dataset.page, "3");
  assert.deepEqual(authors(h), ["Reader 41"]);

  // Hiding the only comment of the last page: the reload of page 3 is empty.
  h.click(action(rowOf(h, "c41"), "hidden"));
  await h.settle();
  const pages = listCalls(h).map((call) => call.query.get("page"));
  assert.deepEqual(pages.slice(-2), ["3", "2"], "page 3 was empty, so page 2 is shown");
  assert.equal(h.$("#moderation").dataset.page, "2");
  assert.equal(rows(h).length, 20);
  assert.equal(t(h, ".hk-pager__info", pager(h)), "第 2 / 2 頁 · 共 40 則");
  assert.equal(status(h).textContent, "留言已更新。");

  // The server contradicts itself: page 2 is empty although the total says it
  // exists. The fake gives up after a few requests so a loop shows up as a count.
  const before = listCalls(h).length;
  h.api.on("GET", "/api/v1/admin/comments", (request) => {
    if (listCalls(h).length - before > 20) return failure(500, "stop");
    const page = Number(request.query.get("page"));
    return { items: page === 1 ? world.comments.slice(0, 20).map((row) => ({ ...row })) : [], total: 40, page, page_size: 20, entries: {}, members: {} };
  });
  h.click("#load-moderation");
  await h.settle(10);
  const requested = listCalls(h).length - before;
  assert.ok(requested <= 3, "an empty page the total promises must not be requested again and again (" + requested + " requests)");
  assert.equal(h.$("#load-moderation").disabled, false, "the list is not stuck loading");
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "false");
  h.close();
}

// Entry titles come from the `entries` map of the list answer.
async function testEntryTitlesLinksAndScope() {
  const world = makeWorld({
    comments: [
      makeComment(1, { entry_id: "e1" }),
      makeComment(2, { entry_id: "e2" }),
      makeComment(3, { entry_id: "e3" }),
      makeComment(4, { entry_id: "e4" }),
      makeComment(5, { entry_id: "gone" }),
    ],
    entries: {
      e1: { title: "第一篇文章", url: "/posts/first", kind: "post" },
      e2: { title: "關於", url: "/about", kind: "page" },
      e3: { title: "Outside <b>link</b>", url: "https://evil.example/x", kind: "post" },
      e4: { title: "Protocol relative", url: "//evil.example/x", kind: "post" },
    },
  });
  const h = await openList(world);
  const line = (id) => rowOf(h, id).querySelector(".hk-comment__entry");
  assert.equal(h.text(line("c1")), "文章：第一篇文章 只看這篇");
  const link = line("c1").querySelector("a");
  assert.equal(link.getAttribute("href"), "/posts/first#comment-c1", "the link goes to the comment");
  assert.equal(link.target, "_blank");
  assert.equal(link.rel, "noopener noreferrer");
  assert.equal(h.text(line("c2")), "頁面：關於 只看這篇", "pages are named as pages");
  assert.equal(line("c2").querySelector("a").getAttribute("href"), "/about#comment-c2");
  // Only same-site paths become links; the title stays plain text.
  assert.equal(line("c3").querySelector("a"), null);
  assert.equal(line("c3").querySelector("b"), null, "titles are text, never markup");
  assert.match(h.text(line("c3")), /^文章：Outside <b>link<\/b>/);
  assert.equal(line("c4").querySelector("a"), null);
  // An entry the server could not name shows its ID.
  assert.match(h.text(line("c5")), /^文章 ID：gone/);
  assert.equal(line("c5").querySelector(".hk-mono").textContent, "gone");

  // 只看這篇 limits the list to one entry and names it, by title, in a chip.
  assert.equal(h.$("[data-comment-entry-chip]"), null, "no chip without an entry filter");
  h.click(line("c2").querySelector("button"));
  await h.settle();
  assert.equal(listCalls(h).at(-1).query.get("entry"), "e2");
  assert.equal(listCalls(h).at(-1).query.get("page"), "1");
  assert.equal(h.$('#admin-comment-filters [name="entry"]').value, "e2", "the ID field still holds the filter, for typing by hand");
  assert.deepEqual(authors(h), ["Reader 2"]);
  const chip = h.$("[data-comment-entry-chip]");
  assert.equal(h.text(chip), "只看：〈關於〉×", "the chip names the entry by its title, not its ID");
  assert.doesNotMatch(h.text(chip), /e2/);
  assert.equal(chip.querySelector(".hk-chip__label").title, "只看：〈關於〉");
  const remove = chip.querySelector("button");
  assert.equal(remove.type, "button");
  assert.equal(remove.getAttribute("aria-label"), "移除篩選：只看〈關於〉");
  assert.equal(h.document.activeElement, remove, "focus follows the filter to its chip");
  assert.equal(h.$("[data-comment-entry-note]"), null, "the old sentence is gone");
  assert.equal(line("c2").querySelector("button"), null, "the entry is already the filter");

  // Removing the chip clears the filter, the field and the list's scope.
  remove.focus();
  h.click(remove);
  await h.settle();
  assert.equal(listCalls(h).at(-1).query.get("entry"), null);
  assert.equal(h.$('#admin-comment-filters [name="entry"]').value, "", "clearing the chip clears the ID field");
  assert.equal(rows(h).length, 5);
  assert.equal(h.$("[data-comment-entry-chip]"), null);
  assert.equal(h.$("[data-comment-filter-chips]"), null);
  assert.equal(h.document.activeElement, h.$('#admin-comment-filters [type="submit"]'), "focus stays in the filters when the chip leaves");

  // An entry ID typed by hand that the server cannot name is reported by ID; the
  // chip follows a hand-typed ID and its removal too.
  h.type('#admin-comment-filters [name="entry"]', "gone", { change: false });
  h.submit("#admin-comment-filters");
  await h.settle();
  assert.equal(h.text("[data-comment-entry-chip]"), "只看：文章 ID gone×");
  assert.equal(h.$("[data-comment-entry-chip] button").getAttribute("aria-label"), "移除篩選：只看文章 ID gone");
  h.type('#admin-comment-filters [name="entry"]', "e1", { change: false });
  h.submit("#admin-comment-filters");
  await h.settle();
  assert.equal(h.text("[data-comment-entry-chip]"), "只看：〈第一篇文章〉×", "a typed ID the server can name shows its title");
  h.click("[data-comment-entry-chip] button");
  await h.settle();
  assert.equal(h.$("[data-comment-entry-chip]"), null);
  assert.equal(listCalls(h).at(-1).query.get("entry"), null);
  h.assertNoErrors();
  h.close();
}

async function testCommentRowsAreSafeAndCompact() {
  const long = "長".repeat(450);
  const lines = Array.from({ length: 10 }, (_, i) => "line " + (i + 1)).join("\n");
  const world = makeWorld({
    comments: [
      makeComment(1, { author_name: "<img src=x onerror=alert(1)>", body: "<script>alert(1)</script><b>bold</b>", status: "published", avatar_url: "https://img.example/a.png" }),
      makeComment(2, { author_name: "", body: "", status: "deleted", member_id: "" }),
      makeComment(3, { body: long, status: "hidden", avatar_url: "javascript:alert(1)" }),
      makeComment(4, { body: lines, status: "spam" }),
      makeComment(5, { author_name: "星野", body: "short", status: "published", avatar_url: "/avatars/5.png" }),
    ],
  });
  const h = await openList(world);
  const first = rowOf(h, "c1");
  assert.equal(h.text(first.querySelector(".hk-comment__author")), "<img src=x onerror=alert(1)>");
  assert.equal(first.querySelector(".hk-comment__author img"), null);
  assert.equal(first.querySelector(".hk-comment__body script"), null);
  assert.equal(first.querySelector(".hk-comment__body b"), null);
  assert.equal(first.querySelector(".hk-comment__body").textContent, "<script>alert(1)</script><b>bold</b>");
  assert.equal(first.dataset.status, "published");
  assert.equal(h.text(first.querySelector(".hk-badge")), "公開");
  assert.equal(first.querySelector(".hk-badge").dataset.status, "published");
  assert.equal(first.querySelector("time").getAttribute("datetime"), "2026-11-29T10:00:00Z");
  assert.ok(first.querySelector("time").title.length > 0, "the exact time is the tooltip");

  // The avatar is an https image that falls back to the initial when it breaks.
  const avatar = first.querySelector(".hk-comment__avatar");
  assert.equal(avatar.querySelector("img").getAttribute("src"), "https://img.example/a.png");
  assert.equal(avatar.querySelector("img").getAttribute("referrerpolicy"), "no-referrer");
  avatar.querySelector("img").dispatchEvent(new h.w.Event("error"));
  assert.equal(avatar.querySelector("img"), null);
  assert.equal(avatar.textContent, "<", "the first character stands in for the picture");
  assert.equal(rowOf(h, "c3").querySelector(".hk-comment__avatar img"), null, "only http(s) pictures are loaded");
  assert.equal(rowOf(h, "c5").querySelector(".hk-comment__avatar img").getAttribute("src"), "/avatars/5.png".replace(/^/, "https://blog.example"));
  assert.equal(rowOf(h, "c5").querySelector(".hk-comment__avatar").textContent, "");

  // A deleted comment has no text, cannot be selected and offers no moderation.
  const deleted = rowOf(h, "c2");
  assert.equal(h.text(deleted.querySelector(".hk-comment__author")), "已刪除的留言");
  assert.equal(h.text(deleted.querySelector(".hk-comment__body")), "（內容已刪除）");
  assert.equal(deleted.querySelector(".hk-comment__select").disabled, true);
  assert.equal(deleted.querySelector(".hk-comment__actions"), null);
  assert.equal(h.text(deleted.querySelector(".hk-badge")), "已刪除");

  // Each row offers every state except its own; 刪除 is the dangerous one.
  assert.deepEqual(actionLabels(rowOf(h, "c1")).slice(0, 3), ["隱藏", "標為垃圾", "刪除"]);
  assert.deepEqual(actionLabels(rowOf(h, "c3")).slice(0, 3), ["公開", "標為垃圾", "刪除"]);
  assert.deepEqual(actionLabels(rowOf(h, "c4")).slice(0, 3), ["公開", "隱藏", "刪除"]);
  assert.match(action(rowOf(h, "c1"), "deleted").className, /hk-btn--danger/);
  assert.equal(action(rowOf(h, "c1"), "hidden").getAttribute("aria-label"), "隱藏留言（<img src=x onerror=alert(1)>）");

  // Long comments are shortened and expand on demand.
  const longRow = rowOf(h, "c3");
  const body = longRow.querySelector(".hk-comment__body");
  assert.ok(body.textContent.endsWith("…"));
  assert.ok(body.textContent.length < long.length);
  const toggle = longRow.querySelector(".hk-comment__toggle");
  assert.equal(toggle.textContent, "展開");
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  h.click(toggle);
  assert.equal(body.textContent, long);
  assert.equal(toggle.textContent, "收合");
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  h.click(toggle);
  assert.ok(body.textContent.endsWith("…"));
  const manyLines = rowOf(h, "c4").querySelector(".hk-comment__body");
  assert.equal(manyLines.textContent, lines.split("\n").slice(0, 8).join("\n") + "…");
  assert.ok(rowOf(h, "c4").querySelector(".hk-comment__toggle"));
  assert.equal(rowOf(h, "c5").querySelector(".hk-comment__toggle"), null, "short comments have no toggle");
  h.assertNoErrors();
  h.close();
}

// Status chips, the search box, the entry field and the page size all rebuild the
// query; the filters never leak between requests.
async function testFilters() {
  const comments = [
    makeComment(1, { status: "pending", body: "needle in a haystack" }),
    makeComment(2, { status: "published", entry_id: "e2" }),
    makeComment(3, { status: "hidden" }),
    makeComment(4, { status: "spam", author_name: "Spammer" }),
    makeComment(5, { status: "deleted", body: "" }),
  ];
  const world = makeWorld({ comments, entries: { e1: { title: "A", url: "/a", kind: "post" }, e2: { title: "B", url: "/b", kind: "post" } } });
  const h = await openList(world);
  const chip = (value) => h.$(`[data-comment-status-tabs] [data-status="${value}"]`);
  const pressed = () => h.$$("[data-comment-status-tabs] [aria-pressed=true]").map((node) => node.dataset.status);
  assert.deepEqual(pressed(), [""], "全部 starts pressed");
  assert.equal(listCalls(h)[0].query.get("status"), null);

  h.click(chip("pending"));
  await h.settle();
  assert.equal(listCalls(h).at(-1).query.get("status"), "pending");
  assert.deepEqual(pressed(), ["pending"]);
  assert.equal(h.$('#admin-comment-filters [name="status"]').value, "pending", "the form keeps the chosen status");
  assert.deepEqual(authors(h), ["Reader 1"]);

  // Searching keeps the status and starts again from page 1.
  h.type('#admin-comment-filters [name="q"]', "  needle ", { change: false });
  h.submit("#admin-comment-filters");
  await h.settle();
  let last = listCalls(h).at(-1).query;
  assert.equal(last.get("q"), "needle", "the search text is trimmed");
  assert.equal(last.get("status"), "pending");
  assert.equal(last.get("page"), "1");
  assert.deepEqual(authors(h), ["Reader 1"]);

  h.click(chip("spam"));
  await h.settle();
  last = listCalls(h).at(-1).query;
  assert.equal(last.get("status"), "spam");
  assert.equal(last.get("q"), "needle", "a search stays when the status changes");
  assert.equal(rows(h).length, 0);
  assert.equal(h.$("[data-comment-empty]").hidden, false);
  assert.equal(h.text("[data-comment-empty-text]"), "沒有符合條件的留言。");

  // 清除篩選 resets the status, the search text and the entry.
  h.type('#admin-comment-filters [name="entry"]', "e2", { change: false });
  h.click(h.$("[data-comment-empty] button"));
  await h.settle();
  last = listCalls(h).at(-1).query;
  assert.equal(last.get("status"), null);
  assert.equal(last.get("q"), null);
  assert.equal(last.get("entry"), null);
  assert.equal(h.$('#admin-comment-filters [name="q"]').value, "");
  assert.equal(h.$('#admin-comment-filters [name="entry"]').value, "");
  assert.deepEqual(pressed(), [""]);
  assert.equal(rows(h).length, 5);
  assert.equal(h.$("[data-comment-empty]").hidden, true);

  // The entry field filters by entry ID.
  h.type('#admin-comment-filters [name="entry"]', " e2 ", { change: false });
  h.submit("#admin-comment-filters");
  await h.settle();
  assert.equal(listCalls(h).at(-1).query.get("entry"), "e2");
  assert.deepEqual(authors(h), ["Reader 2"]);

  // Without any filter an empty list is not blamed on filters.
  world.comments = [];
  h.click("#load-moderation");
  await h.settle();
  assert.equal(h.$("[data-comment-empty]").hidden, false);
  h.assertNoErrors();
  h.close();
}

// The newest filter wins even when an older answer arrives later.
async function testNewestFilterSupersedesStaleAnswers() {
  const world = makeWorld({
    comments: [makeComment(1, { status: "pending" }), makeComment(2, { status: "spam" }), makeComment(3, { status: "hidden" })],
  });
  const slow = deferred();
  const h = await openList(world, {
    routes(api) {
      const fast = api.fetch;
      void fast;
    },
  });
  // Hold the next pending-filter answer back.
  const original = h.w.fetch;
  h.w.fetch = (input, init) => {
    const url = new URL(String(input), "https://blog.example");
    if (url.pathname === "/api/v1/admin/comments" && url.searchParams.get("status") === "pending") {
      return slow.promise.then(() => original(input, init));
    }
    return original(input, init);
  };
  const chip = (value) => h.$(`[data-comment-status-tabs] [data-status="${value}"]`);
  h.click(chip("pending"));
  await h.settle();
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "true");
  h.click(chip("spam"));
  await h.settle();
  assert.deepEqual(authors(h), ["Reader 2"]);
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "false", "the newest request ended the busy state");
  slow.resolve();
  await h.settle();
  assert.deepEqual(authors(h), ["Reader 2"], "the older pending answer must not replace the spam list");
  assert.equal(status(h).dataset.state, undefined);
  assert.equal(h.$("#load-moderation").disabled, false);
  h.assertNoErrors();
  h.close();
}

async function testRouteQueryPrefiltersTheList() {
  const world = makeWorld({
    comments: [makeComment(1, { status: "pending" }), makeComment(2, { status: "published", entry_id: "e2" }), makeComment(3, { status: "pending", entry_id: "e2" })],
    entries: { e1: { title: "A", url: "/a", kind: "post" }, e2: { title: "B", url: "/b", kind: "post" } },
  });
  const h = await openList(world, { hash: "#/comments/list?status=pending&entry=e2&q=Reader" });
  assert.equal(listCalls(h).length, 1, "one request, already filtered");
  const query = listCalls(h)[0].query;
  assert.equal(query.get("status"), "pending");
  assert.equal(query.get("entry"), "e2");
  assert.equal(query.get("q"), "Reader");
  assert.deepEqual(authors(h), ["Reader 3"]);
  assert.equal(h.$('#admin-comment-filters [name="q"]').value, "Reader");
  assert.equal(h.$('#admin-comment-filters [name="entry"]').value, "e2");
  assert.deepEqual(h.$$("[data-comment-status-tabs] [aria-pressed=true]").map((node) => node.dataset.status), ["pending"]);
  assert.equal(h.text("[data-comment-entry-chip]"), "只看：〈B〉×");

  // Leaving and coming back with the same query applies it once more.
  await h.go("settings/tools");
  h.click(h.$("[data-comment-status-tabs] [data-status='']"));
  await h.go("comments/list?status=pending&entry=e2&q=Reader");
  assert.equal(listCalls(h).at(-1).query.get("status"), "pending");

  // An unknown status in the address is ignored rather than sent to the server.
  const other = await openList(makeWorld(), { hash: "#/comments/list?status=bogus" });
  assert.equal(listCalls(other)[0].query.get("status"), null);
  other.close();
  h.close();
}

async function testListFailureStates() {
  const world = makeWorld();
  let failing = false;
  const h = await openList(world, {
    routes(api) {
      api.on("GET", "/api/v1/admin/comments", (request, params) => {
        void params;
        if (failing) return failure(503, "留言服務暫時離線");
        return undefined;
      });
    },
  });
  void h;
  h.close();

  // Failing while the list is being replaced hides the old list; a failing
  // refresh of the same list keeps what is on screen.
  const stable = makeWorld();
  const flaky = { down: false };
  const page = await boot({
    identity: "owner",
    hash: "#/comments/list",
    routes(api, w) {
      install(api, stable);
      const real = api.fetch;
      void real;
      void w;
      api.on("GET", "/api/v1/admin/comments", (request) => {
        if (flaky.down) return failure(503, "留言服務暫時離線");
        return {
          items: stable.comments.map((row) => ({ ...row })),
          total: stable.comments.length,
          page: 1,
          page_size: 20,
          entries: {},
        };
      });
    },
  });
  assert.equal(rows(page).length, 3);
  flaky.down = true;
  page.click("#load-moderation");
  await page.settle();
  assert.equal(status(page).textContent, "留言服務暫時離線");
  assert.equal(status(page).dataset.state, "error");
  assert.equal(page.$("#load-moderation").disabled, false, "reloading is possible again");

  // A changed filter whose list cannot be read must not keep showing the old one.
  page.click(page.$("[data-comment-status-tabs] [data-status='spam']"));
  await page.settle();
  assert.equal(rows(page).length, 0, "the list of another filter is not shown");
  assert.equal(page.$("#moderation").hidden, true);
  assert.equal(page.$("[data-comment-bulk]").hidden, true);
  assert.equal(page.$("[data-comment-pager]").hidden, true);
  assert.equal(status(page).dataset.state, "error");
  flaky.down = false;
  page.click("#load-moderation");
  await page.settle();
  assert.equal(status(page).textContent, "");
  assert.equal(page.$("#moderation").hidden, false);
  page.close();
}

async function testSessionExpiryAndPermissionDenied() {
  const world = makeWorld();
  const h = await openList(world, {
    routes(api) {
      api.on("GET", "/api/v1/admin/comments", () => failure(401, "請先登入。", "unauthenticated"));
    },
  });
  assert.equal(h.$("[data-session-banner]").hidden, false, "the shell tells the member the session ended");
  assert.equal(status(h).textContent, "登入狀態已過期，請重新登入。");
  assert.equal(rows(h).length, 0);
  h.close();
}

// ----- Bulk bar and moderation actions -----------------------------------------------

async function testBulkSelectionAndConfirmation() {
  const world = makeWorld({
    comments: [
      makeComment(1, { status: "pending" }),
      makeComment(2, { status: "published" }),
      makeComment(3, { status: "hidden" }),
      makeComment(4, { status: "deleted", body: "" }),
    ],
  });
  const h = await openList(world);
  const selectAll = h.$("[data-comment-select-all]");
  const count = () => h.text("[data-comment-selected-count]");
  const bulk = (state) => h.$(`[data-bulk-state="${state}"]`);
  const box = (id) => rowOf(h, id).querySelector(".hk-comment__select");
  assert.equal(count(), "未選取留言");
  assert.equal(h.$("[data-comment-bulk]").hidden, false);
  for (const state of ["published", "hidden", "spam", "deleted"]) assert.equal(bulk(state).disabled, true, state + " waits for a selection");
  assert.equal(selectAll.disabled, false);

  // One selected: partial state, but one comment is not asked about.
  h.click(box("c1"));
  assert.equal(count(), "已選取 1 則");
  assert.equal(selectAll.indeterminate, true);
  assert.equal(selectAll.checked, false);
  assert.equal(bulk("hidden").disabled, false);

  // 全選本頁 selects every comment that can still be moderated.
  h.click(selectAll);
  assert.equal(count(), "已選取 3 則", "the deleted comment cannot be selected");
  assert.equal(box("c4").checked, false);
  assert.equal(selectAll.checked, true);
  assert.equal(selectAll.indeterminate, false);
  h.click(selectAll);
  assert.equal(count(), "未選取留言");
  assert.equal(box("c2").checked, false);

  // Declining the confirmation sends nothing.
  h.click(selectAll);
  h.dialogs.answers.push(false);
  h.click(bulk("hidden"));
  await h.settle();
  assert.equal(h.dialogs.confirms.at(-1), "確定將 3 則留言設為隱藏？");
  assert.equal(world.moderated.length, 0);
  assert.equal(rows(h).length, 4);
  assert.equal(count(), "已選取 3 則", "the selection survives a declined confirmation");

  // Confirming sends one request with every ID, the CSRF token and an idempotency key.
  h.click(bulk("hidden"));
  await h.settle();
  assert.equal(world.moderated.length, 1);
  assert.deepEqual(world.moderated[0], { ids: ["c1", "c2", "c3"], state: "hidden" });
  const post = h.api.last("POST", "/api/v1/admin/comments");
  assert.equal(post.headers["x-csrf-token"], "fixture-csrf");
  assert.ok(post.headers["idempotency-key"]);
  assert.ok(h.toasts().some((text) => text.includes("留言已更新。")));
  assert.equal(status(h).textContent, "留言已更新。");
  assert.equal(status(h).dataset.state, "saved");
  assert.deepEqual(rows(h).map((row) => row.dataset.status), ["hidden", "hidden", "hidden", "deleted"], "the list was read again");
  assert.equal(count(), "未選取留言", "the selection is cleared after the change");
  for (const state of ["published", "hidden", "spam", "deleted"]) assert.equal(bulk(state).disabled, true);
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "false");
  h.assertNoErrors();
  h.close();
}

// Ported guarantee: the destructive 刪除 and every bulk change ask first; a single
// reversible change applies at once and the toast reports it.
async function testConfirmationOnlyForDeletionAndBulkChanges() {
  const world = makeWorld({
    comments: [makeComment(1, { status: "pending" }), makeComment(2, { status: "pending" }), makeComment(3, { status: "published" })],
  });
  const h = await openList(world);
  const confirms = () => h.dialogs.confirms.length;

  // 公開, 隱藏 and 標為垃圾 on a single comment apply without a question.
  for (const [id, state, then] of [["c1", "published", "published"], ["c1", "hidden", "hidden"], ["c1", "spam", "spam"]]) {
    h.click(action(rowOf(h, id), state));
    await h.settle();
    assert.equal(confirms(), 0, state + " on one comment must not ask");
    assert.deepEqual(world.moderated.at(-1), { ids: [id], state });
    assert.equal(rowOf(h, id).dataset.status, then);
    assert.ok(h.toasts().some((text) => text.includes("留言已更新。")), "the toast reports the change");
  }
  assert.equal(world.moderated.length, 3);

  // Deleting one comment asks first; declining changes nothing.
  h.dialogs.answers.push(false);
  h.click(action(rowOf(h, "c1"), "deleted"));
  await h.settle();
  assert.deepEqual(h.dialogs.confirms, ["確定永久刪除 1 則留言？刪除後無法復原，回覆會改掛到上一層。"]);
  assert.equal(world.moderated.length, 3);
  assert.equal(rowOf(h, "c1").dataset.status, "spam");
  h.click(action(rowOf(h, "c1"), "deleted"));
  await h.settle();
  assert.equal(confirms(), 2);
  assert.deepEqual(world.moderated.at(-1), { ids: ["c1"], state: "deleted" });
  assert.equal(rowOf(h, "c1"), null, "deleted comment row is removed");

  // A bulk change asks even for a reversible state ...
  h.click(rowOf(h, "c2").querySelector(".hk-comment__select"));
  h.click(rowOf(h, "c3").querySelector(".hk-comment__select"));
  h.click('[data-bulk-state="published"]');
  await h.settle();
  assert.equal(h.dialogs.confirms.at(-1), "確定將 2 則留言設為公開？");
  assert.deepEqual(world.moderated.at(-1), { ids: ["c2", "c3"], state: "published" });

  // ... but a bulk bar acting on one selected comment is just a single change.
  const asked = confirms();
  h.click(rowOf(h, "c2").querySelector(".hk-comment__select"));
  h.click('[data-bulk-state="hidden"]');
  await h.settle();
  assert.equal(confirms(), asked, "one selected comment, reversible state: no question");
  assert.deepEqual(world.moderated.at(-1), { ids: ["c2"], state: "hidden" });

  // Deleting through the bulk bar always asks.
  h.click(rowOf(h, "c3").querySelector(".hk-comment__select"));
  h.dialogs.answers.push(false);
  h.click('[data-bulk-state="deleted"]');
  await h.settle();
  assert.equal(h.dialogs.confirms.at(-1), "確定永久刪除 1 則留言？刪除後無法復原，回覆會改掛到上一層。");
  assert.equal(world.moderated.at(-1).state, "hidden", "declined: nothing was sent");
  h.close();
}

async function testModerationFailuresAndBusyState() {
  const world = makeWorld({ comments: [makeComment(1), makeComment(2)] });
  const hold = deferred();
  const h = await openList(world);
  const bulk = (state) => h.$(`[data-bulk-state="${state}"]`);

  // While a change is in flight every control that could start another is off,
  // and a second click sends nothing.
  h.api.once("POST", "/api/v1/admin/comments", async (request) => {
    world.moderated.push(request.body);
    await hold.promise;
    for (const id of request.body.ids) world.comments.find((row) => row.id === id).status = request.body.state;
    return { results: request.body.ids.map((id) => ({ id, ok: true })) };
  });
  h.click(h.$("[data-comment-select-all]"));
  h.click(bulk("spam"));
  await h.settle();
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "true");
  assert.equal(bulk("spam").disabled, true);
  assert.equal(h.$("#load-moderation").disabled, true);
  assert.equal(h.$("[data-comment-select-all]").disabled, true);
  assert.ok([...h.$$("#moderation .hk-comment__actions button")].every((node) => node.disabled), "row actions are off while saving");
  bulk("spam").dispatchEvent(new h.w.MouseEvent("click", { bubbles: true }));
  await h.settle();
  assert.equal(world.moderated.length, 1, "a second click while saving sends nothing");
  hold.resolve();
  await h.settle();
  assert.equal(world.moderated.length, 1);
  assert.deepEqual(rows(h).map((row) => row.dataset.status), ["spam", "spam"]);
  assert.equal(h.$("#load-moderation").disabled, false);
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "false");

  // Some comments could not be changed: the result says how many.
  h.api.once("POST", "/api/v1/admin/comments", (request) => ({ results: [{ id: request.body.ids[0], ok: true }, { id: request.body.ids[1], ok: false, error: "conflict" }] }));
  h.click(h.$("[data-comment-select-all]"));
  h.click(bulk("published"));
  await h.settle();
  assert.equal(status(h).textContent, "1 則留言處理失敗，請重新核對。");
  assert.equal(status(h).dataset.state, "error");
  assert.ok(h.toasts().some((text) => text.includes("1 則留言處理失敗")));

  // A rejected request keeps the selection so the change can be repeated.
  h.api.once("POST", "/api/v1/admin/comments", () => failure(503, "資料庫忙碌"));
  h.click(h.$("[data-comment-select-all]"));
  h.click(bulk("hidden"));
  await h.settle();
  assert.equal(status(h).textContent, "資料庫忙碌");
  assert.equal(status(h).dataset.state, "error");
  assert.equal(h.text("[data-comment-selected-count]"), "已選取 2 則");
  assert.equal(bulk("hidden").disabled, false, "the controls come back after a failure");
  assert.equal(h.$("#moderation").getAttribute("aria-busy"), "false");

  // The same change retried after a lost response reuses its idempotency key.
  h.api.once("POST", "/api/v1/admin/comments", () => { throw new Error("offline"); });
  h.click(bulk("hidden"));
  await h.settle();
  assert.match(status(h).textContent, /網路連線失敗/);
  h.click(bulk("hidden"));
  await h.settle();
  const posts = h.api.calls("POST", "/api/v1/admin/comments").slice(-2);
  assert.equal(posts[0].headers["idempotency-key"], posts[1].headers["idempotency-key"]);
  h.assertNoErrors();
  h.close();
}

// Focus stays near the row that was moderated so keyboard use continues.
async function testFocusAfterModeration() {
  const world = makeWorld({ comments: [makeComment(1, { status: "pending" }), makeComment(2, { status: "pending" }), makeComment(3, { status: "pending" })] });
  const h = await openList(world);
  const trigger = action(rowOf(h, "c2"), "published");
  trigger.focus();
  h.click(trigger);
  await h.settle();
  const active = h.document.activeElement;
  assert.ok(active && active.closest(".hk-comment"), "focus lands on a comment row after the list refreshed");
  assert.equal(active.closest(".hk-comment").dataset.commentId, "c2", "focus stays on the moderated row");
  h.close();
}

// ----- Restriction ----------------------------------------------------------------------

// Ported from testAdminPoliciesAndHideOnBan: the restriction dialog.
async function testRestrictionDialogHidesCommentsOnRequest() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "spam-reader", author_name: "Spammer" }), makeComment(2, { member_id: "spam-reader", author_name: "Spammer" }), makeComment(3, { member_id: "other" })] });
  const h = await openList(world);
  h.click(action(rowOf(h, "c1"), "restrict"));
  await h.settle();
  const dialog = restrictionDialog(h);
  assert.ok(dialog && dialog.open, "the restriction dialog opens");
  assert.equal(dialog.getAttribute("aria-labelledby"), dialog.querySelector("h2").id);
  assert.equal(h.text(dialog.querySelector("h2")), "禁言 Spammer");
  const hide = dialog.querySelector('input[type="checkbox"]');
  const reason = dialog.querySelector("textarea");
  const duration = dialog.querySelector("select");
  assert.equal(hide.checked, false, "hiding every comment is opt-in");
  assert.deepEqual([...duration.options].map((option) => [option.value, option.textContent]), [["24", "24 小時"], ["168", "7 天"], ["permanent", "直到解除禁言"]]);
  assert.equal(duration.value, "24");
  assert.equal(h.document.activeElement, reason, "focus starts in the reason field");
  assert.equal(reason.maxLength, 2000);

  hide.checked = true;
  reason.value = "spam";
  h.submit(dialog.querySelector("form"));
  await h.settle();
  assert.equal(world.restrictionWrites.length, 1);
  const write = world.restrictionWrites[0];
  assert.equal(write.member, "spam-reader");
  assert.equal(write.body.hide_comments, true);
  assert.equal(write.body.reason, "spam");
  assert.equal(write.csrf, "fixture-csrf");
  assert.ok(write.key, "the write carries an idempotency key");
  const until = Date.parse(write.body.until);
  assert.ok(Math.abs(until - (Date.now() + 24 * 3600000)) < 60000, "24 hours from now");
  assert.match(status(h).textContent, /已禁言此帳號，並隱藏 2 則留言。/);
  assert.ok(h.toasts().some((text) => /並隱藏 2 則留言/.test(text)));
  assert.equal(bodyDialogs(h).length, 0, "the dialog is removed");
  // The list was read again: the author's comments are hidden and the badge appears.
  assert.deepEqual(["c1", "c2", "c3"].map((id) => rowOf(h, id).dataset.status), ["hidden", "hidden", "pending"]);
  assert.ok(rowOf(h, "c1").querySelector("[data-restriction]"));
  h.assertNoErrors();
  h.close();
}

async function testRestrictionDialogDurationsAndCancel() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "reader" })] });
  const h = await openList(world);
  const open = async () => {
    h.click(action(rowOf(h, "c1"), "restrict"));
    await h.settle();
    return restrictionDialog(h);
  };

  // Cancelling closes the dialog, sends nothing and returns focus to the row.
  let dialog = await open();
  const reloads = listCalls(h).length;
  const cancel = [...dialog.querySelectorAll("button")].find((node) => node.textContent === "取消");
  h.click(cancel);
  await h.settle();
  assert.equal(bodyDialogs(h).length, 0);
  assert.equal(world.restrictionWrites.length, 0);
  assert.equal(listCalls(h).length, reloads, "cancelling does not reload the list");
  assert.equal(h.document.activeElement, action(rowOf(h, "c1"), "restrict"), "focus returns to the button that opened the dialog");

  // The close button and Escape do the same.
  dialog = await open();
  h.click(dialog.querySelector('button[aria-label="關閉"]'));
  await h.settle();
  assert.equal(bodyDialogs(h).length, 0);
  dialog = await open();
  dialog.dispatchEvent(new h.w.Event("cancel", { cancelable: true }));
  dialog.close();
  await h.settle();
  assert.equal(world.restrictionWrites.length, 0);

  // 7 days and 直到解除禁言: the second one has no end time at all.
  dialog = await open();
  dialog.querySelector("select").value = "168";
  h.submit(dialog.querySelector("form"));
  await h.settle();
  let body = world.restrictionWrites.at(-1).body;
  assert.ok(Math.abs(Date.parse(body.until) - (Date.now() + 168 * 3600000)) < 60000);
  assert.equal(body.hide_comments, false);
  assert.equal(body.reason, "");
  assert.equal(status(h).textContent, "已禁言此帳號。");

  world.restrictions.delete("reader");
  h.click("#load-moderation");
  await h.settle();
  dialog = await open();
  dialog.querySelector("select").value = "permanent";
  dialog.querySelector("textarea").value = "  repeated abuse ";
  h.submit(dialog.querySelector("form"));
  await h.settle();
  body = world.restrictionWrites.at(-1).body;
  assert.equal("until" in body, false, "a permanent restriction has no end time");
  assert.equal(body.reason, "  repeated abuse ", "the reason is sent as typed");
  h.assertNoErrors();
  h.close();
}

// A restriction that failed to reach the server is retried with the very same
// request (and idempotency key); a refusal lets the moderator change it.
async function testRestrictionRetryKeepsTheSameRequest() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "reader" })] });
  const h = await openList(world);
  h.click(action(rowOf(h, "c1"), "restrict"));
  await h.settle();
  const dialog = restrictionDialog(h);
  const form = dialog.querySelector("form");
  const reason = dialog.querySelector("textarea");
  const submit = dialog.querySelector('[type="submit"]');
  const dialogStatus = dialog.querySelector('[role="status"]');
  const feed = [];
  h.api.on("PUT", "/api/v1/admin/members/:id/restriction", (request, params) => {
    feed.push({ body: request.body, key: request.headers["idempotency-key"] });
    const next = steps.shift();
    if (next === "offline") throw new Error("offline");
    if (next === "server") return failure(503, "資料庫忙碌");
    if (next === "invalid") return failure(422, "原因過長", "invalid_input");
    world.restrictions.set(params.id, { until: request.body.until || "", reason: request.body.reason });
    return { ok: true, hidden_comments: 0 };
  });
  const steps = ["offline", "server", "invalid", "ok"];

  reason.value = "first reason";
  h.submit(form);
  await h.settle();
  assert.match(dialogStatus.textContent, /網路連線失敗/);
  assert.equal(dialogStatus.dataset.state, "error");
  assert.equal(reason.disabled, true, "the request is frozen until it is retried");
  assert.equal(submit.disabled, false);
  assert.equal(dialog.open, true);

  h.submit(form);
  await h.settle();
  assert.equal(dialogStatus.textContent, "資料庫忙碌");
  assert.equal(feed.length, 2);
  assert.equal(feed[1].key, feed[0].key, "the retry reuses the idempotency key");
  assert.deepEqual(feed[1].body, feed[0].body, "and the same body, including the end time");

  h.submit(form);
  await h.settle();
  assert.equal(dialogStatus.textContent, "原因過長");
  assert.equal(feed[2].key, feed[0].key);
  assert.equal(reason.disabled, false, "a refusal unlocks the form so it can be changed");
  reason.value = "shorter";
  h.submit(form);
  await h.settle();
  assert.equal(feed.length, 4);
  assert.notEqual(feed[3].key, feed[0].key, "a new request gets a new key");
  assert.equal(feed[3].body.reason, "shorter");
  assert.equal(bodyDialogs(h).length, 0);
  h.close();
}

// While the request is in flight the dialog cannot be dismissed.
async function testRestrictionDialogIsLockedWhileSaving() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "reader" })] });
  const hold = deferred();
  const h = await openList(world, {
    routes(api) {
      api.on("PUT", "/api/v1/admin/members/:id/restriction", async () => {
        await hold.promise;
        return { ok: true, hidden_comments: 0 };
      });
    },
  });
  h.click(action(rowOf(h, "c1"), "restrict"));
  await h.settle();
  const dialog = restrictionDialog(h);
  h.submit(dialog.querySelector("form"));
  await h.settle();
  assert.equal(h.text(dialog.querySelector('[role="status"]')), "正在套用禁言設定…");
  assert.equal(dialog.querySelector('[type="submit"]').disabled, true);
  assert.equal([...dialog.querySelectorAll("button")].filter((node) => node.textContent === "取消")[0].disabled, true);
  assert.equal(dialog.querySelector('button[aria-label="關閉"]').disabled, true);
  const escape = new h.w.Event("cancel", { cancelable: true });
  dialog.dispatchEvent(escape);
  assert.equal(escape.defaultPrevented, true, "Escape does not close the dialog while saving");
  hold.resolve();
  await h.settle();
  assert.equal(bodyDialogs(h).length, 0);
  h.close();
}

// Coordinator change: the list tells who is restricted, so each comment offers
// either 禁言帳號 or 解除禁言, with a badge for the restricted ones.
async function testRestrictedAuthorsShowABadgeAndLiftingOnly() {
  const until = ISO(36 * 3600000);
  const world = makeWorld({
    comments: [
      makeComment(1, { member_id: "limited", author_name: "Limited" }),
      makeComment(2, { member_id: "forever", author_name: "Forever" }),
      makeComment(3, { member_id: "fine", author_name: "Fine" }),
      makeComment(4, { member_id: "", author_name: "Guest" }),
      makeComment(5, { member_id: "limited", author_name: "Limited" }),
    ],
    restrictions: [["limited", { until, reason: "洗版" }], ["forever", { until: "", reason: "" }]],
  });
  const h = await openList(world);
  const badge = (id) => rowOf(h, id).querySelector("[data-restriction]");
  const buttons = (id) => actionLabels(rowOf(h, id)).filter((label) => /禁言/.test(label));

  // Restricted with an end time: the date, and the reason as the tooltip.
  assert.equal(h.text(badge("c1")), "禁言至 " + norm(h.w.HoshikiAdmin.formatDateTime(until)));
  assert.equal(badge("c1").title, "洗版");
  assert.match(badge("c1").className, /hk-badge/);
  assert.deepEqual(buttons("c1"), ["解除禁言"], "a restricted author can only be released");
  assert.equal(badge("c5") && h.text(badge("c5")), "禁言至 " + norm(h.w.HoshikiAdmin.formatDateTime(until)), "every comment of the author is marked");
  // Restricted without an end time: 已禁言, no tooltip when there is no reason.
  assert.equal(h.text(badge("c2")), "已禁言");
  assert.equal(badge("c2").title, "");
  assert.deepEqual(buttons("c2"), ["解除禁言"]);
  // Not restricted: only the restriction button and no badge.
  assert.equal(badge("c3"), null);
  assert.deepEqual(buttons("c3"), ["禁言帳號"]);
  // A guest has no account to restrict.
  assert.deepEqual(buttons("c4"), []);
  assert.equal(badge("c4"), null);

  // Lifting the restriction: ask, delete, reload; the badge and the button follow.
  h.dialogs.answers.push(false);
  h.click(action(rowOf(h, "c1"), "unrestrict"));
  await h.settle();
  assert.equal(h.dialogs.confirms.at(-1), "確定解除此帳號的禁言？");
  assert.equal(world.restrictionWrites.length, 0, "declined: nothing is sent");
  const reads = listCalls(h).length;
  h.click(action(rowOf(h, "c1"), "unrestrict"));
  await h.settle();
  assert.deepEqual(world.restrictionWrites, [{ member: "limited", method: "DELETE" }]);
  assert.equal(h.api.last("DELETE", "/api/v1/admin/members/:id/restriction").headers["x-csrf-token"], "fixture-csrf");
  assert.equal(listCalls(h).length, reads + 1, "the list is read again after lifting");
  assert.equal(status(h).textContent, "已解除禁言。");
  assert.ok(h.toasts().some((text) => text.includes("已解除禁言。")));
  assert.equal(badge("c1"), null);
  assert.equal(badge("c5"), null);
  assert.deepEqual(buttons("c1"), ["禁言帳號"]);
  assert.equal(h.document.activeElement.closest(".hk-comment")?.dataset.commentId, "c1", "focus stays in the row");

  // Restricting an author turns the button into 解除禁言 with a badge.
  h.click(action(rowOf(h, "c3"), "restrict"));
  await h.settle();
  const dialog = restrictionDialog(h);
  dialog.querySelector("select").value = "permanent";
  dialog.querySelector("textarea").value = "advertising";
  h.submit(dialog.querySelector("form"));
  await h.settle();
  assert.equal(h.text(badge("c3")), "已禁言");
  assert.equal(badge("c3").title, "advertising");
  assert.deepEqual(buttons("c3"), ["解除禁言"]);
  assert.equal(h.document.activeElement, action(rowOf(h, "c3"), "unrestrict"), "focus follows to the new button");
  h.assertNoErrors();
  h.close();
}

// Without data about who is restricted (an older server) both buttons stay, and so
// do they for a member the answer did not list.
async function testRestrictionButtonsWithoutStandingData() {
  const legacyWorld = makeWorld({ legacy: true, comments: [makeComment(1, { member_id: "reader" }), makeComment(2, { member_id: "" })] });
  const legacy = await openList(legacyWorld);
  assert.deepEqual(actionLabels(rowOf(legacy, "c1")).filter((label) => /禁言/.test(label)), ["禁言帳號", "解除禁言"]);
  assert.equal(rowOf(legacy, "c1").querySelector("[data-restriction]"), null);
  assert.deepEqual(actionLabels(rowOf(legacy, "c2")).filter((label) => /禁言/.test(label)), []);
  legacy.close();

  const unlisted = await openList(makeWorld({ comments: [makeComment(1, { member_id: "reader" })] }), {
    routes(api) {
      api.on("GET", "/api/v1/admin/comments", () => ({
        items: [makeComment(1, { member_id: "reader" })],
        total: 1,
        page: 1,
        page_size: 20,
        entries: {},
        members: { someone_else: { restricted: true } },
      }));
    },
  });
  assert.deepEqual(actionLabels(rowOf(unlisted, "c1")).filter((label) => /禁言/.test(label)), ["禁言帳號", "解除禁言"]);
  unlisted.close();

  // A malformed entry is treated as no data.
  const odd = await openList(makeWorld(), {
    routes(api) {
      api.on("GET", "/api/v1/admin/comments", () => ({
        items: [makeComment(1, { member_id: "reader" })],
        total: 1,
        page: 1,
        page_size: 20,
        entries: {},
        members: { reader: "restricted" },
      }));
    },
  });
  assert.deepEqual(actionLabels(rowOf(odd, "c1")).filter((label) => /禁言/.test(label)), ["禁言帳號", "解除禁言"]);
  odd.close();
}

// ----- Permissions: moderator fixture --------------------------------------------------------

async function testModeratorSeesOnlyTheList() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "reader" }), makeComment(2, { member_id: "" })] });
  const h = await openList(world, { identity: "moderator" });
  assert.deepEqual(h.$$("[data-admin-section-link]").map((link) => link.dataset.adminSectionLink), ["comments"]);
  assert.deepEqual(h.$$("#admin-app [data-admin-view]").map((view) => view.dataset.adminView), ["comments/list"]);
  assert.equal(h.route().route, "comments/list");
  assert.equal(h.view("comments/settings"), null, "no settings view for a moderator");
  // Moderating and restricting are theirs; changing the rules is not.
  assert.equal(rows(h).length, 2);
  assert.deepEqual(actionLabels(rowOf(h, "c1")).filter((label) => /禁言/.test(label)), ["禁言帳號"], "members.restrict allows restricting");
  const settingsLink = h.$("[data-requires='settings.manage']");
  assert.equal(settingsLink, null, "the settings link is omitted for a moderator");
  assert.equal(policyStrip(h).hidden, true, "the rules summary needs settings access");
  assert.equal(h.api.calls("GET", "/api/v1/admin/security-policy").length, 0);
  assert.equal(h.w.HoshikiAdmin.can("settings.manage"), false);

  // A hand-typed address to a view they do not have falls back to the list.
  await h.go("comments/settings", { wait: false });
  await h.settle();
  assert.equal(h.route().route, "comments/list");
  assert.ok(h.toasts().some((text) => text.includes("找不到這個畫面")));

  // Moderation works exactly as for the owner.
  h.click(action(rowOf(h, "c1"), "hidden"));
  await h.settle();
  assert.deepEqual(world.moderated, [{ ids: ["c1"], state: "hidden" }]);
  h.assertNoErrors();
  h.api.assertNoUnexpected();
  h.close();
}

// Members who may moderate but not restrict never see the restriction buttons.
async function testRestrictionNeedsItsOwnPermission() {
  const world = makeWorld({ comments: [makeComment(1, { member_id: "reader" })], restrictions: [["reader", { until: "", reason: "r" }]] });
  const h = await openList(world, {
    me: { admin: false, permissions: ["admin.access", "comments.moderate"] },
  });
  assert.deepEqual(actionLabels(rowOf(h, "c1")).filter((label) => /禁言/.test(label)), []);
  assert.ok(rowOf(h, "c1").querySelector("[data-restriction]"), "the badge is information, not an action");
  assert.equal(policyStrip(h).hidden, true);
  h.close();
}

// ----- Policy strip ------------------------------------------------------------------------------

async function testPolicyStripSummarisesTheRules() {
  const world = makeWorld({ security: { moderation_required: true, comments_paused: true, global_comments_enabled: false, allow_comment_links: true } });
  const h = await openList(world);
  assert.equal(policyStrip(h).hidden, false);
  assert.equal(h.text(policyStrip(h)), "留言區：隱藏 · 新增留言：暫停 · 新留言：先審核 · 留言連結：允許 調整留言設定");
  assert.equal(policyStrip(h).querySelector('[data-tone="warn"]').textContent, "隱藏");
  assert.equal(policyStrip(h).querySelectorAll('[data-tone="warn"]').length, 2, "closed and paused are flagged");
  assert.equal(policyStrip(h).querySelector("a").getAttribute("href"), "#/comments/settings");
  world.security = { ...world.security, moderation_required: false, comments_paused: false, global_comments_enabled: true, allow_comment_links: false };
  await h.go("comments/settings");
  await h.go("comments/list");
  assert.equal(h.text(policyStrip(h)), "留言區：顯示 · 新增留言：開放 · 新留言：直接公開 · 留言連結：不允許 調整留言設定", "the strip is read again on every visit");
  h.close();
}

// ----- Comment settings ------------------------------------------------------------------------------

const displayCard = (h) => h.$("#admin-comment-display");
const securityCard = (h) => h.$("#admin-security-policy");

// Ported from testAdminCommentPageSize: the comment display card reads the page
// size from the server, saves 1-100 only and sends nothing but its own fields.
async function testCommentPageSizeCard() {
  const world = makeWorld({ reading: { comment_page_size: 37 } });
  const h = await openSettings(world);
  const form = displayCard(h);
  const input = form.elements.namedItem("comment_page_size");
  assert.equal(input.value, "37", "the server setting replaces the template's default 20");
  assert.equal(input.disabled, false);
  assert.equal(input.min, "1");
  assert.equal(input.max, "100");
  assert.equal(input.step, "1");
  assert.equal(t(h, "[data-settings-status]", form), "");

  for (const value of ["1", "100", "7"]) {
    h.type(input, value);
    h.submit(form);
    await h.settle();
    const write = world.readingWrites.at(-1);
    assert.equal(write.body.comment_page_size, Number(value));
    assert.equal(write.body.links_page_size, undefined, "the comment size must not replace the independent friend page size");
    assert.equal(write.body.home_page_size, undefined, "or the home page size");
    assert.deepEqual(Object.keys(write.body).sort(), ["allowed_comment_orders", "comment_external_link_hint", "comment_order", "comment_page_size", "show_comment_time", "show_exact_comment_time", "show_profile_comments"], "only the card's own fields are sent");
    assert.equal(write.headers["x-csrf-token"], "fixture-csrf");
    assert.ok(write.headers["idempotency-key"]);
    assert.equal(input.value, value);
    assert.equal(input.disabled, false);
    assert.equal(t(h, "[data-settings-status]", form), "留言顯示設定已保存。");
  }
  assert.equal(world.readingWrites.length, 3);
  assert.equal(world.reading.links_page_size, 24);
  assert.equal(world.reading.home_page_size, 7);

  // Invalid sizes never reach the write API: the JavaScript check is the boundary
  // even where the browser's own validation is bypassed.
  const reportValidity = form.reportValidity.bind(form);
  form.reportValidity = () => true;
  for (const value of ["", "0", "-1", "101", "1.5", "not-a-number"]) {
    h.type(input, value);
    form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
    await h.settle();
    assert.equal(world.readingWrites.length, 3, "invalid comment page size must never reach the write API: " + value);
    assert.match(t(h, "[data-settings-status]", form), /1 至 100/);
    assert.equal(h.$("[data-settings-status]", form).dataset.state, "error");
  }
  form.reportValidity = reportValidity;
  h.close();

  // A new settings page reads the saved value back.
  const reloaded = await openSettings(world);
  assert.equal(displayCard(reloaded).elements.namedItem("comment_page_size").value, "7", "the saved page size is read back");
  reloaded.close();
}

// The old page treated a missing size as the documented default 20. The server now
// always sends it; an answer without it, or with an invalid one, leaves the card off.
async function testCommentDisplayCardRefusesInvalidServerData() {
  for (const value of [0, 101, 1.5, "7", undefined, null]) {
    const world = makeWorld();
    const h = await openSettings(world, {
      routes(api) {
        api.on("GET", "/api/v1/admin/reading-settings", () => {
          const policy = { ...world.reading };
          if (value === undefined) delete policy.comment_page_size;
          else policy.comment_page_size = value;
          return policy;
        });
      },
    });
    const form = displayCard(h);
    const label = JSON.stringify(value);
    assert.equal(form.elements.namedItem("comment_page_size").disabled, true, "invalid server data must not enable the settings form: " + label);
    assert.equal(h.$("[data-settings-save]", form).disabled, true, label);
    assert.equal(t(h, "[data-settings-status]", form), "留言顯示設定暫時無法讀取。", label);
    assert.equal(h.$("[data-settings-retry]", form).hidden, false, "a retry button is offered: " + label);
    assert.equal(world.readingWrites.length, 0);
    h.close();
  }
}

async function testCommentDisplayRules() {
  const world = makeWorld({ reading: { comment_order: "oldest", allowed_comment_orders: ["oldest", "newest"], show_comment_time: false, show_exact_comment_time: true, comment_external_link_hint: true, show_profile_comments: false } });
  const h = await openSettings(world);
  const form = displayCard(h);
  const checked = () => [...form.querySelectorAll('[name="allowed_comment_orders"]:checked')].map((node) => node.value);
  assert.deepEqual(checked(), ["oldest", "newest"]);
  assert.equal(form.elements.namedItem("comment_order").value, "oldest");
  assert.equal(form.elements.namedItem("show_comment_time").checked, false);
  assert.equal(form.elements.namedItem("show_exact_comment_time").checked, true);
  assert.equal(form.elements.namedItem("show_exact_comment_time").disabled, true, "exact time toggle is inactive when public comment time is hidden");
  assert.equal(form.elements.namedItem("comment_external_link_hint").checked, true);
  assert.equal(form.elements.namedItem("show_profile_comments").checked, false);

  // Visitors must be able to pick at least one order, and the default must be among them.
  for (const box of form.querySelectorAll('[name="allowed_comment_orders"]')) h.type(box, false);
  h.submit(form);
  await h.settle();
  assert.equal(t(h, "[data-settings-status]", form), "請至少勾選一種訪客可選排序。");
  assert.equal(world.readingWrites.length, 0);
  h.type(form.querySelector('[name="allowed_comment_orders"][value="newest"]'), true);
  h.submit(form);
  await h.settle();
  assert.equal(t(h, "[data-settings-status]", form), "預設排序「最早在前」也必須勾選為訪客可選排序。");
  assert.equal(world.readingWrites.length, 0);

  h.type(form.elements.namedItem("comment_order"), "newest");
  h.type(form.elements.namedItem("show_comment_time"), true);
  assert.equal(form.elements.namedItem("show_exact_comment_time").disabled, false, "enabling public comment time enables the exact-time option");
  h.type(form.elements.namedItem("show_exact_comment_time"), false);
  h.type(form.elements.namedItem("comment_external_link_hint"), false);
  h.type(form.elements.namedItem("show_profile_comments"), true);
  h.submit(form);
  await h.settle();
  assert.deepEqual(world.readingWrites.at(-1).body, { comment_page_size: 20, comment_order: "newest", allowed_comment_orders: ["newest"], show_comment_time: true, show_exact_comment_time: false, comment_external_link_hint: false, show_profile_comments: true });
  assert.equal(t(h, "[data-settings-status]", form), "留言顯示設定已保存。");
  h.close();
}

// Ported from testAdminPoliciesAndHideOnBan: the security card, and that the reading
// policy cards do not take its fields along.
async function testSecurityCardSerialisesItsPolicy() {
  const world = makeWorld();
  const h = await openSettings(world);
  const form = securityCard(h);
  const field = (name) => form.elements.namedItem(name);
  assert.equal(field("comment_min_interval_seconds").value, "15");
  assert.equal(field("comment_window_minutes").value, "10");
  assert.equal(field("comment_window_limit").value, "10");
  assert.equal(field("comment_daily_limit").value, "50");
  assert.equal(field("global_comments_enabled").checked, true);
  assert.equal(field("new_comments_enabled").checked, true, "the form shows 開放新增留言 for comments_paused=false");
  assert.equal(field("moderation_required").checked, false);
  assert.equal(field("allow_comment_links").checked, false);
  assert.equal(t(h, "[data-settings-status], #admin-security-policy-status", form), "");

  // An interval below 1 second is refused before anything is sent.
  h.type(field("comment_min_interval_seconds"), "0");
  form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
  await h.settle();
  assert.equal(world.securityWrites.length, 0);
  assert.match(h.text("#admin-security-policy-status"), /請填入 1 至 3600 的整數/);
  assert.equal(h.document.activeElement, field("comment_min_interval_seconds"), "focus moves to the field to fix");

  h.type(field("comment_min_interval_seconds"), "3");
  h.type(field("global_comments_enabled"), false);
  h.type(field("new_comments_enabled"), false);
  h.submit(form);
  await h.settle();
  assert.equal(world.securityWrites.length, 1);
  const write = world.securityWrites[0];
  assert.equal(write.body.comment_min_interval_seconds, 3);
  assert.equal(write.body.global_comments_enabled, false);
  assert.equal(write.body.comments_paused, true, "closing 開放新增留言 pauses new comments");
  assert.equal("new_comments_enabled" in write.body, false, "the form-only field is not sent");
  assert.equal(write.headers["x-csrf-token"], "fixture-csrf");
  assert.ok(write.headers["idempotency-key"]);
  assert.equal(h.text("#admin-security-policy-status"), "留言安全設定已保存。");
  assert.equal(world.reading.home_page_size, 7);
  assert.equal(world.readingWrites.length, 0, "saving the security card never writes the reading policy");
  // The card shows what the server answered.
  assert.equal(field("new_comments_enabled").checked, false);
  assert.equal(field("global_comments_enabled").checked, false);

  // Each of the other fields is validated against the server's limits.
  const limits = [["comment_window_minutes", "1441", "1 至 1440"], ["comment_window_limit", "1001", "1 至 1000"], ["comment_daily_limit", "10001", "1 至 10000"], ["comment_min_interval_seconds", "3601", "1 至 3600"], ["comment_window_limit", "1.5", "1 至 1000"]];
  for (const [name, value, range] of limits) {
    h.type(field(name), value);
    form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
    await h.settle();
    assert.equal(world.securityWrites.length, 1, name + "=" + value + " is refused");
    assert.match(h.text("#admin-security-policy-status"), new RegExp(range));
    h.type(field(name), name === "comment_min_interval_seconds" ? "3" : name === "comment_window_minutes" ? "10" : name === "comment_window_limit" ? "10" : "50");
  }
  h.assertNoErrors();
  h.close();
}

// Ported from testSettingsSeparationDirtyAndRetry (comment cards): a failed read
// leaves the card off with a retry; every card keeps its own unsaved state.
async function testCommentCardsRetryAndStayIndependent() {
  const world = makeWorld();
  const failing = new Set(["security", "reading"]);
  const h = await openSettings(world, {
    routes(api) {
      api.on("GET", "/api/v1/admin/security-policy", () => (failing.has("security") ? failure(503, "安全設定離線") : { ...world.security }));
      api.on("GET", "/api/v1/admin/reading-settings", () => (failing.has("reading") ? failure(503, "閱讀設定離線") : { ...world.reading }));
    },
  });
  const security = securityCard(h);
  const display = displayCard(h);
  for (const form of [security, display]) {
    assert.equal(form.querySelector('[type="submit"]').disabled, true, "no save while the settings are unknown");
    assert.equal([...form.querySelectorAll("input, select")].every((node) => node.disabled), true);
    const retry = form.querySelector("[data-settings-retry]");
    assert.equal(retry.hidden, false);
    assert.equal(retry.disabled, false, "the retry button stays usable");
  }
  assert.equal(h.text("#admin-security-policy-status"), "安全設定離線");
  assert.equal(h.$("#admin-security-policy-status").dataset.state, "error");
  assert.equal(t(h, "[data-settings-status]", display), "閱讀設定離線");

  // Only the security read recovers; the display card stays off until its own retry.
  failing.delete("security");
  h.click("#admin-security-policy-retry");
  await h.settle();
  assert.equal(security.querySelector('[type="submit"]').disabled, false);
  assert.equal(security.querySelector("[data-settings-retry]").hidden, true);
  assert.equal(h.text("#admin-security-policy-status"), "");
  assert.equal(display.querySelector('[type="submit"]').disabled, true);
  failing.delete("reading");
  h.click(display.querySelector("[data-settings-retry]"));
  await h.settle();
  assert.equal(display.querySelector('[type="submit"]').disabled, false);

  // Edit both cards: each shows its own badge, and saving one leaves the other dirty.
  h.type(security.elements.namedItem("moderation_required"), true);
  h.type(display.elements.namedItem("comment_page_size"), "30");
  assert.equal(h.$("#security-policy-dirty").hidden, false);
  assert.equal(h.$("#comment-display-dirty").hidden, false);
  assert.equal(security.dataset.dirty, "true");
  assert.equal(display.dataset.dirty, "true");
  assert.equal(h.text("#admin-security-policy-status"), "此卡片有尚未保存的變更。");
  assert.equal(h.$("[data-admin-view-link='comments/settings']").dataset.unsaved, "true", "the sub navigation marks the unsaved view");
  assert.equal(h.$("[data-admin-section-link='comments']").dataset.unsaved, "true", "so does the top navigation");
  assert.equal(h.w.HoshikiAdmin.hasUnsaved(), true);

  h.submit(security);
  await h.settle();
  assert.equal(h.$("#security-policy-dirty").hidden, true);
  assert.equal(security.dataset.dirty, "false");
  assert.equal(h.$("#comment-display-dirty").hidden, false, "saving the security card must not clear the display card's badge");
  assert.equal(display.dataset.dirty, "true");
  assert.equal(display.elements.namedItem("comment_page_size").value, "30", "the unsaved edit is kept");
  assert.equal(world.readingWrites.length, 0);
  assert.equal(h.$("[data-admin-section-link='comments']").dataset.unsaved, "true");
  h.submit(display);
  await h.settle();
  assert.equal(h.$("#comment-display-dirty").hidden, true);
  assert.equal(h.$("[data-admin-section-link='comments']").dataset.unsaved, undefined);
  assert.equal(h.w.HoshikiAdmin.hasUnsaved(), false);

  // A failed save keeps the edit and the badge, and leaves the form usable again.
  h.api.once("PUT", "/api/v1/admin/security-policy", () => failure(503, "資料庫忙碌"));
  h.type(security.elements.namedItem("allow_comment_links"), true);
  h.submit(security);
  await h.settle();
  assert.equal(h.text("#admin-security-policy-status"), "資料庫忙碌");
  assert.equal(h.$("#security-policy-dirty").hidden, false);
  assert.equal(security.elements.namedItem("allow_comment_links").checked, true);
  assert.equal(security.querySelector('[type="submit"]').disabled, false);
  h.submit(security);
  await h.settle();
  assert.equal(world.security.allow_comment_links, true);
  assert.equal(h.$("#security-policy-dirty").hidden, true);
  h.assertNoErrors();
  h.close();
}

// Leaving and coming back refreshes a card nobody edited but keeps unsaved edits.
async function testSettingsRevisitKeepsUnsavedEditsAndRefreshesTheRest() {
  const world = makeWorld();
  const h = await openSettings(world);
  const security = securityCard(h);
  const display = displayCard(h);
  h.type(security.elements.namedItem("allow_comment_links"), true);
  world.security = { ...world.security, comment_daily_limit: 99, allow_comment_links: false };
  world.reading = { ...world.reading, comment_page_size: 55 };
  h.dialogs.answers.length = 0;
  await h.go("comments/list");
  await h.go("comments/settings");
  await h.settle();
  assert.equal(security.elements.namedItem("allow_comment_links").checked, true, "the unsaved edit survives the visit");
  assert.equal(h.$("#security-policy-dirty").hidden, false);
  assert.equal(display.elements.namedItem("comment_page_size").value, "55", "an untouched card shows the server's newer value");
  h.close();
}

// On a narrow screen the entry ID and page size wait behind 「更多篩選」 (the
// stylesheet hides them while data-collapsed is true); wide screens ignore it.
// The fields stay in the form either way, so a hidden value is still applied.
async function testMoreFiltersToggle() {
  const world = makeWorld({ entries: { e1: { title: "A", url: "/a", kind: "post" } } });
  const h = await openList(world);
  const form = h.$("#admin-comment-filters");
  const toggle = form.querySelector("[data-filters-toggle]");
  const extras = [...form.querySelectorAll("[data-filter-extra]")];
  assert.equal(toggle.type, "button");
  assert.equal(h.text(toggle), "更多篩選");
  assert.equal(form.dataset.collapsed, "true", "collapsed until asked");
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  assert.deepEqual(extras.map((node) => node.querySelector("input, select").name), ["entry", "limit"], "only the entry ID and the page size are folded away");
  assert.ok(!form.querySelector(".hk-field--grow").hasAttribute("data-filter-extra"), "search stays visible");
  assert.equal(form.querySelector('[type="submit"]').hasAttribute("data-filter-extra"), false, "so does 篩選");

  h.click(toggle);
  assert.equal(form.dataset.collapsed, "false");
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  h.click(toggle);
  assert.equal(form.dataset.collapsed, "true");
  assert.equal(toggle.getAttribute("aria-expanded"), "false");

  // A value typed while the fields were open still counts after they are folded away.
  h.click(toggle);
  h.type('#admin-comment-filters [name="entry"]', "e1", { change: false });
  h.click(toggle);
  h.submit(form);
  await h.settle();
  assert.equal(listCalls(h).at(-1).query.get("entry"), "e1");
  assert.equal(h.text("[data-comment-entry-chip]"), "只看：〈A〉×", "the chip shows the folded filter");
  h.assertNoErrors();
  h.close();
}

// The strip's dots are decoration (narrow screens drop them); the words stay.
async function testPolicyStripSeparatorsAreDecorative() {
  const h = await openList(makeWorld());
  const strip = h.$("[data-comment-policy-strip]");
  const dots = [...strip.querySelectorAll(".hk-policy-strip__sep")];
  assert.equal(dots.length, 3, "one between each pair of the four rules");
  assert.ok(dots.every((node) => node.getAttribute("aria-hidden") === "true" && node.textContent.trim() === "·"));
  assert.equal(h.text(strip), "留言區：顯示 · 新增留言：開放 · 新留言：直接公開 · 留言連結：不允許 調整留言設定");
  h.close();
}

// revealPressed keeps the pressed chip of a sideways-scrolling row in view and
// leaves a row alone when the chip is already visible (jsdom has no layout, so
// the geometry is stubbed).
async function testPressedChipIsRevealedInAScrollingRow() {
  const h = await openList(makeWorld());
  const group = h.$("[data-comment-status-tabs]");
  const [all, pending, , , lastChip] = [...group.querySelectorAll(".hk-tab")];
  const place = (node, left, right) => { node.getBoundingClientRect = () => ({ left, right, top: 0, bottom: 36, width: right - left, height: 36 }); };
  Object.defineProperty(group, "scrollWidth", { configurable: true, value: 420 });
  Object.defineProperty(group, "clientWidth", { configurable: true, value: 390 });
  group.getBoundingClientRect = () => ({ left: 0, right: 390, top: 0, bottom: 40, width: 390, height: 40 });
  group.scrollLeft = 0;
  const press = (chip) => { for (const node of group.querySelectorAll(".hk-tab")) node.setAttribute("aria-pressed", String(node === chip)); };

  press(lastChip); place(lastChip, 340, 407);
  h.w.HoshikiAdmin.revealPressed(group);
  assert.equal(group.scrollLeft, 33, "the last chip is brought fully in, with a margin");
  press(pending); place(pending, 71, 138);
  group.scrollLeft = 0; h.w.HoshikiAdmin.revealPressed(group);
  assert.equal(group.scrollLeft, 0, "a chip that is already visible leaves the row where it is");
  press(all); place(all, -10, 43); group.scrollLeft = 100;
  h.w.HoshikiAdmin.revealPressed(group);
  assert.equal(group.scrollLeft, 74, "a chip cut off at the start scrolls back, with a margin");
  // The keyboard reaching a chip the browser left half hidden scrolls it fully in;
  // a visible chip, or focus outside any chip row, leaves the row alone.
  place(lastChip, 340, 407); group.scrollLeft = 0;
  lastChip.dispatchEvent(new h.w.FocusEvent("focusin", { bubbles: true }));
  assert.equal(group.scrollLeft, 33);
  place(pending, 71, 138); group.scrollLeft = 5;
  pending.dispatchEvent(new h.w.FocusEvent("focusin", { bubbles: true }));
  assert.equal(group.scrollLeft, 5);
  h.$("#load-moderation").dispatchEvent(new h.w.FocusEvent("focusin", { bubbles: true }));
  // A row that does not overflow, or without a pressed chip, is never touched.
  Object.defineProperty(group, "scrollWidth", { configurable: true, value: 390 });
  group.scrollLeft = 7; press(lastChip); h.w.HoshikiAdmin.revealPressed(group);
  assert.equal(group.scrollLeft, 7);
  h.w.HoshikiAdmin.revealPressed(null);
  h.assertNoErrors();
  h.close();
}

// The comments section leaves the owner's other screens alone.
async function testCommentsSectionNavigation() {
  const world = makeWorld();
  const h = await openList(world);
  assert.deepEqual(h.$$("[data-admin-section='comments'] [data-admin-view-link]").map((link) => h.text(link)), ["留言列表", "留言設定"]);
  assert.equal(h.$("[data-admin-section-link='comments']").getAttribute("aria-current"), "page");
  assert.equal(h.w.document.title, "留言列表 · 留言 · 後臺 · Hoshiki");
  h.click(h.$("[data-comment-moderation] a[href='#/comments/settings']"));
  await h.settle();
  await h.ready("comments/settings");
  assert.equal(h.route().route, "comments/settings");
  h.click(h.$("a[href='#/comments/list'][data-requires]"));
  await h.settle();
  assert.equal(h.route().route, "comments/list");
  h.close();
}

run({
  "moderation pagination reaches pages beyond the first 100 comments": testModerationPagination,
  "an emptied last page steps back and an inconsistent answer cannot loop": testEmptiedPageStepsBack,
  "entry titles, links and the entry scope come from the entries map": testEntryTitlesLinksAndScope,
  "comment rows are text-safe, compact and per-state": testCommentRowsAreSafeAndCompact,
  "status chips, search, entry and page size filters": testFilters,
  "the newest filter supersedes stale answers": testNewestFilterSupersedesStaleAnswers,
  "the address pre-filters the list": testRouteQueryPrefiltersTheList,
  "list failures keep or hide the list as appropriate": testListFailureStates,
  "an expired session shows the banner, not an error in the panel": testSessionExpiryAndPermissionDenied,
  "bulk selection, confirmation and one request": testBulkSelectionAndConfirmation,
  "only deletions and bulk changes ask first": testConfirmationOnlyForDeletionAndBulkChanges,
  "moderation failures, double clicks and retries": testModerationFailuresAndBusyState,
  "focus stays on the moderated row": testFocusAfterModeration,
  "restriction dialog can hide every comment of the account": testRestrictionDialogHidesCommentsOnRequest,
  "restriction durations and cancelling": testRestrictionDialogDurationsAndCancel,
  "a restriction retry sends the same request": testRestrictionRetryKeepsTheSameRequest,
  "the restriction dialog is locked while saving": testRestrictionDialogIsLockedWhileSaving,
  "restricted authors show a badge and can only be released": testRestrictedAuthorsShowABadgeAndLiftingOnly,
  "restriction buttons without standing data": testRestrictionButtonsWithoutStandingData,
  "a moderator sees only the list": testModeratorSeesOnlyTheList,
  "restricting needs members.restrict": testRestrictionNeedsItsOwnPermission,
  "the policy strip summarises the rules": testPolicyStripSummarisesTheRules,
  "comment page size card": testCommentPageSizeCard,
  "comment display card refuses invalid server data": testCommentDisplayCardRefusesInvalidServerData,
  "comment display rules": testCommentDisplayRules,
  "security card serialises its policy": testSecurityCardSerialisesItsPolicy,
  "comment cards retry and stay independent": testCommentCardsRetryAndStayIndependent,
  "revisiting the settings keeps unsaved edits": testSettingsRevisitKeepsUnsavedEditsAndRefreshesTheRest,
  "the entry ID and page size fold behind 更多篩選": testMoreFiltersToggle,
  "the policy strip separators are decorative": testPolicyStripSeparatorsAreDecorative,
  "the pressed status chip is revealed in a scrolling row": testPressedChipIsRevealedInAScrollingRow,
  "section navigation": testCommentsSectionNavigation,
});
