// Fake entries API for the admin entries and editor browser tests
// (admin-entries-smoke.cjs, admin-editor-smoke.cjs).
//
// It answers the requests admin-entries.js makes the way internal/web/server.go
// does: the list validates its filters (repeated filters and unknown values are
// rejected with 422), resolves the author scope from entries.edit_all, returns
// per-status counts for counts=1, and saves and lifecycle actions check the
// revision, the CSRF token and the publish permission. Writes remember their
// Idempotency-Key, so a retried request gets the stored answer instead of being
// applied twice, and a key reused with another body is refused.
const { reply, failure, deferred, settle } = require("./admin-harness.cjs");

// Mirrors builtInPageTemplates in internal/web/page_templates.go.
const PAGE_TEMPLATES = [
  { id: "builtin-home", name: "首頁", description: "顯示首頁主視覺、搜尋與已發佈文章列表，可選單一分類篩選。", category_mode: "optional", kind: "home", builtin: true },
  { id: "builtin-archive", name: "歸檔", description: "按時間或標題彙整已發佈文章，可選單一分類篩選。", category_mode: "optional", kind: "archive", builtin: true },
  { id: "builtin-friends", name: "友鏈", description: "在目前頁面呈現友人帳卡片、排序篩選與分頁，不需綁定 /links。", kind: "friends", builtin: true },
  { id: "builtin-about", name: "關於", description: "自我介紹與站點說明頁版面。", kind: "about", builtin: true },
  { id: "builtin-section", name: "分類／板塊", description: "以指定分類呈現已發佈文章列表、搜尋與分頁，發佈前必須選擇一個分類。", category_mode: "required", kind: "section", builtin: true },
  { id: "wide", name: "寬版", description: "加寬閱讀區域的獨立頁面版面。", builtin: true },
  { id: "landing", name: "封面頁", description: "搭配摘要與封面圖的展示頁版面。", builtin: true },
];

const FIXED_TIME = "2026-11-20T03:04:00.000Z";
const EDITABLE = ["kind", "slug", "title", "body", "format", "excerpt", "visibility", "published_at", "allow_comments", "allow_feed", "pinned", "priority", "cover_media_id", "page_template"];

// entry builds a stored entry; fields override the defaults.
function entry(fields) {
  const id = fields.id;
  return {
    id,
    kind: "post",
    slug: id,
    title: id,
    body: "",
    format: "markdown",
    excerpt: "",
    author_id: "owner",
    author_name: "Owner",
    visibility: "public",
    status: "draft",
    revision: 1,
    published_at: FIXED_TIME,
    created_at: FIXED_TIME,
    updated_at: FIXED_TIME,
    allow_comments: true,
    allow_feed: true,
    pinned: 0,
    priority: 0,
    taxonomies: [],
    cover_media_id: "",
    page_template: "",
    ...fields,
  };
}

// serialize drops the fields store.Entry marks omitempty when they are empty.
function serialize(item) {
  const copy = JSON.parse(JSON.stringify(item));
  for (const name of ["cover_media_id", "page_template", "author_id", "legacy_id"]) {
    if (!copy[name]) delete copy[name];
  }
  return copy;
}

function managedKind(item) {
  if (item.kind !== "page") return "";
  return PAGE_TEMPLATES.find((template) => template.id === item.page_template)?.kind || "";
}

// validManagedPage mirrors validateManagedPage in internal/web/managed_pages.go.
function validManagedPage(item, publishing) {
  const kind = managedKind(item);
  if (!["home", "archive", "section"].includes(kind)) return true;
  const count = (item.taxonomies || []).filter((term) => term.kind === "category").length;
  return !(count > 1 || (publishing && kind === "section" && count !== 1));
}

function entriesBackend(api, options = {}) {
  const db = {
    viewer: options.viewer || "owner",
    viewerName: options.viewerName || "Owner",
    canViewAll: options.canViewAll ?? true,
    canPublish: options.canPublish ?? true,
    csrf: options.csrf || "fixture-csrf",
    expired: false,
    entries: (options.entries || []).map(entry),
    categories: (options.categories || []).map((item) => ({ kind: "category", ...item })),
    tags: (options.tags || []).map((item) => ({ kind: "tag", ...item })),
    templates: options.templates || PAGE_TEMPLATES,
    media: options.media || [],
    plugins: options.plugins || [],
    revisions: new Map(),
    keys: new Map(),
    ids: [...(options.ids || [])],
    serial: 0,
    log: [],
  };
  for (const item of db.entries) db.revisions.set(item.id, [{ id: item.id + "-r1", entry_id: item.id, title: item.title, created_at: FIXED_TIME }]);

  const find = (id) => db.entries.find((item) => item.id === id);
  const nextID = (prefix) => db.ids.shift() || prefix + "-" + ++db.serial;
  const now = () => new Date().toISOString();

  function guard(request, write) {
    if (db.expired) return failure(401, "請先登入。", "unauthenticated");
    if (write && request.headers["x-csrf-token"] !== db.csrf) return failure(403, "CSRF token mismatch", "forbidden");
    return null;
  }

  // keyed replays the stored answer of a write whose Idempotency-Key was seen.
  function keyed(request, apply) {
    const key = request.headers["idempotency-key"];
    // JSON bodies arrive parsed; a FormData body is compared by key only.
    const body = JSON.stringify(request.body && typeof request.body === "object" && typeof request.body.get !== "function" ? request.body : null);
    if (key && db.keys.has(key)) {
      const prior = db.keys.get(key);
      if (prior.body !== body) return failure(422, "idempotency key reused with another request", "invalid_input");
      db.log.push({ replay: key });
      return prior.result;
    }
    const result = apply();
    if (key && !(result && result.__reply && result.status >= 400)) db.keys.set(key, { body, result });
    return result;
  }

  function canEdit(item) {
    return db.canViewAll || item.author_id === db.viewer;
  }

  // taxonomies gives new category and tag names a stored identity, as the
  // store does when an entry is saved.
  function taxonomies(list = []) {
    return list.map((term) => {
      const pool = term.kind === "category" ? db.categories : db.tags;
      let known = pool.find((item) => (term.id && item.id === term.id) || item.name === term.name);
      if (!known) {
        known = { id: nextID(term.kind === "category" ? "cat" : "tag"), kind: term.kind, name: term.name, slug: term.slug || term.name };
        pool.push(known);
      }
      const copy = { ...known };
      delete copy.count;
      return copy;
    });
  }

  function addRevision(item) {
    const list = db.revisions.get(item.id) || [];
    const rev = { id: item.id + "-r" + item.revision, entry_id: item.id, title: item.title, created_at: now() };
    list.unshift(rev);
    db.revisions.set(item.id, list);
    item.working_revision_id = rev.id;
    return rev;
  }

  function statusMatches(item, status) {
    if (!status) return true;
    if (status === "active") return item.status !== "trash";
    return item.status === status;
  }

  const handlers = {
    list(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      const query = request.query;
      for (const name of ["kind", "status", "scope", "counts", "authors", "author", "pinned", "sort"]) {
        if (query.getAll(name).length > 1) return failure(422, "invalid_input", "invalid_input");
      }
      const kind = query.get("kind") || "";
      const status = query.get("status") || "";
      const search = (query.get("q") || "").trim().toLowerCase();
      const category = query.get("category") || "";
      const author = (query.get("author") || "").trim();
      const pinned = (query.get("pinned") || "").trim();
      const sort = (query.get("sort") || "").trim();
      if (
        (kind && kind !== "post" && kind !== "page") ||
        !["", "active", "published", "scheduled", "draft", "trash"].includes(status) ||
        !["", "pinned", "unpinned"].includes(pinned) ||
        !["", "default", "priority", "published_desc", "published_asc", "priority_desc", "updated_desc"].includes(sort)
      ) return failure(422, "invalid_input", "invalid_input");
      let scope = "mine";
      const requested = query.get("scope") || "";
      if (requested === "" || requested === "all") {
        if (db.canViewAll) scope = "all";
      } else if (requested !== "mine") return failure(422, "invalid_input", "invalid_input");
      if (author) {
        if (!db.canViewAll && author !== db.viewer) return failure(403, "forbidden", "forbidden");
        if (scope === "mine" && author !== db.viewer) return failure(422, "invalid_input", "invalid_input");
      }
      let page = Number.parseInt(query.get("page") || "", 10);
      if (!(page >= 1)) page = 1;
      let limit = Number.parseInt(query.get("limit") || "", 10);
      if (!(limit >= 1 && limit <= 100)) limit = 20;
      const scoped = db.entries.filter((item) => {
        if (scope !== "all" && item.author_id !== db.viewer) return false;
        if (author && item.author_id !== author) return false;
        return true;
      });
      const matching = (filters) =>
        scoped.filter(
          (item) =>
            (!filters.kind || item.kind === filters.kind) &&
            statusMatches(item, filters.status) &&
            (!filters.search || item.title.toLowerCase().includes(filters.search) || item.body.toLowerCase().includes(filters.search)) &&
            (!filters.category || item.taxonomies.some((term) => term.kind === "category" && (term.slug === filters.category || term.id === filters.category))) &&
            (!filters.pinned || (filters.pinned === "pinned" ? Number(item.pinned) > 0 : !(Number(item.pinned) > 0))),
        );
      const found = matching({ kind, status, search, category, pinned });
      if (sort === "published_desc") {
        found.sort((a, b) => String(b.published_at || "").localeCompare(String(a.published_at || "")));
      } else if (sort === "published_asc") {
        found.sort((a, b) => String(a.published_at || "").localeCompare(String(b.published_at || "")));
      } else if (sort === "priority_desc") {
        found.sort((a, b) => (Number(b.priority) || 0) - (Number(a.priority) || 0) || (Number(b.pinned) || 0) - (Number(a.pinned) || 0));
      } else if (sort === "updated_desc") {
        found.sort((a, b) => String(b.updated_at || "").localeCompare(String(a.updated_at || "")));
      } else {
        found.sort((a, b) =>
          (Number(b.pinned) > 0 ? 1 : 0) - (Number(a.pinned) > 0 ? 1 : 0) ||
          (Number(b.pinned) || 0) - (Number(a.pinned) || 0) ||
          (Number(b.priority) || 0) - (Number(a.priority) || 0),
        );
      }
      const result = {
        items: found.slice((page - 1) * limit, page * limit).map(serialize),
        total: found.length,
        page,
        page_size: limit,
        taxonomies: [...db.categories, ...db.tags],
        scope,
        can_view_all: db.canViewAll,
      };
      if (db.canViewAll && query.get("authors") === "1") {
        const map = new Map();
        for (const item of db.entries) {
          if (kind && item.kind !== kind) continue;
          if (!item.author_id) continue;
          const prev = map.get(item.author_id) || { id: item.author_id, display_name: item.author_name || item.author_id, public_key: item.author_key || "", count: 0 };
          prev.count++;
          map.set(item.author_id, prev);
        }
        result.authors = [...map.values()].sort((a, b) => b.count - a.count || a.display_name.localeCompare(b.display_name));
      }
      if (query.get("counts") === "1") {
        result.counts = Object.fromEntries(["active", "published", "scheduled", "draft", "trash"].map((name) => [name, matching({ kind, status: name }).length]));
      }
      return result;
    },
    detail(request, { id }) {
      const denied = guard(request, false);
      if (denied) return denied;
      const item = find(id);
      if (!item || !canEdit(item)) return failure(404, "找不到這篇內容。", "not_found");
      const revisions = db.revisions.get(id) || [];
      if (request.query.get("revision_history") === "paged") {
        return { entry: serialize(item), revisions: revisions.slice(0, 20), revision_history: { total: revisions.length, page: 1, page_size: 20, complete: true } };
      }
      return { entry: serialize(item), revisions };
    },
    revisions(request, { id }) {
      const denied = guard(request, false);
      if (denied) return denied;
      const revisions = db.revisions.get(id) || [];
      let page = Number.parseInt(request.query.get("page") || "", 10);
      if (!(page >= 1)) page = 1;
      let limit = Number.parseInt(request.query.get("limit") || "", 10);
      if (!(limit >= 1 && limit <= 100)) limit = 20;
      return { items: revisions.slice((page - 1) * limit, page * limit), total: revisions.length, page, page_size: limit, complete: true };
    },
    create(request) {
      const denied = guard(request, true);
      if (denied) return denied;
      return keyed(request, () => {
        const body = request.body || {};
        if (!validManagedPage(body, false)) return failure(422, "頁面分類設定不正確。", "invalid_input");
        const created = entry({ id: nextID("entry"), author_id: db.viewer, author_name: db.viewerName, status: "draft", revision: 1, updated_at: now() });
        for (const name of EDITABLE) if (body[name] !== undefined) created[name] = body[name];
        created.taxonomies = taxonomies(body.taxonomies);
        db.entries.unshift(created);
        addRevision(created);
        return serialize(created);
      });
    },
    save(request, { id }) {
      const denied = guard(request, true);
      if (denied) return denied;
      return keyed(request, () => {
        const item = find(id);
        if (!item || !canEdit(item)) return failure(404, "找不到這篇內容。", "not_found");
        const body = request.body || {};
        if (Number(body.revision) !== item.revision) return failure(409, "內容已在其他地方更新。", "revision_conflict");
        if (!validManagedPage(body, false)) return failure(422, "頁面分類設定不正確。", "invalid_input");
        for (const name of EDITABLE) if (body[name] !== undefined) item[name] = body[name];
        if (!body.page_template) item.page_template = "";
        item.taxonomies = taxonomies(body.taxonomies);
        item.revision++;
        item.updated_at = now();
        addRevision(item);
        return serialize(item);
      });
    },
    action(request, { id, action }) {
      const denied = guard(request, true);
      if (denied) return denied;
      if (action !== "restore-revision" && !db.canPublish) return failure(403, "沒有權限。", "forbidden");
      return keyed(request, () => {
        const item = find(id);
        if (!item || !canEdit(item)) return failure(404, "找不到這篇內容。", "not_found");
        const body = request.body || {};
        if (Number(body.revision) !== item.revision) return failure(409, "內容已在其他地方更新。", "revision_conflict");
        if (action === "publish") {
          if (!validManagedPage(item, true)) return failure(422, "「分類／板塊」頁面必須選擇一個分類。", "invalid_input");
          item.status = "published";
        } else if (action === "schedule") {
          if (item.status === "published" || item.status === "trash") return failure(409, "目前狀態無法定時發佈。", "revision_conflict");
          if (!item.published_at || Date.parse(item.published_at) <= Date.now()) return failure(422, "定時發佈時間必須晚於目前時間。", "schedule_time_past");
          if (!validManagedPage(item, true)) return failure(422, "「分類／板塊」頁面必須選擇一個分類。", "invalid_input");
          item.status = "scheduled";
          item.published_revision_id = "";
        } else if (action === "withdraw") { item.status = "draft"; item.published_revision_id = ""; }
        else if (action === "trash") { item.status = "trash"; item.published_revision_id = ""; }
        else if (action === "restore") { item.status = "draft"; item.published_revision_id = ""; }
        else if (action === "restore-revision") {
          const revision = (db.revisions.get(id) || []).find((candidate) => candidate.id === body.revision_id);
          if (!revision) return failure(404, "找不到這個修訂。", "not_found");
          item.title = revision.title;
        } else return failure(404, "not_found", "not_found");
        item.revision++;
        item.updated_at = now();
        const rev = addRevision(item);
        if (action === "publish") item.published_revision_id = rev.id;
        return serialize(item);
      });
    },
    categories(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      return { items: db.categories.map((item) => ({ ...item })) };
    },
    taxonomies(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      const categories = db.categories.map((item) => ({ ...item }));
      const tags = db.tags.map((item) => ({ ...item }));
      return { items: [...categories, ...tags], categories, tags };
    },
    createCategory(request) {
      const denied = guard(request, true);
      if (denied) return denied;
      return keyed(request, () => {
        const { name = "", slug = "" } = request.body || {};
        if (!name.trim() || !slug.trim()) return failure(422, "分類名稱與網址不可空白。", "invalid_input");
        if (db.categories.some((item) => item.slug === slug)) return failure(409, "已有相同網址的分類。", "conflict");
        const created = { id: nextID("cat"), kind: "category", name, slug };
        db.categories.push(created);
        return reply(201, { ...created });
      });
    },
    templates(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      return { items: db.templates };
    },
    preview(request) {
      const denied = guard(request, true);
      if (denied) return denied;
      const body = request.body || {};
      const escape = (value) => String(value || "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
      if (body.page_template) return { html: `<section class="page-template" data-page-template="${escape(body.page_template)}"><h1>${escape(body.title)}</h1></section>` };
      return { html: `<h1>${escape(body.title)}</h1><p>${escape(body.body)}</p>` };
    },
    previewSession(request) {
      const denied = guard(request, true);
      if (denied) return denied;
      const token = nextID("prev");
      const url = "/admin/preview/" + token;
      return { id: token, url, embed_url: url + "?embed=1" };
    },
    plugins(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      return { items: db.plugins };
    },
    media(request) {
      const denied = guard(request, false);
      if (denied) return denied;
      let page = Number.parseInt(request.query.get("page") || "", 10);
      if (!(page >= 1)) page = 1;
      const limit = Number.parseInt(request.query.get("limit") || "24", 10) || 24;
      const kind = request.query.get("kind");
      const items = db.media.filter((item) => kind !== "image" || /^image\//.test(item.mime));
      return { items: items.slice((page - 1) * limit, page * limit), total: items.length, page, limit };
    },
    upload(request) {
      const denied = guard(request, true);
      if (denied) return denied;
      const file = request.body?.get?.("file");
      if (!file) return failure(422, "invalid_input", "invalid_input");
      const id = nextID("media");
      const created = { id, name: file.name, url: "/media/" + id + "/" + encodeURIComponent(file.name), size: file.size, mime: file.type || "application/octet-stream" };
      db.media.unshift({ ...created, created_at: now(), variants: {} });
      return reply(201, created);
    },
  };

  api.on("GET", "/api/v1/admin/entries", handlers.list);
  api.on("POST", "/api/v1/admin/entries", handlers.create);
  api.on("GET", "/api/v1/admin/entries/:id", handlers.detail);
  api.on("PUT", "/api/v1/admin/entries/:id", handlers.save);
  api.on("GET", "/api/v1/admin/entries/:id/revisions", handlers.revisions);
  api.on("POST", "/api/v1/admin/entries/:id/:action", handlers.action);
  api.on("GET", "/api/v1/admin/categories", handlers.categories);
  api.on("POST", "/api/v1/admin/categories", handlers.createCategory);
  api.on("GET", "/api/v1/admin/taxonomies", handlers.taxonomies);
  api.on("GET", "/api/v1/admin/page-templates", handlers.templates);
  api.on("POST", "/api/v1/admin/preview", handlers.preview);
  api.on("POST", "/api/v1/admin/preview/session", handlers.previewSession);
  api.on("GET", "/api/v1/admin/plugins", handlers.plugins);
  api.on("GET", "/api/v1/admin/media", handlers.media);
  api.on("POST", "/api/v1/admin/media", handlers.upload);

  // gate holds the matching requests until the test answers them. release()
  // answers with the normal fake handler (evaluated at release time) or with a
  // given result; fail() drops the connection; lose() lets the server apply the
  // request and then drops the answer, like a response lost on the way back.
  db.gate = (method, pattern, handler) => {
    const queue = [];
    const gate = {
      holding: true,
      queue,
      get size() {
        return queue.length;
      },
      next() {
        const item = queue.shift();
        if (!item) throw new Error(`no held ${method} ${pattern} request`);
        return item;
      },
      open() {
        gate.holding = false;
        return gate;
      },
    };
    api.on(method, pattern, (request, params) => {
      if (!gate.holding) return handler(request, params);
      const answer = deferred();
      queue.push({
        request,
        params,
        async release(result) {
          answer.resolve(result !== undefined ? result : handler(request, params));
          await settle();
        },
        async fail(error = new Error("connection reset")) {
          answer.reject(error);
          await settle();
        },
        async lose() {
          handler(request, params);
          answer.reject(new Error("connection reset"));
          await settle();
        },
      });
      return answer.promise;
    });
    return gate;
  };
  db.handlers = handlers;
  db.find = find;
  return db;
}

// installClock hands the page's long timers (the 2 s autosave, toast expiry,
// download cleanup: anything of minDelay ms or more) to the test, which fires
// them with advance(); shorter timers (search debounce, split preview) run
// normally. Install it before the page scripts run.
function installClock(w, { minDelay = 1000 } = {}) {
  const realSet = w.setTimeout.bind(w);
  const realClear = w.clearTimeout.bind(w);
  const timers = new Map();
  let serial = 0;
  let now = 0;
  w.setTimeout = (callback, delay = 0, ...args) => {
    if (!(Number(delay) >= minDelay)) return realSet(callback, delay, ...args);
    const id = -++serial;
    timers.set(id, { callback, at: now + Number(delay), delay: Number(delay), args });
    return id;
  };
  w.clearTimeout = (id) => {
    if (timers.has(id)) timers.delete(id);
    else realClear(id);
  };
  return {
    // pending lists the delays of the timers still waiting.
    pending() {
      return [...timers.values()].map((timer) => timer.delay);
    },
    has(delay) {
      return [...timers.values()].some((timer) => timer.delay === delay);
    },
    async advance(ms) {
      const until = now + ms;
      for (;;) {
        const due = [...timers.entries()].filter(([, timer]) => timer.at <= until).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        timers.delete(due[0]);
        now = due[1].at;
        due[1].callback(...due[1].args);
        await settle();
      }
      now = until;
      await settle();
    },
  };
}

// openAdmin boots the admin page for an identity with the fake entries API.
// Options: identity, hash, data (entriesBackend options), me (extra /me
// fields), width, storage, clock (default true), routes(api, w, backend).
async function openAdmin({ identity = "owner", hash = "#/entries/posts", data = {}, me = {}, width, storage, clock = true, routes, wait = true } = {}) {
  const { boot, IDENTITIES } = require("./admin-harness.cjs");
  const base = IDENTITIES[identity] || IDENTITIES.owner;
  const extra = () => (typeof me === "function" ? me() : me);
  const permissions = extra().permissions || base.permissions;
  let backend = null;
  let timers = null;
  const h = await boot({
    identity,
    hash,
    width,
    storage,
    wait,
    me: () => ({ csrf_token: backend.csrf, ...(backend.expired ? { authenticated: false } : {}), ...extra() }),
    routes(api, w) {
      backend = entriesBackend(api, {
        viewer: base.member_id,
        viewerName: base.display_name,
        canViewAll: permissions.includes("entries.edit_all"),
        canPublish: permissions.includes("entries.publish"),
        ...data,
      });
      if (clock) timers = installClock(w);
      routes?.(api, w, backend);
    },
  });
  const form = h.$("#editor");
  const helpers = {
    backend,
    clock: timers,
    form,
    field: (name) => form?.elements.namedItem(name),
    // visit navigates to a route (aliases included) and waits for its view.
    async visit(route, { settleRounds = 6 } = {}) {
      h.w.location.hash = "#/" + route.replace(/^#?\/?/, "");
      await settle(2);
      await h.waitFor(() => {
        const current = h.route();
        const view = current && h.view(current.route);
        return view && !view.hidden && ["ready", "error"].includes(view.dataset.viewState);
      }, { message: `route ${route}` });
      await settle(settleRounds);
    },
    // edit types into an editor field like a person does (input, then change).
    edit(name, value) {
      return h.type(form.elements.namedItem(name), value);
    },
    status: () => h.$("#save-status"),
    saveState: () => h.$("#save-status").dataset.saveState,
    list: (kind = "post") => h.$(`[data-entry-list="${kind}"]`),
    rows: (kind = "post") => h.$$(`[data-entry-list="${kind}"] tbody[data-entry-rows] tr[data-entry-id]`),
    draft(key) {
      const raw = h.w.sessionStorage.getItem(key);
      return raw ? JSON.parse(raw) : null;
    },
    draftKey: (id) => "hoshiki:https://blog.example:editor:" + base.member_id + ":" + id,
  };
  return Object.assign(h, helpers);
}

module.exports = { entriesBackend, entry, serialize, installClock, openAdmin, PAGE_TEMPLATES, FIXED_TIME };
