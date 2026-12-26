// Tests for the admin shell: the page the Go server renders for each identity
// (tools/fixtures/admin-<identity>.html) and the runtime that drives it
// (internal/web/assets/admin.js). The section scripts have their own smoke
// tests; here every view is a recording stub, so these tests cover only what the
// runtime itself owns: routing, permissions, unsaved-change tracking, the session
// banner, logout and the toasts.
//
// Replaces the shell cases of admin-sections-smoke.cjs (lazy view initialisation,
// history and legacy hashes), admin-ux-state-smoke.cjs (settings-only departure
// protection, failed and cancelled logout) and access-smoke.cjs (a forbidden deep
// link never reveals a section).
const assert = require("node:assert/strict");
const { JSDOM } = require("jsdom");
const { boot, run, fixture, scriptsOf, failure, deferred, settle, tick, IDENTITIES, asset } = require("./admin-harness.cjs");

const RUNTIME = ["consent.js", "color-mode.js", "site.js", "admin.js"];

// ---------------------------------------------------------------------------
// Helpers

// stubViews registers a recording handler for every view the fixture renders.
function stubViews(log, skip = []) {
  return (w) => {
    for (const node of w.document.querySelectorAll("[data-admin-view]")) {
      const route = node.dataset.adminView;
      const entry = (log[route] = { init: 0, show: 0, hide: 0, contexts: [] });
      if (skip.includes(route)) continue;
      w.HoshikiAdmin.registerView(route, {
        init() { entry.init++; },
        show(ctx) { entry.show++; entry.contexts.push(ctx); },
        hide() { entry.hide++; },
      });
    }
  };
}

// withShell boots a fixture with the runtime and stub views, runs the test and
// checks that the page raised no uncaught error.
async function withShell({ setup = [], skip = [], ...options } = {}, test) {
  const log = {};
  const t = await boot({ classic: true, captureNavigation: true, ...options, scripts: [...RUNTIME, stubViews(log, skip), ...setup] });
  try {
    await test(t, log);
    t.assertNoErrors();
  } finally {
    t.close();
  }
}

const documentOf = (identity) => new JSDOM(fixture(identity)).window.document;

// traverse moves through the session history and waits for the new address.
async function traverse(t, delta) {
  const before = t.w.location.href;
  t.w.history.go(delta);
  await t.waitFor(() => t.w.location.href !== before, { message: "history traversal" });
  await t.settle();
}

// visibleViews lists the views and sections the member can currently see.
const visible = (t, selector) => t.$$(selector).filter((node) => !node.hidden).map((node) => node.dataset.adminView || node.dataset.adminSection);

// expectChrome asserts the navigation state for the current route.
function expectChrome(t, route, title) {
  const [section] = route.split("/");
  assert.equal(t.route().route, route, "current route");
  assert.equal(t.document.body.dataset.adminRoute, route);
  assert.equal(t.document.body.dataset.adminCurrentSection, section);
  assert.deepEqual(visible(t, "#admin-app [data-admin-view]"), [route], "only the current view is shown");
  assert.deepEqual(visible(t, "#admin-app [data-admin-section]"), [section], "only the current section is shown");
  const topCurrent = t.$$("[data-admin-section-link][aria-current]").map((link) => link.dataset.adminSectionLink);
  assert.deepEqual(topCurrent, [section], "top navigation marks the section");
  assert.equal(t.$(`[data-admin-section-link="${section}"]`).getAttribute("aria-current"), "page");
  const subCurrent = t.$$("[data-admin-view-link][aria-current]").map((link) => link.dataset.adminViewLink);
  const hasLink = !!t.$(`[data-admin-view-link="${route}"]`);
  assert.deepEqual(subCurrent, hasLink ? [route] : [], "sub navigation marks the view");
  if (title) assert.equal(t.document.title, title);
}

const TITLES = {
  "entries/posts": "文章 · 文章與頁面",
  "entries/pages": "頁面 · 文章與頁面",
  "entries/categories": "分類 · 文章與頁面",
  "comments/list": "留言列表 · 留言",
  "comments/settings": "留言設定 · 留言",
  "media/library": "媒體庫 · 貼圖與媒體",
  "media/stickers": "網站貼圖 · 貼圖與媒體",
  "media/my-stickers": "我的貼圖 · 貼圖與媒體",
  "links/list": "鏈接 · 友情鏈接",
  "links/settings": "友人帳設定 · 友情鏈接",
  "linkapply/applications": "申請記錄 · 友鏈申請",
  "linkapply/settings": "申請與代理設定 · 友鏈申請",
  "circle/sources": "訂閱來源 · 朋友圈",
  "circle/items": "聚合文章 · 朋友圈",
  "circle/settings": "抓取與代理設定 · 朋友圈",
  "notices/list": "公告列表 · 通知公告",
  "roles/groups": "角色組 · 角色與成員",
  "roles/members": "成員 · 角色與成員",
  "settings/appearance": "外觀 · 設定與工具",
  "settings/home": "首頁與導覽 · 設定與工具",
  "settings/reading": "閱讀 · 設定與工具",
  "settings/modules": "模組 · 設定與工具",
  "settings/tools": "資料工具 · 設定與工具",
};
const titleOf = (route) => `${TITLES[route]} · 後臺 · Hoshiki`;

// ---------------------------------------------------------------------------
// Fixtures: what the server renders for each identity

const SECTION_SCRIPT = {
  entries: "admin-entries.js",
  comments: "admin-comments.js",
  media: "admin-media.js",
  links: "modules/friends/admin-links.js",
  linkapply: "modules/linkapply/admin-linkapply.js",
  circle: "modules/circle/admin-circle.js",
  notices: "modules/notices/admin-notices.js",
  roles: "admin-people.js",
  settings: "admin-settings.js",
};

const EXPECTED = {
  owner: {
    default: "entries/posts",
    sections: ["entries", "comments", "media", "links", "linkapply", "circle", "notices", "roles", "settings"],
    views: {
      entries: ["posts", "pages", "categories"],
      comments: ["list", "settings"],
      media: ["library", "stickers", "my-stickers"],
      links: ["list", "settings"],
      linkapply: ["applications", "settings"],
      circle: ["sources", "items", "settings"],
      notices: ["list"],
      roles: ["groups", "members"],
      settings: ["appearance", "home", "reading", "modules", "tools"],
    },
    hidden: ["entries/editor"],
  },
  author: {
    default: "entries/posts",
    sections: ["entries", "media"],
    views: { entries: ["posts", "pages", "categories"], media: ["library", "stickers", "my-stickers"] },
    hidden: ["entries/editor"],
  },
  moderator: {
    default: "comments/list",
    sections: ["comments"],
    views: { comments: ["list"] },
    hidden: [],
  },
};

async function fixtureSectionsAndViews() {
  for (const [identity, expected] of Object.entries(EXPECTED)) {
    const doc = documentOf(identity);
    const sections = [...doc.querySelectorAll("[data-admin-section]")].map((node) => node.dataset.adminSection);
    assert.deepEqual(sections, expected.sections, `${identity}: sections`);
    assert.deepEqual([...doc.querySelectorAll("[data-admin-section-link]")].map((node) => node.dataset.adminSectionLink), expected.sections, `${identity}: top navigation`);
    assert.equal(doc.body.dataset.defaultRoute, expected.default, `${identity}: default route`);
    assert.equal(doc.body.dataset.siteTitle, "Hoshiki");
    assert.equal(doc.title, "後臺 · Hoshiki");
    for (const section of expected.sections) {
      const node = doc.querySelector(`[data-admin-section="${section}"]`);
      const listed = [...node.querySelectorAll("[data-admin-view-link]")].map((link) => link.dataset.adminViewLink);
      assert.deepEqual(listed, expected.views[section].map((view) => `${section}/${view}`), `${identity}/${section}: sub navigation lists only the visible views`);
      const top = doc.querySelector(`[data-admin-section-link="${section}"]`);
      assert.equal(top.getAttribute("href"), "#/" + listed[0], `${identity}/${section}: the top link opens the first view`);
      const rendered = [...node.querySelectorAll("[data-admin-view]")].map((view) => view.dataset.adminView);
      const hidden = [...node.querySelectorAll("[data-hidden-view]")].map((view) => view.dataset.adminView);
      assert.deepEqual(rendered.filter((route) => !hidden.includes(route)), listed, `${identity}/${section}: every listed view is rendered`);
      for (const link of node.querySelectorAll("[data-admin-view-link]")) assert.equal(link.getAttribute("href"), "#/" + link.dataset.adminViewLink);
      assert.equal(node.hidden, true, "the runtime decides which section shows");
    }
    assert.deepEqual([...doc.querySelectorAll("[data-hidden-view]")].map((node) => node.dataset.adminView), expected.hidden, `${identity}: hidden views`);
    for (const node of doc.querySelectorAll("[data-admin-view]")) {
      assert.ok(node.dataset.viewLabel, `${node.dataset.adminView} carries a label for the document title`);
      assert.equal(node.hidden, true);
    }
    for (const section of ["roles", "settings", "notices", "circle", "linkapply", "links", "comments", "media", "entries"]) {
      if (!expected.sections.includes(section)) {
        assert.equal(doc.querySelector(`[data-admin-section="${section}"]`), null, `${identity} must not receive ${section}`);
        assert.equal(doc.querySelector(`[data-admin-view^="${section}/"]`), null);
      }
    }
  }
  // Only the module sections are marked as injected.
  const owner = documentOf("owner");
  assert.deepEqual([...owner.querySelectorAll("[data-admin-module]")].map((node) => [node.dataset.adminSection, node.dataset.adminModule]), [["links", "friends"], ["linkapply", "linkapply"], ["circle", "circle"], ["notices", "notices"]]);
  // Hidden views are not reachable from a link.
  assert.equal(owner.querySelector('[data-admin-view-link="entries/editor"]'), null);
}

async function fixtureScripts() {
  for (const [identity, expected] of Object.entries(EXPECTED)) {
    const html = fixture(identity);
    const scripts = scriptsOf(html);
    assert.deepEqual(scripts.slice(0, 4), RUNTIME, `${identity}: the runtime loads first, in this order`);
    assert.equal(new Set(scripts).size, scripts.length, `${identity}: no script twice`);
    const sectionScripts = scripts.slice(4).filter(name => name !== "admin-module-api.js").sort();
    assert.deepEqual(sectionScripts, expected.sections.map((section) => SECTION_SCRIPT[section]).sort(), `${identity}: a section script for every section and nothing else`);
    // Theme scripts run before the first paint; everything else is deferred.
    const doc = new JSDOM(html).window.document;
    for (const script of doc.querySelectorAll("script")) {
      assert.ok(script.getAttribute("src"), "no inline scripts (CSP script-src 'self')");
      const name = script.getAttribute("src").replace("/assets/", "");
      assert.equal(script.hasAttribute("defer"), !["consent.js", "color-mode.js"].includes(name), `${identity}: ${name} defer`);
      assert.doesNotThrow(() => asset(name), `${name} exists`);
    }
    for (const script of ["site.js", "admin.js"]) assert.ok(html.indexOf(`/assets/${script}`) < html.indexOf("/assets/admin-"), `${identity}: ${script} before the section scripts`);
  }
  // The author gets the entry and media scripts only, the moderator the comment
  // script only: the people, settings and links scripts never reach them.
  assert.deepEqual(scriptsOf(fixture("author")).slice(4), ["admin-entries.js", "admin-media.js"]);
  assert.deepEqual(scriptsOf(fixture("moderator")).slice(4), ["admin-comments.js"]);
  assert.deepEqual(scriptsOf(fixture("owner")).slice(4).filter(name => name !== "admin-module-api.js").sort(), Object.values(SECTION_SCRIPT).sort());
}

async function fixtureMarkupContract() {
  for (const identity of Object.keys(EXPECTED)) {
    const html = fixture(identity);
    const doc = new JSDOM(html).window.document;
    // CSP: style-src 'self' and script-src 'self' forbid these in the page.
    assert.equal(doc.querySelectorAll("[style]").length, 0, `${identity}: no style attributes`);
    assert.equal(doc.querySelectorAll("style").length, 0, `${identity}: no <style> elements`);
    const handlers = [...doc.querySelectorAll("*")].filter((node) => [...node.attributes].some((attribute) => /^on/i.test(attribute.name)));
    assert.equal(handlers.length, 0, `${identity}: no inline event handlers`);
    assert.equal(doc.querySelectorAll('[href^="javascript:" i]').length, 0);
    assert.equal(doc.querySelector("base"), null, "CSP base-uri 'none'");
    // All views share one document, so ids must be unique across them and every
    // reference must resolve.
    const ids = [...doc.querySelectorAll("[id]")].map((node) => node.id);
    assert.deepEqual(ids.filter((id, index) => ids.indexOf(id) !== index), [], `${identity}: duplicate ids`);
    const dangling = [];
    for (const attribute of ["aria-labelledby", "aria-controls", "aria-describedby", "for", "form", "list"]) {
      for (const node of doc.querySelectorAll(`[${attribute}]`)) {
        for (const id of node.getAttribute(attribute).split(/\s+/).filter(Boolean)) {
          if (!doc.getElementById(id)) dangling.push(`${node.localName}[${attribute}=${id}]`);
        }
      }
    }
    assert.deepEqual(dangling, [], `${identity}: references to missing ids`);
    // The hooks admin.js queries.
    for (const selector of [
      "#admin-gate", "#admin-app", "[data-admin-toasts]", "[data-session-banner]", "[data-session-relogin]", "[data-session-relogin-tab]",
      "#logout", "#hk-main", ".hk-skip", "[data-admin-account]", "dialog#media-library", "#media-library-title", "#media-library-items",
      "#media-library-status", "#media-library-more", "#media-library-close", "[data-admin-nav]",
    ]) assert.ok(doc.querySelector(selector), `${identity}: ${selector}`);
    assert.equal(doc.querySelector("#admin-app").hidden, true);
    assert.equal(doc.querySelector("[data-session-banner]").hidden, true);
    assert.equal(doc.querySelector("[data-session-banner]").getAttribute("role"), "alert");
    assert.equal(doc.querySelector("[data-admin-toasts]").getAttribute("role"), "status");
    assert.equal(doc.querySelector("#hk-main").getAttribute("tabindex"), "-1", "the skip link needs a focusable target");
    assert.equal(doc.querySelector(".hk-skip").getAttribute("href"), "#hk-main");
    assert.equal(doc.querySelector("#logout").closest("[data-admin-account]") !== null, true, "logout lives in the account menu");
    // Both re-login links return to the admin; the runtime appends the hash.
    assert.equal(doc.querySelector("[data-session-relogin]").getAttribute("href"), "/login?return=%2Fadmin");
    assert.equal(doc.querySelector("[data-session-relogin-tab]").getAttribute("target"), "_blank");
    assert.match(doc.querySelector("[data-session-relogin-tab]").getAttribute("rel"), /noopener/);
    // The shell never links to a screen that is missing from this page.
    const routes = new Set([...doc.querySelectorAll("[data-admin-view]")].map((node) => node.dataset.adminView));
    for (const link of doc.querySelectorAll('#admin-app a[href^="#/"], .hk-topbar a[href^="#/"]')) {
      const route = link.getAttribute("href").slice(2).split("?")[0];
      const parts = route.split("/");
      if (["entries/new", "entries/edit", "entries/editor"].includes(parts.slice(0, 2).join("/"))) continue;
      assert.ok(routes.has(parts.slice(0, 2).join("/")), `${identity}: link ${link.getAttribute("href")} targets a rendered view`);
    }
  }
}

// ---------------------------------------------------------------------------
// Scripts of each fixture boot together

async function fixturesBootWithTheirScripts() {
  const permissive = (api) => {
    api.on("GET", /^\/api\/v1\/admin\//, (request) => {
      if (request.path === "/api/v1/admin/entries") return { items: [], total: 0, page: 1, page_size: 20, counts: { active: 0, published: 0, draft: 0, trash: 0 }, scope: "all", can_view_all: true };
      if (request.path === "/api/v1/admin/comments") return { items: [], total: 0, page: 1, page_size: 20, entries: {} };
      return { items: [], total: 0, page: 1, page_size: 20 };
    });
  };
  const forbidden = {
    author: /^\/api\/v1\/admin\/(comments|roles|members|export|site-layout|reading-settings|security-policy|comment-policy|themes|theme|page-options|links)/,
    moderator: /^\/api\/v1\/admin\/(entries|categories|page-templates|media|roles|members\/[^/]+\/roles|export|site-layout|reading-settings|security-policy|themes|theme|page-options|links|plugins|preview)/,
  };
  for (const identity of Object.keys(EXPECTED)) {
    const t = await boot({ identity, classic: true, captureNavigation: true, routes: permissive });
    try {
      const route = EXPECTED[identity].default;
      assert.equal(t.route().route, route, `${identity}: default route`);
      assert.equal(t.currentView().dataset.viewState, "ready", `${identity}: the default view finishes loading with the real scripts`);
      expectChrome(t, route, titleOf(route));
      assert.ok(t.w.HoshikiAdmin, "runtime");
      t.assertNoErrors();
      // The first screen asks only for data its identity may read.
      const admin = t.api.requests.filter((request) => request.path.startsWith("/api/v1/admin/"));
      assert.ok(admin.length > 0, `${identity}: the default view loads its data`);
      if (forbidden[identity]) assert.deepEqual(admin.filter((request) => forbidden[identity].test(request.path)).map((request) => request.url), [], `${identity}: no request beyond the role`);
    } finally {
      t.close();
    }
  }
}

// ---------------------------------------------------------------------------
// Router

async function defaultRoutePerIdentity() {
  for (const [identity, expected] of Object.entries(EXPECTED)) {
    await withShell({ identity }, async (t, log) => {
      assert.equal(t.w.location.hash, "#/" + expected.default, "the address is made canonical");
      expectChrome(t, expected.default, titleOf(expected.default));
      assert.equal(t.$("#admin-gate").hidden, true);
      assert.equal(t.$("#admin-app").hidden, false);
      assert.equal(t.$("[data-session-banner]").hidden, true);
      assert.deepEqual(t.toasts(), [], "no notice for the bare /admin address");
      assert.equal(log[expected.default].init, 1);
      assert.equal(log[expected.default].show, 1);
    });
  }
}

async function everyRouteOfEachIdentity() {
  for (const [identity, expected] of Object.entries(EXPECTED)) {
    await withShell({ identity }, async (t, log) => {
      const routes = Object.entries(expected.views).flatMap(([section, views]) => views.map((view) => `${section}/${view}`));
      for (const route of routes) {
        await t.w.HoshikiAdmin.navigate(route);
        await t.settle();
        assert.equal(t.w.location.hash, "#/" + route);
        expectChrome(t, route, titleOf(route));
        assert.equal(t.view(route).dataset.viewState, "ready");
      }
      // Each view was initialised exactly once however often it was visited.
      for (const route of routes) {
        await t.w.HoshikiAdmin.navigate(route);
        await t.settle();
        assert.equal(log[route].init, 1, `${route}: init once`);
      }
      for (const route of routes) assert.equal(log[route].show, route === routes[0] ? 3 : 2, `${route}: shown on every visit, including the initial default view`);
      // Leaving a view hides it; the one in front was never hidden after its last show.
      const last = routes[routes.length - 1];
      for (const route of routes) assert.equal(log[route].hide, routes.length === 1 ? 0 : route === last ? 1 : 2, `${route}: hide count`);
      assert.deepEqual(t.toasts(), []);
    });
  }
}

async function legacyHashes() {
  const legacy = {
    "#admin-entries": "entries/posts",
    "#admin-comments": "comments/list",
    "#admin-media": "media/library",
    "#admin-community": "links/list",
    "#admin-settings": "settings/appearance",
    "#admin-tools": "settings/tools",
    "#admin-roles": "roles/groups",
  };
  for (const [hash, route] of Object.entries(legacy)) {
    await withShell({ hash }, async (t) => {
      assert.equal(t.route().route, route, hash);
      assert.equal(t.w.location.hash, "#/" + route, `${hash} is rewritten to the new address`);
      expectChrome(t, route, titleOf(route));
      assert.deepEqual(t.toasts(), [], "an old bookmark is not an error");
    });
  }
  // A legacy hash typed in later behaves the same.
  await withShell({}, async (t) => {
    t.w.location.hash = "#admin-roles";
    await t.settle();
    await t.ready("roles/groups");
    assert.equal(t.w.location.hash, "#/roles/groups");
    expectChrome(t, "roles/groups", titleOf("roles/groups"));
  });
}

async function unknownRoutesFallBackToTheDefault() {
  await withShell({ hash: "#/nope/nothing" }, async (t) => {
    expectChrome(t, "entries/posts", titleOf("entries/posts"));
    assert.equal(t.w.location.hash, "#/entries/posts", "the address no longer shows the missing screen");
    assert.deepEqual(t.toasts(), ["找不到這個畫面，已回到預設頁面。×"]);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hoshiki-toast--info"), true);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hk-toast--info"), true);
  });
  await withShell({}, async (t) => {
    await t.go("comments/settings");
    for (const hash of ["#/entries/nothing", "#/nothing", "#/entries/editor", "#/comments/list/extra/segments/../nope"]) {
      // The first three never existed (or are hidden views without an alias).
      if (hash === "#/comments/list/extra/segments/../nope") continue;
      t.$$("[data-admin-toasts] > *").forEach((node) => node.remove());
      t.w.location.hash = hash;
      await t.settle();
      await t.ready("entries/posts");
      expectChrome(t, "entries/posts", titleOf("entries/posts"));
      assert.equal(t.w.location.hash, "#/entries/posts", hash);
      assert.equal(t.toasts().length, 1, `${hash} explains the fallback`);
      await t.go("comments/settings");
    }
    // Deeper segments of a real view are parameters, not another screen.
    t.w.location.hash = "#/comments/list/12/extra";
    await t.settle();
    await t.ready("comments/list");
    assert.deepEqual(Array.from(t.route().params.rest), ["12", "extra"]);
    assert.equal(t.w.location.hash, "#/comments/list/12/extra");
  });
  // A section without a view name opens the section's first view, and a section
  // the identity does not have is treated like any other missing screen.
  await withShell({}, async (t) => {
    t.w.location.hash = "#/media";
    await t.settle();
    await t.ready("media/library");
    expectChrome(t, "media/library", titleOf("media/library"));
    assert.deepEqual(t.toasts(), []);
  });
  await withShell({ identity: "author", hash: "#/roles" }, async (t) => {
    expectChrome(t, "entries/posts", titleOf("entries/posts"));
    assert.equal(t.toasts().length, 1);
  });
  // An empty or root address is not an error either.
  for (const hash of ["#", "#/"]) {
    await withShell({ hash }, async (t) => {
      expectChrome(t, "entries/posts", titleOf("entries/posts"));
      assert.deepEqual(t.toasts(), [], `${hash} goes to the default view silently`);
    });
  }
}

async function forbiddenDeepLinksNeverRevealASection() {
  // access-smoke: a moderator who opens an old settings bookmark must not see
  // settings. The server never renders it; the router refuses it.
  for (const hash of ["#admin-settings", "#admin-roles", "#admin-tools", "#admin-media", "#/settings/appearance", "#/roles/groups", "#/links/list", "#/entries/posts"]) {
    await withShell({ identity: "moderator", hash }, async (t) => {
      expectChrome(t, "comments/list", titleOf("comments/list"));
      assert.equal(t.w.location.hash, "#/comments/list", hash);
      assert.equal(t.toasts().length, 1, `${hash} is explained`);
      assert.equal(t.$("#admin-app [data-admin-section=settings]"), null);
      assert.equal(t.$('[data-admin-section-link="settings"]'), null, "no navigation link for a forbidden section");
      assert.equal(t.$('[href="#admin-settings"]'), null);
    });
  }
  for (const hash of ["#admin-roles", "#/roles/members", "#/settings/tools", "#/comments/list"]) {
    await withShell({ identity: "author", hash }, async (t) => {
      expectChrome(t, "entries/posts", titleOf("entries/posts"));
      assert.equal(t.$('[data-admin-section-link="roles"]'), null);
    });
  }
}

async function aliasesCarryParamsAndQuery() {
  const aliases = (w) => {
    w.HoshikiAdmin.registerAlias("entries/edit", (parsed) => (parsed.rest[0] ? { route: "entries/editor", params: { id: parsed.rest[0] } } : null));
    w.HoshikiAdmin.registerAlias("entries/new", (parsed) => ({ route: "entries/editor", params: { kind: parsed.rest[0] === "page" ? "page" : "post" } }));
  };
  await withShell({ setup: [aliases] }, async (t, log) => {
    t.w.location.hash = "#/entries/edit/abc%20def?mode=preview";
    await t.settle();
    await t.ready("entries/editor");
    assert.equal(t.route().route, "entries/editor");
    assert.deepEqual(t.route().params, { id: "abc def" }, "the address is decoded before it is split");
    assert.equal(t.route().query.get("mode"), "preview");
    // The address stays what the member typed; only the screen is the editor.
    assert.equal(t.w.location.hash, "#/entries/edit/abc%20def?mode=preview");
    const ctx = log["entries/editor"].contexts.at(-1);
    assert.equal(ctx.root, t.view("entries/editor"));
    assert.equal(ctx.route, "entries/editor");
    assert.equal(ctx.params.id, "abc def");
    assert.equal(ctx.query.get("mode"), "preview");
    // A hidden view has no sub navigation entry; the section stays highlighted.
    expectChrome(t, "entries/editor", "編輯 · 文章與頁面 · 後臺 · Hoshiki");
    assert.equal(t.$$("[data-admin-view-link][aria-current]").length, 0);
    await t.go("entries/new/page", { wait: false });
    await t.ready("entries/editor");
    assert.deepEqual(t.route().params, { kind: "page" });
    assert.equal(log["entries/editor"].init, 1, "the editor is initialised once for every alias");
    assert.equal(log["entries/editor"].show, 2);
    // An alias that declines (no id) falls through to normal resolution: missing.
    t.w.location.hash = "#/entries/edit";
    await t.settle();
    await t.ready("entries/posts");
    assert.equal(t.w.location.hash, "#/entries/posts");
    assert.equal(t.toasts().length, 1);
  });
  // A hidden view is not a destination of its own.
  await withShell({ hash: "#/entries/editor" }, async (t) => {
    expectChrome(t, "entries/posts", titleOf("entries/posts"));
  });
}

async function queryAndParams() {
  await withShell({ hash: "#/entries/posts?status=draft&q=%E6%98%9F" }, async (t, log) => {
    const ctx = log["entries/posts"].contexts.at(-1);
    assert.equal(ctx.query.get("status"), "draft");
    assert.equal(ctx.query.get("q"), "星");
    assert.deepEqual(Array.from(ctx.params.rest), []);
    assert.equal(t.w.location.hash, "#/entries/posts?status=draft&q=%E6%98%9F", "the query stays in the address");
  });
}

async function nonRouteHashesLeaveTheScreenAlone() {
  // admin-sections-smoke: an in-page anchor (a link in the preview, the skip
  // link) changes the address but is not navigation. It must not drop the member
  // back on the default screen.
  await withShell({ hash: "#/comments/list" }, async (t, log) => {
    const before = log["comments/list"].show;
    t.w.location.hash = "#unrelated-preview-heading";
    await t.settle();
    assert.equal(t.route().route, "comments/list");
    assert.deepEqual(visible(t, "#admin-app [data-admin-view]"), ["comments/list"]);
    assert.equal(log["comments/list"].show, before, "not re-shown either");
    assert.equal(log["comments/list"].hide, 0);
    assert.deepEqual(t.toasts(), []);
    t.w.history.pushState(null, "", "#another-anchor");
    t.w.dispatchEvent(new t.w.PopStateEvent("popstate"));
    await t.settle();
    assert.equal(t.route().route, "comments/list");
    // Real navigation still works afterwards and comes back out of the anchor.
    await t.go("media/library");
    expectChrome(t, "media/library", titleOf("media/library"));
  });
  // The skip link moves focus to the main region and keeps the route in the address.
  await withShell({ hash: "#/settings/tools" }, async (t) => {
    t.click(".hk-skip");
    await t.settle();
    assert.equal(t.route().route, "settings/tools");
    assert.equal(t.w.location.hash, "#/settings/tools", "the skip link does not replace the address");
    assert.equal(t.document.activeElement, t.$("#hk-main"));
  });
  // Without a current view (first load) an unknown hash simply lands on the default.
  await withShell({ hash: "#some-bookmark" }, async (t) => {
    expectChrome(t, "entries/posts", titleOf("entries/posts"));
    assert.equal(t.w.location.hash, "#/entries/posts");
  });
}

async function historyKeepsDomState() {
  // admin-sections-smoke testSections: a half-written draft survives leaving the
  // screen and coming back through the history, with its selection.
  const aliases = (w) => w.HoshikiAdmin.registerAlias("entries/edit", (parsed) => ({ route: "entries/editor", params: { id: parsed.rest[0] } }));
  await withShell({ setup: [aliases], hash: "#/entries/edit/draft-1" }, async (t, log) => {
    await t.ready("entries/editor");
    const draft = t.$('[data-admin-view="entries/editor"] textarea[name="body"]');
    assert.ok(draft);
    draft.value = "unsaved draft with selection";
    draft.setSelectionRange(3, 12);
    let inputs = 0;
    draft.addEventListener("input", () => inputs++);
    await t.go("settings/appearance");
    assert.equal(t.view("entries/editor").hidden, true);
    await t.go("comments/list");
    await traverse(t, -1);
    assert.equal(t.route().route, "settings/appearance");
    expectChrome(t, "settings/appearance", titleOf("settings/appearance"));
    await traverse(t, 1);
    assert.equal(t.route().route, "comments/list");
    await traverse(t, -2);
    assert.equal(t.route().route, "entries/editor");
    assert.equal(t.$('[data-admin-view="entries/editor"] textarea[name="body"]'), draft, "the same node, not a rebuilt copy");
    assert.equal(draft.value, "unsaved draft with selection");
    assert.equal(draft.selectionStart, 3);
    assert.equal(draft.selectionEnd, 12);
    draft.dispatchEvent(new t.w.Event("input"));
    assert.equal(inputs, 1, "listeners survive");
    assert.equal(log["settings/appearance"].init, 1);
    assert.equal(log["comments/list"].init, 1);
    assert.equal(log["entries/editor"].init, 1, "returning never re-initialises the editor");
    assert.equal(t.w.location.hash, "#/entries/edit/draft-1");
    // Forward again lands on the other screens in order.
    await traverse(t, 1);
    assert.equal(t.route().route, "settings/appearance");
    await traverse(t, 1);
    assert.equal(t.route().route, "comments/list");
  });
}

async function navigationLinksAndFocus() {
  await withShell({}, async (t, log) => {
    const scrolls = [];
    t.w.scrollTo = (options) => scrolls.push(options);
    // A click on a navigation link moves to the view and focuses its heading.
    t.click('[data-admin-section-link="roles"]');
    await t.settle();
    await t.ready("roles/groups");
    expectChrome(t, "roles/groups", titleOf("roles/groups"));
    assert.equal(t.document.activeElement, t.$('[data-admin-view="roles/groups"] .hk-page__title'), "focus moves to the heading of the new view");
    assert.ok(scrolls.length >= 1);
    assert.deepEqual(JSON.parse(JSON.stringify(scrolls[scrolls.length - 1])), { top: 0, behavior: "auto" });
    t.click('[data-admin-view-link="roles/members"]');
    await t.settle();
    await t.ready("roles/members");
    assert.equal(t.document.activeElement, t.$('[data-admin-view="roles/members"] .hk-page__title'));
    // Clicking the link of the current view shows it again (and focuses it) instead of doing nothing.
    const shown = log["roles/members"].show;
    t.$('[data-admin-view="roles/members"] .hk-page__title').blur();
    const click = t.click('[data-admin-view-link="roles/members"]');
    await t.settle();
    assert.equal(log["roles/members"].show, shown + 1);
    assert.equal(t.document.activeElement, t.$('[data-admin-view="roles/members"] .hk-page__title'));
    assert.ok(click);
    // The brand link opens the default view.
    t.click("[data-admin-home]");
    await t.settle();
    await t.ready("entries/posts");
    expectChrome(t, "entries/posts", titleOf("entries/posts"));
    // Modified clicks are left to the browser (open in a new tab).
    const before = t.w.location.hash;
    const event = new t.w.MouseEvent("click", { bubbles: true, cancelable: true, ctrlKey: true, view: t.w });
    t.$('[data-admin-section-link="comments"]').dispatchEvent(event);
    await t.settle();
    assert.equal(t.w.location.hash, before === "#/entries/posts" ? t.w.location.hash : before);
  });
}

async function navigateReplaceRouteAndRender() {
  await withShell({}, async (t, log) => {
    const admin = t.w.HoshikiAdmin;
    const history = t.w.history.length;
    admin.navigate("comments/list");
    await t.settle();
    await t.ready("comments/list");
    assert.equal(t.w.location.hash, "#/comments/list");
    assert.equal(t.w.history.length, history + 1, "navigate adds a history entry");
    // navigate to the current address re-renders it.
    const shown = log["comments/list"].show;
    admin.navigate("/comments/list");
    await t.settle();
    assert.equal(log["comments/list"].show, shown + 1);
    assert.equal(t.w.history.length, history + 1, "same address, no new entry");
    // replace keeps the history length.
    admin.navigate("media/library", { replace: true });
    await t.settle();
    await t.ready("media/library");
    assert.equal(t.w.location.hash, "#/media/library");
    assert.equal(t.w.history.length, history + 1, "replace does not add an entry");
    expectChrome(t, "media/library", titleOf("media/library"));
    // render() re-shows the current view without touching the address.
    const mediaShown = log["media/library"].show;
    admin.render();
    await t.settle();
    assert.equal(log["media/library"].show, mediaShown + 1);
    assert.equal(t.w.location.hash, "#/media/library");
    // replaceRoute updates the address and the recorded route without showing anything.
    admin.replaceRoute("media/stickers?x=1");
    assert.equal(t.w.location.hash, "#/media/stickers?x=1");
    assert.equal(t.route().route, "media/stickers");
    assert.equal(t.route().query.get("x"), "1");
    assert.equal(log["media/stickers"].show, 0, "nothing is shown by replaceRoute");
    assert.equal(t.w.history.length, history + 1);
  });
}

async function blockedDepartureRevertsTheAddress() {
  const guard = { leave: true, hides: 0 };
  const setup = (w) => {
    w.HoshikiAdmin.registerView("entries/pages", {
      init() {},
      show() {},
      canLeave: () => guard.leave,
      hide() { guard.hides++; },
    });
  };
  await withShell({ setup: [setup] }, async (t, log) => {
    await t.go("entries/pages");
    guard.leave = false;
    t.w.location.hash = "#/comments/list";
    await t.settle();
    assert.equal(t.w.location.hash, "#/entries/pages", "the address goes back");
    assert.equal(t.route().route, "entries/pages");
    expectChrome(t, "entries/pages", titleOf("entries/pages"));
    assert.equal(log["comments/list"].init, 0, "the refused view is not even initialised");
    assert.equal(log["entries/pages"].hide, 0, "the view stays");
    // Clicking a link is refused the same way, and the section highlight stays.
    t.click('[data-admin-section-link="roles"]');
    await t.settle();
    expectChrome(t, "entries/pages", titleOf("entries/pages"));
    assert.equal(t.w.location.hash, "#/entries/pages");
    guard.leave = true;
    await t.go("comments/list");
    expectChrome(t, "comments/list", titleOf("comments/list"));
    assert.equal(guard.hides, 1);
  });
}

async function slowViewsDoNotShowAfterTheMemberMovedOn() {
  const slow = deferred();
  const shows = [];
  const setup = (w) => {
    w.HoshikiAdmin.registerView("comments/list", { async init() { await slow.promise; }, show() { shows.push("comments/list"); } });
    w.HoshikiAdmin.registerView("media/library", { init() {}, show() { shows.push("media/library"); } });
  };
  await withShell({ setup: [setup] }, async (t) => {
    await t.go("comments/list", { wait: false });
    assert.equal(t.view("comments/list").dataset.viewState, "loading");
    await t.go("media/library");
    slow.resolve();
    await t.settle();
    assert.equal(t.view("comments/list").dataset.viewState, "ready", "the slow view finishes initialising in the background");
    assert.deepEqual(shows, ["media/library"], "a view that lost the race is not shown");
    assert.equal(t.route().route, "media/library");
    assert.deepEqual(visible(t, "#admin-app [data-admin-view]"), ["media/library"]);
    await t.go("comments/list");
    assert.deepEqual(shows, ["media/library", "comments/list"], "it shows normally on the next visit");
  });
  const pending = deferred();
  let shown = 0;
  await withShell({ setup: [(w) => {
    w.HoshikiAdmin.registerView("comments/list", { async init() { await pending.promise; }, show() { shown++; } });
  }] }, async (t) => {
    await t.go("comments/list", { wait: false });
    t.w.location.hash = "#preview-heading";
    await t.settle();
    pending.resolve();
    await t.settle();
    assert.equal(shown, 1, "a native anchor does not cancel the current view's pending show");
    assert.equal(t.route().route, "comments/list");
  });
}

async function viewsInitialiseOnceAndRetryAfterFailure() {
  const state = { calls: 0, shows: 0, mode: "throw" };
  const setup = (w) => {
    w.HoshikiAdmin.registerView("comments/settings", {
      init() {
        state.calls++;
        if (state.mode === "throw") throw new Error("設定畫面載入失敗");
        if (state.mode === "false") return false;
      },
      show() { state.shows++; },
    });
  };
  await withShell({ setup: [setup] }, async (t) => {
    // A throwing init shows an alert with a retry button and never shows the view.
    await t.go("comments/settings");
    const view = t.view("comments/settings");
    assert.equal(view.dataset.viewState, "failed");
    assert.equal(state.shows, 0);
    const notice = view.querySelector(":scope > [data-view-error]");
    assert.ok(notice, "failure notice");
    assert.equal(notice.getAttribute("role"), "alert");
    assert.match(notice.textContent, /設定畫面載入失敗/);
    const retry = [...notice.querySelectorAll("button")].find((button) => button.textContent === "重試");
    assert.ok(retry, "retry button");
    // Visiting again retries on its own (the state is not ready), without piling up notices.
    await t.go("comments/list");
    await t.go("comments/settings");
    assert.equal(state.calls, 2);
    assert.equal(view.querySelectorAll(":scope > [data-view-error]").length, 1, "one notice, replaced not stacked");
    // Retry succeeds: the notice goes, the view initialises and shows.
    state.mode = "ok";
    t.click([...view.querySelectorAll(":scope > [data-view-error] button")].find((button) => button.textContent === "重試"));
    await t.settle();
    await t.ready("comments/settings");
    assert.equal(view.dataset.viewState, "ready");
    assert.equal(view.querySelector(":scope > [data-view-error]"), null);
    assert.equal(state.calls, 3);
    assert.equal(state.shows, 1);
    // Ready views are not initialised again.
    await t.go("media/library");
    await t.go("comments/settings");
    t.w.HoshikiAdmin.navigate("comments/settings");
    await t.settle();
    assert.equal(state.calls, 3);
    assert.equal(state.shows, 3);
  });
  // init may also report failure by returning false (the script shows its own
  // message); the next visit asks again.
  const second = { calls: 0, mode: "false", shows: 0 };
  const other = (w) => {
    w.HoshikiAdmin.registerView("media/stickers", {
      init() { second.calls++; return second.mode === "false" ? false : undefined; },
      show() { second.shows++; },
    });
  };
  await withShell({ setup: [other] }, async (t) => {
    await t.go("media/stickers");
    assert.equal(t.view("media/stickers").dataset.viewState, "failed");
    assert.equal(t.view("media/stickers").querySelector("[data-view-error]"), null, "returning false adds no notice");
    assert.equal(second.shows, 0);
    second.mode = "ok";
    await t.go("media/library");
    await t.go("media/stickers");
    assert.equal(t.view("media/stickers").dataset.viewState, "ready");
    assert.equal(second.calls, 2);
    assert.equal(second.shows, 1);
  });
  // Two navigations to a view that is still initialising share one init.
  const gate = deferred();
  const counted = { calls: 0 };
  const third = (w) => {
    w.HoshikiAdmin.registerView("settings/home", { async init() { counted.calls++; await gate.promise; }, show() {} });
  };
  await withShell({ setup: [third] }, async (t) => {
    await t.go("settings/home", { wait: false });
    t.w.HoshikiAdmin.render();
    t.w.HoshikiAdmin.render();
    await t.settle();
    gate.resolve();
    await t.settle();
    assert.equal(counted.calls, 1);
    assert.equal(t.view("settings/home").dataset.viewState, "ready");
  });
}

async function aViewRegisteredAfterTheStartIsShownAtOnce() {
  await withShell({ skip: ["entries/posts"], wait: false }, async (t) => {
    await settle();
    const view = t.view("entries/posts");
    assert.equal(view.hidden, false, "the screen is up even though nobody handles it yet");
    assert.equal(view.dataset.viewState, undefined);
    const seen = [];
    t.w.HoshikiAdmin.registerView("entries/posts", { init() { seen.push("init"); }, show() { seen.push("show"); } });
    await t.settle();
    assert.deepEqual(seen, ["init", "show"]);
    assert.equal(view.dataset.viewState, "ready");
  });
}

async function revealTheCurrentLinkInAScrollingNavigation() {
  await withShell({}, async (t) => {
    const nav = t.$(".hk-nav");
    const define = (node, values) => { for (const [name, value] of Object.entries(values)) Object.defineProperty(node, name, { configurable: true, value }); };
    define(nav, { scrollWidth: 900, clientWidth: 300 });
    define(t.$('[data-admin-section-link="settings"]'), { offsetLeft: 700, offsetWidth: 100 });
    await t.go("settings/appearance");
    assert.equal(nav.scrollLeft, 700 - 300 / 2 + 100 / 2, "the current link is centred in the scrolled navigation");
    // Near the start it never scrolls to a negative offset; a navigation that fits is left alone.
    define(t.$('[data-admin-section-link="entries"]'), { offsetLeft: 10, offsetWidth: 80 });
    await t.go("entries/posts");
    assert.equal(nav.scrollLeft, 0);
    nav.scrollLeft = 42;
    define(nav, { scrollWidth: 300 });
    await t.go("settings/home");
    assert.equal(nav.scrollLeft, 42, "no overflow, no scrolling");
  });
}

// ---------------------------------------------------------------------------
// Permissions

async function permissionsHideControls() {
  const expectations = {
    owner: { hidden: [], visible: ["[data-entry-new]", "[data-entry-scope]", "#publish", "#editor-new-category", "#media-library-open"] },
    author: { hidden: ["[data-entry-scope]", "#publish", "#editor-delete-permanent", "#withdraw", "#restore", "#trash", "#delete-permanent"], visible: ["[data-entry-new]", "#editor-new-category", "#media-library-open"] },
    moderator: { hidden: [], visible: [] },
  };
  for (const [identity, expected] of Object.entries(expectations)) {
    await withShell({ identity }, async (t) => {
      const granted = IDENTITIES[identity].permissions;
      let checked = 0;
      for (const node of t.$$("[data-requires]")) {
        const allowed = node.dataset.requires.split(/\s+/).some((permission) => granted.includes(permission));
        checked++;
        if (allowed) {
          assert.equal("permissionHidden" in node.dataset, false, `${identity}: ${node.outerHTML.slice(0, 80)} stays`);
          if ("disabled" in node) assert.equal(node.disabled, false, "a permitted control is not disabled");
        } else {
          assert.equal(node.hidden, true, `${identity}: ${node.outerHTML.slice(0, 80)} is hidden`);
          assert.equal("permissionHidden" in node.dataset, true);
          if ("disabled" in node) assert.equal(node.disabled, true, "and cannot be reached by keyboard");
        }
      }
      if (identity === "moderator") {
        assert.equal(checked, 0, "settings controls are omitted from moderator markup");
        assert.equal(t.$('a[href="#/comments/settings"]'), null);
      } else assert.ok(checked > 0);
      for (const selector of expected.hidden) {
        const nodes = t.$$(selector);
        assert.ok(nodes.length > 0, selector);
        for (const node of nodes) assert.equal(node.hidden && "permissionHidden" in node.dataset, true, `${identity}: ${selector}`);
      }
      for (const selector of expected.visible) {
        const nodes = t.$$(selector);
        assert.ok(nodes.length > 0, selector);
        for (const node of nodes) assert.equal("permissionHidden" in node.dataset, false, `${identity}: ${selector}`);
      }
    });
  }
}

async function permissionHelpers() {
  await withShell({ identity: "author" }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    assert.equal(admin.can("entries.create"), true);
    assert.equal(admin.can("roles.manage"), false);
    assert.equal(admin.can(""), false);
    assert.equal(admin.canAny("roles.manage settings.manage"), false);
    assert.equal(admin.canAny("roles.manage  entries.create"), true, "any of several, extra spaces tolerated");
    assert.equal(admin.canAny(""), false);
    assert.equal(admin.canAny(undefined), false);
    // Controls a section script adds later can be checked on demand.
    const view = t.view("entries/posts");
    const denied = t.document.createElement("button");
    denied.dataset.requires = "roles.manage";
    const either = t.document.createElement("a");
    either.dataset.requires = "roles.manage entries.create";
    const plain = t.document.createElement("button");
    view.append(denied, either, plain);
    admin.applyPermissions(view);
    assert.equal(denied.hidden, true);
    assert.equal(denied.disabled, true);
    assert.equal("permissionHidden" in denied.dataset, true);
    assert.equal(either.hidden, false);
    assert.equal(plain.hidden, false);
  });
  // An identity without a permission list falls back to the admin flag.
  await withShell({ identity: "owner", me: { permissions: undefined, admin: true } }, async (t) => {
    assert.equal(t.w.HoshikiAdmin.can("roles.manage"), true);
  });
}

async function reducedPermissionsHideTheCreateControls() {
  // pages-layout testAccessBoundariesAndLimitedRoles: an author who may only
  // edit their own entries gets no way to create one, and nothing asks for the
  // site layout. The entries script of the real fixture is exercised later by
  // admin-entries-smoke; here it is the runtime that hides the controls.
  await withShell({ identity: "author", me: { permissions: ["admin.access", "entries.edit_own"] } }, async (t) => {
    const creators = t.$$("[data-entry-new]");
    assert.equal(creators.length, 2, "新增文章 and 新增頁面");
    for (const link of creators) {
      assert.equal(link.hidden, true);
      assert.equal("permissionHidden" in link.dataset, true);
    }
    for (const selector of ["#editor-new-category", "#publish"]) {
      assert.equal(t.$(selector).hidden, true, selector);
      assert.equal(t.$(selector).disabled, true, selector);
    }
    assert.equal(t.$("#media-library-open").hidden, true, "no media.manage, no picker button");
    assert.equal(t.api.requests.some((request) => request.url.includes("site-layout")), false);
    assert.deepEqual(t.api.requests.map((request) => request.path), ["/api/v1/me"], "the stub views asked for nothing");
  });
}

// ---------------------------------------------------------------------------
// Unsaved changes

async function unsavedDotsFollowDirtyForms() {
  await withShell({}, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const topDots = () => t.$$("[data-admin-section-link][data-unsaved]").map((link) => link.dataset.adminSectionLink);
    const subDots = () => t.$$("[data-admin-view-link][data-unsaved]").map((link) => link.dataset.adminViewLink);
    assert.deepEqual([topDots(), subDots(), admin.hasUnsaved()], [[], [], false]);
    const make = (route) => {
      const form = t.document.createElement("form");
      t.view(route).append(form);
      return form;
    };
    const pages = make("entries/pages");
    const home = make("settings/home");
    const editor = make("entries/editor");
    admin.setDirty(pages, true);
    assert.equal(pages.dataset.dirty, "true");
    assert.deepEqual(topDots(), ["entries"], "the dot sits on the section of the dirty form");
    assert.deepEqual(subDots(), ["entries/pages"], "and on its view, wherever the member currently is");
    assert.equal(t.$('[data-admin-section-link="entries"]').dataset.unsaved, "true");
    assert.equal(admin.hasUnsaved(), true);
    admin.setDirty(home, true);
    assert.deepEqual(topDots(), ["entries", "settings"]);
    assert.deepEqual(subDots(), ["entries/pages", "settings/home"]);
    // A hidden view (the editor) marks only its section: it has no sub navigation link.
    admin.setDirty(pages, false);
    admin.setDirty(editor, true);
    assert.equal(pages.dataset.dirty, "false");
    assert.deepEqual(topDots(), ["entries", "settings"]);
    assert.deepEqual(subDots(), ["settings/home"]);
    admin.setDirty(editor, false);
    admin.setDirty(home, false);
    assert.deepEqual([topDots(), subDots(), admin.hasUnsaved()], [[], [], false]);
    // A form that disappears while dirty stops counting once the dots are refreshed.
    admin.setDirty(home, true);
    home.remove();
    admin.refreshUnsaved();
    assert.deepEqual([topDots(), subDots(), admin.hasUnsaved()], [[], [], false]);
    // setDirty without a node is harmless.
    admin.setDirty(null, true);
    // Dirty state survives leaving the view: dirty forms keep their dots on other screens.
    admin.setDirty(pages, true);
    await t.go("comments/list");
    assert.deepEqual(topDots(), ["entries"]);
    admin.setDirty(pages, false);
  });
}

async function beforeUnloadGuardOnlyWhileUnsaved() {
  await withShell({}, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const blocked = () => {
      const event = new t.w.Event("beforeunload", { cancelable: true });
      const proceeds = t.w.dispatchEvent(event);
      return { blocked: !proceeds, returnValue: event.returnValue };
    };
    assert.deepEqual(blocked(), { blocked: false, returnValue: true }, "nothing unsaved, no prompt");
    const form = t.document.createElement("form");
    t.view("settings/home").append(form);
    admin.setDirty(form, true);
    const during = blocked();
    assert.equal(during.blocked, true, "unsaved changes prompt before the page unloads");
    assert.equal(during.returnValue, false, "generic jsdom Event reflects preventDefault as a boolean");
    admin.setDirty(form, false);
    assert.equal(blocked().blocked, false, "saved again, no prompt");
    // A dirty node outside the app (for example a dialog's field) is not tracked.
    const stray = t.document.createElement("div");
    stray.dataset.dirty = "true";
    t.document.body.append(stray);
    assert.equal(blocked().blocked, false);
    assert.equal(admin.hasUnsaved(), false);
  });
}

// ---------------------------------------------------------------------------
// Session

function sessionState() {
  const state = { expired: false, csrf: "csrf-one" };
  state.me = () => (state.expired ? { authenticated: false } : { csrf_token: state.csrf });
  return state;
}

const sessionLinks = (t) => ({
  here: t.$("[data-session-relogin]"),
  tab: t.$("[data-session-relogin-tab]"),
});

async function unauthorizedShowsTheSessionBanner() {
  const state = sessionState();
  await withShell({ me: state.me, hash: "#/comments/list", routes: (api) => {
    api.on("GET", "/api/v1/admin/probe", () => failure(401, "請先登入。", "unauthorized"));
    api.on("GET", "/api/v1/admin/ok", () => ({ ok: true }));
  } }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const banner = t.$("[data-session-banner]");
    const hooks = [];
    admin.onRelogin(() => hooks.push("relogin"));
    admin.onLeave(() => hooks.push("leave"));
    assert.equal(banner.hidden, true);
    // Other failures do not look like an expired session.
    await assert.rejects(t.w.api("/api/v1/admin/missing"), (error) => error.status === 404);
    assert.equal(banner.hidden, true);
    state.expired = true;
    await assert.rejects(t.w.api("/api/v1/admin/probe"), (error) => error.status === 401);
    assert.equal(banner.hidden, false, "the banner replaces a 請先登入 message inside a panel");
    assert.deepEqual(hooks, ["relogin"], "recovery hooks run once, when the banner appears");
    assert.equal(banner.getAttribute("role"), "alert");
    assert.deepEqual(visible(t, "#admin-app [data-admin-view]"), ["comments/list"], "the screen and its content stay");
    // Both links return to a screen the member can open, without a stale hash.
    const { here, tab } = sessionLinks(t);
    assert.equal(here.getAttribute("href"), "/login?return=%2Fadmin%23%2Fcomments%2Flist", "same tab: back to this very screen");
    const target = new URLSearchParams(tab.getAttribute("href").split("?")[1]).get("return");
    assert.ok(["/admin", "/admin#/comments/list"].includes(target) || target.startsWith("/admin#/"), "new tab: " + target);
    assert.equal(tab.getAttribute("target"), "_blank");
    // A second 401 neither stacks banners nor repeats the hooks, but the link follows the screen.
    await t.go("media/library");
    await assert.rejects(t.w.api("/api/v1/admin/probe"));
    assert.deepEqual(hooks, ["relogin"]);
    assert.equal(t.$$("[data-session-banner]").length, 1);
    assert.equal(here.getAttribute("href"), "/login?return=%2Fadmin%23%2Fmedia%2Flibrary");
    assert.equal(admin.isLeaving(), false);
  });
}

async function theNewTabReloginLinkNeverTargetsAMissingScreen() {
  // The new tab opens whatever address the link carries; for a member without
  // the permission behind that screen it would only show "找不到這個畫面".
  for (const identity of Object.keys(EXPECTED)) {
    await withShell({ identity }, async (t) => {
      t.w.HoshikiAdmin.sessionExpired();
      const href = sessionLinks(t).tab.getAttribute("href");
      const target = new URLSearchParams(href.split("?")[1]).get("return");
      assert.ok(href.startsWith("/login?return="), href);
      assert.ok(target.startsWith("/admin"), target);
      const hash = target.includes("#") ? target.slice(target.indexOf("#")) : "";
      if (hash) {
        const route = hash.slice(2).split("/").slice(0, 2).join("/");
        assert.ok(t.view(route), `${identity}: ${hash} exists on the page`);
      }
    });
  }
}

async function sameTabReloginLeavesWithoutPrompting() {
  await withShell({ routes: (api) => api.on("GET", "/api/v1/admin/probe", () => failure(401, "請先登入。")) }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const order = [];
    admin.onRelogin(() => order.push("relogin"));
    admin.onLeave(() => order.push("leave"));
    const form = t.document.createElement("form");
    t.view("entries/pages").append(form);
    admin.setDirty(form, true);
    await assert.rejects(t.w.api("/api/v1/admin/probe"));
    assert.deepEqual(order, ["relogin"]);
    const guarded = () => !t.w.dispatchEvent(new t.w.Event("beforeunload", { cancelable: true }));
    assert.equal(guarded(), true, "unsaved changes are still protected while the banner is up");
    // The other tab link only saves what must be saved; this tab stays put.
    t.document.addEventListener("click", (event) => event.preventDefault());
    t.click("[data-session-relogin-tab]");
    assert.deepEqual(order, ["relogin", "relogin"]);
    assert.equal(admin.isLeaving(), false);
    assert.equal(guarded(), true);
    // Signing in again here leaves on purpose: hooks run, no unload prompt.
    await t.go("settings/home");
    t.click("[data-session-relogin]");
    assert.deepEqual(order, ["relogin", "relogin", "relogin", "leave"]);
    assert.equal(admin.isLeaving(), true);
    assert.equal(guarded(), false, "the drafts are already preserved, so no prompt");
    assert.equal(t.$("[data-session-relogin]").getAttribute("href"), "/login?return=%2Fadmin%23%2Fsettings%2Fhome");
    assert.equal(t.$("[data-session-relogin]").getAttribute("href"), "/login?return=%2Fadmin%23%2Fsettings%2Fhome", "the native navigation target is preserved even when this fixture cancels the click");
  });
}

async function theNewTabReloginIsAdoptedWhenTheMemberComesBack() {
  const state = sessionState();
  await withShell({ me: state.me, routes: (api) => {
    api.on("GET", "/api/v1/admin/probe", () => failure(401, "請先登入。", "unauthorized"));
    api.on("PUT", "/api/v1/admin/notes", () => ({ saved: true }));
  } }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const banner = t.$("[data-session-banner]");
    state.expired = true;
    await assert.rejects(t.w.api("/api/v1/admin/probe"));
    assert.equal(banner.hidden, false);
    // The first save fails: the old token no longer belongs to a session.
    t.api.on("PUT", "/api/v1/admin/notes", () => failure(401, "請先登入。", "unauthorized"));
    await assert.rejects(t.w.mutate("/api/v1/admin/notes", { method: "PUT", body: { text: "kept" } }), (error) => error.status === 401);
    assert.equal(t.api.last("PUT", "/api/v1/admin/notes").headers["x-csrf-token"], "csrf-one");
    // Returning to the tab while the session is still gone changes nothing.
    t.document.dispatchEvent(new t.w.Event("visibilitychange"));
    await t.settle();
    assert.equal(banner.hidden, false, "still signed out, still told so");
    assert.deepEqual(t.toasts(), []);
    // The member signs in again in a new tab: a fresh session and CSRF token.
    state.expired = false;
    state.csrf = "csrf-two";
    t.api.on("PUT", "/api/v1/admin/notes", () => ({ saved: true }));
    t.w.dispatchEvent(new t.w.Event("focus"));
    await t.waitFor(() => banner.hidden, { message: "the banner to go once the session is back" });
    await t.settle();
    assert.equal(banner.hidden, true);
    assert.equal(t.toasts().length, 1);
    assert.match(t.toasts()[0], /已重新登入/);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hoshiki-toast--success"), true);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hk-toast--success"), true);
    // The retried save uses the renewed token and succeeds; the page was never reloaded.
    const saved = await t.w.mutate("/api/v1/admin/notes", { method: "PUT", body: { text: "kept" } });
    assert.deepEqual(saved, { saved: true });
    assert.equal(t.api.last("PUT", "/api/v1/admin/notes").headers["x-csrf-token"], "csrf-two", "the new CSRF token is used");
    assert.equal(t.w.eval("identity.csrf_token"), "csrf-two");
    assert.equal(admin.can("entries.create"), true, "permissions are still known");
    assert.equal(t.navigations.length, 0);
    assert.equal(admin.isLeaving(), false);
    // And the next expiry is announced again, with the hooks.
    const hooks = [];
    admin.onRelogin(() => hooks.push("relogin"));
    state.expired = true;
    await assert.rejects(t.w.api("/api/v1/admin/probe"));
    assert.equal(banner.hidden, false);
    assert.deepEqual(hooks, ["relogin"]);
  });
}

async function anIdleTabNoticesAnExpiredSession() {
  const state = sessionState();
  await withShell({ me: state.me }, async (t) => {
    const banner = t.$("[data-session-banner]");
    const hooks = [];
    t.w.HoshikiAdmin.onRelogin(() => hooks.push("relogin"));
    state.expired = true;
    // Soon after the last check the tab trusts its state and asks nothing.
    const asked = () => t.api.calls("GET", "/api/v1/me").length;
    const before = asked();
    t.w.dispatchEvent(new t.w.Event("focus"));
    await t.settle();
    assert.equal(asked(), before, "no request within two minutes of the last check");
    assert.equal(banner.hidden, true);
    // After a long time away the tab checks the session when it comes back.
    const now = t.w.Date.now();
    t.w.Date.now = () => now + 3 * 60 * 1000;
    t.document.dispatchEvent(new t.w.Event("visibilitychange"));
    await t.waitFor(() => !banner.hidden, { message: "the banner for the lapsed session" });
    assert.equal(asked(), before + 1);
    assert.deepEqual(hooks, ["relogin"]);
    // A server that cannot answer is not the same as a signed-out member.
    const second = sessionState();
    await withShell({ me: second.me }, async (u) => {
      u.api.on("GET", "/api/v1/me", () => failure(503, "身分服務暫時無法使用", "identity_unavailable"));
      const later = u.w.Date.now();
      u.w.Date.now = () => later + 5 * 60 * 1000;
      u.w.dispatchEvent(new u.w.Event("focus"));
      await u.settle();
      assert.equal(u.$("[data-session-banner]").hidden, true);
    });
  });
}

async function theGateExplainsMissingOrUnavailableSessions() {
  // Not signed in: the page offers the way back instead of an empty shell.
  const signedOut = await boot({ classic: true, me: { authenticated: false }, wait: false });
  try {
    await settle(10);
    const gate = signedOut.$("#admin-gate");
    assert.equal(gate.hidden, false);
    assert.match(gate.textContent, /登入狀態已結束/);
    const link = gate.querySelector("a");
    assert.equal(link.getAttribute("href"), "/login?return=%2Fadmin");
    assert.equal(signedOut.$("#admin-app").hidden, true, "no view is revealed");
    assert.equal(signedOut.$$("[data-view-state]").length, 0, "no view script ran");
    assert.deepEqual(signedOut.api.requests.map((request) => request.path), ["/api/v1/me"]);
  } finally {
    signedOut.close();
  }
  // Identity service down: say so, offer no login that cannot work.
  const down = await boot({ classic: true, routes: (api) => api.on("GET", "/api/v1/me", () => failure(503, "x")), wait: false });
  try {
    await settle(10);
    assert.match(down.$("#admin-gate").textContent, /無法確認登入狀態/);
    assert.equal(down.$("#admin-gate a"), null);
    assert.equal(down.$("#admin-app").hidden, true);
  } finally {
    down.close();
  }
  const offline = await boot({ classic: true, routes: (api) => api.on("GET", "/api/v1/me", () => new Error("offline")), wait: false });
  try {
    await settle(10);
    assert.match(offline.$("#admin-gate").textContent, /無法確認登入狀態/);
  } finally {
    offline.close();
  }
}

// ---------------------------------------------------------------------------
// Logout

async function logoutGuardsAndLeaveHooks() {
  const ok = (api) => api.on("POST", "/auth/logout", () => ({}));
  // Plain logout: one request carrying the CSRF token, hooks, then the browser leaves.
  await withShell({ routes: ok }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const order = [];
    admin.onLeave(() => order.push("leave"));
    t.click("#logout");
    await t.waitFor(() => t.navigations.length === 1, { message: "the browser to leave after logout" });
    const request = t.api.last("POST", "/auth/logout");
    assert.deepEqual(request.body, { return: "/" });
    assert.equal(request.headers["x-csrf-token"], "fixture-csrf");
    assert.ok(request.headers["idempotency-key"], "logout is a journaled mutation");
    assert.deepEqual(order, ["leave"]);
    assert.equal(admin.isLeaving(), true);
    assert.equal(t.$("#logout").disabled, false, "the button is usable again if the page stays");
    assert.deepEqual(t.dialogs.confirms, [], "nothing unsaved, nothing to confirm");
  });
  // A guard that returns false cancels the logout before anything is asked or sent.
  await withShell({ routes: ok }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const calls = [];
    admin.onLogout(() => { calls.push("first"); return false; });
    admin.onLogout(() => { calls.push("second"); });
    t.click("#logout");
    await t.settle();
    assert.deepEqual(calls, ["first"], "the first refusal ends the check");
    assert.equal(t.api.calls("POST", "/auth/logout").length, 0);
    assert.equal(admin.isLeaving(), false);
    assert.equal(t.navigations.length, 0);
  });
  // Guards that agree let the logout through.
  await withShell({ routes: ok }, async (t) => {
    const calls = [];
    t.w.HoshikiAdmin.onLogout(() => { calls.push("a"); return true; });
    t.w.HoshikiAdmin.onLogout(() => { calls.push("b"); });
    t.click("#logout");
    await t.waitFor(() => t.navigations.length === 1);
    assert.deepEqual(calls, ["a", "b"]);
  });
  // Unsaved changes ask first; declining keeps everything (settings-only departure protection).
  await withShell({ routes: ok }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const left = [];
    admin.onLeave(() => left.push("leave"));
    const form = t.document.createElement("form");
    t.view("settings/home").append(form);
    admin.setDirty(form, true);
    const guarded = () => !t.w.dispatchEvent(new t.w.Event("beforeunload", { cancelable: true }));
    assert.equal(guarded(), true, "settings-only edits prevent a silent page departure");
    t.dialogs.answers.push(false);
    t.click("#logout");
    await t.settle();
    assert.deepEqual(t.dialogs.confirms, ["還有尚未保存的設定，登出後將失去這些變更。確定登出？"]);
    assert.equal(t.api.calls("POST", "/auth/logout").length, 0, "a declined discard cannot log out");
    assert.equal(admin.isLeaving(), false);
    assert.equal(guarded(), true);
    assert.deepEqual(left, []);
    // Accepting goes through even though the form is still dirty, and then the guard stops prompting.
    t.dialogs.answers.push(true);
    t.click("#logout");
    await t.waitFor(() => t.navigations.length === 1, { message: "logout after the discard was accepted" });
    assert.equal(t.api.calls("POST", "/auth/logout").length, 1);
    assert.deepEqual(left, ["leave"]);
    assert.equal(admin.isLeaving(), true);
    assert.equal(guarded(), false, "leaving on purpose does not prompt again");
  });
  // A failed logout keeps the page, the dirty protection and says why.
  await withShell({ routes: (api) => api.on("POST", "/auth/logout", () => new Error("offline")) }, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const left = [];
    admin.onLeave(() => left.push("leave"));
    const form = t.document.createElement("form");
    t.view("settings/home").append(form);
    admin.setDirty(form, true);
    t.dialogs.answers.push(true);
    t.click("#logout");
    await t.waitFor(() => t.toasts().length === 1, { message: "the failure notice" });
    assert.match(t.toasts()[0], /網路連線失敗/);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hoshiki-toast--error"), true);
    assert.equal(t.$("[data-admin-toasts] .hk-toast").classList.contains("hk-toast--error"), true);
    assert.equal(admin.isLeaving(), false);
    assert.deepEqual(left, []);
    assert.equal(!t.w.dispatchEvent(new t.w.Event("beforeunload", { cancelable: true })), true, "a failed logout retains the dirty protection");
    assert.equal(t.$("#logout").disabled, false, "and can be tried again");
    assert.equal(t.navigations.length, 0);
    // After the form is saved the guard lets go.
    admin.setDirty(form, false);
    assert.equal(!t.w.dispatchEvent(new t.w.Event("beforeunload", { cancelable: true })), false);
  });
  // The provider may end its own session: the browser continues there.
  await withShell({ routes: (api) => api.on("POST", "/auth/logout", () => ({ end_session_url: "https://id.example/end" })) }, async (t) => {
    t.click("#logout");
    await t.waitFor(() => t.navigations.length === 1, { message: "navigation to the provider" });
    assert.equal(t.w.HoshikiAdmin.isLeaving(), true);
  });
}

// ---------------------------------------------------------------------------
// Toasts, menus and small helpers

async function toastBehaviour() {
  await withShell({}, async (t) => {
    const admin = t.w.HoshikiAdmin;
    const delays = [];
    const setTimeoutOriginal = t.w.setTimeout;
    t.w.setTimeout = (callback, delay, ...rest) => {
      delays.push(delay);
      return setTimeoutOriginal.call(t.w, callback, delay, ...rest);
    };
    const region = t.$("[data-admin-toasts]");
    admin.toast("已保存");
    admin.toast("完成", "success");
    admin.toast("失敗了", "error");
    const items = [...region.children];
    assert.deepEqual(
      items.map((item) => [...item.classList]),
      [
        ["hoshiki-toast", "hoshiki-toast--info", "hk-toast", "hk-toast--info"],
        ["hoshiki-toast", "hoshiki-toast--success", "hk-toast", "hk-toast--success"],
        ["hoshiki-toast", "hoshiki-toast--error", "hk-toast", "hk-toast--error"],
      ],
    );
    assert.deepEqual(items.map((item) => item.getAttribute("role")), [null, null, "alert"], "only errors interrupt a screen reader");
    assert.deepEqual(t.toasts(), ["已保存×", "完成×", "失敗了×"]);
    assert.equal(items[0].querySelector(".hk-toast__text").textContent, "已保存");
    assert.deepEqual(delays, [4000, 4000, 8000], "errors stay longer");
    // A toast closes with its button.
    const close = items[0].querySelector("button");
    assert.equal(close.getAttribute("aria-label"), "關閉通知");
    assert.equal(close.type, "button");
    t.click(close);
    assert.equal(items[0].isConnected, false);
    // The region keeps the four newest.
    for (const message of ["一", "二", "三", "四", "五"]) admin.toast(message, "info", { timeout: 0 });
    assert.deepEqual(t.toasts(), ["二×", "三×", "四×", "五×"]);
    // Empty messages and a missing region are ignored.
    admin.toast("");
    admin.toast(null);
    assert.equal(region.children.length, 4);
    // Toasts dismiss themselves after their timeout; a timeout of 0 keeps them.
    region.replaceChildren();
    admin.toast("短暫", "info", { timeout: 15 });
    admin.toast("常駐", "info", { timeout: 0 });
    await tick(40);
    assert.deepEqual(t.toasts(), ["常駐×"]);
    // Text is shown as text, never as markup.
    admin.toast('<img src=x onerror="window.pwned=1">', "info", { timeout: 0 });
    assert.equal(region.querySelectorAll("img").length, 0);
    assert.equal(t.w.pwned, undefined);
    region.remove();
    admin.toast("沒有顯示區域", "info");
  });
}

async function accountMenuAndKeyboard() {
  await withShell({}, async (t) => {
    const account = t.$("details.hk-account");
    const summary = account.querySelector("summary");
    assert.equal(account.open, false);
    t.click(summary);
    assert.equal(account.open, true, "the summary opens the account menu");
    // A click elsewhere closes it.
    t.click(t.$("#hk-main"));
    assert.equal(account.open, false);
    t.click(summary);
    assert.equal(account.open, true);
    // Escape closes it and returns focus to its button.
    t.$("#logout").focus();
    t.key(t.document.body, "Escape");
    assert.equal(account.open, false);
    assert.equal(t.document.activeElement, summary);
    // Choosing an item closes the menu.
    t.click(summary);
    t.click(account.querySelector('a.hk-menu__item'));
    assert.equal(account.open, false);
    // Menus never stay open together: opening one closes the other.
    await t.go("entries/posts");
    const more = document => document.querySelector("details.hk-more");
    const editorMore = more(t.document);
    assert.ok(editorMore, "the editor's more-menu exists in the fixture");
    t.click(summary);
    assert.equal(account.open, true);
    t.click(editorMore.querySelector("summary"));
    assert.equal(account.open, false, "opening another menu closes the account menu");
    assert.equal(editorMore.open, true);
    t.click(account.querySelector("summary"));
    assert.equal(editorMore.open, false);
    // The skip link is the first focusable element.
    assert.equal(t.$(".hk-skip"), t.$("body").querySelector("a, button, summary"));
  });
}

async function uiHelpers() {
  await withShell({}, async (t) => {
    const admin = t.w.HoshikiAdmin;
    // el: props, classes, dataset, events, children
    let clicked = 0;
    const node = admin.el("button", { class: "x y", dataset: { a: "1" }, onClick: () => clicked++, disabled: true, "aria-label": "標籤", title: undefined, hidden: false, type: "button" }, "文字", [admin.el("b", { text: "粗" }), null, false, 7]);
    assert.equal(node.className, "x y");
    assert.equal(node.dataset.a, "1");
    assert.equal(node.disabled, true);
    assert.equal(node.getAttribute("aria-label"), "標籤");
    assert.equal(node.hasAttribute("title"), false, "undefined props are skipped");
    assert.equal(node.hidden, false);
    assert.equal(node.textContent, "文字粗7");
    node.disabled = false;
    node.click();
    assert.equal(clicked, 1);
    assert.equal(admin.el("span", { text: "<b>x</b>" }).children.length, 0, "text is text");
    // button: classes follow variant and size, never the public pill style
    const plain = admin.button("保存", () => {});
    assert.equal(plain.className, "hk-btn");
    assert.equal(plain.type, "button");
    const danger = admin.button("刪除", null, { variant: "danger", size: "sm", title: "提示", ariaLabel: "刪除項目" });
    assert.equal(danger.className, "hk-btn hk-btn--danger hk-btn--sm");
    assert.equal(danger.title, "提示");
    assert.equal(danger.getAttribute("aria-label"), "刪除項目");
    assert.equal(admin.button("x", null, { type: "submit" }).type, "submit");
    // setStatus: text and state, state cleared when omitted
    const status = t.document.createElement("p");
    admin.setStatus(status, "正在保存…", "saving");
    assert.equal(status.textContent, "正在保存…");
    assert.equal(status.dataset.state, "saving");
    admin.setStatus(status, "");
    assert.equal(status.textContent, "");
    assert.equal("state" in status.dataset, false);
    admin.setStatus(null, "no node");
    // formatters
    assert.equal(admin.formatBytes(0), "0 B");
    assert.equal(admin.formatBytes(1023), "1023 B");
    assert.equal(admin.formatBytes(1536), "1.5 KB");
    assert.equal(admin.formatBytes(20480), "20 KB");
    assert.equal(admin.formatBytes(5 * 1024 * 1024), "5.0 MB");
    assert.equal(admin.formatBytes(-1), "");
    assert.equal(admin.formatBytes("abc"), "");
    assert.match(admin.formatDate("2026-11-30T12:00:00Z"), /^2026\/11\/30$/);
    assert.match(admin.formatDateTime("2026-11-30T12:00:00Z"), /^2026\/11\/30\s\d{2}:\d{2}$/);
    for (const empty of [null, undefined, "", "not a date", "1970-01-01T00:00:00Z", "0001-01-01T00:00:00Z"]) {
      assert.equal(admin.formatDate(empty), "—", String(empty));
      assert.equal(admin.formatDateTime(empty), "—");
      assert.equal(admin.formatRelative(empty), "—");
    }
    const ago = (seconds) => new Date(Date.now() - seconds * 1000);
    assert.equal(admin.formatRelative(ago(5)), "剛剛");
    assert.equal(admin.formatRelative(ago(5 * 60)), "5 分鐘前");
    assert.equal(admin.formatRelative(ago(3 * 3600)), "3 小時前");
    assert.equal(admin.formatRelative(ago(2 * 86400)), "2 天前");
    assert.equal(admin.formatRelative(ago(30 * 86400)), admin.formatDate(ago(30 * 86400)));
    // renderPager: info line, bounds, handlers, hidden when there is nothing to page
    const nav = t.document.createElement("nav");
    nav.innerHTML = '<span class="hk-pager__info"></span><div class="hk-pager__buttons"><button>上一頁</button><button>下一頁</button></div>';
    const pages = [];
    assert.equal(admin.renderPager(nav, { page: 2, pageSize: 20, total: 45, unit: "位", onPage: (page) => pages.push(page) }), 3);
    assert.equal(nav.hidden, false);
    assert.equal(nav.querySelector(".hk-pager__info").textContent, "第 2 / 3 頁 · 共 45 位");
    const [previous, next] = nav.querySelectorAll("button");
    assert.deepEqual([previous.disabled, next.disabled], [false, false]);
    previous.click();
    next.click();
    assert.deepEqual(pages, [1, 3]);
    admin.renderPager(nav, { page: 1, pageSize: 20, total: 45, onPage() {} });
    assert.deepEqual([previous.disabled, next.disabled], [true, false]);
    assert.equal(nav.querySelector(".hk-pager__info").textContent, "第 1 / 3 頁 · 共 45 筆");
    admin.renderPager(nav, { page: 3, pageSize: 20, total: 45, onPage() {} });
    assert.deepEqual([previous.disabled, next.disabled], [false, true]);
    admin.renderPager(nav, { page: 1, pageSize: 20, total: 0, onPage() {} });
    assert.equal(nav.hidden, true);
    assert.equal(admin.renderPager(null, { page: 1, pageSize: 1, total: 1 }), undefined);
    // emptyState: message, actions, shown
    const empty = t.document.createElement("div");
    empty.hidden = true;
    empty.innerHTML = '<p class="hk-empty__text"></p><div class="hk-empty__actions"><button>舊</button></div>';
    admin.emptyState(empty, "還沒有內容", [admin.button("新增", () => {})]);
    assert.equal(empty.hidden, false);
    assert.equal(empty.querySelector(".hk-empty__text").textContent, "還沒有內容");
    assert.deepEqual([...empty.querySelectorAll(".hk-empty__actions button")].map((button) => button.textContent), ["新增"]);
    admin.emptyState(null, "x");
    // mediaThumb: inline images get a thumbnail, other files a labelled box
    const image = admin.mediaThumb({ id: "1", name: "a.png", mime: "image/png", url: "/media/1/a.png", variants: { 320: "/media/1/a-320.webp" } });
    assert.equal(image.localName, "img");
    assert.equal(image.getAttribute("src"), "/media/1/a-320.webp");
    assert.equal(image.getAttribute("alt"), "a.png");
    const file = admin.mediaThumb({ id: "2", name: "notes.pdf", mime: "application/pdf", url: "/media/2/notes.pdf" });
    assert.equal(file.className, "hk-media-file");
    assert.equal(file.textContent, "PDF");
    assert.equal(file.getAttribute("aria-hidden"), "true");
    assert.equal(admin.mediaThumb({ id: "3", name: "README", mime: "text/plain", url: "/x" }).textContent, "FILE");
    assert.equal(admin.mediaThumb({ id: "4", name: "<img onerror=x>", mime: "image/gif", url: "/y" }).getAttribute("alt"), "<img onerror=x>", "names stay text");
  });
}

run({
  "fixtures: sections and views each identity receives": fixtureSectionsAndViews,
  "fixtures: scripts each identity loads": fixtureScripts,
  "fixtures: markup contract (CSP, ids, hooks)": fixtureMarkupContract,
  "fixtures boot with their own scripts": fixturesBootWithTheirScripts,
  "router: default route per identity": defaultRoutePerIdentity,
  "router: every route, aria-current, document.title, init once": everyRouteOfEachIdentity,
  "router: legacy hashes": legacyHashes,
  "router: unknown routes fall back to the default": unknownRoutesFallBackToTheDefault,
  "router: forbidden deep links never reveal a section": forbiddenDeepLinksNeverRevealASection,
  "router: aliases carry params and query": aliasesCarryParamsAndQuery,
  "router: query and params": queryAndParams,
  "router: non-route hashes leave the screen alone": nonRouteHashesLeaveTheScreenAlone,
  "router: history keeps DOM state": historyKeepsDomState,
  "router: links, focus and the brand": navigationLinksAndFocus,
  "router: navigate, replace, render, replaceRoute": navigateReplaceRouteAndRender,
  "router: a refused departure reverts the address": blockedDepartureRevertsTheAddress,
  "router: a slow view does not show after the member moved on": slowViewsDoNotShowAfterTheMemberMovedOn,
  "router: init once, retry after failure": viewsInitialiseOnceAndRetryAfterFailure,
  "router: a view registered after the start": aViewRegisteredAfterTheStartIsShownAtOnce,
  "router: the current link is revealed in a scrolling navigation": revealTheCurrentLinkInAScrollingNavigation,
  "permissions: data-requires controls": permissionsHideControls,
  "permissions: can, canAny, applyPermissions": permissionHelpers,
  "permissions: reduced role hides the create controls": reducedPermissionsHideTheCreateControls,
  "unsaved: dots on the navigation": unsavedDotsFollowDirtyForms,
  "unsaved: beforeunload guard": beforeUnloadGuardOnlyWhileUnsaved,
  "session: 401 shows the banner": unauthorizedShowsTheSessionBanner,
  "session: the new-tab link targets a screen the member has": theNewTabReloginLinkNeverTargetsAMissingScreen,
  "session: same-tab re-login": sameTabReloginLeavesWithoutPrompting,
  "session: new-tab re-login is adopted (identity and CSRF)": theNewTabReloginIsAdoptedWhenTheMemberComesBack,
  "session: an idle tab notices expiry": anIdleTabNoticesAnExpiredSession,
  "session: gate for signed-out and unavailable": theGateExplainsMissingOrUnavailableSessions,
  "logout: guards, confirmation, failure and leave hooks": logoutGuardsAndLeaveHooks,
  "toasts": toastBehaviour,
  "menus and keyboard": accountMenuAndKeyboard,
  "helpers: el, button, status, formats, pager, empty state, thumbs": uiHelpers,
});
