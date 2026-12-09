"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { JSDOM } = require("jsdom");
const { boot, settle, run } = require("./admin-harness.cjs");

const repo = path.join(__dirname, "..");
const publicJS = fs.readFileSync(path.join(repo, "internal/web/assets/circle.js"), "utf8");

run({
  "public circle.js: auto-opens #hoshiki-bot and copies Bot snippet without external fetch": async () => {
    let copied = "";
    let submitted = false;
    const dom = new JSDOM(
      `<!doctype html><html><body>
        <section data-circle-root data-label-copy="複製" data-label-copied="已複製">
          <form data-circle-filter-form>
            <select name="friend" data-circle-friend-select>
              <option value="">全部友站</option>
              <option value="f1">Friend One</option>
            </select>
          </form>
          <details id="hoshiki-bot">
            <summary>Hoshiki Bot</summary>
            <button type="button" data-circle-copy="User-agent: HoshikiBot&#10;Disallow: /">複製</button>
          </details>
        </section>
      </body></html>`,
      { url: "https://blog.hoshiki.moe/circle#hoshiki-bot", runScripts: "outside-only" }
    );
    try {
      const w = dom.window;
      w.fetch = () => {
        throw new Error("public circle page must never invoke browser fetch");
      };
      Object.defineProperty(w.navigator, "clipboard", {
        value: {
          async writeText(text) {
            copied = text;
          },
        },
        configurable: true,
      });
      const form = w.document.querySelector("[data-circle-filter-form]");
      form.requestSubmit = () => {
        submitted = true;
      };
      vm.runInContext(publicJS, dom.getInternalVMContext(), { filename: "circle.js" });

      assert.equal(w.document.getElementById("hoshiki-bot").open, true);

      const copyBtn = w.document.querySelector("[data-circle-copy]");
      copyBtn.click();
      await settle();
      assert.match(copied, /User-agent: HoshikiBot/);
      assert.equal(copyBtn.textContent, "已複製");

      const sel = w.document.querySelector("[data-circle-friend-select]");
      sel.value = "f1";
      sel.dispatchEvent(new w.Event("change", { bubbles: true }));
      assert.equal(submitted, true);
    } finally {
      dom.window.close();
    }
  },

  "admin circle views: sources management, items moderation, settings and test-source": async () => {
    let savedSource = null;
    let syncedOne = false;
    let syncedAll = false;
    let hiddenToggled = false;
    let savedSettings = null;
    let testedURL = "";

    const sampleSource = {
      friend_id: "f-1",
      friend_name: "Alice Blog",
      friend_url: "https://alice.example.org",
      friend_category: "friend",
      policy_mode: "",
      state: "explicit_rss",
      state_reason: "明確指定 RSS 來源",
      discovery_method: "explicit_friend",
      effective_rss_url: "https://alice.example.org/feed.xml",
      robots_status: "allowed",
      last_http_status: 200,
      via_proxy: true,
      latency_ms: 150,
      item_count: 2,
      last_fetched_at: "2026-12-10T01:00:00Z",
      last_success_at: "2026-12-10T01:00:00Z",
    };

    const sampleItem = {
      id: "item-1",
      friend_id: "f-1",
      friend_name: "Alice Blog",
      friend_url: "https://alice.example.org",
      title: "Hello Circle Feed",
      url: "https://alice.example.org/posts/hello",
      summary: "Plain text summary",
      published_at: "2026-12-10T00:30:00Z",
      hidden: false,
      revision: 1,
    };

    const h = await boot({
      classic: true,
      hash: "#/circle/sources",
      routes(api, w) {
        w.TextEncoder = TextEncoder;
        api.on("GET", "/api/v1/admin/circle/sources", () => ({
          items: [sampleSource],
          total: 1,
          page: 1,
          page_size: 20,
          total_items: 2,
          counts: { all: 1, fetchable: 0, auto_guess: 0, disabled: 0, explicit_rss: 1 },
        }));
        api.on("PUT", "/api/v1/admin/circle/sources/f-1", ({ body }) => {
          savedSource = body;
          return { ...sampleSource, ...body, state: body.policy_mode || sampleSource.state };
        });
        api.on("POST", "/api/v1/admin/circle/sources/f-1/sync", () => {
          syncedOne = true;
          return { ok: true, source: sampleSource, items_count: 2 };
        });
        api.on("POST", "/api/v1/admin/circle/sync", () => {
          syncedAll = true;
          return { running: false, total_sources: 1, done_sources: 1, succeeded: 1, disabled: 0, failed: 0, items_total: 2, finished_at: "2026-12-10T01:05:00Z" };
        });
        api.on("GET", "/api/v1/admin/circle/status", () => ({
          running: false,
          total_sources: 1,
          done_sources: 1,
          succeeded: 1,
          disabled: 0,
          failed: 0,
          items_total: 2,
          finished_at: "2026-12-10T01:05:00Z",
        }));
        api.on("GET", "/api/v1/admin/circle/items", () => ({
          items: [sampleItem],
          total: 1,
          page: 1,
          page_size: 20,
          friends: [{ id: "f-1", name: "Alice Blog", item_count: 1 }],
        }));
        api.on("PUT", "/api/v1/admin/circle/items/item-1", ({ body }) => {
          hiddenToggled = body.hidden === true;
          sampleItem.hidden = body.hidden;
          sampleItem.revision = 2;
          return sampleItem;
        });
        api.on("GET", "/api/v1/admin/circle-settings", () => ({
          enabled: true,
          scheduler_enabled: true,
          respect_robots: true,
          allow_auto_guess: true,
          show_bot_protocol: true,
          bot_name: "HoshikiBot",
          sync_interval_minutes: 120,
          max_items_per_friend: 5,
          max_total_items: 300,
          max_item_age_days: 180,
          concurrency: 4,
          excluded_categories: ["tobec"],
          page_title: "朋友圈",
          page_subtitle: "匯聚友人帳最新動態",
          proxy_url: "http://127.0.0.1:17890",
          proxy_fallback_direct: false,
          timeout_seconds: 15,
          max_redirects: 5,
          user_agent: "",
          revision: 1,
        }));
        api.on("PUT", "/api/v1/admin/circle-settings", ({ body }) => {
          savedSettings = body;
          return { ...body, revision: 2 };
        });
        api.on("POST", "/api/v1/admin/circle-settings/test-source", ({ body }) => {
          testedURL = body.url;
          return {
            source: { ...sampleSource, friend_url: body.url },
            items: [sampleItem],
          };
        });
      },
    });

    try {
      await settle();
      assert.match(h.text("#admin-circle-sources-list"), /Alice Blog/);

      // Trigger full sync
      h.click("#admin-circle-sync-all");
      await settle();
      assert.equal(syncedAll, true);

      // Open source modal, sync once & save policy
      h.$("#admin-circle-sources-list button").click();
      await settle();
      h.click("#admin-circle-source-sync-one");
      await settle();
      assert.equal(syncedOne, true);

      const srcForm = h.$("#admin-circle-source-form");
      srcForm.elements.namedItem("policy_mode").value = "explicit_rss";
      srcForm.elements.namedItem("override_rss_url").value = "https://alice.example.org/atom.xml";
      srcForm.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.ok(savedSource);
      assert.equal(savedSource.override_rss_url, "https://alice.example.org/atom.xml");

      // Close modal before leaving
      h.$("[data-ci-dialog-close]").click();

      // Switch to items view & toggle hide
      h.w.location.hash = "#/circle/items";
      await settle(10);
      assert.match(h.text("#admin-circle-items-list"), /Hello Circle Feed/);
      h.$("#admin-circle-items-list button").click();
      await settle();
      assert.equal(hiddenToggled, true);

      // Switch to settings view, save & test-source
      h.w.location.hash = "#/circle/settings";
      await settle(10);
      const settingsForm = h.$("#admin-circle-settings-form");
      assert.equal(settingsForm.elements.namedItem("proxy_url").value, "http://127.0.0.1:17890");
      settingsForm.elements.namedItem("scheduler_enabled").checked = false;
      settingsForm.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.ok(savedSettings);
      assert.equal(savedSettings.scheduler_enabled, false);

      const testForm = h.$("#admin-circle-test-form");
      h.$("#admin-circle-test-url").value = "https://alice.example.org";
      testForm.dispatchEvent(new h.w.Event("submit", { bubbles: true, cancelable: true }));
      await settle();
      assert.equal(testedURL, "https://alice.example.org");
      assert.match(h.text("#admin-circle-test-result"), /Hello Circle Feed/);
      h.assertNoErrors();
    } finally {
      h.close();
    }
  },
});
