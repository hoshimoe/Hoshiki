const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { TextEncoder } = require("node:util");
const { JSDOM } = require("jsdom");
const assets = path.join(__dirname, "../internal/web/assets");
const coreSource = fs.readFileSync(path.join(assets, "search-core.js"), "utf8");
const uiSource = fs.readFileSync(path.join(assets, "search.js"), "utf8");
const sandbox = vm.createContext({});
vm.runInContext(coreSource, sandbox);
const core = sandbox.HoshikiSearchCore;
const docs = [
  { id: "a", kind: "post", title: "星記", text: "日本語の部分一致。繁體中文 test 100%_ literal 🚲星", url: "/posts/a", date: "2026-07-01", published_at: "2026-07-01T00:00:00Z", taxonomies: [{ id: "cat", kind: "category", slug: "tech", name: "技術" }] },
  { id: "b", kind: "post", title: "TEST", text: "other content", url: "/posts/b", date: "2025-06-01", published_at: "2025-06-01T00:00:00Z" },
  { id: "p1", kind: "page", title: "常見問題 FAQ", text: "登入問題排查步驟", url: "/faq", date: "2026-08-01", published_at: "2026-08-01T00:00:00Z" },
  ...Array.from({ length: 203 }, (_, n) => ({ id: `doc${n}`, title: `Post ${n}`, text: "body content", url: `/posts/doc${n}`, date: "2026-06-01", published_at: "2026-06-01T00:00:00Z" })),
];
const index = core.createIndex(docs);
const search = options => JSON.parse(JSON.stringify(core.search(index, options)));
assert.equal(search({ query: "test" }).items[0].id, "b", "exact title outranks newer body match");
assert.equal(search({ query: "faq" }).items[0].kind, "page", "core search preserves page kind");
assert.equal(search({ query: "ＴＥＳＴ" }).total, 2, "full width and case normalization");
for (const query of ["本語の", "繁體", "%_", "🚲星"]) assert.equal(search({ query }).items[0].id, "a", query);
assert.equal(search({ query: "1", taxonomy: "tech" }).items[0].id, "a");
assert.equal(search({ query: "test", taxonomy: "tech", taxonomyKind: "category", year: 2026, month: 7 }).total, 1);
assert.equal(search({ query: "test", taxonomy: "tech", taxonomyKind: "tag" }).total, 0);
assert.equal(search({ query: "Post", page: 11, limit: 20 }).items.length, 3);
assert.equal(search({ query: "Post", page: 999, limit: 20 }).page, 11);
assert.equal(search({ query: "Post", page: 1.5, limit: 20.5 }).page, 1);
assert.equal(search({ query: "Post", page: 1.5, limit: 20.5 }).page_size, 20);
const offsets = core.createIndex([
  { id: "early", title: "same", text: "", published_at: "2026-07-01T00:30:00+09:00" },
  { id: "later", title: "same", text: "", published_at: "2026-06-30T18:00:00Z" },
]);
assert.equal(core.search(offsets, { query: "same" }).items[0].id, "later", "date order uses instants across offsets");
const fractions = core.createIndex([
  { id: "old", title: "same", text: "", published_at: "2026-11-29T00:00:00Z" },
  { id: "new", title: "same", text: "", published_at: "2026-11-29T00:00:00.1Z" },
]);
assert.equal(core.search(fractions, { query: "same" }).items[0].id, "new", "fractional seconds sort after whole seconds");
assert.equal(search({ query: "missing" }).total, 0);
assert.equal(search({ query: " " }).total, 0);
assert.equal(search({ query: "Post" }).items[0].text, undefined, "worker only returns result metadata");
for (const [text, query, expected] of [
  ["Read ＦＡＱ here", "faq", "ＦＡＱ"],
  ["Cafe\u0301 guide", "CAFÉ", "Cafe\u0301"],
  ["The ﬃ ligature", "ffi", "ﬃ"],
  ["🚲星 guide", "星", "星"],
]) {
  const ranges = core.matchRanges(text, query);
  assert.equal(ranges.map(([from, to]) => text.slice(from, to)).join(""), expected, "highlight preserves original Unicode display text");
}
const lateBody = "開頭內容。".repeat(100) + "請查看 FAQ 的登入說明。";
const lateMatch = core.search(core.createIndex([{ id: "late", title: "登入", text: lateBody }]), { query: "ＦＡＱ" });
assert.match(lateMatch.items[0].excerpt, /FAQ/, "normalized query snippets show the matching passage");
const excerptMatch = core.search(core.createIndex([{ id: "excerpt", title: "說明", text: "正文內容", excerpt: "FAQ 摘要" }]), { query: "faq" });
assert.match(excerptMatch.items[0].excerpt, /FAQ/, "a custom excerpt match stays visible when the body does not match");
console.log("PASS client search CJK/short/literal/Unicode, ranking, scope and >200 result pagination");

const html = `<section data-public-search data-page-size="20"><form action="/search"><input name="q" type="search"></form><a data-search-all href="/search">all</a><p data-search-status></p><p data-search-empty hidden>Try a shorter query or browse archives.</p><button data-search-retry hidden>retry</button><div data-search-results></div><nav data-search-pagination hidden><button data-search-previous>prev</button><span data-search-page></span><button data-search-next>next</button></nav></section>`;
const tick = () => new Promise(resolve => setTimeout(resolve, 15));
function fixture(query = "") {
  const w = new JSDOM(html, { url: "https://blog.example/search" + query, runScripts: "outside-only" }).window;
  w.TextEncoder = TextEncoder;
  const requests = [];
  class Worker {
    constructor(url) { assert.equal(url, "/assets/search-worker.js"); }
    postMessage(data) { requests.push({ ...data, respond: result => this.onmessage({ data: { id: data.id, result } }), fail: error => this.onmessage({ data: { id: data.id, error } }), crash: () => this.onerror() }); }
    terminate() {}
  }
  w.Worker = Worker;
  w.document.querySelector("input").value = new URL(w.location).searchParams.get("q") || "";
  w.eval(coreSource); w.eval(uiSource);
  return { w, requests, field: w.document.querySelector("input"), root: w.document.querySelector("[data-public-search]") };
}

async function testUI() {
  const { w, requests, field, root } = fixture();
  const form = root.querySelector("form");
  const submit = () => form.dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
  try {
    assert.equal(requests.length, 0, "no index/worker before a query");
    field.value = "first"; submit();
    const stale = requests.shift();
    field.value = "new"; field.dispatchEvent(new w.Event("input", { bubbles: true }));
    stale.respond({ total: 1, page: 1, page_size: 20, items: [{ title: "STALE", url: "/posts/old" }] });
    assert.doesNotMatch(root.textContent, /STALE/);
    submit();
    requests.shift().respond({ total: 22, page: 1, page_size: 20, items: [
      { title: '<img src=x onerror="bad()"> new', excerpt: "<script>bad()</script> new", url: "/posts/safe", date: "2026-07-01" },
      { title: "evil", url: "javascript:bad()" }, { title: "external", url: "https://evil.example/" },
    ] });
    assert.equal(root.querySelectorAll("article").length, 1);
    assert.equal(root.querySelector("article img"), null);
    assert.match(root.querySelector("article").textContent, /<img/);
    assert.equal(root.querySelector("article h2 mark").textContent, "new");
    assert.equal(root.querySelector("article p mark").textContent, "new");
    assert.equal(new URL(root.querySelector("[data-search-all]").href).searchParams.get("q"), "new", "search all uses the edited query");
    assert.equal(root.querySelector("[data-search-pagination]").hidden, false);
    root.querySelector("[data-search-next]").click();
    assert.equal(requests[0].options.page, 2);
    assert.equal(new URL(w.location).searchParams.get("page"), "2");
    requests.shift().fail("資料暫時無法載入");
    assert.equal(root.querySelector("[data-search-retry]").hidden, false);
    assert.equal(root.querySelector("[data-search-results]").hasAttribute("aria-busy"), false);
    root.querySelector("[data-search-retry]").click();
    assert.equal(requests[0].options.page, 2, "retry retains the requested page");
    requests.shift().respond({ total: 0, page: 1, page_size: 20, items: [] });
    assert.match(root.querySelector("[data-search-status]").textContent, /沒有找到/);
    assert.equal(root.querySelector("[data-search-empty]").hidden, false, "empty results offer another way to find content");
    field.value = "字".repeat(170); submit();
    assert.equal(requests.length, 0);
    assert.match(root.querySelector("[data-search-status]").textContent, /過長/);
    field.value = ""; submit();
    assert.equal(new URL(w.location).searchParams.has("q"), false);
    console.log("PASS search UI lazy requests, stale response guard, safe rendering, URL pagination and retry");
  } finally { w.close(); }
}

async function testCompositionAndRecovery() {
  const { w, requests, field, root } = fixture();
  try {
    field.dispatchEvent(new w.CompositionEvent("compositionstart", { bubbles: true }));
    field.value = "登";
    field.dispatchEvent(new w.InputEvent("input", { bubbles: true, isComposing: true }));
    await new Promise(resolve => setTimeout(resolve, 280));
    root.querySelector("form").dispatchEvent(new w.Event("submit", { cancelable: true }));
    assert.equal(requests.length, 0, "IME composition and its Enter key do not search incomplete text");
    assert.equal(new URL(w.location).searchParams.has("q"), false);
    field.value = "登入";
    field.dispatchEvent(new w.CompositionEvent("compositionend", { bubbles: true }));
    field.dispatchEvent(new w.InputEvent("input", { bubbles: true }));
    await new Promise(resolve => setTimeout(resolve, 280));
    assert.equal(requests.length, 1, "one search after IME commits");
    assert.equal(requests[0].options.query, "登入");
    let fetched = 0;
    w.fetch = async () => { fetched++; return { ok: true, json: async () => ({ version: "recovery", items: [{ title: "登入說明", text: "登入步驟", url: "/posts/login" }] }) }; };
    requests.shift().crash();
    await tick();
    assert.equal(fetched, 1);
    assert.equal(root.querySelector("article a").textContent, "登入說明", "a worker failure recovers on the reader's device");
    assert.equal(root.querySelector("[data-search-retry]").hidden, true);
    assert.equal(requests.length, 0, "the failed worker is not restarted repeatedly");
    console.log("PASS IME composition, normalized highlights and local worker recovery");
  } finally { w.close(); }
}

async function testFallbackAndWorker() {
  const w = new JSDOM(html, { url: "https://blog.example/search?q=test", runScripts: "outside-only" }).window;
  w.TextEncoder = TextEncoder;
  w.document.querySelector("input").value = "test";
  let fetches = 0;
  w.fetch = async url => { assert.equal(url, "/search/index.json"); fetches++; return { ok: true, json: async () => ({ version: "v1", items: docs }) }; };
  try {
    w.eval(coreSource); w.eval(uiSource); await tick();
    assert.equal(fetches, 1);
    assert.equal(w.document.querySelectorAll("article").length, 2);
    w.document.querySelector("form").dispatchEvent(new w.Event("submit", { cancelable: true })); await tick();
    assert.equal(fetches, 1, "reuse freshly loaded index");
  } finally { w.close(); }
  const messages = [];
  let calls = 0;
  const workerContext = vm.createContext({ importScripts() {}, self: { postMessage: value => messages.push(value) },
    HoshikiSearchCore: core, Date, fetch: async () => { calls++; return { ok: true, json: async () => ({ version: "1", items: docs }) }; } });
  vm.runInContext(fs.readFileSync(path.join(assets, "search-worker.js"), "utf8"), workerContext);
  await Promise.all([workerContext.self.onmessage({ data: { id: 1, options: { query: "星記" } } }), workerContext.self.onmessage({ data: { id: 2, options: { query: "test" } } })]);
  assert.equal(calls, 1, "parallel searches share one index request");
  assert.equal(messages.length, 2);
  assert.equal(messages.find(message => message.id === 2).result.total, 2);
  console.log("PASS non-worker fallback and worker concurrent index request reuse");
}
async function testHistory() {
  const { w, field, requests, root } = fixture("?q=first");
  const result = { total: 1, page: 1, page_size: 20, items: [{ title: "item", url: "/posts/item" }] };
  try {
    requests.shift().respond(result);
    field.value = "second"; field.dispatchEvent(new w.Event("input", { bubbles: true }));
    await new Promise(resolve => setTimeout(resolve, 280));
    requests.shift().respond(result);
    root.querySelector("form").dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
    requests.shift().respond(result);
    assert.equal(w.history.length, 2, "submit must not add a duplicate typed query");
    w.history.back(); await tick(); await tick();
    assert.equal(new URL(w.location).searchParams.get("q"), "first");
    assert.equal(field.value, "first");
    assert.equal(requests.shift().options.query, "first");
    console.log("PASS typing/submit retains previous search and browser Back restores the query");
  } finally { w.close(); }
}
async function testScopesClearAndStates() {
  const scopeHTML = `<section data-public-search data-page-size="20" data-search-state="initial"><form action="/search"><input name="q" type="search"><button type="button" data-search-clear hidden>×</button></form><nav data-search-scopes><a href="/search" data-search-scope="" aria-current="true">全部文章</a><a href="/search?category=tech" data-search-scope="tech" data-search-scope-id="cat-1" data-search-scope-name="技術">技術</a></nav><p data-search-scope-note><span data-search-scope-label>搜尋已公開的文章標題與正文。</span> <a data-search-all href="/search" hidden>all</a></p><p data-search-status></p><div data-search-initial></div><div data-search-empty hidden><a data-search-empty-all hidden href="/search">all</a><button type="button" data-search-empty-clear>clear</button></div><div data-search-retry-wrap hidden><button data-search-retry hidden>retry</button></div><div data-search-results></div><nav data-search-pagination hidden><button data-search-previous>prev</button><span data-search-page></span><button data-search-next>next</button></nav></section>`;
  const w = new JSDOM(scopeHTML, { url: "https://blog.example/search", runScripts: "outside-only" }).window;
  w.TextEncoder = TextEncoder;
  const requests = [];
  w.Worker = class {
    postMessage(data) { requests.push({ ...data, respond: result => this.onmessage({ data: { id: data.id, result } }), fail: error => this.onmessage({ data: { id: data.id, error } }) }); }
    terminate() {}
  };
  w.eval(coreSource); w.eval(uiSource);
  const root = w.document.querySelector("[data-public-search]");
  const field = root.querySelector("input");
  const clear = root.querySelector("[data-search-clear]");
  const tech = root.querySelector('[data-search-scope="tech"]');
  try {
    assert.equal(root.dataset.searchState, "initial");
    assert.equal(clear.hidden, true);
    field.value = "login";
    root.querySelector("form").dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
    assert.equal(root.dataset.searchState, "loading");
    assert.equal(clear.hidden, false);
    requests.shift().respond({ total: 1, page: 1, page_size: 20, items: [{ kind: "page", title: "login FAQ", excerpt: "steps to login", url: "/faq", date: "2026-12-01" }] });
    assert.equal(root.dataset.searchState, "results");
    assert.equal(root.querySelector("[data-search-status]").textContent, "找到 1 筆內容。");
    assert.equal(root.querySelector("article .search-result-kind").textContent, "頁面");
    assert.equal(root.querySelector("article h2 a").getAttribute("href"), "/faq");
    assert.equal(root.querySelector("article h2 mark").textContent, "login");
    assert.equal(root.querySelector("article p mark").textContent, "login");

    tech.click();
    assert.equal(new URL(w.location).searchParams.get("category"), "tech");
    assert.equal(new URL(w.location).searchParams.get("q"), "login", "switching category preserves query");
    assert.equal(root.querySelector('input[name="category"]').value, "tech");
    assert.match(root.querySelector("[data-search-scope-label]").textContent, /技術/);
    assert.equal(root.querySelector("[data-search-all]").hidden, false);
    assert.equal(requests[0].options.taxonomy, "tech");
    requests.shift().respond({ total: 0, page: 1, page_size: 20, items: [] });
    assert.equal(root.dataset.searchState, "empty");
    assert.equal(root.querySelector("[data-search-empty-all]").hidden, false);

    w.history.back(); await tick(); await tick();
    assert.equal(new URL(w.location).searchParams.has("category"), false);
    assert.equal(new URL(w.location).searchParams.get("q"), "login");
    assert.equal(root.querySelector('input[name="category"]'), null);
    requests.shift().fail("offline");
    assert.equal(root.dataset.searchState, "error");
    assert.equal(root.querySelector("[data-search-retry-wrap]").hidden, false);

    clear.click();
    assert.equal(field.value, "");
    assert.equal(root.dataset.searchState, "initial");
    assert.equal(clear.hidden, true);
    console.log("PASS scope chips preserve query, popstate restores scope, 5-state machine and clear reset");
  } finally { w.close(); }
}

function testPriorityAuthorAndSort() {
  const priorityDocs = [
    { id: "p-pin", kind: "post", title: "Alpha Note", text: "shared keyword", url: "/posts/p-pin", date: "2026-01-01", published_at: "2026-01-01T00:00:00Z", author_name: "Alice", author_key: "alicekey12345678", pinned: 5, priority: -10 },
    { id: "p-hi", kind: "post", title: "Beta Note", text: "shared keyword", url: "/posts/p-hi", date: "2026-02-01", published_at: "2026-02-01T00:00:00Z", author_name: "Bob", author_key: "bobkey1234567890", pinned: 0, priority: 80 },
    { id: "p-new", kind: "post", title: "Gamma Note", text: "shared keyword", url: "/posts/p-new", date: "2026-05-01", published_at: "2026-05-01T00:00:00Z", author_name: "Alice", author_key: "alicekey12345678", pinned: 0, priority: 0 },
  ];
  const idx = core.createIndex(priorityDocs);
  const runSearch = options => JSON.parse(JSON.stringify(core.search(idx, options)));
  assert.deepEqual(runSearch({ query: "shared", sort: "priority" }).items.map(i => i.id), ["p-pin", "p-hi", "p-new"]);
  assert.deepEqual(runSearch({ query: "shared", sort: "newest" }).items.map(i => i.id), ["p-new", "p-hi", "p-pin"]);
  assert.deepEqual(runSearch({ query: "shared", sort: "oldest" }).items.map(i => i.id), ["p-pin", "p-hi", "p-new"]);
  assert.deepEqual(runSearch({ query: "", author: "bobkey1234567890", sort: "priority" }).items.map(i => i.id), ["p-hi"]);
  assert.deepEqual(runSearch({ query: "", pinned: "pinned", sort: "priority" }).items.map(i => i.id), ["p-pin"]);
  console.log("PASS client search author, pinned, and priority/date sort");
}

(async () => { testPriorityAuthorAndSort(); await testUI(); await testFallbackAndWorker(); await testHistory(); await testCompositionAndRecovery(); await testScopesClearAndStates(); })().catch(error => { console.error(error); process.exitCode = 1; });
