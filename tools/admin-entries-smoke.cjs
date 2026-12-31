// Browser tests for the admin entry lists (文章, 頁面), the editor routes and
// resume banner, and the category manager, run against the /admin page the Go
// server renders (tools/fixtures) with admin.js and admin-entries.js. The fake
// API in admin-entries-backend.cjs answers like internal/web/server.go.
"use strict";
const assert = require("node:assert/strict");
const { run, settle, tick, failure } = require("./admin-harness.cjs");
const { openAdmin, FIXED_TIME } = require("./admin-entries-backend.cjs");

const CATEGORIES = [
  { id: "cat-tech", name: "技術", slug: "tech" },
  { id: "cat-life", name: "生活", slug: "life" },
];
const TECH = { id: "cat-tech", kind: "category", name: "技術", slug: "tech" };
const LIFE = { id: "cat-life", kind: "category", name: "生活", slug: "life" };
const ENTRIES = [
  { id: "a", title: "Alpha", slug: "alpha", status: "published", body: "alpha body", taxonomies: [TECH] },
  { id: "b", title: "Beta", slug: "beta", status: "draft", visibility: "private", author_id: "writer", author_name: "Writer" },
  { id: "c", title: "Gamma", slug: "gamma", status: "trash" },
  { id: "d", title: "Delta", slug: "delta", status: "published", author_id: "writer", author_name: "Writer", taxonomies: [LIFE] },
  { id: "p", kind: "page", title: "About", slug: "about", status: "published", page_template: "builtin-about" },
  { id: "q", kind: "page", title: "Plain page", slug: "plain", status: "draft" },
];

const query = (request) => Object.fromEntries(request.query);
const listCalls = (h, kind) => h.api.calls("GET", "/api/v1/admin/entries").filter((request) => !kind || request.query.get("kind") === kind);
const titles = (h, kind = "post") => h.rows(kind).map((row) => row.querySelector(".hk-cell-title").textContent);
const counts = (h, kind = "post") => Object.fromEntries(h.$$(`[data-entry-list="${kind}"] .hk-count[data-count]`).map((node) => [node.dataset.count, node.hidden ? null : node.textContent]));
const pressed = (root, attribute) => [...root.querySelectorAll(`[${attribute}]`)].filter((node) => node.getAttribute("aria-pressed") === "true").map((node) => node.getAttribute(attribute));
const button = (root, label) => [...root.querySelectorAll("button")].find((node) => node.textContent.trim() === label);
const links = (row) => [...row.querySelectorAll(".hk-row-actions a")].map((link) => [link.textContent, link.getAttribute("href")]);

// Every list request names each filter at most once: the server rejects a
// repeated kind/status/scope/counts with 422 instead of guessing.
function assertSingleFilters(h) {
  for (const request of listCalls(h)) {
    for (const name of new Set(request.query.keys())) assert.equal(request.query.getAll(name).length, 1, `${name} repeated in ${request.url}`);
  }
}

async function testListStatusScopeCountsAndFilters() {
  const h = await openAdmin({ data: { entries: ENTRIES, categories: CATEGORIES } });
  try {
    const list = h.list("post");
    assert.equal(h.route().route, "entries/posts", "the admin opens on the post list");
    assert.deepEqual(listCalls(h).map(query), [{ kind: "post", status: "active", limit: "20", counts: "1" }], "first load asks for active entries with counts");
    assert.deepEqual(titles(h), ["Alpha", "Beta", "Delta"], "active hides the trash");
    assert.deepEqual(counts(h), { active: "3", published: "2", scheduled: "0", draft: "1", trash: "1" });
    assert.deepEqual(pressed(list, "data-status"), ["active"]);
    assert.deepEqual(pressed(list, "data-scope"), ["all"]);
    assert.equal(list.querySelector("[data-entry-scope]").hidden, false, "editors of every entry get the scope switch");
    assert.equal(list.querySelector("[data-entry-scope-note]").hidden, true);
    assert.equal(list.querySelector('th[data-col="author"]').hidden, false);

    const [alpha, beta, delta] = h.rows();
    assert.equal(alpha.querySelector(".hk-cell-title").getAttribute("href"), "#/entries/edit/a");
    assert.equal(alpha.querySelector(".hk-cell-sub").textContent, "/alpha");
    assert.equal(alpha.querySelector(".hk-badge[data-status]").dataset.status, "published");
    assert.equal(alpha.querySelector(".hk-badge[data-status]").textContent, "已發佈");
    assert.equal(alpha.querySelector('td[data-col="author"]').textContent, "Owner");
    assert.equal(alpha.querySelector('td[data-col="author"]').hidden, false);
    assert.equal(alpha.querySelector(".hk-col-meta").textContent, "技術");
    assert.equal(alpha.querySelector("time").getAttribute("datetime"), FIXED_TIME);
    assert.deepEqual(links(alpha), [["編輯", "#/entries/edit/a"], ["檢視", "/posts/alpha"]], "public published entries link to the site");
    assert.equal(beta.querySelector(".hk-badge[data-status]").textContent, "草稿");
    assert.match(beta.querySelector(".hk-cell-sub").textContent, /私人/, "private entries are marked");
    assert.deepEqual(links(beta), [["編輯", "#/entries/edit/b"], ["預覽", "/admin/preview/entry/b"]], "drafts link to admin preview rather than a public post URL");
    assert.equal(beta.querySelector(".hk-col-meta").textContent, "—");
    assert.equal(beta.querySelector('td[data-col="author"]').textContent, "Writer");
    assert.deepEqual(links(delta)[1], ["檢視", "/posts/delta"]);
    const category = list.querySelector('[data-entry-filters] select[name="category"]');
    assert.deepEqual([...category.options].map((option) => [option.value, option.textContent]), [["", "所有分類"], ["cat-tech", "技術"], ["cat-life", "生活"]]);

    // Status chips filter without asking for the counts again.
    h.click(button(list, "草稿1"));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "draft", limit: "20" });
    assert.deepEqual(titles(h), ["Beta"]);
    assert.deepEqual(pressed(list, "data-status"), ["draft"]);
    h.click(list.querySelector('[data-status="trash"]'));
    await settle();
    assert.deepEqual(titles(h), ["Gamma"]);
    assert.equal(h.rows()[0].querySelector(".hk-badge[data-status]").textContent, "垃圾桶");

    // Only mine: narrower counts, no author column.
    h.click(list.querySelector('[data-scope="mine"]'));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "trash", scope: "mine", limit: "20", counts: "1" });
    assert.deepEqual(titles(h), ["Gamma"]);
    assert.deepEqual(counts(h), { active: "1", published: "1", scheduled: "0", draft: "0", trash: "1" });
    assert.deepEqual(pressed(list, "data-scope"), ["mine"]);
    assert.equal(list.querySelector('th[data-col="author"]').hidden, true, "my own list has no author column");
    assert.equal(h.rows()[0].querySelector('td[data-col="author"]').hidden, true);
    const before = listCalls(h).length;
    h.click(list.querySelector('[data-scope="mine"]'));
    await settle();
    assert.equal(listCalls(h).length, before, "pressing the current scope again does not reload");
    h.click(list.querySelector('[data-scope="all"]'));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "trash", limit: "20", counts: "1" });
    assert.deepEqual(counts(h), { active: "3", published: "2", scheduled: "0", draft: "1", trash: "1" });
    assert.equal(list.querySelector('th[data-col="author"]').hidden, false);
    h.click(list.querySelector('[data-status="active"]'));
    await settle();

    // Search waits for typing to pause, then asks once.
    const search = list.querySelector('[data-entry-filters] input[name="q"]');
    const typed = listCalls(h).length;
    for (const value of ["a", "al", "alp"]) h.type(search, value, { change: false });
    await tick(120);
    assert.equal(listCalls(h).length, typed, "no request while typing");
    await tick(250);
    await settle();
    assert.equal(listCalls(h).length, typed + 1, "one request after typing stops");
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "active", q: "alp", limit: "20" });
    assert.deepEqual(titles(h), ["Alpha"]);
    // Enter submits at once.
    h.type(search, "delta", { change: false });
    h.submit(list.querySelector("[data-entry-filters]"));
    await settle();
    assert.equal(listCalls(h).length, typed + 2);
    await tick(300);
    assert.equal(listCalls(h).length, typed + 2, "submitting cancels the pending search");
    assert.deepEqual(titles(h), ["Delta"]);

    // Category and page size selects reload immediately.
    h.type(search, "", { change: false });
    h.type(category, "cat-life");
    await settle();
    assert.equal(query(listCalls(h).at(-1)).category, "cat-life");
    assert.deepEqual(titles(h), ["Delta"]);
    h.type(list.querySelector('[data-entry-filters] select[name="limit"]'), "50");
    await settle();
    assert.equal(query(listCalls(h).at(-1)).limit, "50");

    // A filter without matches explains itself and offers to clear the filters.
    h.click(list.querySelector('[data-status="draft"]'));
    await settle();
    assert.deepEqual(titles(h), []);
    const empty = list.querySelector("[data-entry-empty]");
    assert.equal(empty.hidden, false);
    assert.equal(list.querySelector("[data-entry-table]").hidden, true);
    assert.equal(empty.querySelector(".hk-empty__text").textContent, "找不到符合篩選條件的文章。");
    h.click(button(empty, "清除篩選"));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "active", limit: "20" }, "clearing resets search, category, size and status");
    assert.deepEqual(pressed(list, "data-status"), ["active"]);
    assert.equal(category.value, "");
    assert.deepEqual(titles(h), ["Alpha", "Beta", "Delta"]);
    assert.equal(empty.hidden, true);
    assert.equal(list.querySelector("[data-entry-table]").hidden, false);

    // Unfiltered empty states name the status and offer a new entry outside the trash.
    h.backend.entries = h.backend.entries.filter((item) => item.status !== "draft" || item.kind !== "post");
    h.click(list.querySelector('[data-status="draft"]'));
    await settle();
    assert.equal(empty.querySelector(".hk-empty__text").textContent, "沒有文章草稿。");
    assert.deepEqual([...empty.querySelectorAll(".hk-empty__actions a")].map((link) => [link.textContent, link.getAttribute("href")]), [["新增文章", "#/entries/new/post"]]);
    h.backend.entries = h.backend.entries.filter((item) => item.status !== "trash");
    h.click(list.querySelector('[data-status="trash"]'));
    await settle();
    assert.equal(empty.querySelector(".hk-empty__text").textContent, "垃圾桶是空的。");
    assert.equal(empty.querySelectorAll(".hk-empty__actions a").length, 0);
    assertSingleFilters(h);
    h.api.assertNoUnexpected();
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

async function testListPagingStaleResponsesAndErrors() {
  const many = Array.from({ length: 25 }, (_, index) => ({ id: "n" + String(index + 1).padStart(2, "0"), title: "Note " + (index + 1), slug: "note-" + (index + 1), status: index % 2 ? "draft" : "published" }));
  let failList = true;
  const h = await openAdmin({
    data: { entries: many },
    routes(api, w, backend) {
      api.on("GET", "/api/v1/admin/entries", (request) => (failList ? failure(503, "暫時無法連線") : backend.handlers.list(request)));
    },
  });
  try {
    const list = h.list("post");
    const status = list.querySelector("[data-entry-status]");
    // The first load failing shows an error with a retry, not an empty list.
    assert.equal(status.dataset.state, "error");
    assert.match(status.textContent, /無法載入文章列表：暫時無法連線/);
    assert.equal(list.querySelector("[data-entry-empty]").hidden, true, "a failed load is not an empty list");
    assert.equal(list.querySelector("[data-entry-pager]").hidden, true);
    assert.equal(h.rows().length, 0);
    failList = false;
    h.click(button(status, "重試"));
    await settle();
    assert.equal(query(listCalls(h).at(-1)).counts, "1", "the retry still asks for the counts");
    assert.equal(status.textContent, "");
    assert.equal(status.dataset.state, undefined);
    assert.equal(h.rows().length, 20);
    assert.deepEqual(counts(h), { active: "25", published: "13", scheduled: "0", draft: "12", trash: "0" });

    const pager = list.querySelector("[data-entry-pager]");
    const [previous, next] = pager.querySelectorAll(".hk-pager__buttons button");
    assert.equal(pager.hidden, false);
    assert.equal(pager.querySelector(".hk-pager__info").textContent, "第 1 / 2 頁 · 共 25 篇");
    assert.equal(previous.disabled, true);
    assert.equal(next.disabled, false);
    h.click(next);
    await settle();
    assert.equal(query(listCalls(h).at(-1)).page, "2");
    assert.equal(h.rows().length, 5);
    assert.equal(pager.querySelector(".hk-pager__info").textContent, "第 2 / 2 頁 · 共 25 篇");
    assert.equal(previous.disabled, false);
    assert.equal(next.disabled, true);

    // A refresh after entries disappeared lands on the last page that exists.
    h.backend.entries.splice(0, 10);
    h.click(h.$('[data-admin-view-link="entries/posts"]'));
    await settle();
    const refreshed = listCalls(h).slice(-2).map(query);
    assert.equal(refreshed[0].page, "2", "the refresh keeps the page");
    assert.equal(refreshed[1].page, undefined, "then falls back to page 1");
    assert.equal(h.rows().length, 15);
    assert.equal(pager.querySelector(".hk-pager__info").textContent, "第 1 / 1 頁 · 共 15 篇");
    assert.ok([...pager.querySelectorAll(".hk-pager__buttons button")].every((node) => node.hidden), "one page needs no page buttons");

    // The latest filter wins even when an older answer arrives later.
    const gate = h.backend.gate("GET", "/api/v1/admin/entries", h.backend.handlers.list);
    h.click(list.querySelector('[data-status="draft"]'));
    await settle();
    h.click(list.querySelector('[data-status="published"]'));
    await settle();
    const stale = gate.next();
    const latest = gate.next();
    assert.equal(stale.request.query.get("status"), "draft");
    assert.equal(latest.request.query.get("status"), "published");
    assert.equal(list.getAttribute("aria-busy"), "true");
    assert.equal(status.dataset.state, "loading");
    await latest.release();
    assert.ok(h.rows().every((row) => row.dataset.entryStatus === "published"));
    const shown = titles(h);
    await stale.release();
    assert.deepEqual(titles(h), shown, "a stale answer cannot replace the current list");
    assert.equal(list.hasAttribute("aria-busy"), false);
    // A stale failure is ignored too.
    h.click(list.querySelector('[data-status="draft"]'));
    await settle();
    h.click(list.querySelector('[data-status="active"]'));
    await settle();
    const staleFailure = gate.next();
    await gate.next().release();
    await staleFailure.release(failure(503, "舊請求失敗"));
    assert.equal(status.dataset.state, undefined, "an outdated failure does not show an error");
    assert.equal(h.rows().length, 15);
    gate.open();
    // Once loaded, a failed refresh keeps the rows that are on screen.
    failList = true;
    h.api.on("GET", "/api/v1/admin/entries", request => failList ? failure(503, "暫時無法連線") : h.backend.handlers.list(request));
    h.click(list.querySelector('[data-status="published"]'));
    await settle();
    assert.equal(status.dataset.state, "error");
    assert.equal(h.rows().length, 15, "rows stay while the refresh failed");
    failList = false;
    h.click(button(status, "重試"));
    await settle();
    assert.ok(h.rows().every((row) => row.dataset.entryStatus === "published"));
    assertSingleFilters(h);
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

// Servers from before the redesign reject status=active and scope with 422 and
// know nothing about counts, scope or can_view_all in the answer.
async function testListFallsBackOnOlderServers() {
  const h = await openAdmin({
    data: { entries: ENTRIES },
    routes(api, w, backend) {
      api.on("GET", "/api/v1/admin/entries", (request) => {
        if (request.query.get("status") === "active" || request.query.has("scope")) return failure(422, "invalid_input", "invalid_input");
        const { counts: _counts, scope: _scope, can_view_all: _all, ...answer } = backend.handlers.list(request);
        return answer;
      });
    },
  });
  try {
    const list = h.list("post");
    assert.deepEqual(listCalls(h).map(query), [
      { kind: "post", status: "active", limit: "20", counts: "1" },
      { kind: "post", limit: "20", counts: "1" },
    ]);
    assert.equal(list.querySelector("[data-entry-status]").dataset.state, undefined, "the fallback is silent");
    assert.equal(h.rows().length, 4, "without a status the old server lists every status");
    assert.ok(Object.values(counts(h)).every((value) => value === null), "unknown counts stay hidden");
    h.click(list.querySelector('[data-scope="mine"]'));
    await settle();
    assert.deepEqual(listCalls(h).slice(-2).map(query), [
      { kind: "post", scope: "mine", limit: "20", counts: "1" },
      { kind: "post", limit: "20", counts: "1" },
    ], "status=active is not tried again; scope is dropped");
    assert.equal(list.querySelector("[data-entry-scope]").hidden, true, "a server that cannot narrow the list hides the switch");
    assert.deepEqual(pressed(list, "data-scope"), ["all"]);
    h.click(list.querySelector('[data-status="draft"]'));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", status: "draft", limit: "20" });
    assert.deepEqual(titles(h), ["Beta"]);
    h.click(list.querySelector('[data-status="active"]'));
    await settle();
    assert.deepEqual(query(listCalls(h).at(-1)), { kind: "post", limit: "20" });
    assert.equal(list.querySelector("[data-entry-status]").dataset.state, undefined);
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

async function testAuthorSeesOnlyOwnEntries() {
  const own = [
    { id: "mine-1", title: "My draft", slug: "my-draft", status: "draft", author_id: "author", author_name: "Author" },
    { id: "mine-2", title: "My post", slug: "my-post", status: "published", author_id: "author", author_name: "Author" },
    { id: "mine-3", title: "My old post", slug: "my-old", status: "trash", author_id: "author", author_name: "Author" },
  ];
  const h = await openAdmin({ identity: "author", data: { entries: [...ENTRIES, ...own] } });
  try {
    const list = h.list("post");
    assert.equal(h.$('[data-admin-section-link="entries"]').getAttribute("aria-current"), "page");
    assert.equal(list.querySelector("[data-entry-scope]").hidden, true, "authors have no scope switch");
    assert.equal(list.querySelector("[data-entry-scope-note]").hidden, false);
    assert.equal(list.querySelector("[data-entry-scope-note]").textContent, "只列出你撰寫的文章。");
    assert.deepEqual(listCalls(h).map(query), [{ kind: "post", status: "active", limit: "20", counts: "1" }], "the server narrows an author's list; the page sends no scope");
    assert.deepEqual(titles(h), ["My draft", "My post"]);
    assert.deepEqual(counts(h), { active: "2", published: "1", scheduled: "0", draft: "1", trash: "1" });
    assert.equal(list.querySelector('th[data-col="author"]').hidden, true, "no author column for an author's own list");
    assert.ok(h.rows().every((row) => row.querySelector('td[data-col="author"]').hidden));
    assert.equal(list.querySelector("[data-entry-new]").hidden, false, "authors can start entries");
    h.click(list.querySelector('[data-status="trash"]'));
    await settle();
    assert.deepEqual(titles(h), ["My old post"]);
    assert.ok(listCalls(h).every((request) => !request.query.has("scope")));

    // The editor offers no publishing to an author without entries.publish.
    await h.visit("entries/edit/mine-2");
    assert.equal(h.field("title").value, "My post");
    for (const id of ["publish", "withdraw", "trash", "restore"]) {
      assert.equal(h.$("#" + id).hidden, true, `#${id} hidden without entries.publish`);
      assert.equal(h.$("#" + id).disabled, true, `#${id} disabled without entries.publish`);
    }
    assert.equal(h.$("#editor-save").hidden, false, "saving a draft stays available");
    // Someone else's entry is not available to an author.
    await h.visit("entries/edit/a");
    assert.match(h.status().textContent, /無法載入內容：找不到這篇內容。/);
    assert.ok(h.toasts().some((text) => text.includes("找不到這篇內容，可能已被刪除或沒有權限。")));
    assert.equal(h.field("title").value, "My post", "the open entry stays");
    assert.equal(h.form.hidden, false, "something is open, so the editor stays and no not-found panel replaces it");
    assert.equal(h.$("[data-editor-missing]").hidden, true);
    assert.equal(h.w.location.hash, "#/entries/edit/mine-2", "the address follows the entry still shown");
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

async function testPriorityPinningAndAuthorFilter() {
  const items = [
    { id: "p-pin", title: "Pinned Notice", slug: "pinned-notice", status: "published", author_id: "owner", author_name: "Owner", author_key: "ownerkey12345678", pinned: 10, priority: 0, published_at: "2026-11-01T00:00:00Z" },
    { id: "p-hi", title: "Priority Guide", slug: "priority-guide", status: "published", author_id: "writer", author_name: "Writer", author_key: "writerkey1234567", pinned: 0, priority: 50, published_at: "2026-11-02T00:00:00Z" },
    { id: "p-new", title: "Newest Note", slug: "newest-note", status: "published", author_id: "owner", author_name: "Owner", author_key: "ownerkey12345678", pinned: 0, priority: 0, published_at: "2026-11-05T00:00:00Z" },
  ];
  const h = await openAdmin({ data: { entries: items } });
  try {
    const list = h.list("post");
    assert.deepEqual(titles(h), ["Pinned Notice", "Priority Guide", "Newest Note"]);
    assert.match(h.rows()[0].textContent, /置頂 10/);
    assert.match(h.rows()[1].textContent, /優先級 50/);
    assert.equal(h.rows()[0].querySelector('td[data-col="author"] a').getAttribute("href"), "/people/ownerkey12345678");

    const filters = list.querySelector("[data-entry-filters]");
    const authorSelect = filters.elements.namedItem("author");
    assert.equal(authorSelect.closest("[data-entry-author-filter]").hidden, false);
    authorSelect.value = "writer";
    authorSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    await settle();
    assert.deepEqual(titles(h), ["Priority Guide"]);

    authorSelect.value = "";
    authorSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    await settle();
    const pinnedSelect = filters.elements.namedItem("pinned");
    pinnedSelect.value = "pinned";
    pinnedSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    await settle();
    assert.deepEqual(titles(h), ["Pinned Notice"]);

    pinnedSelect.value = "";
    const sortSelect = filters.elements.namedItem("sort");
    sortSelect.value = "published_desc";
    sortSelect.dispatchEvent(new h.w.Event("change", { bubbles: true }));
    await settle();
    assert.deepEqual(titles(h), ["Newest Note", "Priority Guide", "Pinned Notice"]);

    await h.visit("entries/edit/p-hi");
    assert.equal(h.field("priority").value, "50");
    assert.equal(h.field("is_pinned").checked, false);
    h.field("is_pinned").checked = true;
    h.field("is_pinned").dispatchEvent(new h.w.Event("input", { bubbles: true }));
    assert.equal(h.field("pinned").value, "1");
    h.field("priority").value = "120";
    h.field("priority").dispatchEvent(new h.w.Event("input", { bubbles: true }));
    h.click(h.$("#editor-save"));
    await settle();
    assert.equal(h.backend.entries.find((e) => e.id === "p-hi").pinned, 1);
    assert.equal(h.backend.entries.find((e) => e.id === "p-hi").priority, 120);
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

async function testCategoryLinkPrefiltersTheList() {
  const h = await openAdmin({ hash: "#/entries/posts?category=tech", data: { entries: ENTRIES, categories: CATEGORIES } });
  try {
    const last = listCalls(h).at(-1);
    assert.ok(last, "list request was sent");
    const catParam = last.query.get("category");
    assert.ok(catParam === "tech" || catParam === "cat-tech", `unexpected category query param: ${catParam}`);
    const select = h.list("post").querySelector('[data-entry-filters] select[name="category"]');
    assert.ok(select.value, "category select should be set");
    assert.equal(select.selectedOptions[0]?.textContent, "技術");
    const techOptions = [...select.options].filter((opt) => opt.textContent === "技術");
    assert.equal(techOptions.length, 1, "should not render duplicate category option");
    assert.deepEqual(titles(h), ["Alpha"]);
    h.assertNoErrors();
  } finally {
    h.close();
  }
}

run({
  testListStatusScopeCountsAndFilters,
  testListPagingStaleResponsesAndErrors,
  testListFallsBackOnOlderServers,
  testAuthorSeesOnlyOwnEntries,
  testPriorityPinningAndAuthorFilter,
  testCategoryLinkPrefiltersTheList,
});
