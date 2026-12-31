// Public/shared browser regressions. Admin workflows now run against rendered
// fixtures in admin-shell/comments/entries/editor/media/links/settings smoke suites.
async function testComments() {
  const assert = require("node:assert/strict");
  const fs = require("node:fs");
  const { JSDOM } = require("jsdom");
  const html =
    '<main><section class="comments" data-entry="entry-1"><div id="comment-list"><p>server rendered</p></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">send</button><p class="form-status"></p></form></section></main>';
  const dom = new JSDOM(html, {
    url: "https://blog.example/posts/example",
    runScripts: "outside-only",
  });
  const w = dom.window;
  let withdrawn = false;
  let deleted = false;
  let sends = 0;
  const requests = [];
  w.confirm = () => {
    throw new Error("unexpected native window.confirm");
  };
  w.HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute("open", "");
  };
  w.HTMLDialogElement.prototype.close = function () {
    const wasOpen = this.hasAttribute("open");
    this.removeAttribute("open");
    if (wasOpen) this.dispatchEvent(new w.Event("close"));
  };
  w.document.addEventListener("hoshiki:dialog-open", (event) => {
    event.detail?.dialog?.querySelector("[data-hoshiki-dialog-confirm]")?.click();
  });
  w.fetch = async (url, options = {}) => {
    requests.push({ url, options });
    if (url === "/api/v1/me")
      return response({
        authenticated: true,
        admin: false,
        member_id: "member-1",
        csrf_token: "csrf-1",
      });
    if (url.includes("/comments?page="))
      return response({
        items: [
          {
            id: "mine",
            legacy_id: "11",
            entry_id: "entry-1",
            parent_id: "",
            author_name: "<img src=x onerror=alert(1)>",
            body: withdrawn ? "" : "pending body",
            status: withdrawn ? "deleted" : "pending",
            created_at: "2026-11-17T00:00:00Z",
            can_withdraw: !withdrawn,
            revision: 1,
          },
        ],
        total: 1,
      });
    if (url === "/api/v1/comments/mine") {
      assert.equal(options.method, "DELETE");
      assert.equal(options.headers["X-CSRF-Token"], "csrf-1");
      assert.equal(JSON.parse(options.body).revision, 1);
      withdrawn = true;
      deleted = true;
      return response({ id: "mine", status: "deleted" });
    }
    if (url === "/api/v1/entries/entry-1/comments") {
      sends++;
      return response({ id: "new", status: "pending" });
    }
    throw new Error(url);
  };
  function response(data) {
    return { ok: true, status: 200, json: async () => data };
  }
  const tick = () => new Promise((resolve) => setTimeout(resolve, 10));
  w.eval(
    fs.readFileSync(
      require("node:path").join(__dirname, "../internal/web/assets/site.js"),
      "utf8",
    ),
  );
  return (async () => {
    await tick();
    const list = w.document.querySelector("#comment-list");
    assert.match(list.textContent, /pending body/);
    assert.match(list.textContent, /等待審核/);
    assert.equal(list.querySelectorAll("img").length, 0);
    assert.equal(list.querySelector("#comment-11") !== null, true);
    const withdraw = [...list.querySelectorAll("button")].find(
      (button) => button.textContent === "撤回",
    );
    assert.ok(withdraw);
    withdraw.click();
    await tick();
    assert.equal(deleted, true);
    assert.doesNotMatch(list.textContent, /pending body/);
    assert.match(list.textContent, /目前不公開/);
    const form = w.document.querySelector("#comment-form");
    form.elements.namedItem("body").value = "new comment";
    form.elements
      .namedItem("body")
      .dispatchEvent(new w.Event("input", { bubbles: true }));
    form.dispatchEvent(
      new w.Event("submit", { bubbles: true, cancelable: true }),
    );
    await tick();
    assert.equal(sends, 1);
    assert.equal(form.elements.namedItem("body").value, "");
    assert.equal(w.sessionStorage.length, 0);
    assert.match(form.querySelector(".form-status").textContent, /等待審核/);
    console.log(
      "PASS frontend own-pending comments, escaped names, legacy anchors, authenticated withdrawal, submitted draft cleanup",
    );
    w.close();
  })().catch((error) => {
    console.error(error);
    w.close();
    process.exitCode = 1;
  });
}

async function testMutationRetry() {
  const assert = require("node:assert/strict");
  const fs = require("node:fs");
  const { JSDOM } = require("jsdom");
  const source = fs.readFileSync(
    require("node:path").join(__dirname, "../internal/web/assets/site.js"),
    "utf8",
  );
  const journalKey = "hoshiki:https://blog.example:mutations:member";
  const requests = [];
  function windowWithStorage(saved, csrf) {
    const dom = new JSDOM('<main><p id="admin-gate"></p></main>', {
      url: "https://blog.example/admin",
      runScripts: "outside-only",
    });
    const w = dom.window;
    if (saved) w.sessionStorage.setItem(journalKey, saved);
    w.fetch = async (url, options = {}) => {
      if (url === "/api/v1/me")
        return {
          ok: true,
          status: 200,
          json: async () => ({
            authenticated: true,
            admin: false,
            member_id: "member",
            csrf_token: csrf,
          }),
        };
      return new Promise((resolve, reject) =>
        requests.push({ url, options, resolve, reject }),
      );
    };
    w.eval(source);
    return w;
  }
  const tick = () => new Promise((resolve) => setTimeout(resolve, 10));
  const first = windowWithStorage(null, "one");
  await tick();
  const initial = first
    .eval('mutate("/api/v1/admin/entries/entry/publish",{body:{revision:3}})')
    .catch((error) => error);
  await tick();
  requests[0].reject(new Error("unknown outcome"));
  await initial;
  const savedJournal = first.sessionStorage.getItem(journalKey);
  assert.ok(savedJournal);
  const initialKey = requests[0].options.headers["Idempotency-Key"];
  first.close();
  const second = windowWithStorage(savedJournal, "two");
  await tick();
  const retried = second.eval(
    'mutate("/api/v1/admin/entries/entry/publish",{body:{revision:3}})',
  );
  await tick();
  assert.equal(requests[1].options.headers["Idempotency-Key"], initialKey);
  assert.equal(requests[1].options.headers["X-CSRF-Token"], "two");
  assert.equal(requests[1].options.body, requests[0].options.body);
  requests[1].resolve({
    ok: true,
    status: 200,
    json: async () => ({ revision: 4 }),
  });
  await retried;
  assert.equal(second.sessionStorage.getItem(journalKey), null);
  const rejected = second
    .eval('mutate("/api/v1/admin/entries/entry/withdraw",{body:{revision:4}})')
    .catch((error) => error);
  await tick();
  requests[2].resolve({
    ok: false,
    status: 409,
    json: async () => ({ error: { message: "conflict" } }),
  });
  await rejected;
  assert.equal(second.sessionStorage.getItem(journalKey), null);
  second.close();
  console.log(
    "PASS mutation retry key survives reload, uses fresh CSRF, preserves payload, and clears confirmed outcomes",
  );
}

function interactiveWindow(html, url = "https://blog.example/posts/example") {
  const { JSDOM } = require("jsdom");
  const dom = new JSDOM(html, { url, runScripts: "outside-only" });
  const w = dom.window;
  w.confirm = () => {
    throw new Error("unexpected native window.confirm");
  };
  w.prompt = () => {
    throw new Error("unexpected native window.prompt");
  };
  w.HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute("open", "");
  };
  w.HTMLDialogElement.prototype.close = function () {
    const wasOpen = this.hasAttribute("open");
    this.removeAttribute("open");
    if (wasOpen) this.dispatchEvent(new w.Event("close"));
  };
  w.document.addEventListener("hoshiki:dialog-open", (event) => {
    const detail = event.detail || {};
    if (detail.kind === "prompt") {
      const input = detail.dialog?.querySelector("[data-hoshiki-dialog-input]");
      if (input) input.value = "description";
    }
    detail.dialog?.querySelector("[data-hoshiki-dialog-confirm]")?.click();
  });
  return w;
}

function loadFrontend(w) {
  w.eval(
    require("node:fs").readFileSync(
      require("node:path").join(__dirname, "../internal/web/assets/site.js"),
      "utf8",
    ),
  );
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));
const okResponse = (data) => ({
  ok: true,
  status: 200,
  json: async () => data,
});

async function testCommentPaginationAndReply() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><section class="comments" data-entry="entry"><div id="comment-list"><p>SSR</p></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">送出</button><p class="form-status"></p></form></section></main>',
  );
  const comment = (id, author, parent = "") => ({
    id,
    author_name: author,
    parent_id: parent,
    body: id === "child" ? "First\r\nSecond\r\n\r\n\r\nThird <b>literal</b>" : "body " + id,
    status: "published",
    created_at: "2026-11-17T00:00:00Z",
    legacy_id: id === "root" ? "77" : "",
  });
  w.fetch = async (url) => {
    if (url === "/api/v1/me")
      return okResponse({
        authenticated: true,
        member_id: "reader",
        csrf_token: "csrf",
      });
    if (url === "/api/v1/notifications/preferences")
      return okResponse({ available: false, email: "", replies: false });
    if (url.includes("comments?page=1"))
      return okResponse({ items: [comment("root", "Parent"), comment("child", "Reader", "root")], total: 2, page: 1, page_size: 1, pages: 2 });
    if (url.includes("comments?page=2"))
      return okResponse({
        items: [
          comment("last", "Last"),
        ],
        total: 2, page: 2, page_size: 1, pages: 2,
      });
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  const cancel = [...w.document.querySelectorAll("button")].find(
    (node) => node.textContent === "取消回覆",
  );
  assert.equal(cancel.hidden, true);
  const more = [...w.document.querySelectorAll("button")].find(
    (node) => node.textContent === "載入更多留言",
  );
  assert.equal(more, undefined, "thread pagination uses actual pages instead of a growing prefix");
  assert.equal(w.document.querySelectorAll(".comment").length, 2);
  assert.equal(w.document.querySelectorAll("#comment-root").length, 1);
  assert.equal(w.document.querySelectorAll("#comment-77").length, 1);
  assert.equal(w.document.querySelector("#comment-child").dataset.depth, "1");
  const form = w.document.querySelector("#comment-form");
  let scrolls = 0;
  w.HTMLElement.prototype.scrollIntoView = () => scrolls++;
  Object.defineProperty(w, "scrollY", { value: 350, configurable: true });
  const trigger = w.document.querySelector("#comment-child .reply");
  trigger.click();
  assert.equal(form.isConnected, true);
  assert.equal(form.closest("[data-comment-composer]").previousElementSibling.id, "comment-child");
  assert.equal(w.document.querySelectorAll("#comment-form").length, 1);
  assert.equal(w.scrollY, 350);
  assert.equal(scrolls, 0);
  assert.equal(w.document.querySelector("#comment-child .comment-body").textContent, "First\nSecond\n\nThird <b>literal</b>");
  assert.equal(w.document.querySelector("#comment-child .comment-body b"), null);
  assert.equal(w.document.querySelector('[name="parent_id"]').value, "child");
  assert.match(w.document.querySelector("#reply-status").textContent, /Reader/);
  const body = w.document.querySelector('[name="body"]');
  body.value = "keep this draft";
  body.dispatchEvent(new w.Event("input", { bubbles: true }));
  cancel.click();
  assert.equal(cancel.hidden, true);
  assert.equal(body.value, "keep this draft");
  assert.equal(w.document.querySelector('[name="parent_id"]').value, "");
  assert.equal(w.document.activeElement, trigger);
  assert.equal(w.scrollY, 350);
  assert.equal(form.isConnected, true);
  assert.equal(form.closest("[data-comment-composer]").parentElement.className, "comments");
  w.close();
  console.log(
    "PASS comment pagination deduplicates, preserves legacy anchors, and cancels replies without losing text",
  );
}

async function testCommentReplyDraftRetry() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow('<main><section class="comments" data-entry="entry"><h2>留言</h2><div id="comment-list"></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">送出</button><p class="form-status"></p></form></section></main>');
  const writes = [];
  let posted = false;
  const row = (id) => ({ id, author_name: id, body: id, status: "published", created_at: "2026-11-17T00:00:00Z" });
  w.fetch = async (url, options = {}) => {
    if (url === "/api/v1/me") return okResponse({ authenticated: true, member_id: "reader", csrf_token: "csrf", can_comment: true });
    if (url === "/api/v1/notifications/preferences") return okResponse({ available: false });
    if (url.includes("comments?page=")) return okResponse({ items: [row("parent"), row("other"), ...(posted ? [{ ...row("new"), can_withdraw: true }] : [])], total: posted ? 3 : 2 });
    if (url === "/api/v1/entries/entry/comments" && options.method === "POST") {
      writes.push({ key: options.headers["Idempotency-Key"], body: JSON.parse(options.body) });
      if (writes.length === 1) throw new Error("uncertain outcome");
      posted = true;
      return okResponse(row("new"));
    }
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  const form = w.document.querySelector("#comment-form");
  const body = form.elements.namedItem("body");
  body.value = "original draft";
  body.dispatchEvent(new w.Event("input", { bubbles: true }));
  w.document.querySelector("#comment-parent .reply").click();
  form.dispatchEvent(new w.Event("submit", { cancelable: true, bubbles: true }));
  await settle();
  body.value = "edited draft";
  body.dispatchEvent(new w.Event("input", { bubbles: true }));
  body.setSelectionRange(2, 7);
  w.document.querySelector("#comment-other .reply").click();
  assert.equal(body.selectionStart, 2);
  assert.equal(body.selectionEnd, 7);
  assert.equal(w.document.activeElement, body);
  assert.equal(form.isConnected, true);
  form.dispatchEvent(new w.Event("submit", { cancelable: true, bubbles: true }));
  await settle();
  assert.equal(writes.length, 2);
  assert.equal(writes[1].key, writes[0].key);
  assert.deepEqual(writes[1].body, { body: "original draft", parent_id: "parent" });
  assert.equal(body.value, "edited draft");
  assert.equal(form.elements.namedItem("parent_id").value, "other");
  assert.equal(form.isConnected, true);
  assert.equal(w.document.querySelectorAll("#comment-form").length, 1);
  assert.equal(w.document.querySelectorAll(".emoji-picker-trigger").length, 1);
  assert.equal(form.closest("[data-comment-composer]").previousElementSibling.id, "comment-other");
  w.close();
  console.log("PASS reply docking preserves one connected composer, selection, edited drafts and uncertain-submission idempotency");
}

async function testImageViewer() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><div class="prose"><img id="first" src="/media/a/photo?width=640" data-original="/media/a/photo" alt="First photo"><img src="/media/b/photo" alt="Second photo"></div></main>',
  );
  w.fetch = async () => {
    throw new Error("reading images does not need identity request");
  };
  loadFrontend(w);
  await settle();
  const first = w.document.querySelector("#first");
  first.focus();
  first.click();
  const dialog = w.document.querySelector(".hoshiki-lightbox");
  assert.equal(dialog.open, true);
  assert.equal(
    dialog.querySelector("img").getAttribute("src"),
    "https://blog.example/media/a/photo",
  );
  assert.equal(dialog.querySelector("figcaption").textContent, "First photo");
  dialog.dispatchEvent(
    new w.KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }),
  );
  assert.equal(
    dialog.querySelector("img").getAttribute("src"),
    "https://blog.example/media/b/photo",
  );
  dialog.querySelector(".lightbox-close").click();
  assert.equal(dialog.open, false);
  assert.equal(w.document.activeElement, first);
  assert.equal(dialog.querySelector("img").hasAttribute("src"), false);
  w.close();
  console.log(
    "PASS image viewer opens original images, supports keyboard navigation, and restores focus",
  );
}

function definedTemplateFixture(file, blockName) {
  const source = require("node:fs").readFileSync(
    require("node:path").join(__dirname, "../internal/web/templates/" + file + ".gohtml"),
    "utf8",
  );
  const start = source.indexOf(`{{define "${blockName}"}}`);
  if (start < 0) throw new Error(`missing template block ${blockName} in ${file}`);
  const body = source.slice(start + `{{define "${blockName}"}}`.length);
  const end = body.indexOf("{{end}}");
  return (end >= 0 ? body.slice(0, end) : body).replace(/\{\{[^}]+\}\}/g, "");
}

async function testNotificationPreferencesAndLanding() {
  const assert = require("node:assert/strict");
  const html =
    '<header><a class="icon-button header-account-link" href="/account" data-header-account></a></header>' +
    "<main>" + definedTemplateFixture("common", "account") + "</main>";
  const w = interactiveWindow(html, "https://blog.example/account");
  const calls = [];
  w.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me")
      return okResponse({
        authenticated: true,
        display_name: "Reader",
        member_id: "reader",
        role_names: ["一般成員"],
        can_comment: true,
        can_reply: true,
        csrf_token: "csrf",
      });
    if (url === "/api/v1/avatar-preferences")
      return okResponse({
        available: true,
        enabled: true,
        can_enable: false,
        effective: false,
      });
    if (url === "/api/v1/notifications/preferences" && options.method === "GET")
      return okResponse({
        available: true,
        managed_by_oidc: false,
        email: "",
        verified: false,
        replies: false,
        pending_verification: false,
      });
    if (url === "/api/v1/notifications/preferences") {
      calls.push(JSON.parse(options.body));
      assert.equal(options.headers["X-CSRF-Token"], "csrf");
      return okResponse({
        available: true,
        managed_by_oidc: false,
        email: calls.at(-1).email,
        replies: calls.at(-1).replies,
        pending_verification: calls.at(-1).replies,
        verified: false,
      });
    }
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  assert.equal(w.document.querySelector("#account-dashboard").hidden, false);
  assert.equal(w.document.querySelector("[data-account-name]").textContent, "Reader");
  assert.match(w.document.querySelector("[data-account-roles]").textContent, /一般成員/);
  assert.equal(w.document.querySelector("[data-account-standing-badge]").textContent, "可以留言");
  assert.equal(w.document.querySelector("[data-header-account]").classList.contains("is-signed-in"), true);
  const form = w.document.querySelector(".notification-settings form");
  assert.equal(form.elements.namedItem("replies").checked, false);
  form.elements.namedItem("email").value = "reader@example.test";
  form.elements.namedItem("replies").checked = true;
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.deepEqual(calls[0], { email: "reader@example.test", replies: true });
  assert.match(
    w.document.querySelector(".notification-settings .form-status").textContent,
    /驗證信/,
  );
  assert.match(
    w.document.querySelector("[data-account-notify-summary]").textContent,
    /reader@example\.test/,
  );
  form.elements.namedItem("email").value = "";
  form.elements.namedItem("replies").checked = false;
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.deepEqual(calls[1], { email: "", replies: false });
  assert.equal(form.elements.namedItem("email").value, "");
  w.close();

  const token = "opaque-proof-do-not-persist";
  const landing = interactiveWindow(
    '<main><section id="notification-page" data-action="verify"><p id="notification-status"></p><button id="notification-confirm">確認</button></section></main>',
    "https://blog.example/notifications/verify#" + token,
  );
  let sends = 0;
  let firstKey;
  landing.fetch = async (url, options) => {
    sends++;
    assert.equal(url, "/api/v1/notifications/verify");
    assert.equal(JSON.parse(options.body).token, token);
    if (sends === 1) {
      firstKey = options.headers["Idempotency-Key"];
      throw new Error("network outcome unknown");
    }
    assert.equal(options.headers["Idempotency-Key"], firstKey);
    return okResponse({ ok: true });
  };
  loadFrontend(landing);
  await settle();
  assert.equal(landing.location.hash, "");
  assert.equal(sends, 0);
  assert.equal(landing.sessionStorage.length, 0);
  landing.document.querySelector("#notification-confirm").click();
  await settle();
  landing.document.querySelector("#notification-confirm").click();
  await settle();
  assert.equal(sends, 2);
  assert.match(
    landing.document.querySelector("#notification-status").textContent,
    /信箱已確認/,
  );
  assert.equal(landing.sessionStorage.length, 0);
  landing.close();
  console.log(
    "PASS notification consent, email removal, and explicit token confirmation without browser storage",
  );
}

async function testColorModes() {
  const assert = require("node:assert/strict");
  const fs = require("node:fs");
  const path = require("node:path");
  const { JSDOM } = require("jsdom");
  const partial = fs
    .readFileSync(
      path.join(__dirname, "../internal/web/templates/appearance.gohtml"),
      "utf8",
    )
    .replace('{{define "appearance"}}', "")
    .replace("{{end}}", "");
  const dom = new JSDOM('<button id="outside">Elsewhere</button>' + partial, {
    url: "https://blog.example",
    runScripts: "outside-only",
    pretendToBeVisual: true,
  });
  const w = dom.window;
  let systemHandler;
  const preference = {
    matches: true,
    addEventListener: (name, callback) => {
      systemHandler = callback;
    },
  };
  w.matchMedia = () => preference;
  w.localStorage.setItem("hoshiki.colorMode", "dark");
  w.eval(
    fs.readFileSync(
      path.join(__dirname, "../internal/web/assets/color-mode.js"),
      "utf8",
    ),
  );
  const button = w.document.querySelector("button[data-color-mode]");
  const menu = w.document.querySelector("[data-appearance-menu]");
  const option = (mode) =>
    w.document.querySelector('[data-color-option="' + mode + '"]');
  const root = w.document.documentElement;
  assert.equal(root.dataset.colorMode, "dark");
  assert.equal(root.dataset.colorScheme, "dark");
  assert.equal(menu.hidden, true);
  const mutations = [];
  const observer = new w.MutationObserver((records) =>
    mutations.push(...records),
  );
  observer.observe(root, {
    attributes: true,
    attributeFilter: ["data-color-mode", "data-color-scheme"],
  });
  button.click();
  await settle();
  assert.equal(menu.hidden, false);
  assert.equal(button.getAttribute("aria-expanded"), "true");
  assert.equal(option("dark").getAttribute("aria-checked"), "true");
  assert.equal(w.document.activeElement, option("dark"));
  assert.equal(root.dataset.colorScheme, "dark");
  assert.equal(
    mutations.length,
    0,
    "opening appearance must not change the page color",
  );
  option("auto").click();
  await settle();
  assert.equal(root.dataset.colorMode, "auto");
  assert.equal(root.dataset.colorScheme, "dark");
  assert.equal(w.localStorage.getItem("hoshiki.colorMode"), "auto");
  assert.equal(menu.hidden, true);
  assert.equal(w.document.activeElement, button);
  assert.equal(
    mutations.length,
    2,
    "choosing an option applies mode and scheme once",
  );
  mutations.length = 0;
  button.dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "ArrowDown",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(w.document.activeElement, option("light"));
  option("light").dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "ArrowDown",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(w.document.activeElement, option("dark"));
  option("dark").dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "End",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(w.document.activeElement, option("auto"));
  option("auto").dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "Home",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(w.document.activeElement, option("light"));
  option("light").dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(menu.hidden, true);
  assert.equal(w.document.activeElement, button);
  await settle();
  assert.equal(
    mutations.length,
    0,
    "navigating or dismissing the menu must not recolor",
  );
  button.click();
  w.document.querySelector("#outside").click();
  assert.equal(menu.hidden, true);
  button.click();
  option("dark").click();
  preference.matches = false;
  systemHandler();
  assert.equal(
    root.dataset.colorScheme,
    "dark",
    "manual dark must ignore light system preference",
  );
  button.click();
  option("light").click();
  assert.equal(root.dataset.colorScheme, "light");
  w.localStorage.setItem("hoshiki.colorMode", "dark");
  w.dispatchEvent(
    new w.StorageEvent("storage", {
      key: "hoshiki.colorMode",
      newValue: "dark",
    }),
  );
  assert.equal(root.dataset.colorMode, "dark");
  w.localStorage.clear();
  w.dispatchEvent(new w.StorageEvent("storage", { key: null, newValue: null }));
  assert.equal(root.dataset.colorMode, "auto");
  assert.equal(root.dataset.colorScheme, "light");
  preference.matches = true;
  systemHandler();
  assert.equal(root.dataset.colorScheme, "dark");
  button.click();
  option("auto").dispatchEvent(
    new w.KeyboardEvent("keydown", {
      key: "Tab",
      bubbles: true,
      cancelable: true,
    }),
  );
  assert.equal(menu.hidden, true);
  assert.equal(w.document.activeElement, button);
  observer.disconnect();
  w.close();

  const legacy = new JSDOM('<button type="button" data-color-mode></button>', {
    url: "https://blog.example",
    runScripts: "outside-only",
  });
  legacy.window.matchMedia = () => ({ matches: true, addEventListener() {} });
  legacy.window.eval(
    fs.readFileSync(
      path.join(__dirname, "../internal/web/assets/color-mode.js"),
      "utf8",
    ),
  );
  legacy.window.document.querySelector("button[data-color-mode]").click();
  assert.equal(
    legacy.window.document.documentElement.dataset.colorScheme,
    "dark",
  );
  assert.equal(
    legacy.window.document.querySelectorAll('[role="menuitemradio"]').length,
    3,
  );
  legacy.window.close();
  console.log(
    "PASS direct appearance menu opens without recoloring, supports keyboard dismissal, preserves preference, and synchronizes system/tabs",
  );
}

function fixtureReadingPolicy(overrides = {}) {
  return {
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
    allowed_links_sorts: ["name", "created", "category", "random"],
    allow_links_direction_override: true,
    allow_links_category_filter: true,
    gravatar_enabled: true,
    ...overrides,
  };
}

function templateFixture(name) {
  return require("node:fs")
    .readFileSync(
      require("node:path").join(
        __dirname,
        "../internal/web/templates/" + name + ".gohtml",
      ),
      "utf8",
    )
    .replace(/\{\{[^}]+\}\}/g, "");
}

async function testVisitorReadingPolicy() {
  const assert = require("node:assert/strict");
  let policy = fixtureReadingPolicy();
  const w = interactiveWindow(
    "<main>" +
      templateFixture("visitor-settings") +
      '<a id="external" href="https://other.example/article" rel="nofollow">Elsewhere</a></main>',
    "https://blog.example/settings",
  );
  let avatarRequests = 0;
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings") return okResponse(policy);
    if (url === "/api/v1/me")
      return okResponse({ authenticated: false, login_available: true });
    if (url === "/api/v1/links?page=1")
      return okResponse({ categories: ["Code", "Friends"], items: [] });
    if (url === "/api/v1/avatar-preferences") avatarRequests++;
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  const form = w.document.querySelector("#visitor-reading-settings");
  const control = (name) => form.elements.namedItem(name);
  control("open_external_new_tab").value = "true";
  control("open_external_new_tab").dispatchEvent(
    new w.Event("change", { bubbles: true }),
  );
  await settle();
  assert.equal(w.document.querySelector("#external").target, "_blank");
  assert.match(w.document.querySelector("#external").rel, /nofollow/);
  assert.match(w.document.querySelector("#external").rel, /noopener/);
  let saved = JSON.parse(w.localStorage.getItem("hoshiki.readingPreferences"));
  assert.equal(saved.open_external_new_tab, true);
  const cookie = w.document.cookie
    .split(";")
    .map((entry) => entry.trim())
    .find((entry) => entry.startsWith("hoshiki.preferences="));
  assert.equal(
    JSON.parse(decodeURIComponent(cookie.slice("hoshiki.preferences=".length)))
      .open_external_new_tab,
    true,
  );
  control("links_sort").value = "random";
  control("links_sort").dispatchEvent(new w.Event("change", { bubbles: true }));
  await settle();
  control("links_category").value = "Code";
  control("links_category").dispatchEvent(
    new w.Event("change", { bubbles: true }),
  );
  await settle();
  assert.equal(
    JSON.parse(w.localStorage.getItem("hoshiki.readingPreferences"))
      .links_category,
    "Code",
  );
  policy = fixtureReadingPolicy({
    allow_external_target_override: false,
    allowed_links_sorts: ["name"],
    allow_links_category_filter: false,
  });
  control("links_sort").value = "random";
  control("links_sort").dispatchEvent(new w.Event("change", { bubbles: true }));
  await settle();
  assert.equal(
    w.document.querySelector("#external").hasAttribute("target"),
    false,
  );
  saved = JSON.parse(
    w.localStorage.getItem("hoshiki.readingPreferences") || "{}",
  );
  assert.deepEqual(saved, {});
  assert.equal(control("open_external_new_tab").disabled, true);
  assert.equal(control("open_external_new_tab").closest("label").hidden, true);
  assert.equal(control("links_sort").closest("label").hidden, true);
  assert.equal(control("links_category").disabled, true);
  assert.equal(control("links_category").closest("label").hidden, true);
  assert.equal(control("comment_order").closest("label").hidden, false);
  assert.equal(control("links_direction").closest("label").hidden, false);
  assert.equal(form.hidden, false);
  assert.equal(
    [...control("links_sort").options].some(
      (entry) => entry.value === "random",
    ),
    false,
  );
  policy = fixtureReadingPolicy({
    allow_external_target_override: false,
    allowed_comment_orders: ["oldest"],
    allowed_links_sorts: ["name"],
    allow_links_direction_override: false,
    allow_links_category_filter: false,
  });
  w.document.querySelector("#visitor-settings-reset").click();
  await settle();
  for (const group of form.querySelectorAll("fieldset")) {
    assert.equal(group.hidden, true);
  }
  assert.equal(form.hidden, true);
  assert.equal(avatarRequests, 0);
  assert.ok(
    w.document.querySelector('#visitor-account-actions a[href^="/login"]'),
  );
  w.close();
  console.log(
    "PASS visitor preferences persist without login and revoked choices cannot remain active",
  );
}

async function testCommentOrderingAndRestriction() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><section class="comments" data-entry="entry"><div id="comment-list"></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">送出</button><p class="form-status"></p></form></section></main>',
  );
  w.localStorage.setItem(
    "hoshiki.readingPreferences",
    JSON.stringify({ comment_order: "newest" }),
  );
  const orders = [];
  let posts = 0;
  w.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me")
      return okResponse({
        authenticated: true,
        member_id: "blocked",
        csrf_token: "csrf",
        can_comment: false,
        restriction: {
          active: true,
          reason: "Repeated spam",
          until: "2030-01-01T00:00:00Z",
        },
      });
    if (url.includes("/comments?page=")) {
      orders.push(new URL(url, w.location.href).searchParams.get("order"));
      return okResponse({
        items: [
          {
            id: "one",
            body: "Existing comment",
            author_name: "Reader",
            status: "published",
            created_at: "2026-11-17T00:00:00Z",
          },
        ],
        total: 1,
      });
    }
    if (url === "/api/v1/notifications/preferences")
      return okResponse({ available: false });
    if (url === "/api/v1/entries/entry/comments" && options.method === "POST")
      posts++;
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  assert.equal(orders[0], "newest");
  const form = w.document.querySelector("#comment-form");
  assert.equal(form.querySelector('[type="submit"]').disabled, true);
  assert.match(
    w.document.querySelector(".comment-account-status").textContent,
    /Repeated spam/,
  );
  form.elements.namedItem("body").value = "keep my draft";
  form.elements
    .namedItem("body")
    .dispatchEvent(new w.Event("input", { bubbles: true }));
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.equal(posts, 0);
  assert.equal(form.elements.namedItem("body").value, "keep my draft");
  const order = w.document.querySelector(".comment-order select");
  const originalURL = new URL(w.location.href);
  const originalHistoryLength = w.history.length;
  const requestCount = orders.length;
  order.value = "oldest";
  order.dispatchEvent(new w.Event("change"));
  await settle();
  assert.equal(orders.length, requestCount, "sorting must not request comments again");
  assert.equal(w.location.pathname, originalURL.pathname, "sorting stays in the current document");
  assert.equal(w.history.length, originalHistoryLength, "sorting replaces the current history entry");
  assert.equal(new URL(w.location.href).searchParams.get("order"), "oldest");
  assert.equal(order.value, "oldest");
  assert.equal(w.document.querySelectorAll(".comment-avatar img").length, 0);
  w.close();
  console.log(
    "PASS comment sorting follows allowed preference and restricted accounts keep drafts without posting",
  );
}

async function testProfileGravatarConsent() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    "<main>" + definedTemplateFixture("common", "account") + "</main>",
    "https://blog.example/account",
  );
  const calls = [];
  const profileCalls = [];
  let canEnable = false;
  w.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me")
      return okResponse({
        authenticated: true,
        member_id: "reader",
        csrf_token: "csrf",
        display_name: "Reader",
        role_names: ["一般成員"],
        can_comment: true,
      });
    if (url === "/api/v1/notifications/preferences")
      return okResponse({
        available: true,
        email: "reader@example.test",
        verified: false,
        replies: false,
      });
    if (url === "/api/v1/avatar-preferences") {
      if (options.method === "GET")
        return okResponse({
          available: true,
          enabled: false,
          can_enable: canEnable,
          effective: false,
        });
      const enabled = JSON.parse(options.body).enabled;
      calls.push(enabled);
      return okResponse({
        available: true,
        enabled,
        can_enable: true,
        effective: enabled,
        avatar_url: enabled ? "/avatars/" + "a".repeat(64) : "",
      });
    }
    if (url === "/api/v1/profile-preferences") {
      if ((options.method || "GET") === "GET")
        return okResponse({
          show_posts: true,
          show_comments: false,
          comments_available: false,
          effective_show_posts: true,
          effective_show_comments: false,
        });
      const body = JSON.parse(options.body);
      profileCalls.push(body);
      return okResponse({
        show_posts: !!body.show_posts,
        show_comments: !!body.show_comments,
        comments_available: false,
        effective_show_posts: !!body.show_posts,
        effective_show_comments: false,
      });
    }
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  const form = w.document.querySelector(".avatar-settings form");
  assert.ok(form);
  assert.equal(form.querySelector('input[type="checkbox"]').disabled, true);
  canEnable = true;
  [...form.querySelectorAll("button")]
    .find((node) => node.textContent === "重新檢查信箱狀態")
    .click();
  await settle();
  assert.equal(form.querySelector('input[type="checkbox"]').disabled, false);
  assert.equal(form.querySelector('input[type="checkbox"]').checked, false);
  assert.equal(w.document.querySelectorAll(".avatar-preview img").length, 0);
  form.querySelector("input").checked = true;
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.equal(calls[0], true);
  assert.equal(w.document.querySelectorAll(".avatar-preview img").length, 1);
  assert.match(w.document.querySelector("[data-account-avatar-summary]").textContent, /Gravatar/);
  form.querySelector("input").checked = false;
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.equal(w.document.querySelectorAll(".avatar-preview img").length, 0);
  const visForm = w.document.querySelector(".profile-visibility-form");
  assert.ok(visForm);
  assert.equal(visForm.elements.namedItem("show_posts").checked, true);
  assert.equal(visForm.elements.namedItem("show_comments").checked, false);
  assert.equal(visForm.elements.namedItem("show_comments").disabled, true);
  visForm.elements.namedItem("show_posts").checked = false;
  visForm.dispatchEvent(new w.Event("submit", { cancelable: true, bubbles: true }));
  await settle();
  assert.deepEqual(profileCalls[0], { show_posts: false, show_comments: false });
  assert.match(w.document.querySelector("[data-account-visibility-summary]").textContent, /已隱藏你發佈的文章/);
  w.close();
  console.log(
    "PASS /account avatar preference toggles proxied Gravatar and updates live preview",
  );
}

function loadConsent(w) {
  const fs = require("node:fs");
  const path = require("node:path");
  w.eval(
    fs.readFileSync(
      path.join(__dirname, "../internal/web/assets/consent.js"),
      "utf8",
    ),
  );
}

function loadAppearance(w) {
  const fs = require("node:fs");
  const path = require("node:path");
  w.matchMedia = () => ({ matches: true, addEventListener() {} });
  w.eval(
    fs.readFileSync(
      path.join(__dirname, "../internal/web/assets/color-mode.js"),
      "utf8",
    ),
  );
}

async function testConsentDefaultsAndPreferences() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><a id="external" href="https://external.test/">External</a><button data-color-mode type="button">外觀</button></main>',
  );
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    throw new Error("unexpected " + url);
  };
  loadConsent(w);
  loadAppearance(w);
  loadFrontend(w);
  await settle();
  assert.equal(w.HoshikiConsent.state().preferences, true);
  assert.equal(w.HoshikiConsent.state().third_party_avatars, true);
  assert.equal(w.HoshikiConsent.state().decided, false);
  assert.ok(w.document.querySelector(".cookie-card"));
  w.document.querySelector("button[data-color-mode]").click();
  w.document.querySelector('[data-color-option="light"]').click();
  assert.equal(w.document.documentElement.dataset.colorScheme, "light");
  assert.equal(w.localStorage.getItem("hoshiki.colorMode"), "light");
  await w.eval('changeReadingPreference("open_external_new_tab", "true")');
  assert.equal(w.document.querySelector("#external").target, "_blank");
  assert.equal(
    JSON.parse(w.localStorage.getItem("hoshiki.readingPreferences"))
      .open_external_new_tab,
    true,
  );
  assert.ok(w.document.cookie.includes("hoshiki.preferences="));
  [...w.document.querySelectorAll(".cookie-card button")]
    .find((node) => node.textContent === "只用必要項目")
    .click();
  assert.equal(w.document.querySelector(".cookie-card"), null);
  assert.match(w.document.cookie, /hoshiki\.consent=/);
  assert.equal(w.HoshikiConsent.state().preferences, false);
  assert.equal(w.HoshikiConsent.state().third_party_avatars, false);
  assert.equal(w.localStorage.length, 0);
  assert.equal(w.document.cookie.includes("hoshiki.preferences="), false);
  assert.equal(w.document.documentElement.dataset.colorScheme, "light");
  w.HoshikiConsent.update({ preferences: true, third_party_avatars: true });
  assert.equal(w.localStorage.getItem("hoshiki.colorMode"), "light");
  assert.equal(
    JSON.parse(w.localStorage.getItem("hoshiki.readingPreferences"))
      .open_external_new_tab,
    true,
  );
  assert.ok(w.document.cookie.includes("hoshiki.preferences="));
  w.HoshikiConsent.update({ preferences: false });
  assert.equal(w.localStorage.length, 0);
  assert.equal(w.document.cookie.includes("hoshiki.preferences="), false);
  assert.equal(w.document.documentElement.dataset.colorScheme, "light");
  w.close();

  const legacy = interactiveWindow("<main></main>");
  legacy.localStorage.setItem("hoshiki.colorMode", "dark");
  loadConsent(legacy);
  assert.equal(legacy.HoshikiConsent.state().preferences, true);
  assert.equal(legacy.HoshikiConsent.state().third_party_avatars, true);
  assert.match(legacy.document.cookie, /^hoshiki\.consent=/);
  legacy.close();
  console.log(
    "PASS consent defaults to remember+avatars enabled and clears optional storage on withdrawal",
  );
}

async function testThirdPartyAvatarConsent() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><section class="comments" data-entry="entry"><div id="comment-list"></div></section></main>',
  );
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me") return okResponse({ authenticated: false });
    if (url.includes("/comments?page="))
      return okResponse({
        items: [
          {
            id: "comment",
            author_name: "Reader",
            body: "Hi",
            status: "published",
            created_at: "2026-11-17T00:00:00Z",
            avatar_url: "https://www.gravatar.com/avatar/example",
          },
        ],
        total: 1,
      });
    throw new Error("unexpected " + url);
  };
  loadConsent(w);
  loadFrontend(w);
  await settle();
  assert.equal(w.document.querySelectorAll("#comment-list img").length, 1);
  const image = w.document.querySelector("#comment-list img");
  assert.equal(image.hidden, false, "lazy avatar must retain its layout box while loading");
  assert.equal(image.classList.contains("is-loading"), true);
  image.dispatchEvent(new w.Event("load"));
  assert.equal(image.classList.contains("is-loading"), false);
  assert.equal(w.document.querySelector(".comment-avatar-initial").hidden, true);
  image.dispatchEvent(new w.Event("error"));
  assert.equal(w.document.querySelectorAll("#comment-list img").length, 0);
  assert.equal(w.document.querySelector(".comment-avatar-initial").hidden, false);
  w.HoshikiConsent.update({ third_party_avatars: false });
  await settle();
  assert.equal(w.document.querySelectorAll("#comment-list img").length, 0);
  w.HoshikiConsent.update({ third_party_avatars: true });
  await settle();
  assert.equal(w.document.querySelectorAll("#comment-list img").length, 1);
  w.close();
  console.log(
    "PASS avatars default enabled, fall back on error, and disappear when consent is withdrawn",
  );
}

async function testMarkdownToolsAndEmotes() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><textarea id="compose"></textarea><article class="friend-card">' +
      '<a href="https://friend.example"><img class="friend-preview" src="/preview.png"></a>' +
      '<div class="friend-heading"><img class="friend-avatar" src="/avatar.png"><h3>星記</h3></div></article></main>',
  );
  const imageID = "1234567890abcdef1234567890abcdef";
  const nextID = "234567890abcdef1234567890abcdef1";
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/emotes")
      return okResponse({
        page: 1,
        page_size: 1,
        total: 2,
        groups: [
          {
            id: "system",
            label: "表情",
            source: "unicode",
            items: [{ id: "smile", label: "開心", text: "😀" }],
          },
          {
            id: "site",
            label: "本站",
            source: "site",
            items: [
              {
                id: imageID,
                label: "Custom",
                text: ":emote_" + imageID + ":",
                url: "/media/" + imageID + "/emote.png",
              },
            ],
          },
        ],
      });
    if (url === "/api/v1/emotes?page=2")
      return okResponse({
        page: 2,
        page_size: 1,
        total: 2,
        groups: [
          {
            id: "system",
            items: [{ id: "smile", label: "開心", text: "😀" }],
          },
          {
            id: "site",
            items: [{ id: nextID, label: "Next", url: "/emotes/" + nextID }],
          },
        ],
      });
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  for (const image of w.document.querySelectorAll(
    ".friend-preview,.friend-avatar",
  ))
    image.dispatchEvent(new w.Event("error"));
  assert.equal(w.document.querySelector(".friend-card > a").hidden, true);
  assert.equal(
    w.document.querySelector(".friend-placeholder").textContent,
    "星",
  );
  // The editor-only Markdown buttons are exercised through admin-editor-smoke.
  // Keep public emoji insertion, pagination, friend-image fallback and input events here.
  const field = w.document.querySelector("#compose");
  let events = 0;
  field.addEventListener("input", () => events++);
  w.eval('attachEmojiButton(document.querySelector("#compose"), document.querySelector("main"))');
  const click = () => w.document.querySelector(".emoji-picker-trigger").click();
  field.value = "text ";
  field.setSelectionRange(5, 5);
  click("表情");
  await settle();
  let picker = w.document.querySelector(".emoji-picker");
  assert.equal(picker.open, true);
  assert.equal(picker.querySelector('.emoji-groups [aria-pressed="true"]').textContent, "全部");
  assert.equal(picker.querySelector('[aria-label="關閉表情選單"]').textContent, "×");
  assert.ok(picker.querySelector('[aria-label="Custom"] img'));
  assert.equal(picker.querySelector(".emoji-upload").hidden, true);
  picker.querySelector('[aria-label="開心"]').click();
  assert.equal(field.value, "text 😀");
  click("表情");
  await settle();
  picker = w.document.querySelector(".emoji-picker");
  [...picker.querySelectorAll(".emoji-groups button")]
    .find((node) => node.textContent === "本站")
    .click();
  const more = [...picker.querySelectorAll("button")].find(
    (node) => node.textContent === "載入更多表情",
  );
  assert.equal(more.hidden, false);
  more.click();
  await settle();
  assert.equal(more.hidden, true);
  assert.ok(picker.querySelector('[aria-label="Next"] img'));
  assert.ok(picker.querySelector('[aria-label="Custom"] img'));
  picker.querySelector('[aria-label="Custom"]').click();
  assert.equal(field.value, "text 😀:emote_" + imageID + ":");
  assert.equal(events, 2, "each public emoji insertion emits one input event");
  w.close();
  console.log(
    "PASS friend image fallbacks and public emote picker insert Unicode or controlled image tokens",
  );
}

async function testEmoteUploadTransport() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow(
    '<main><section id="editor" class="comments" data-entry="entry"><div id="comment-list"></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">送出</button><p class="form-status"></p></form></section></main>',
  );
  const id = "fedcba9876543210fedcba9876543210";
  let uploaded = false;
  let deleted = false;
  w.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me")
      return okResponse({
        authenticated: true,
        permissions: ["emotes.manage"],
        member_id: "reader",
        csrf_token: "csrf",
        can_comment: true,
      });
    if (url.includes("/comments?page="))
      return okResponse({ items: [], total: 0 });
    if (url === "/api/v1/notifications/preferences")
      return okResponse({ available: false });
    if (url === "/api/v1/emotes")
      return okResponse({
        groups: [
          {
            id: "user",
            label: "我的表情",
            source: "user",
            items:
              uploaded && !deleted
                ? [
                    {
                      id,
                      label: "Own emote",
                      url: "/emotes/" + id,
                      can_delete: true,
                    },
                  ]
                : [],
          },
        ],
      });
    if (url === "/api/v1/emotes/upload") {
      assert.equal(options.method, "POST");
      assert.equal(options.headers["X-CSRF-Token"], "csrf");
      assert.ok(options.headers["Idempotency-Key"]);
      assert.equal(options.body.get("label"), "Own emote");
      assert.equal(options.body.get("file").name, "own.png");
      uploaded = true;
      return okResponse({
        item: { id, label: "Own emote", url: "/media/" + id + "/emote.png" },
      });
    }
    if (url === "/api/v1/emotes/" + id) {
      assert.equal(options.method, "DELETE");
      assert.equal(options.headers["X-CSRF-Token"], "csrf");
      assert.ok(options.headers["Idempotency-Key"]);
      deleted = true;
      return okResponse({ ok: true });
    }
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  w.document.querySelector(".emoji-picker-trigger").click();
  await settle();
  const form = w.document.querySelector(".emoji-upload");
  assert.equal(form.hidden, false);
  form.reportValidity = () => true;
  form.querySelector('input:not([type="file"])').value = "Own emote";
  const fileInput = form.querySelector('[type="file"]');
  Object.defineProperty(fileInput, "files", {
    value: [new w.File(["test-image"], "own.png", { type: "image/png" })],
  });
  form.dispatchEvent(
    new w.Event("submit", { cancelable: true, bubbles: true }),
  );
  await settle();
  assert.equal(uploaded, true);
  assert.equal(
    w.document.querySelector('#comment-form [name="body"]').value,
    ":emote_" + id + ":",
  );
  assert.equal(w.document.querySelector(".emoji-picker").open, false);
  w.document.querySelector(".emoji-picker-trigger").click();
  await settle();
  w.document.querySelector('[aria-label="刪除表情「Own emote」"]').click();
  await settle();
  assert.equal(deleted, true);
  assert.equal(w.document.querySelector('[aria-label="Own emote"]'), null);
  w.close();
  console.log(
    "PASS authenticated emote upload uses the protected transport and inserts the returned controlled token",
  );
}

async function testSafeInlineEmotes() {
  const assert = require("node:assert/strict");
  const w = interactiveWindow('<main><p id="content"></p></main>');
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings")
      return okResponse(fixtureReadingPolicy());
    throw new Error("unexpected " + url);
  };
  loadFrontend(w);
  await settle();
  const id = "0123456789abcdef0123456789abcdef";
  w.safeParts = [
    { text: "Hello <script>" },
    { emote: { id, label: "Smile", url: "/media/" + id + "/emote.png" } },
    {
      emote: {
        id,
        label: "External",
        url: "https://third-party.invalid/tracker",
      },
    },
  ];
  w.eval(
    'appendCommentContent(document.querySelector("#content"), "original", window.safeParts)',
  );
  const content = w.document.querySelector("#content");
  assert.equal(content.querySelectorAll("img").length, 1);
  assert.equal(content.querySelectorAll("script").length, 0);
  assert.equal(content.querySelector("img").alt, "Smile");
  assert.match(content.textContent, /Hello <script>/);
  assert.match(content.textContent, /:emote_/);
  w.close();
  console.log(
    "PASS inline emote parts use safe text and same-origin images without HTML injection",
  );
}

async function testCommentLoginReturnAndSessionExpiry() {
  const assert = require("node:assert/strict");
  const commentHTML =
    '<main><section class="comments" data-entry="entry-1">' +
    '<div id="comment-list"></div>' +
    '<form id="comment-form"><input name="parent_id"><p id="reply-status"></p>' +
    '<textarea name="body"></textarea>' +
    '<div class="form-actions"><button type="submit">送出</button><a class="button secondary" data-login href="/login?return=%2Fposts%2Fexample">登入後留言</a></div>' +
    '<p class="comment-availability"></p><p class="form-status"></p></form></section></main>';
  const parentItem = {
    id: "c-parent",
    entry_id: "entry-1",
    parent_id: "",
    author_name: "SupportLead",
    body: "Please share your error code.",
    status: "published",
    created_at: "2026-12-01T00:00:00Z",
    can_withdraw: false,
    revision: 1,
  };

  // Phase 1: visitor selects a reply target -> [data-login] carries full return URL & visitor draft hands off to authenticated session.
  const vw = interactiveWindow(commentHTML, "https://blog.example/posts/example?comment_page=2&order=newest");
  vw.fetch = async (url) => {
    if (url === "/api/v1/reading-settings") return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me") return okResponse({ authenticated: false, login_available: true });
    if (url.includes("/comments?")) return okResponse({ items: [parentItem], total: 1 });
    throw new Error("unexpected visitor fetch " + url);
  };
  loadFrontend(vw);
  await settle();
  const replyBtn = [...vw.document.querySelectorAll("#comment-list button")].find((b) => b.textContent.trim() === "回覆");
  assert.ok(replyBtn, "reply button rendered for visitor");
  replyBtn.click();
  await settle();
  const loginLink = vw.document.querySelector('#comment-form [data-login]');
  assert.equal(loginLink.hidden, false);
  const loginReturn = new URL(loginLink.href, "https://blog.example").searchParams.get("return");
  assert.equal(loginReturn, "/posts/example?comment_page=2&order=newest#comment-c-parent");
  const vBody = vw.document.querySelector('#comment-form [name="body"]');
  vBody.value = "Error 401 on login";
  vBody.dispatchEvent(new vw.Event("input", { bubbles: true }));
  const savedVisitorDraft = vw.sessionStorage.getItem("hoshiki:https://blog.example:comment:visitor:entry-1");
  assert.ok(savedVisitorDraft, "visitor draft & reply context stored before login");
  vw.close();

  // Phase 2: returning authenticated picks up visitor draft + reply context, handles 401 expiry without data loss, and recovers on focus.
  let meAuthenticated = true;
  let postCount = 0;
  const aw = interactiveWindow(commentHTML, "https://blog.example/posts/example?comment_page=2&order=newest");
  aw.sessionStorage.setItem("hoshiki:https://blog.example:comment:visitor:entry-1", savedVisitorDraft);
  aw.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings") return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me") {
      return meAuthenticated
        ? okResponse({ authenticated: true, admin: false, member_id: "member-1", csrf_token: "csrf-fresh", login_available: true })
        : okResponse({ authenticated: false, login_available: true });
    }
    if (url.includes("/comments?")) return okResponse({ items: [parentItem], total: 1 });
    if (url === "/api/v1/entries/entry-1/comments" && options.method === "POST") {
      postCount++;
      if (postCount === 1) {
        return { ok: false, status: 401, json: async () => ({ message: "登入狀態已過期" }) };
      }
      return okResponse({ id: "c-new", status: "pending" });
    }
    throw new Error("unexpected auth fetch " + url);
  };
  loadFrontend(aw);
  await settle();
  const form = aw.document.querySelector("#comment-form");
  assert.equal(form.elements.namedItem("body").value, "Error 401 on login", "visitor draft preserved after login");
  assert.equal(form.elements.namedItem("parent_id").value, "c-parent", "reply target preserved after login");
  assert.match(aw.document.querySelector("#reply-status").textContent, /SupportLead/);

  meAuthenticated = false;
  form.dispatchEvent(new aw.Event("submit", { bubbles: true, cancelable: true }));
  await settle();
  const statusEl = form.querySelector(".form-status");
  assert.equal(statusEl.dataset.statusTone, "error");
  assert.match(statusEl.textContent, /登入狀態已過期/);
  const reLoginSameTab = form.querySelector("[data-login]");
  const reLoginNewTab = form.querySelector("[data-comment-relogin-tab]");
  assert.equal(reLoginSameTab.hidden, false);
  assert.equal(reLoginSameTab.textContent, "重新登入並繼續");
  assert.ok(reLoginNewTab && reLoginNewTab.textContent === "在新分頁登入");
  assert.equal(form.elements.namedItem("body").value, "Error 401 on login", "401 leaves draft intact");

  meAuthenticated = true;
  aw.dispatchEvent(new aw.Event("focus"));
  await settle();
  assert.equal(reLoginSameTab.hidden, true);
  assert.equal(form.querySelector("[data-comment-relogin-tab]"), null);
  assert.equal(statusEl.dataset.statusTone, "success");

  form.dispatchEvent(new aw.Event("submit", { bubbles: true, cancelable: true }));
  await settle();
  assert.equal(postCount, 2);
  assert.equal(form.elements.namedItem("body").value, "");
  assert.equal(aw.sessionStorage.getItem("hoshiki:https://blog.example:comment:visitor:entry-1"), null, "visitor draft cleaned after submit");
  aw.close();

  // Phase 3: re-authenticating as a different member on focus moves draft key cleanly and uses fresh CSRF token.
  let activeMember = "member-a";
  let activeCSRF = "csrf-a";
  let switchSubmitted = null;
  const sw = interactiveWindow(commentHTML, "https://blog.example/posts/example");
  sw.fetch = async (url, options = {}) => {
    if (url === "/api/v1/reading-settings") return okResponse(fixtureReadingPolicy());
    if (url === "/api/v1/me") {
      return activeMember
        ? okResponse({ authenticated: true, admin: false, member_id: activeMember, csrf_token: activeCSRF, login_available: true })
        : okResponse({ authenticated: false, login_available: true });
    }
    if (url.includes("/comments?")) return okResponse({ items: [], total: 0 });
    if (url === "/api/v1/entries/entry-1/comments" && options.method === "POST") {
      if (!activeMember) return { ok: false, status: 401, json: async () => ({ message: "登入狀態已過期" }) };
      switchSubmitted = { csrf: options.headers["X-CSRF-Token"], body: JSON.parse(options.body) };
      return okResponse({ id: "c-switched", status: "published" });
    }
    throw new Error("unexpected switch fetch " + url);
  };
  loadFrontend(sw);
  await settle();
  const sForm = sw.document.querySelector("#comment-form");
  sForm.elements.namedItem("body").value = "Draft across account switch";
  activeMember = "";
  sForm.dispatchEvent(new sw.Event("submit", { bubbles: true, cancelable: true }));
  await settle();
  assert.equal(sForm.querySelector(".form-status").dataset.statusTone, "error");
  activeMember = "member-b";
  activeCSRF = "csrf-b";
  sw.dispatchEvent(new sw.Event("focus"));
  await settle();
  assert.ok(sw.sessionStorage.getItem("hoshiki:https://blog.example:comment:member-b:entry-1"), "draft moved to newly signed-in member key");
  sForm.dispatchEvent(new sw.Event("submit", { bubbles: true, cancelable: true }));
  await settle();
  assert.equal(switchSubmitted?.csrf, "csrf-b");
  assert.equal(sw.sessionStorage.getItem("hoshiki:https://blog.example:comment:member-b:entry-1"), null);
  sw.close();
  console.log("PASS comment dynamic login return URL, visitor reply handoff, 401 recovery on focus and draft cleanup");
}

async function testVisitorReadingPolicyWithoutFriendsModule() {
  const assert = require("node:assert/strict");
  const htmlWithoutFriends = templateFixture("visitor-settings").replace(
    /<fieldset><legend>[^<]*<\/legend>[\s\S]*?links_sort[\s\S]*?<\/fieldset>/,
    "",
  );
  assert.doesNotMatch(htmlWithoutFriends, /links_sort|友人帳/);
  const w = interactiveWindow(
    "<main>" + htmlWithoutFriends + "</main>",
    "https://help.example/settings",
  );
  let linksFetched = 0;
  w.fetch = async (url) => {
    if (url === "/api/v1/reading-settings") return okResponse(fixtureReadingPolicy());
    if (url.startsWith("/api/v1/links")) {
      linksFetched++;
      return { ok: false, status: 404, json: async () => ({ error: { message: "not found" } }) };
    }
    if (url === "/api/v1/me") return okResponse({ authenticated: false, login_available: true });
    throw new Error("unexpected fetch " + url);
  };
  loadFrontend(w);
  await settle();
  assert.equal(linksFetched, 0, "must not request /api/v1/links when friends module controls are absent");
  assert.match(w.document.querySelector("#visitor-settings-status").textContent, /偏好會自動保存/);
  assert.equal(w.document.querySelector("#visitor-settings-reset").disabled, false);
  w.close();
  console.log("PASS visitor reading settings load cleanly without friends module or /api/v1/links requests");
}

async function testComposeAfterARefusedPublication() {
  const assert = require("node:assert/strict");
  const { JSDOM } = require("jsdom");
  const form = '<form id="compose-entry"><input name="title"><input name="slug"><textarea name="body"></textarea><input name="publish" type="checkbox"><button type="submit">保存文章</button></form><p id="compose-status"></p>';
  const writes = [];
  let revision = 0;
  const open = async (stored = {}) => {
    const dom = new JSDOM(`<main>${form}</main>`, { url: "https://blog.example/write", runScripts: "outside-only" });
    const w = dom.window;
    for (const [key, value] of Object.entries(stored)) w.sessionStorage.setItem(key, value);
    w.fetch = async (url, options = {}) => {
      if (url === "/api/v1/me") return okResponse({ authenticated: true, member_id: "m1", csrf_token: "c", display_name: "M", permissions: ["entries.create", "entries.publish"] });
      if (url === "/api/v1/reading-settings") return okResponse(fixtureReadingPolicy());
      if (!url.startsWith("/api/v1/entries")) throw new Error("unexpected fetch " + url);
      const body = JSON.parse(options.body);
      writes.push(`${options.method} ${url} ${body.body ?? ""}@${body.revision ?? ""}`);
      if (!url.endsWith("/publish")) return okResponse({ id: "e1", revision: ++revision, body: body.body });
      if (writes.some((write) => write.includes("fixed"))) return okResponse({ id: "e1", revision: ++revision });
      return { ok: false, status: 422, json: async () => ({ error: { code: "media_missing", message: "檔案不存在" } }) };
    };
    loadFrontend(w);
    await settle();
    return { w, field: (name) => w.document.querySelector("#compose-entry").elements.namedItem(name), submit: async () => {
      w.document.querySelector("#compose-entry").dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
    } };
  };
  let page = await open();
  page.field("title").value = "T"; page.field("body").value = "broken"; page.field("publish").checked = true;
  await page.submit();
  assert.equal(page.w.document.querySelector("#compose-status").textContent, "檔案不存在");
  assert.equal(page.field("body").disabled, false, "the refused text can be changed");
  const stored = { ...page.w.sessionStorage };
  page.w.close();
  page = await open(stored);
  assert.equal(page.field("body").value, "broken", "the text survives a reload");
  assert.equal(page.field("body").disabled, false, "and can still be changed");
  page.field("body").value = "fixed";
  await page.submit();
  assert.deepEqual(writes, ["POST /api/v1/entries broken@", "POST /api/v1/entries/e1/publish @1", "PUT /api/v1/entries/e1 fixed@1", "POST /api/v1/entries/e1/publish @2"]);
  assert.equal(page.w.document.querySelector("#compose-status").textContent, "文章已發佈。");
  assert.equal(page.field("body").value, "");
  page.w.close();
  console.log("PASS a refused publication leaves the article editable and saves to the same draft");
}

(async () => {
  await testComments();
  await testComposeAfterARefusedPublication();
  await testMutationRetry();
  await testCommentPaginationAndReply();
  await testCommentReplyDraftRetry();
  await testImageViewer();
  await testNotificationPreferencesAndLanding();
  await testColorModes();
  await testVisitorReadingPolicy();
  await testVisitorReadingPolicyWithoutFriendsModule();
  await testCommentOrderingAndRestriction();
  await testProfileGravatarConsent();
  await testConsentDefaultsAndPreferences();
  await testThirdPartyAvatarConsent();
  await testMarkdownToolsAndEmotes();
  await testEmoteUploadTransport();
  await testSafeInlineEmotes();
  await testCommentLoginReturnAndSessionExpiry();
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
