"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { JSDOM } = require("jsdom");
const { boot, settle, run } = require("./admin-harness.cjs");

const repo = path.join(__dirname, "..");
const publicJS = fs.readFileSync(path.join(repo, "internal/web/assets/link-apply.js"), "utf8");

function buildPublicDOM(markup, fetchImpl) {
  const dom = new JSDOM(`<!doctype html><html><body>${markup}</body></html>`, {
    url: "https://blog.hoshiki.moe/links",
    runScripts: "outside-only",
  });
  const w = dom.window;
  for (const dialog of w.document.querySelectorAll("dialog")) {
    dialog.open = false;
    dialog.showModal = function () {
      this.open = true;
      this.setAttribute("open", "");
    };
    dialog.close = function () {
      this.open = false;
      this.removeAttribute("open");
      this.dispatchEvent(new w.Event("close"));
    };
  }
  w.fetch = fetchImpl;
  const ctx = dom.getInternalVMContext();
  vm.runInContext(publicJS, ctx, { filename: "link-apply.js" });
  return dom;
}

run({
  "public link-apply modal: opens top-layer card, submits form, displays verification success": async () => {
    let submitted = null;
    const dom = buildPublicDOM(
      `
      <a href="/links/apply" data-link-apply-open>自助申請友鏈</a>
      <dialog id="link-apply-dialog" data-link-apply-dialog>
        <button type="button" data-link-apply-close>×</button>
        <div data-link-apply-root>
          <form data-link-apply-form>
            <input name="name" value="">
            <input name="url" value="">
            <input name="verify_url" value="">
            <textarea name="description"></textarea>
            <input name="avatar_url" value="">
            <input name="rss_url" value="">
            <input name="contact_email" value="">
            <textarea name="note"></textarea>
            <input name="website" value="">
            <button type="submit" data-link-apply-submit>驗證回鏈並送出申請</button>
            <div data-link-apply-result hidden></div>
          </form>
        </div>
      </dialog>
      `,
      async (url, opts) => {
        submitted = { url, method: opts.method, body: JSON.parse(opts.body) };
        return {
          ok: true,
          status: 201,
          async json() {
            return {
              ok: true,
              status: "auto_approved",
              auto_approved: true,
              message: "回鏈驗證成功！你的友鏈已自動通過並加入友人帳。",
              check: { matched_url: "https://blog.hoshiki.moe/", latency_ms: 142 },
            };
          },
        };
      }
    );
    try {
      const doc = dom.window.document;
      const dialog = doc.querySelector("#link-apply-dialog");
      assert.equal(dialog.open, false);

      doc.querySelector("[data-link-apply-open]").click();
      assert.equal(dialog.open, true);

      const form = doc.querySelector("[data-link-apply-form]");
      form.elements.namedItem("name").value = "星海札記";
      form.elements.namedItem("url").value = "https://star.example.org";
      form.elements.namedItem("verify_url").value = "https://star.example.org/links";
      form.elements.namedItem("description").value = "記錄星空與程式碼";
      form.dispatchEvent(new dom.window.Event("submit", { bubbles: true, cancelable: true }));
      await settle();

      assert.equal(submitted.url, "/api/v1/link-apply");
      assert.equal(submitted.method, "POST");
      assert.equal(submitted.body.name, "星海札記");
      assert.equal(submitted.body.verify_url, "https://star.example.org/links");

      const result = doc.querySelector("[data-link-apply-result]");
      assert.equal(result.hidden, false);
      assert.match(result.textContent, /自動通過/);
      assert.match(result.textContent, /https:\/\/blog\.hoshiki\.moe\//);
    } finally {
      dom.window.close();
    }
  },

  "admin linkapply views: applications management and settings/proxy test": async () => {
    let savedSettings = null;
    let approved = false;
    let testedURL = "";
    const sampleApp = {
      id: "app-1",
      name: "Alice Blog",
      url: "https://alice.example.org",
      verify_url: "https://alice.example.org/links",
      domain: "alice.example.org",
      description: "Alice notes",
      status: "pending",
      check_count: 1,
      revision: 1,
      created_at: "2026-12-08T12:00:00Z",
      last_check: {
        verified: true,
        http_status: 200,
        final_url: "https://alice.example.org/links",
        matched_url: "https://blog.hoshiki.moe/",
        via_proxy: true,
        latency_ms: 210,
        checked_at: "2026-12-08T12:00:00Z",
      },
    };
    const h = await boot({
      classic: true,
      hash: "#/linkapply/applications",
      routes(api, w) {
        w.TextEncoder = TextEncoder;
        api.on("GET", "/api/v1/admin/link-apply/applications", () => ({
          items: [sampleApp],
          total: 1,
          page: 1,
          page_size: 20,
          counts: { all: 1, auto_approved: 0, approved: approved ? 1 : 0, pending: approved ? 0 : 1, failed: 0, rejected: 0, revoked: 0 },
        }));
        api.on("POST", "/api/v1/admin/link-apply/applications/app-1/approve", () => {
          approved = true;
          sampleApp.status = "approved";
          sampleApp.friend_id = "friend-99";
          sampleApp.revision = 2;
          return { application: sampleApp };
        });
        api.on("GET", "/api/v1/admin/link-apply-settings", () => ({
          enabled: true,
          auto_approve: true,
          record_failed_attempts: true,
          required_targets: ["https://blog.hoshiki.moe", "https://hoshiki.moe"],
          match_mode: "host",
          same_domain_mode: "registrable",
          default_category: "friend",
          default_visible: true,
          default_sort_order: 100,
          append_from_param: true,
          proxy_url: "http://127.0.0.1:17890",
          timeout_seconds: 15,
          max_redirects: 5,
          cooldown_minutes: 10,
          revision: 1,
        }));
        api.on("PUT", "/api/v1/admin/link-apply-settings", ({ body }) => {
          savedSettings = body;
          return { ...body, revision: 2 };
        });
        api.on("POST", "/api/v1/admin/link-apply-settings/test-fetch", ({ body }) => {
          testedURL = body.url;
          return {
            verified: true,
            http_status: 200,
            final_url: body.url,
            matched_url: "https://blog.hoshiki.moe/",
            via_proxy: true,
            latency_ms: 120,
            checked_at: "2026-12-08T12:05:00Z",
          };
        });
      },
    });
    try {
      await settle();
      assert.match(h.text("#admin-linkapply-list"), /Alice Blog/);
      h.$("#admin-linkapply-list button").click();
      await settle();
      assert.match(h.text("#la-report-summary"), /回鏈檢測通過/);

      h.click("#admin-linkapply-approve");
      await settle();
      assert.equal(approved, true);

      // Navigate to settings view
      h.w.location.hash = "#/linkapply/settings";
      await settle(10);
      const settingsForm = h.$("#admin-linkapply-settings-form");
      assert.equal(settingsForm.elements.namedItem("proxy_url").value, "http://127.0.0.1:17890");
      settingsForm.elements.namedItem("proxy_fallback_direct").checked = true;
      settingsForm.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.ok(savedSettings, "settings saved");
      assert.equal(savedSettings.proxy_fallback_direct, true);

      const testForm = h.$("#admin-linkapply-test-form");
      h.$("#admin-linkapply-test-url").value = "https://alice.example.org/links";
      testForm.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.equal(testedURL, "https://alice.example.org/links");
      assert.match(h.text("#admin-linkapply-test-result"), /抓取並驗證成功/);
      h.assertNoErrors();
    } finally {
      h.close();
    }
  },
});
