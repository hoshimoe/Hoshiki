// Public browser interface v1 for trusted Hoshiki administration modules.
// The server remains the authority for identity, view access and operations.
(() => {
  "use strict";
  const identifier = /^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$/;
  function valid(value, max) {
    if (typeof value !== "string" || value.length > max || !identifier.test(value)) throw new TypeError("Invalid module identifier");
    return value;
  }
  async function request(url, options) {
    const result = await api(url, options);
    if (!result || result.api_version !== 1) throw new Error("Unsupported module API version");
    return result;
  }
  function forModule(id) {
    valid(id, 64);
    const base = "/api/v1/modules/" + id;
    const operation = name => base + "/operations/" + valid(name, 48);
    return Object.freeze({
      id,
      catalog: ({ signal } = {}) => request(base, { signal }),
      async query(name, input = {}, { signal } = {}) {
        const raw = JSON.stringify(input);
        if (typeof raw !== "string" || new TextEncoder().encode(raw).length > 8192) throw new TypeError("Module query input too large");
        return (await request(operation(name) + "?" + new URLSearchParams({ input: raw }), { signal })).result;
      },
      async command(name, input, { key, signal } = {}) {
        if (typeof key !== "string" || key.length < 8 || key.length > 160) throw new TypeError("A stable idempotency key is required");
        return (await request(operation(name), { method: "POST", body: { input }, key, signal })).result;
      },
      events(after = 0, limit = 50, { signal } = {}) {
        if (!Number.isSafeInteger(after) || after < 0 || !Number.isInteger(limit) || limit < 1 || limit > 100) throw new TypeError("Invalid event cursor or page size");
        return request(base + "/events?" + new URLSearchParams({ after, limit }), { signal });
      },
      registerView(route, handlers) {
        if (typeof route !== "string" || !/^[a-z][a-z0-9-]*\/[a-z][a-z0-9-]*$/.test(route)) throw new TypeError("Invalid administration route");
        const view = document.querySelector('[data-admin-view="' + route + '"]');
        if (!view) return false; // The current member may not have this view.
        if (view.closest("[data-admin-module]")?.dataset.adminModule !== id) throw new Error("Administration view belongs to another module");
        window.HoshikiAdmin.registerView(route, handlers);
        return true;
      },
    });
  }
  const ui = {};
  for (const name of ["el", "button", "setStatus", "toast", "notify", "confirm", "prompt", "alert", "openMediaPicker", "can", "canAny", "setDirty", "hasUnsaved", "renderPager", "emptyState", "formatDate", "formatDateTime"]) ui[name] = window.HoshikiAdmin[name];
  const baseButton = ui.button;
  if (typeof baseButton === "function") {
    ui.button = (label, onClick, opts) => {
      if (typeof opts === "string") {
        const node = baseButton(label, onClick, {});
        if (opts.trim()) node.className = opts.trim();
        return node;
      }
      return baseButton(label, onClick, opts);
    };
  }
  window.HoshikiModules = Object.freeze({ version: 1, forModule, ui: Object.freeze(ui) });
})();
