const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { JSDOM } = require("jsdom");

const siteJS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/site.js"), "utf8");
const collectionsJS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/collections.js"), "utf8");
const colorModeJS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/color-mode.js"), "utf8");

function readTemplate(name, defineName = "") {
  let raw = fs.readFileSync(path.join(__dirname, "../internal/web/templates/" + name + ".gohtml"), "utf8");
  if (defineName) {
    const startMarker = `{{define "${defineName}"}}`;
    const start = raw.indexOf(startMarker);
    if (start >= 0) {
      const rest = raw.slice(start + startMarker.length);
      const nextDefine = rest.search(/\r?\n\{\{define "/);
      raw = nextDefine >= 0 ? rest.slice(0, nextDefine) : rest;
      raw = raw.replace(/\{\{end\}\}\s*$/, "");
    }
  }
  return raw.replace(/\{\{[^}]+\}\}/g, "");
}

function interactiveWindow(html, url = "https://blog.example/admin") {
  const dom = new JSDOM(html, { url, runScripts: "outside-only", pretendToBeVisual: true });
  const w = dom.window;
  w.confirm = () => { throw new Error("unexpected native window.confirm"); };
  w.prompt = () => { throw new Error("unexpected native window.prompt"); };
  w.matchMedia = () => ({ matches: false, addEventListener() {} });
  w.HTMLDialogElement.prototype.showModal = function () { this.setAttribute("open", ""); };
  w.HTMLDialogElement.prototype.close = function () {
    const wasOpen = this.hasAttribute("open");
    this.removeAttribute("open");
    if (wasOpen) this.dispatchEvent(new w.Event("close"));
  };
  w.document.addEventListener("hoshiki:dialog-open", (event) => {
    event.detail?.dialog?.querySelector("[data-hoshiki-dialog-confirm]")?.click();
  });
  return w;
}

const ok = (data, status = 200) => ({ ok: true, status, json: async () => data });
const errResp = (status, message) => ({ ok: false, status, json: async () => ({ error: { message } }) });
const settle = () => new Promise((resolve) => setTimeout(resolve, 25));

async function testPublicNavGroupsCollectionsAndAppearance() {
  const html = `
  <html lang="zh-Hant">
  <head></head>
  <body>
    <header class="site-header" id="page-top">
      <nav class="site-nav">
        <details class="nav-group" data-nav-group>
          <summary class="nav-group-trigger">分類</summary>
          <div class="nav-group-menu" role="list">
            <a role="listitem" id="nav-g1" href="/tech">技術</a>
            <a role="listitem" id="nav-g2" href="/life">生活</a>
          </div>
        </details>
        ${readTemplate("appearance")}
      </nav>
    </header>
    <main>
      <section class="friends-section friends" id="friends" data-page="1" data-page-size="1" data-sort="name" data-direction="asc">
        <form class="friends-filters" method="get" action="/custom-friends#friends">
          <select name="sort"><option value="name">名稱</option></select>
          <select name="direction"><option value="asc">升序</option></select>
          <select name="category"><option value="">所有分類</option><option value="Dev">Dev</option><option value="Empty">Empty</option></select>
          <button type="submit" data-friends-submit>套用</button>
        </form>
        <div class="friends-grid">
          <article class="friend-card" data-friend-name="Alpha" data-category="Dev" data-created="1" data-order="1"><div class="friend-heading"><h3><a href="https://alpha.example">Alpha</a></h3></div></article>
          <article class="friend-card" data-friend-name="Beta" data-category="Dev" data-created="2" data-order="2" hidden><div class="friend-heading"><h3><a href="https://beta.example">Beta</a></h3></div></article>
        </div>
        <p class="muted" data-friends-empty hidden>這個分類暫時沒有友鏈。</p>
        <nav class="pagination"><a href="/custom-friends?page=0#friends" data-friends-previous hidden>←</a><span data-friends-page>1</span><a href="/custom-friends?page=2#friends" data-friends-next>→</a></nav>
      </section>
      <section class="comments" data-entry="page-friends" data-comment-independent-page="true" data-comment-page="1" data-comment-page-size="1" data-comment-total="2" data-comment-pages="2">
        <div id="comment-list"></div>
      </section>
    </main>
  </body></html>`;

  const w = interactiveWindow(html, "https://blog.example/custom-friends?page=2");
  const commentCalls = [];
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings") return ok({ home_page_size: 7, archive_sort: "date", archive_direction: "desc", links_page_size: 1, open_external_new_tab: false, allow_external_target_override: true, comment_order: "oldest", allowed_comment_orders: ["oldest", "newest"], links_sort: "name", links_direction: "asc", allowed_links_sorts: ["name"], allow_links_direction_override: true, allow_links_category_filter: true, gravatar_enabled: false });
    if (url === "/api/v1/me") return ok({ authenticated: false, login_available: true });
    if (url.includes("/comments?")) {
      commentCalls.push(url);
      return ok({ items: [{ id: "c1", author_name: "Visitor", body: "Hi", status: "published", created_at: "2026-11-29T00:00:00Z" }], total: 2, page: 1, page_size: 1, pages: 2 });
    }
    throw new Error("unexpected " + url);
  };

  w.eval(colorModeJS);
  w.eval(siteJS);
  w.eval(collectionsJS);
  await settle();

  // Keyboard navigation on nav group.
  const group = w.document.querySelector("[data-nav-group]");
  const summary = group.querySelector("summary");
  summary.focus();
  summary.dispatchEvent(new w.KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
  assert.equal(group.open, true);
  assert.equal(w.document.activeElement.id, "nav-g1");
  w.document.activeElement.dispatchEvent(new w.KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
  assert.equal(w.document.activeElement.id, "nav-g2");
  group.dispatchEvent(new w.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  assert.equal(group.open, false);
  assert.equal(w.document.activeElement, summary);

  // Friends collections.js works on custom path /custom-friends and handles empty category state.
  const catSelect = w.document.querySelector('.friends-filters select[name="category"]');
  catSelect.value = "Empty";
  catSelect.dispatchEvent(new w.Event("change", { bubbles: true }));
  assert.equal(w.document.querySelector("[data-friends-empty]").hidden, false);
  assert.equal(w.location.pathname, "/custom-friends");

  // Independent comment pagination keeps comment_page=1 instead of inheriting collection ?page=2.
  assert.match(commentCalls[0], /page=1/);

  // Dark / light mode switching.
  w.document.querySelector("button[data-color-mode]").click();
  w.document.querySelector('[data-color-option="dark"]').click();
  assert.equal(w.document.documentElement.dataset.colorScheme, "dark");
  w.document.querySelector("button[data-color-mode]").click();
  w.document.querySelector('[data-color-option="light"]').click();
  assert.equal(w.document.documentElement.dataset.colorScheme, "light");

  // Responsive CSS & CSP checks across modified templates and stylesheets.
  const baseCSS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/base.css"), "utf8");
  const layoutsCSS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/page-layouts.css"), "utf8");
  const adminCSS = fs.readFileSync(path.join(__dirname, "../internal/web/assets/admin.css"), "utf8");
  assert.match(baseCSS, /@media \(max-width: 860px\)/);
  assert.match(layoutsCSS, /@media \(max-width: 720px\)/);
  assert.match(adminCSS, /@media \(max-width:/);
  for (const name of ["page", "page-templates", "common", "admin-settings"]) {
    const src = fs.readFileSync(path.join(__dirname, "../internal/web/templates/" + name + ".gohtml"), "utf8");
    assert.equal(/\sstyle="/i.test(src), false, name + " must not use inline style attributes (CSP)");
  }

  w.close();
  console.log("PASS public nav group keyboard flow, non-/links friends empty state, independent comments, light/dark modes, and responsive/CSP checks");
}

(async () => {
  await testPublicNavGroupsCollectionsAndAppearance();
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
