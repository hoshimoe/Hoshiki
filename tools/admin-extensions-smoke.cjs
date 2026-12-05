const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { JSDOM } = require("jsdom");
const { boot, settle, IDENTITIES } = require("./admin-harness.cjs");

(async () => {
  const dom = new JSDOM(`<section data-admin-module="notes"><div data-admin-view="notes/list"></div></section><section data-admin-module="other"><div data-admin-view="other/list"></div></section>`, { runScripts: "outside-only", url: "https://blog.example/admin" });
  try {
    const w = dom.window;
    w.TextEncoder = TextEncoder;
    const calls = [], registrations = [];
    w.HoshikiAdmin = { registerView: (...args) => registrations.push(args), el() {}, button() {}, setStatus() {}, toast() {}, can() {}, canAny() {}, setDirty() {}, hasUnsaved() {}, renderPager() {}, emptyState() {}, formatDate() {}, formatDateTime() {} };
    w.api = async (url, options) => { calls.push({ url, options }); return { api_version: 1, result: { saved: true }, items: [], next: 7 }; };
    w.eval(fs.readFileSync(path.join(__dirname, "../internal/web/assets/admin-module-api.js"), "utf8"));
    const client = w.HoshikiModules.forModule("notes");
    assert.equal(w.HoshikiModules.version, 1);
    assert.ok(Object.isFrozen(client) && Object.isFrozen(w.HoshikiModules.ui));
    const input = { value: "星記與友鏈" };
    assert.equal((await client.query("find", input)).saved, true);
    assert.deepEqual(JSON.parse(new URL(calls.at(-1).url, w.location.href).searchParams.get("input")), input);
    await client.command("save", input, { key: "same-retry-key" });
    await client.command("save", input, { key: "same-retry-key" });
    assert.equal(calls.at(-1).options.key, calls.at(-2).options.key);
    assert.equal(calls.at(-1).options.method, "POST");
    assert.deepEqual(JSON.parse(JSON.stringify(calls.at(-1).options.body)), { input });
    await assert.rejects(client.command("save", input), /idempotency key/);
    await assert.rejects(client.query("find", { huge: "星".repeat(3000) }), /too large/);
    assert.throws(() => w.HoshikiModules.forModule("../other"), /identifier/);
    assert.throws(() => client.events(-1), /cursor/);
    assert.throws(() => client.events(Number.MAX_SAFE_INTEGER + 1), /cursor/);
    await client.events(7, 20);
    assert.equal(calls.at(-1).url, "/api/v1/modules/notes/events?after=7&limit=20");
    assert.equal(client.registerView("notes/list", { init() {} }), true);
    assert.equal(registrations.length, 1);
    assert.equal(client.registerView("notes/private", {}), false);
    assert.throws(() => client.registerView("other/list", {}), /another module/);
    w.api = async () => ({ api_version: 99 });
    await assert.rejects(client.catalog(), /Unsupported/);
    console.log("PASS public module client: query encoding, stable retry keys, event cursors, version and view scope");
  } finally { dom.window.close(); }
  let saved;
  const policy = { revision: 1, default_role_ids: ["member"], roles: [
    { id: "admin", name: "Admin", permissions: IDENTITIES.owner.permissions },
    { id: "member", name: "Member", permissions: ["notes.read", "oldnotes.read"] },
  ] };
  const h = await boot({ classic: true, hash: "#/roles/groups", routes(api) {
    api.on("GET", "/api/v1/admin/roles", () => ({ policy, permissions: [...IDENTITIES.owner.permissions, "notes.read"], permission_definitions: [{ id: "notes.read", title: "閱讀模組筆記" }], inactive_permissions: ["oldnotes.read"] }));
    api.on("PUT", "/api/v1/admin/roles", r => { saved = r.body; return { ...r.body, revision: 2 }; });
  } });
  try {
    const card = [...h.document.querySelectorAll("[data-role-card]")].find(node => node.querySelector('[name="id"]').value === "member");
    assert.ok(h.document.querySelector("#role-manager").textContent.includes("閱讀模組筆記"));
    const inactive = [...h.document.querySelectorAll('[value="oldnotes.read"]')].find(node => node.checked);
    assert.ok(inactive.checked && inactive.disabled, "inactive permission is retained but cannot be newly granted");
    h.type(card.querySelector('[name="name"]'), "Renamed member");
    h.click("#role-save"); await settle();
    assert.ok(saved.roles.find(role => role.id === "member").permissions.includes("oldnotes.read"));
    assert.ok(h.document.querySelector('[value="oldnotes.read"]').disabled, "save does not enable dormant permission checkbox");
    h.assertNoErrors();
    console.log("PASS role editor: module titles and dormant grants survive unrelated edits");
  } finally { h.close(); }
})().catch(error => { console.error(error); process.exitCode = 1; });
