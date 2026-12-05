const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { JSDOM } = require("jsdom");
const { boot, run, settle } = require("./admin-harness.cjs");

const repo = path.join(__dirname, "..");
const consentJS = fs.readFileSync(path.join(repo, "internal/web/assets/consent.js"), "utf8");
const noticesJS = fs.readFileSync(path.join(repo, "internal/web/assets/notices.js"), "utf8");

function buildPublicDOM(html, { localStorageSeed, sessionStorageSeed } = {}) {
  const dom = new JSDOM(`<!doctype html><html><head></head><body>${html}</body></html>`, {
    url: "https://blog.example/",
    runScripts: "outside-only",
  });
  if (localStorageSeed) {
    for (const [k, v] of Object.entries(localStorageSeed)) dom.window.localStorage.setItem(k, v);
  }
  if (sessionStorageSeed) {
    for (const [k, v] of Object.entries(sessionStorageSeed)) dom.window.sessionStorage.setItem(k, v);
  }
  // Polyfill native <dialog> showModal / close for JSDOM.
  for (const dialog of dom.window.document.querySelectorAll("dialog")) {
    dialog.showModal = function showModal() {
      this.setAttribute("open", "");
      this.open = true;
    };
    dialog.close = function close() {
      if (!this.open) return;
      this.removeAttribute("open");
      this.open = false;
      this.dispatchEvent(new dom.window.Event("close"));
    };
  }
  const ctx = dom.getInternalVMContext();
  vm.runInContext(consentJS, ctx, { filename: "consent.js" });
  vm.runInContext(noticesJS, ctx, { filename: "notices.js" });
  dom.window.document.dispatchEvent(new dom.window.Event("DOMContentLoaded"));
  return dom;
}

run({
  "public notices: dismiss banner/hero persists and ack_version bump resurfaces": async () => {
    const markup = (ack) => `
      <section class="site-notices-banner" data-notices-region="banner">
        <div class="site-notice-banner" data-site-notice data-notice-id="n-banner" data-notice-ack="${ack}" data-notice-kind="banner" data-tone="accent">
          <div class="site-notice__body"><p>詳見 <a href="https://status.example.test">狀態頁</a></p></div>
          <button type="button" data-notice-dismiss>關閉</button>
        </div>
      </section>
      <section class="site-notices-hero" data-notices-region="hero">
        <article class="site-notice-hero" data-site-notice data-notice-id="n-hero" data-notice-ack="1" data-notice-kind="hero" data-tone="info">
          <div class="site-notice__body"><p><a href="/privacy">隱私說明</a></p></div>
          <button type="button" data-notice-dismiss>關閉</button>
        </article>
      </section>`;

    const dom1 = buildPublicDOM(markup(1));
    try {
      const banner = dom1.window.document.querySelector('[data-notice-id="n-banner"]');
      assert.equal(banner.hidden, false);
      assert.equal(banner.querySelector('a[href="https://status.example.test"]').textContent, "狀態頁");
      banner.querySelector("[data-notice-dismiss]").click();
      assert.equal(banner.hidden, true);
      assert.equal(dom1.window.document.querySelector('[data-notices-region="banner"]').hidden, true);
      const saved = dom1.window.localStorage.getItem("hoshiki.notices.ack");
      assert.deepEqual(JSON.parse(saved), { "n-banner": 1 });

      // Reload with same ack_version keeps banner hidden and hero visible.
      const dom2 = buildPublicDOM(markup(1), { localStorageSeed: { "hoshiki.notices.ack": saved } });
      try {
        assert.equal(dom2.window.document.querySelector('[data-notice-id="n-banner"]').hidden, true);
        assert.equal(dom2.window.document.querySelector('[data-notices-region="banner"]').hidden, true);
        assert.equal(dom2.window.document.querySelector('[data-notice-id="n-hero"]').hidden, false);
      } finally {
        dom2.window.close();
      }

      // Reload with bumped ack_version resurfaces the banner.
      const dom3 = buildPublicDOM(markup(2), { localStorageSeed: { "hoshiki.notices.ack": saved } });
      try {
        assert.equal(dom3.window.document.querySelector('[data-notice-id="n-banner"]').hidden, false);
        assert.equal(dom3.window.document.querySelector('[data-notices-region="banner"]').hidden, false);
      } finally {
        dom3.window.close();
      }

      // Opting out of preference storage clears localStorage acks.
      dom1.window.HoshikiConsent.update({ preferences: false });
      assert.equal(dom1.window.localStorage.getItem("hoshiki.notices.ack"), null);
    } finally {
      dom1.window.close();
    }
  },

  "public notices: fullscreen confirmation blocks Escape, chains queue, and persists confirm": async () => {
    const markup = `
      <dialog class="site-notice-modal" data-site-notice data-notice-id="fs-1" data-notice-ack="1" data-notice-kind="fullscreen" data-notice-dismissible="false" data-tone="warning">
        <div class="site-notice__body"><p>請先閱讀<a href="/privacy">隱私說明</a></p></div>
        <button type="button" data-notice-confirm>我已知悉</button>
      </dialog>
      <dialog class="site-notice-modal" data-site-notice data-notice-id="fs-2" data-notice-ack="1" data-notice-kind="fullscreen" data-notice-dismissible="true" data-tone="info">
        <div class="site-notice__body"><p>第二則確認</p></div>
        <button type="button" data-notice-confirm>確認</button>
      </dialog>`;

    const dom = buildPublicDOM(markup);
    try {
      const fs1 = dom.window.document.querySelector('[data-notice-id="fs-1"]');
      const fs2 = dom.window.document.querySelector('[data-notice-id="fs-2"]');
      assert.equal(fs1.open, true, "first fullscreen dialog opens automatically");
      assert.equal(fs2.open, false, "second dialog waits for first");

      // Non-dismissible fullscreen blocks cancel (Escape), keydown Escape, and forced UA close.
      const cancelEvent = new dom.window.Event("cancel", { cancelable: true });
      fs1.dispatchEvent(cancelEvent);
      assert.equal(cancelEvent.defaultPrevented, true);
      assert.equal(fs1.open, true, "Escape cancel must not close non-dismissible confirmation");

      const escEvent = new dom.window.KeyboardEvent("keydown", { key: "Escape", cancelable: true, bubbles: true });
      fs1.dispatchEvent(escEvent);
      assert.equal(escEvent.defaultPrevented, true);
      assert.equal(fs1.open, true, "Escape keydown must not close non-dismissible confirmation");

      fs1.close();
      assert.equal(fs1.open, true, "Forced UA close (e.g. double Escape) must re-open non-dismissible confirmation");

      // Confirming fs1 closes it and opens fs2.
      fs1.querySelector("[data-notice-confirm]").click();
      assert.equal(fs1.open, false);
      assert.equal(fs2.open, true, "second fullscreen dialog opens after first is confirmed");

      // Confirming fs2 closes it and persists both acks.
      fs2.querySelector("[data-notice-confirm]").click();
      assert.equal(fs2.open, false);
      const saved = dom.window.localStorage.getItem("hoshiki.notices.ack");
      assert.deepEqual(JSON.parse(saved), { "fs-1": 1, "fs-2": 1 });

      // Reload keeps both closed.
      const domReload = buildPublicDOM(markup, { localStorageSeed: { "hoshiki.notices.ack": saved } });
      try {
        assert.equal(domReload.window.document.querySelector('[data-notice-id="fs-1"]').open, false);
        assert.equal(domReload.window.document.querySelector('[data-notice-id="fs-2"]').open, false);
      } finally {
        domReload.window.close();
      }
    } finally {
      dom.window.close();
    }
  },

  "admin notices view: loads list, renders live link preview, creates and reprompts": async () => {
    let created = null;
    let updatedPayload = null;
    let listItems = [];
    const h = await boot({
      classic: true,
      hash: "#/notices/list",
      routes(api, w) {
        w.TextEncoder = TextEncoder;
        api.on("GET", "/api/v1/modules/notices/operations/list", () => ({
          api_version: 1,
          result: { items: listItems, total: listItems.length, page: 1, page_size: 20 },
        }));
        api.on("GET", "/api/v1/modules/notices/operations/preview", () => ({
          api_version: 1,
          result: {
            title: "站點通知",
            html: '<p>詳見<a href="https://status.example.test" rel="nofollow">https://status.example.test</a>與<a href="/privacy">隱私說明</a></p>',
            kind: "banner",
            tone: "accent",
            action_label: "查看",
            action_url: "/privacy",
            dismissible: true,
          },
        }));
        api.on("POST", "/api/v1/modules/notices/operations/create", ({ body, headers }) => {
          assert.ok(headers["idempotency-key"] || headers["Idempotency-Key"], "create sends idempotency key");
          created = {
            id: "notice-created-1",
            ...body.input,
            ack_version: 1,
            revision: 1,
            created_at: "2026-12-04T00:00:00Z",
            updated_at: "2026-12-04T00:00:00Z",
          };
          listItems = [created];
          return { api_version: 1, result: created };
        });
        api.on("GET", "/api/v1/modules/notices/operations/get", () => ({
          api_version: 1,
          result: created,
        }));
        api.on("POST", "/api/v1/modules/notices/operations/update", ({ body }) => {
          updatedPayload = body.input;
          created = { ...created, ...body.input.input, revision: 2, ack_version: body.input.reprompt ? 2 : 1 };
          listItems = [created];
          return { api_version: 1, result: created };
        });
      },
    });
    try {
      await settle();
      assert.equal(h.$("[data-notices-empty]").hidden, false);

      h.click("#admin-notice-new");
      await settle();
      const form = h.$("#admin-notice-form");
      form.elements.namedItem("title").value = "站點通知";
      form.elements.namedItem("body").value = "詳見https://status.example.test與[隱私說明](/privacy)";
      form.elements.namedItem("tone").value = "accent";
      form.elements.namedItem("action_label").value = "查看";
      form.elements.namedItem("action_url").value = "/privacy";
      h.click("#admin-notice-preview-btn");
      await settle();

      const previewLinks = [...h.$("[data-notice-preview]").querySelectorAll("a[href]")].map((a) => a.getAttribute("href"));
      assert.ok(previewLinks.includes("https://status.example.test"), "preview renders bare URL link");
      assert.ok(previewLinks.includes("/privacy"), "preview renders relative link");

      form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.ok(created, "notice created via module API");
      assert.match(h.text("#admin-notices-list"), /站點通知/);

      // Edit with reprompt checked.
      h.$('#admin-notices-list tr[data-notice-id="notice-created-1"] button').click();
      await settle();
      form.elements.namedItem("reprompt").checked = true;
      form.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.equal(updatedPayload.reprompt, true);
      assert.equal(created.ack_version, 2);
      h.assertNoErrors();
    } finally {
      h.close();
    }
  },
});
