const assert = require("node:assert/strict");
const { boot, run, settle, failure } = require("./admin-harness.cjs");

run({
  "module catalog renders declared collections and retries safely": async () => {
    let fail = true;
    const h = await boot({ hash: "#/settings/modules", classic: true, routes(api) {
      api.on("GET", "/api/v1/admin/modules", () => fail ? failure(503, "暫時無法載入") : ({ items: [{ id: "friends", name: "友情鏈接<script>", version: "1.1.0", data: { version: 1, collections: [{ name: "links" }] }, operations: [{ title: "新增友鏈", kind: "command", access: { admin: true } }, { title: "公開數量", kind: "query", access: { public: true } }], events: { admin: true } }] }));
    } });
    try {
      await settle();
      assert.equal(h.$("#module-retry").hidden, false);
      fail = false;
      h.click("#module-retry");
      await settle();
      assert.equal(h.$("#module-list script"), null);
      assert.match(h.text("#module-list"), /友情鏈接<script>/);
      assert.match(h.text("#module-list"), /links/);
      assert.match(h.text("#module-list"), /操作：新增友鏈（需後臺權限）/);
      assert.match(h.text("#module-list"), /查詢：公開數量（公開）/);
      assert.match(h.text("#module-list"), /事件紀錄/);
      assert.match(h.text("#module-status"), /保留/);
      h.assertNoErrors();
    } finally { h.close(); }
  },
});
