// Shared loader for the admin browser tests.
//
// Each test boots the admin page that the Go server renders for one identity
// (tools/fixtures/admin-<identity>.html, regenerated with
// `HOSHIKI_UPDATE_FIXTURES=1 go test ./internal/web -run '^TestAdminPageFixtures$'`),
// runs the same scripts the page loads, in the same order, and answers their
// requests from a fake API that records every call.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { JSDOM, VirtualConsole } = require("jsdom");

const repo = path.join(__dirname, "..");
const assetDir = path.join(repo, "internal/web/assets");
const fixtureDir = path.join(__dirname, "fixtures");
const origin = "https://blog.example";

const sources = new Map();
function asset(name) {
  let target = path.join(assetDir, name);
  if (name === "admin-links.js" || name === "modules/friends/admin-links.js") {
    target = path.join(repo, "modules/friends/admin/admin-links.js");
  } else if (name === "modules/notices/admin-notices.js") {
    target = path.join(repo, "modules/notices/admin/admin-notices.js");
  } else if (name === "modules/linkapply/admin-linkapply.js") {
    target = path.join(repo, "modules/linkapply/admin/admin-linkapply.js");
  } else if (name === "modules/circle/admin-circle.js") {
    target = path.join(repo, "modules/circle/admin/admin-circle.js");
  }
  if (!sources.has(name)) sources.set(name, fs.readFileSync(target, "utf8"));
  return sources.get(name);
}

function fixture(identity) {
  const file = path.join(fixtureDir, `admin-${identity}.html`);
  if (!fs.existsSync(file)) throw new Error(`missing ${file}; run HOSHIKI_UPDATE_FIXTURES=1 go test ./internal/web -run '^TestAdminPageFixtures$'`);
  return fs.readFileSync(file, "utf8");
}

const ALL_PERMISSIONS = [
  "admin.access", "entries.create", "entries.edit_own", "entries.edit_all", "entries.publish",
  "comments.create", "comments.reply", "comments.moderate", "members.restrict",
  "media.manage", "emotes.manage", "links.manage", "settings.manage", "roles.manage", "data.export",
];

// The identities match the roles TestAdminPageFixtures gives each fixture.
const IDENTITIES = {
  owner: { member_id: "owner", display_name: "Owner", admin: true, permissions: ALL_PERMISSIONS },
  author: { member_id: "author", display_name: "Author", admin: false, permissions: ["admin.access", "entries.create", "entries.edit_own", "media.manage", "emotes.manage", "comments.create", "comments.reply"] },
  moderator: { member_id: "moderator", display_name: "Moderator", admin: false, permissions: ["admin.access", "comments.moderate", "members.restrict", "comments.create", "comments.reply"] },
};

const tick = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms));

// settle lets pending fetch replies, microtasks and short timers run.
async function settle(rounds = 6) {
  for (let i = 0; i < rounds; i++) await tick(5);
}

// deferred returns a promise a test resolves by hand, to hold a reply back
// while it changes what the page shows.
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

// reply builds a non-default response for a fake route.
function reply(status, body, headers = {}) {
  return { __reply: true, status, body, headers };
}

function failure(status, message, code = "error") {
  return reply(status, { error: { code, message } });
}

function toResponse(result) {
  const { status, body, headers } = result && result.__reply ? result : { status: 200, body: result, headers: {} };
  const empty = status === 204 || status === 304 || body === undefined;
  const text = empty ? null : typeof body === "string" ? body : JSON.stringify(body);
  return new Response(text, { status, headers: { "Content-Type": "application/json", ...headers } });
}

function matcher(pattern) {
  if (pattern instanceof RegExp) return (pathname) => pathname.match(pattern);
  if (pattern.includes(":")) {
    const names = [];
    const re = new RegExp("^" + pattern.replace(/:([a-z_]+)/gi, (_, name) => { names.push(name); return "([^/]+)"; }) + "$");
    return (pathname) => {
      const found = pathname.match(re);
      if (!found) return null;
      return Object.fromEntries(names.map((name, i) => [name, decodeURIComponent(found[i + 1])]));
    };
  }
  return (pathname) => (pathname === pattern ? {} : null);
}

// createApi is the fake server. Routes registered later win, so a test can
// override a default route. A handler gets the recorded request and the route
// parameters and returns a JSON body, reply(...), or a promise of either.
function createApi(w) {
  const routes = [];
  const requests = [];
  const unexpected = [];
  const api = {
    requests,
    unexpected,
    on(method, pattern, handler, { times = Infinity } = {}) {
      routes.unshift({ method: method.toUpperCase(), match: matcher(pattern), handler, times });
      return api;
    },
    once(method, pattern, handler) {
      return api.on(method, pattern, handler, { times: 1 });
    },
    calls(method, pattern) {
      const match = pattern ? matcher(pattern) : () => true;
      return requests.filter((request) => (!method || request.method === method.toUpperCase()) && match(request.path));
    },
    last(method, pattern) {
      const all = api.calls(method, pattern);
      return all[all.length - 1];
    },
    clear() {
      requests.length = 0;
      unexpected.length = 0;
    },
    assertNoUnexpected() {
      assert.deepEqual(unexpected.map((request) => `${request.method} ${request.url}`), [], "requests without a fake route");
    },
  };
  api.fetch = (input, init = {}) => {
    const url = new URL(String(input), origin);
    const method = String(init.method || "GET").toUpperCase();
    const headers = {};
    for (const [name, value] of Object.entries(init.headers || {})) headers[name.toLowerCase()] = value;
    let body = init.body;
    if (typeof body === "string" && /json/.test(headers["content-type"] || "")) {
      try { body = JSON.parse(body); } catch {}
    }
    const request = { method, url: url.pathname + url.search, path: url.pathname, query: url.searchParams, body, headers, signal: init.signal };
    requests.push(request);
    const route = routes.find((candidate) => candidate.times > 0 && candidate.method === method && (request.params = candidate.match(url.pathname)));
    if (!route) {
      unexpected.push(request);
      return Promise.resolve(toResponse(failure(404, `no fake route for ${method} ${url.pathname}`, "not_found")));
    }
    route.times--;
    return new Promise((resolve, reject) => {
      const signal = init.signal;
      const abort = () => reject(new w.DOMException("The operation was aborted.", "AbortError"));
      if (signal?.aborted) return abort();
      signal?.addEventListener?.("abort", abort, { once: true });
      Promise.resolve()
        .then(() => route.handler(request, request.params || {}))
        .then((result) => {
          if (result instanceof Error) throw result;
          resolve(toResponse(result));
        }).catch(reject);
    });
  };
  return api;
}

// installBrowserStubs fills in what jsdom lacks and records custom HoshikiUI dialogs.
// Native browser confirm/prompt/alert are flagged as errors to guarantee core UI handles them.
function installBrowserStubs(w, { width = 1440, confirm = true } = {}) {
  const dialogs = { confirms: [], prompts: [], alerts: [], answers: [], nativeCalls: [], manual: false };
  w.confirm = (message) => {
    dialogs.nativeCalls.push({ kind: "confirm", message: String(message) });
    throw new Error("unexpected native window.confirm: " + message);
  };
  w.prompt = (message) => {
    dialogs.nativeCalls.push({ kind: "prompt", message: String(message) });
    throw new Error("unexpected native window.prompt: " + message);
  };
  w.alert = (message) => {
    dialogs.nativeCalls.push({ kind: "alert", message: String(message) });
    throw new Error("unexpected native window.alert: " + message);
  };
  w.document.addEventListener("hoshiki:dialog-open", (event) => {
    const detail = event.detail || {};
    const { kind, dialog, message = "", defaultValue = "" } = detail;
    if (dialogs.manual || !dialog) return;
    if (kind === "confirm") {
      dialogs.confirms.push(String(message));
      const answer = dialogs.answers.length ? dialogs.answers.shift() : confirm;
      const target = dialog.querySelector(answer ? "[data-hoshiki-dialog-confirm]" : "[data-hoshiki-dialog-cancel]");
      target?.click();
      return;
    }
    if (kind === "prompt") {
      dialogs.prompts.push(String(message));
      const answer = dialogs.answers.length ? dialogs.answers.shift() : defaultValue;
      if (answer === null || answer === false) {
        dialog.querySelector("[data-hoshiki-dialog-cancel]")?.click();
      } else {
        const input = dialog.querySelector("[data-hoshiki-dialog-input]");
        if (input) input.value = String(answer);
        dialog.querySelector("[data-hoshiki-dialog-confirm]")?.click();
      }
      return;
    }
    if (kind === "alert") {
      dialogs.alerts.push(String(message));
      dialog.querySelector("[data-hoshiki-dialog-confirm]")?.click();
    }
  });
  w.matchMedia = (query) => {
    const min = /min-width:\s*(\d+)px/.exec(query);
    const max = /max-width:\s*(\d+)px/.exec(query);
    let matches = false;
    if (min) matches = width >= Number(min[1]);
    if (max) matches = width <= Number(max[1]) && (!min || matches);
    if (/prefers-reduced-motion/.test(query)) matches = false;
    return { matches, media: query, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} };
  };
  if (!w.HTMLDialogElement.prototype.showModal || !w.__hoshikiDialogPatched) {
    w.HTMLDialogElement.prototype.showModal = function () { this.setAttribute("open", ""); };
    w.HTMLDialogElement.prototype.show = function () { this.setAttribute("open", ""); };
    w.HTMLDialogElement.prototype.close = function (value) {
      if (value !== undefined) this.returnValue = value;
      const wasOpen = this.hasAttribute("open");
      this.removeAttribute("open");
      if (wasOpen) this.dispatchEvent(new w.Event("close"));
    };
    w.__hoshikiDialogPatched = true;
  }
  w.scrollTo = () => {};
  w.scrollBy = () => {};
  w.Element.prototype.scrollIntoView = function () {};
  w.Element.prototype.scrollTo = function () {};
  if (!w.CSS) w.CSS = {};
  if (!w.CSS.escape) w.CSS.escape = (value) => String(value).replace(/[^a-zA-Z0-9_-]/g, (c) => "\\" + c);
  if (!w.CSS.supports) w.CSS.supports = () => false;
  class Observer { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } }
  w.ResizeObserver = w.ResizeObserver || Observer;
  w.IntersectionObserver = w.IntersectionObserver || Observer;
  w.URL.createObjectURL = w.URL.createObjectURL || (() => "blob:" + origin + "/fixture");
  w.URL.revokeObjectURL = w.URL.revokeObjectURL || (() => {});
  w.requestAnimationFrame = w.requestAnimationFrame || ((callback) => setTimeout(() => callback(Date.now()), 0));
  w.cancelAnimationFrame = w.cancelAnimationFrame || ((id) => clearTimeout(id));
  return dialogs;
}

// scriptsOf lists the scripts a fixture loads, in page order.
function scriptsOf(html) {
  return [...html.matchAll(/<script\b[^>]*\bsrc="\/assets\/([^"?]+)[^"]*"[^>]*><\/script>/g)].map((found) => found[1]);
}

// boot loads a fixture and runs its scripts. Options:
//   identity   fixture and /api/v1/me identity (owner, author, moderator)
//   hash       initial location hash, e.g. "#/entries/posts"
//   me         fields merged into the /api/v1/me answer (or a function)
//   routes     function (api) registering fake routes before the scripts run
//   scripts    overrides the list of scripts to run; an entry may also be a
//              function (w, api) that runs between two scripts, for example to
//              register stub views right after admin.js
//   width      viewport width for matchMedia
//   storage    { session: {key: value}, local: {key: value} } seeded first
//   wait       false to return before the first view is ready
//   classic    true evaluates each script like a classic <script>, so top-level
//              let/const (site.js's `identity`) are shared between scripts as in
//              a browser; the default evaluates them with window.eval, which
//              keeps every script's lexical declarations to itself
//   captureNavigation  true records jsdom's "navigation not implemented" errors
//              (location.assign/reload) in harness.navigations instead of printing them
async function boot({ identity = "owner", hash = "", me = {}, routes, scripts, width = 1440, confirm = true, storage = {}, wait = true, classic = false, captureNavigation = false } = {}) {
  const html = fixture(identity);
  const page = html.replace(/<script\b[^>]*>[\s\S]*?<\/script>/g, "");
  const navigations = [];
  let virtualConsole;
  if (captureNavigation) {
    virtualConsole = new VirtualConsole();
    virtualConsole.sendTo(console, { omitJSDOMErrors: true });
    virtualConsole.on("jsdomError", (error) => {
      if (/navigation/i.test(error.message)) navigations.push(error.message);
      else console.error(error.stack, error.detail);
    });
  }
  const dom = new JSDOM(page, { url: origin + "/admin" + hash, runScripts: "outside-only", pretendToBeVisual: true, ...(virtualConsole ? { virtualConsole } : {}) });
  const w = dom.window;
  const document = w.document;
  const dialogs = installBrowserStubs(w, { width, confirm });
  for (const [key, value] of Object.entries(storage.session || {})) w.sessionStorage.setItem(key, typeof value === "string" ? value : JSON.stringify(value));
  for (const [key, value] of Object.entries(storage.local || {})) w.localStorage.setItem(key, typeof value === "string" ? value : JSON.stringify(value));
  const api = createApi(w);
  const base = IDENTITIES[identity] || IDENTITIES.owner;
  api.on("GET", "/api/v1/me", () => {
    const extra = typeof me === "function" ? me() : me;
    return { authenticated: true, can_admin: true, csrf_token: "fixture-csrf", login_available: true, roles: [], can_comment: true, can_reply: true, restriction: { active: false }, ...base, ...extra };
  });
  routes?.(api, w);
  w.fetch = api.fetch;
  const errors = [];
  w.addEventListener("error", (event) => errors.push(event.error || event.message));
  w.addEventListener("unhandledrejection", (event) => errors.push(event.reason));
  const list = scripts || scriptsOf(html);
  const context = classic ? dom.getInternalVMContext() : null;
  for (const item of list) {
    if (typeof item === "function") {
      item(w, api);
      continue;
    }
    const name = item;
    try {
      if (classic) new vm.Script(asset(name), { filename: name }).runInContext(context);
      else w.eval(asset(name) + "\n//# sourceURL=" + name);
    } catch (error) {
      error.message = `${name}: ${error.message}`;
      throw error;
    }
  }
  if (document.readyState === "loading") await new Promise((resolve) => document.addEventListener("DOMContentLoaded", resolve, { once: true }));
  const harness = makeHarness({ w, dom, document, api, dialogs, errors });
  harness.navigations = navigations;
  if (wait && w.HoshikiAdmin) await harness.ready();
  return harness;
}

function makeHarness({ w, dom, document, api, dialogs, errors }) {
  const $ = (selector, root = document) => root.querySelector(selector);
  const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];
  const h = {
    w, dom, document, api, dialogs, errors, $, $$,
    view(route) {
      return $(`#admin-app [data-admin-view="${route}"]`);
    },
    currentView() {
      return $$("#admin-app [data-admin-view]").find((view) => !view.hidden) || null;
    },
    route() {
      return w.HoshikiAdmin?.currentRoute?.() ?? null;
    },
    async waitFor(predicate, { timeout = 2000, message = "condition" } = {}) {
      const start = Date.now();
      for (;;) {
        const value = predicate();
        if (value) return value;
        if (Date.now() - start > timeout) throw new Error(`timed out waiting for ${message}`);
        await tick(5);
      }
    },
    // ready waits until the visible view finished loading (or failed).
    async ready(route) {
      await h.waitFor(() => {
        const view = route ? h.view(route) : h.currentView();
        return view && !view.hidden && ["ready", "error", "failed"].includes(view.dataset.viewState) ? view : null;
      }, { message: `view ${route || "(current)"} to be ready` });
      await settle();
      return route ? h.view(route) : h.currentView();
    },
    // go navigates like a click on a link and waits for the view.
    async go(route, { wait = true } = {}) {
      w.location.hash = "#/" + route.replace(/^#?\/?/, "");
      await settle(2);
      if (wait) return h.ready(route.split("?")[0].split("/").slice(0, 2).join("/"));
      return null;
    },
    click(target) {
      const element = typeof target === "string" ? $(target) : target;
      assert.ok(element, `nothing to click: ${target}`);
      element.dispatchEvent(new w.MouseEvent("click", { bubbles: true, cancelable: true, view: w }));
      return element;
    },
    // type sets a field value the way typing does and fires input + change.
    type(target, value, { change = true } = {}) {
      const element = typeof target === "string" ? $(target) : target;
      assert.ok(element, `no field: ${target}`);
      if (element.type === "checkbox" || element.type === "radio") element.checked = Boolean(value);
      else element.value = value;
      element.dispatchEvent(new w.Event("input", { bubbles: true }));
      if (change) element.dispatchEvent(new w.Event("change", { bubbles: true }));
      return element;
    },
    submit(target) {
      const form = typeof target === "string" ? $(target) : target;
      assert.ok(form, `no form: ${target}`);
      form.requestSubmit ? form.requestSubmit() : form.dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
      return form;
    },
    key(target, key, init = {}) {
      const element = typeof target === "string" ? $(target) : target || document.activeElement || document.body;
      const event = new w.KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
      element.dispatchEvent(event);
      return event;
    },
    toasts() {
      return $$("[data-admin-toasts] > *").map((toast) => toast.textContent.trim());
    },
    text(target) {
      const element = typeof target === "string" ? $(target) : target;
      return element ? element.textContent.replace(/\s+/g, " ").trim() : null;
    },
    settle,
    assertNoErrors() {
      assert.deepEqual(dialogs.nativeCalls, [], "native browser confirm/prompt/alert must not be used");
      assert.deepEqual(errors.map((error) => String(error?.stack || error)), [], "uncaught errors in the page");
    },
    close() {
      w.close();
    },
  };
  return h;
}

// run executes named async test functions in order and reports each one.
async function run(tests) {
  let failed = 0;
  for (const [name, test] of Object.entries(tests)) {
    try {
      await test();
      console.log(`ok - ${name}`);
    } catch (error) {
      failed++;
      console.error(`not ok - ${name}`);
      console.error(error);
    }
  }
  if (failed) {
    console.error(`${failed} test(s) failed`);
    process.exit(1);
  }
}

module.exports = { boot, run, asset, fixture, scriptsOf, createApi, reply, failure, deferred, settle, tick, ALL_PERMISSIONS, IDENTITIES, origin };
