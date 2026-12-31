// Hoshiki admin runtime. The server renders one view per screen the signed-in
// member may use; this script owns routing between them, permissions on
// individual controls, session expiry, unsaved-change tracking and the shared
// UI helpers. Section scripts (admin-*.js, module scripts) register their views
// through window.HoshikiAdmin before the router starts on DOMContentLoaded.
(() => {
  "use strict";

  const views = new Map();
  const routeAliases = new Map();
  const logoutGuards = [];
  const reloginHooks = [];
  const leaveHooks = [];
  // Set once the page is intentionally leaving (signed out or re-login in this
  // tab) so unload prompts do not fire for drafts that are already preserved.
  let leaving = false;
  let started = false;
  let currentView = null;
  let currentRoute = null;
  let previousHash = "";
  let identityLoaded = null;
  const scrollPositions = new Map();
  let popstateNav = false;
  let forwardNav = false;
  const RETURN_HASH_KEY = "hk.admin.returnHash";

  // ----- DOM helpers ------------------------------------------------------

  function el(tag, props = {}, ...children) {
    const node = document.createElement(tag);
    for (const [key, value] of Object.entries(props || {})) {
      if (value === undefined || value === null || value === false) continue;
      if (key === "class" || key === "className") node.className = value;
      else if (key === "text") node.textContent = value;
      else if (key === "dataset") Object.assign(node.dataset, value);
      else if (key.startsWith("on") && typeof value === "function") node.addEventListener(key.slice(2).toLowerCase(), value);
      else if (key in node && typeof value !== "string") node[key] = value;
      else node.setAttribute(key, value === true ? "" : String(value));
    }
    for (const child of children.flat()) {
      if (child === undefined || child === null || child === false) continue;
      node.append(child instanceof Node ? child : document.createTextNode(String(child)));
    }
    return node;
  }

  const ICON_PATHS = {
    expand: '<path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/>',
    compress: '<path d="M4 14h6v6M20 10h-6V4M14 10l7-7M10 14l-7 7"/>',
    "panel-right": '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M15 4v16"/>',
    more: '<circle cx="5" cy="12" r="1.5" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.5" fill="currentColor" stroke="none"/><circle cx="19" cy="12" r="1.5" fill="currentColor" stroke="none"/>',
    "arrow-left": '<path d="M19 12H5m6-6-6 6 6 6"/>',
    external: '<path d="M14 4h6v6M10 14 20 4M19 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2h5"/>',
    close: '<path d="M18 6 6 18M6 6l12 12"/>',
    refresh: '<path d="M21 12a9 9 0 1 1-2.64-6.36L21 8"/><path d="M21 3v5h-5"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    "chevron-down": '<path d="m6 9 6 6 6-6"/>',
    eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/>',
    edit: '<path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z"/>',
    columns: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16"/>',
    clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    bold: '<path d="M6 4h8a4 4 0 0 1 0 8H6z"/><path d="M6 12h9a4 4 0 0 1 0 8H6z"/>',
    italic: '<path d="M19 4h-9M14 20H5M15 4 9 20"/>',
    link: '<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>',
    "heading-1": '<path d="M4 12h8M4 18V6M12 18V6"/><path d="m17 10 3-2v10"/>',
    "heading-2": '<path d="M4 12h8M4 18V6M12 18V6"/><path d="M21 18h-4c0-4 4-3 4-6 0-1.5-2-2.5-4-1"/>',
    quote: '<path d="M3 21c3 0 7-1 7-8V5c0-1.25-.75-2-2-2H4c-1.25 0-2 .75-2 2v6c0 1.25.75 2 2 2h4c0 1-1 4-5 5z"/><path d="M15 21c3 0 7-1 7-8V5c0-1.25-.75-2-2-2h-4c-1.25 0-2 .75-2 2v6c0 1.25.75 2 2 2h4c0 1-1 4-5 5z"/>',
    list: '<path d="M8 6h13M8 12h13M8 18h13"/><circle cx="3.5" cy="6" r="1" fill="currentColor" stroke="none"/><circle cx="3.5" cy="12" r="1" fill="currentColor" stroke="none"/><circle cx="3.5" cy="18" r="1" fill="currentColor" stroke="none"/>',
    code: '<path d="m16 18 6-6-6-6M8 6l-6 6 6 6"/>',
    image: '<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.09-3.09a2 2 0 0 0-2.82 0L6 21"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
  };

  function icon(name, { size = "", className = "" } = {}) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    const classes = ["hk-icon"];
    if (size) classes.push("hk-icon--" + size);
    if (className) classes.push(className);
    svg.setAttribute("class", classes.join(" "));
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("focusable", "false");
    svg.innerHTML = ICON_PATHS[name] || "";
    return svg;
  }

  // Admin buttons always carry hk-btn classes so public theme rules never apply.
  function adminButton(label, onClick, { variant = "", size = "", title = "", ariaLabel = "", type = "button" } = {}) {
    const classes = ["hk-btn"];
    if (variant) classes.push("hk-btn--" + variant);
    if (size) classes.push("hk-btn--" + size);
    const node = el("button", { type, class: classes.join(" "), title: title || undefined, "aria-label": ariaLabel || undefined }, label);
    if (onClick) node.addEventListener("click", onClick);
    return node;
  }

  function setStatus(node, message, state = "") {
    if (!node) return;
    node.textContent = message || "";
    if (state) node.dataset.state = state;
    else delete node.dataset.state;
  }

  const dateFormat = new Intl.DateTimeFormat("zh-Hant", { year: "numeric", month: "2-digit", day: "2-digit" });
  const dateTimeFormat = new Intl.DateTimeFormat("zh-Hant", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });

  function parseDate(value) {
    const date = value instanceof Date ? value : new Date(value);
    return Number.isFinite(date.getTime()) && date.getUTCFullYear() > 1970 ? date : null;
  }
  function formatDate(value) {
    const date = parseDate(value);
    return date ? dateFormat.format(date) : "—";
  }
  function formatDateTime(value) {
    const date = parseDate(value);
    return date ? dateTimeFormat.format(date) : "—";
  }
  function formatRelative(value) {
    const date = parseDate(value);
    if (!date) return "—";
    const seconds = Math.round((Date.now() - date.getTime()) / 1000);
    if (seconds < 60) return "剛剛";
    if (seconds < 3600) return Math.floor(seconds / 60) + " 分鐘前";
    if (seconds < 86400) return Math.floor(seconds / 3600) + " 小時前";
    if (seconds < 86400 * 7) return Math.floor(seconds / 86400) + " 天前";
    return formatDate(date);
  }
  function formatBytes(bytes) {
    const value = Number(bytes);
    if (!Number.isFinite(value) || value < 0) return "";
    if (value < 1024) return value + " B";
    if (value < 1024 * 1024) return (value / 1024).toFixed(value < 10240 ? 1 : 0) + " KB";
    return (value / 1024 / 1024).toFixed(1) + " MB";
  }

  // ----- Toasts & Dialogs (delegated to HoshikiUI core) ---------------------

  function ui() {
    return window.HoshikiUI || null;
  }

  function toast(message, tone = "info", options = {}) {
    if (ui()?.notify) return ui().notify(message, { ...options, tone });
    const timeout = typeof options.timeout === "number" ? options.timeout : tone === "error" ? 8000 : 4000;
    const region = document.querySelector("[data-admin-toasts]");
    if (!region || !message) return;
    const item = el("div", { class: "hk-toast hk-toast--" + tone, role: tone === "error" ? "alert" : undefined }, el("span", { class: "hk-toast__text" }, message));
    const close = adminButton(icon("close", { size: "sm" }), () => item.remove(), { variant: "ghost", size: "icon", ariaLabel: "關閉通知" });
    item.append(close);
    region.append(item);
    while (region.children.length > 4) region.firstElementChild.remove();
    if (timeout > 0) setTimeout(() => item.remove(), timeout);
  }

  function notify(message, options = {}) {
    if (ui()?.notify) return ui().notify(message, options);
    return toast(message, typeof options === "string" ? options : options?.tone || "info", typeof options === "object" ? options : {});
  }

  async function uiConfirm(input, options) {
    if (ui()?.confirm) return ui().confirm(input, options);
    return false;
  }

  async function uiPrompt(input, defaultValue = "") {
    if (ui()?.prompt) return ui().prompt(input, defaultValue);
    return null;
  }

  async function uiAlert(input, options) {
    if (ui()?.alert) return ui().alert(input, options);
  }

  // ----- Permissions --------------------------------------------------------

  function can(permission) {
    return typeof hasPermission === "function" ? hasPermission(permission) : false;
  }
  function canAny(list) {
    return String(list || "").split(/\s+/).filter(Boolean).some(can);
  }
  // [data-requires="a b"] keeps a control only when any listed permission is
  // granted. The server already omits whole views; this covers single controls.
  function applyPermissions(root = document) {
    for (const node of root.querySelectorAll("[data-requires]")) {
      if (canAny(node.dataset.requires)) continue;
      node.hidden = true;
      node.dataset.permissionHidden = "";
      if ("disabled" in node) node.disabled = true;
    }
  }

  // ----- Unsaved changes ----------------------------------------------------

  function refreshUnsaved() {
    const app = document.querySelector("#admin-app");
    if (!app) return;
    const dirtyRoutes = new Set();
    const dirtySections = new Set();
    for (const node of app.querySelectorAll('[data-dirty="true"]')) {
      const view = node.closest("[data-admin-view]");
      if (!view) continue;
      dirtyRoutes.add(view.dataset.adminView);
      dirtySections.add(view.dataset.adminView.split("/")[0]);
    }
    for (const link of document.querySelectorAll("[data-admin-view-link]")) {
      if (dirtyRoutes.has(link.dataset.adminViewLink)) link.dataset.unsaved = "true";
      else delete link.dataset.unsaved;
    }
    for (const link of document.querySelectorAll("[data-admin-section-link]")) {
      if (dirtySections.has(link.dataset.adminSectionLink)) link.dataset.unsaved = "true";
      else delete link.dataset.unsaved;
    }
    for (const group of document.querySelectorAll("[data-admin-nav-group]")) {
      const hasDirtyChild = !!group.querySelector('[data-admin-section-link][data-unsaved="true"]');
      if (hasDirtyChild) group.dataset.unsaved = "true";
      else delete group.dataset.unsaved;
    }
  }
  function setDirty(node, dirty) {
    if (!node) return;
    node.dataset.dirty = dirty ? "true" : "false";
    refreshUnsaved();
  }
  function hasUnsaved() {
    return !!document.querySelector('#admin-app [data-dirty="true"]');
  }

  // ----- Router ---------------------------------------------------------------

  const legacyHashes = {
    "admin-entries": "entries/posts",
    "admin-comments": "comments/list",
    "admin-media": "media/library",
    "admin-community": "links/list",
    "admin-settings": "settings/appearance",
    "admin-tools": "settings/tools",
    "admin-roles": "roles/groups",
  };

  function parseHash(hash = location.hash) {
    let raw = hash.replace(/^#/, "");
    try { raw = decodeURIComponent(raw); } catch {}
    if (legacyHashes[raw]) raw = "/" + legacyHashes[raw];
    if (!raw.startsWith("/")) return null;
    const [path, search = ""] = raw.slice(1).split("?");
    const parts = path.split("/").filter(Boolean);
    return { section: parts[0] || "", view: parts[1] || "", rest: parts.slice(2), query: new URLSearchParams(search), path: parts.join("/") };
  }

  function viewElement(route) {
    return document.querySelector(`#admin-app [data-admin-view="${CSS.escape(route)}"]`);
  }

  function defaultViewOf(section) {
    const link = document.querySelector(`#admin-app [data-admin-section="${CSS.escape(section)}"] [data-admin-view-link]`);
    return link ? link.dataset.adminViewLink : null;
  }

  // Resolves a parsed hash to { route, params } of a rendered view.
  function resolve(parsed) {
    const fallback = document.body.dataset.defaultRoute || "";
    if (!parsed || !parsed.section) return { route: fallback, params: {}, query: new URLSearchParams(), canonical: fallback };
    if (!parsed.view) {
      const route = defaultViewOf(parsed.section);
      if (route) return { route, params: {}, query: parsed.query, canonical: route };
      return { route: fallback, params: {}, query: new URLSearchParams(), canonical: fallback, missing: true };
    }
    const alias = routeAliases.get(parsed.section + "/" + parsed.view);
    if (alias) {
      const result = alias(parsed);
      if (result && viewElement(result.route)) return { query: parsed.query, canonical: parsed.path, ...result };
    }
    const route = parsed.section + "/" + parsed.view;
    if (viewElement(route) && !viewElement(route).hasAttribute("data-hidden-view")) return { route, params: { rest: parsed.rest }, query: parsed.query, canonical: parsed.path };
    return { route: fallback, params: {}, query: new URLSearchParams(), canonical: fallback, missing: true };
  }

  function context(route, resolved) {
    const root = viewElement(route);
    return {
      root,
      route,
      params: resolved?.params || {},
      query: resolved?.query || new URLSearchParams(),
      revert: () => revert(),
    };
  }

  async function initialize(route, ctx) {
    const entry = views.get(route);
    const root = ctx.root;
    if (!entry || root.dataset.viewState === "ready") return true;
    if (entry.initializing) return entry.initializing;
    root.dataset.viewState = "loading";
    entry.initializing = Promise.resolve().then(async () => {
      try {
        const result = await entry.init?.(ctx);
        root.dataset.viewState = result === false ? "failed" : "ready";
        return result !== false;
      } catch (error) {
        root.dataset.viewState = "failed";
        let notice = root.querySelector(":scope > [data-view-error]");
        if (!notice) {
          notice = el("div", { class: "hk-banner hk-banner--error", dataset: { viewError: "" }, role: "alert" });
          root.prepend(notice);
        }
        notice.replaceChildren(el("p", { class: "hk-banner__text" }, (error && error.message) || "這個畫面暫時無法載入。"), adminButton("重試", () => { notice.remove(); root.dataset.viewState = ""; render({ focus: false }); }, { size: "sm" }));
        return false;
      } finally {
        entry.initializing = null;
      }
    });
    return entry.initializing;
  }

  function updateChrome(route) {
    const section = route.split("/")[0];
    for (const node of document.querySelectorAll("#admin-app [data-admin-section]")) node.hidden = node.dataset.adminSection !== section;
    for (const node of document.querySelectorAll("#admin-app [data-admin-view]")) node.hidden = node.dataset.adminView !== route;
    for (const link of document.querySelectorAll("[data-admin-section-link]")) {
      if (link.dataset.adminSectionLink === section) link.setAttribute("aria-current", "page");
      else link.removeAttribute("aria-current");
    }
    for (const group of document.querySelectorAll("[data-admin-nav-group]")) {
      const isCurrent = !!group.querySelector('[data-admin-section-link][aria-current="page"]');
      if (isCurrent) group.dataset.active = "true";
      else delete group.dataset.active;
      group.open = false;
    }
    for (const link of document.querySelectorAll("[data-admin-view-link]")) {
      if (link.dataset.adminViewLink === route) link.setAttribute("aria-current", "page");
      else link.removeAttribute("aria-current");
    }
    const sectionNode = document.querySelector(`#admin-app [data-admin-section="${CSS.escape(section)}"]`);
    const viewNode = viewElement(route);
    document.body.dataset.adminRoute = route;
    // Not data-admin-section: that attribute marks the section elements.
    document.body.dataset.adminCurrentSection = section;
    const siteTitle = document.body.dataset.siteTitle || "";
    const parts = [viewNode?.dataset.viewLabel, sectionNode?.dataset.sectionLabel, "後臺", siteTitle].filter((value, index, list) => value && list.indexOf(value) === index);
    document.title = parts.join(" · ");
    revealActiveLinks();
  }

  function revealActiveLinks() {
    for (const link of document.querySelectorAll('.hk-nav [aria-current="page"], .hk-subnav [aria-current="page"]')) {
      const nav = link.parentElement;
      if (!nav || nav.scrollWidth <= nav.clientWidth) continue;
      const left = link.offsetLeft - nav.clientWidth / 2 + link.offsetWidth / 2;
      nav.scrollLeft = Math.max(0, left);
    }
  }

  function saveCurrentScroll() {
    if (!currentView) return;
    const scroller = viewElement(currentView)?.querySelector(".hk-page");
    scrollPositions.set(currentView, {
      winY: window.scrollY || 0,
      pageTop: scroller ? scroller.scrollTop || 0 : 0,
    });
  }

  function restoreScrollFor(route, restore) {
    const saved = restore ? scrollPositions.get(route) : null;
    const winY = saved ? saved.winY : 0;
    const pageTop = saved ? saved.pageTop : 0;
    window.scrollTo({ top: winY, behavior: "auto" });
    const scroller = viewElement(route)?.querySelector(".hk-page");
    if (scroller && scroller.scrollHeight > scroller.clientHeight) {
      scroller.scrollTop = pageTop;
    }
  }

  let renderSerial = 0;
  let preCheckedLeaveForHash = "";
  async function render({ focus = false } = {}) {
    const parsed = parseHash();
    if (!parsed && currentView && location.hash && location.hash !== "#") return;
    const serial = ++renderSerial;
    const resolved = resolve(parsed);
    if (!resolved.route) return;
    if (resolved.missing && location.hash && location.hash !== "#" && location.hash !== "#/") toast("找不到這個畫面，已回到預設頁面。", "info");
    const canonicalHash = "#/" + resolved.canonical;
    if (!parsed || resolved.missing || (legacyHashes[location.hash.slice(1)])) history.replaceState(null, "", canonicalHash);
    const ctx = context(resolved.route, resolved);
    const prevRoute = currentView;
    const fromEditorToList = prevRoute === "entries/editor" && (resolved.route === "entries/posts" || resolved.route === "entries/pages");
    const shouldRestoreScroll = (!forwardNav && popstateNav) || fromEditorToList;
    popstateNav = false;
    forwardNav = false;
    if (prevRoute && prevRoute !== resolved.route) {
      saveCurrentScroll();
      const leaving = views.get(prevRoute);
      if (preCheckedLeaveForHash !== canonicalHash && preCheckedLeaveForHash !== location.hash && leaving?.canLeave) {
        const allowed = await leaving.canLeave(context(prevRoute, currentRoute));
        if (serial !== renderSerial) return;
        if (allowed === false) {
          revert();
          return;
        }
      }
      preCheckedLeaveForHash = "";
      leaving?.hide?.(context(prevRoute, currentRoute));
    } else {
      preCheckedLeaveForHash = "";
    }
    currentView = resolved.route;
    currentRoute = resolved;
    updateChrome(resolved.route);
    if (focus || shouldRestoreScroll) {
      restoreScrollFor(resolved.route, shouldRestoreScroll);
    }
    const ready = await initialize(resolved.route, ctx);
    if (serial !== renderSerial) return;
    if (ready) await views.get(resolved.route)?.show?.(ctx);
    if (serial !== renderSerial) return;
    if (shouldRestoreScroll) restoreScrollFor(resolved.route, true);
    if (focus) {
      const heading = ctx.root?.querySelector(".hk-page__title, [data-view-focus]");
      heading?.focus({ preventScroll: true });
    }
    previousHash = location.hash;
  }

  function revert() {
    if (previousHash && previousHash !== location.hash) history.replaceState(null, "", previousHash);
    updateChrome(currentView);
  }

  function navigate(path, { replace = false } = {}) {
    const hash = "#/" + String(path).replace(/^#?\/?/, "");
    if (location.hash === hash) {
      render({ focus: true });
      return;
    }
    if (replace) {
      forwardNav = true;
      history.replaceState(null, "", hash);
      render({ focus: true });
    } else {
      forwardNav = true;
      location.hash = hash;
    }
  }

  // Updates the address of the current view without re-rendering, for example
  // after a new draft receives its ID.
  function replaceRoute(path) {
    const hash = "#/" + String(path).replace(/^#?\/?/, "");
    history.replaceState(null, "", hash);
    previousHash = hash;
    currentRoute = resolve(parseHash(hash));
  }

  // ----- Session expiry -------------------------------------------------------

  function reloginURL(target = "/admin" + (location.hash || "")) {
    try {
      if (location.hash && location.hash.startsWith("#/")) {
        sessionStorage.setItem(RETURN_HASH_KEY, location.hash);
      }
    } catch {}
    return "/login?" + new URLSearchParams({ return: target });
  }
  function runHooks(list) {
    for (const hook of list) {
      try { hook(); } catch {}
    }
  }
  function showSessionExpired() {
    const banner = document.querySelector("[data-session-banner]");
    if (!banner) return;
    const here = banner.querySelector("[data-session-relogin]");
    if (here) here.href = reloginURL();
    const elsewhere = banner.querySelector("[data-session-relogin-tab]");
    if (elsewhere) {
      const route = viewElement("settings/tools") ? "settings/tools" : document.body.dataset.defaultRoute;
      elsewhere.href = reloginURL("/admin" + (route ? "#/" + route : ""));
    }
    if (banner.hidden) {
      banner.hidden = false;
      runHooks(reloginHooks);
    }
  }
  // Signing in again in another tab renews the shared cookie. When this tab
  // regains focus, adopt the new session and its CSRF token and carry on.
  async function sessionRestored() {
    const banner = document.querySelector("[data-session-banner]");
    if (!banner || banner.hidden) return;
    identity = null;
    identityRequest = null;
    const current = await loadIdentity();
    if (current?.authenticated) {
      banner.hidden = true;
      toast("已重新登入，可以繼續操作；先前未完成的保存請再按一次。", "success");
    }
  }
  let lastSessionCheck = Date.now();
  async function checkSession() {
    const banner = document.querySelector("[data-session-banner]");
    const expired = banner && !banner.hidden;
    if (!expired && Date.now() - lastSessionCheck < 120000) return;
    lastSessionCheck = Date.now();
    try {
      const response = await fetch("/api/v1/me", { credentials: "same-origin" });
      const data = await response.json();
      if (data && data.authenticated === false && !data.unavailable) showSessionExpired();
      else if (data?.authenticated && expired) await sessionRestored();
    } catch {}
  }

  // ----- Media picker ---------------------------------------------------------

  const inlineMIME = ["image/jpeg", "image/png", "image/gif", "image/webp"];
  const pickerState = { page: 0, total: 0, busy: false, selecting: false, options: null, session: 0, groupID: "" };

  function mediaThumb(media) {
    const inline = !media.mime || inlineMIME.includes(media.mime);
    if (inline) return el("img", { src: media.variants?.["320"] || media.url, alt: media.name || "", loading: "lazy", decoding: "async" });
    const extension = (media.name || "").split(".").pop();
    return el("span", { class: "hk-media-file", "aria-hidden": "true" }, extension && extension !== media.name ? extension.toUpperCase() : "FILE");
  }

  async function loadPicker(reset) {
    const dialog = document.querySelector("#media-library");
    const items = document.querySelector("#media-library-items");
    const more = document.querySelector("#media-library-more");
    const status = document.querySelector("#media-library-status");
    if (!dialog || !items) return;
    if (pickerState.busy && !reset) return;
    if (reset) pickerState.session++;
    const session = pickerState.session;
    pickerState.busy = true;
    if (more) more.disabled = true;
    const next = reset ? 1 : pickerState.page + 1;
    setStatus(status, "正在載入圖片…", "loading");
    try {
      const params = new URLSearchParams({ page: String(next), limit: "24", exclude_emotes: "1" });
      if (pickerState.options?.imagesOnly) params.set("kind", "image");
      if (pickerState.groupID) params.set("group_id", pickerState.groupID);
      const searchVal = document.querySelector("#media-library-search")?.value?.trim() || "";
      if (searchVal) params.set("q", searchVal);
      let result;
      try {
        result = await api("/api/v1/admin/media?" + params);
      } catch (error) {
        if (!pickerState.options?.imagesOnly || error.status !== 503) throw error;
        params.delete("kind");
        result = await api("/api/v1/admin/media?" + params);
      }
      if (session !== pickerState.session) return;
      if (reset) {
        items.replaceChildren();
        renderPickerGroups(result);
      }
      for (const media of result.items || []) {
        const inline = !media.mime || inlineMIME.includes(media.mime);
        const actions = el("div", { class: "hk-media-tile__actions" });
        for (const action of pickerState.options?.actions || []) {
          if (action.inlineOnly && !inline) continue;
          actions.append(adminButton(typeof action.label === "function" ? action.label(media, inline) : action.label, () => select(action, media), { size: "sm", variant: action.primary ? "primary" : "" }));
        }
        items.append(el("article", { class: "hk-media-tile", dataset: { mediaId: media.id } },
          el("div", { class: "hk-media-tile__thumb" }, mediaThumb(media)),
          el("p", { class: "hk-media-tile__name", title: media.name }, media.name),
          actions));
      }
      pickerState.page = next;
      pickerState.total = result.total || 0;
      if (more) more.hidden = items.children.length >= pickerState.total;
      setStatus(status, pickerState.total ? "" : "還沒有圖片。可以先到媒體庫上傳。", pickerState.total ? "" : "empty");
    } catch (error) {
      if (session === pickerState.session) setStatus(status, error.message, "error");
    } finally {
      if (session === pickerState.session) {
        pickerState.busy = false;
        if (more) more.disabled = false;
      }
    }
  }

  async function select(action, media) {
    const dialog = document.querySelector("#media-library");
    const status = document.querySelector("#media-library-status");
    if (pickerState.selecting) return;
    const generation = pickerState.options?.generation;
    if (typeof generation === "function" && generation() !== pickerState.options.openedAt) {
      setStatus(status, "編輯中的內容已切換，請重新開啟圖片庫。", "error");
      return;
    }
    pickerState.selecting = true;
    const buttons = [...dialog.querySelectorAll(".hk-media-tile button")];
    buttons.forEach((node) => { node.disabled = true; });
    try {
      const result = await action.handler(media);
      if (result !== false) dialog.close();
    } catch (error) {
      setStatus(status, error.message, "error");
    } finally {
      pickerState.selecting = false;
      buttons.forEach((node) => { node.disabled = false; });
    }
  }

  function renderPickerGroups(data) {
    const bar = document.querySelector("#media-library-groups");
    if (!bar) return;
    bar.replaceChildren();
    if (!data?.groups_supported || !Array.isArray(data.groups) || !data.groups.length) {
      bar.hidden = true;
      return;
    }
    const options = [
      { id: "", label: "全部" },
      { id: "ungrouped", label: `未分組 (${data.ungrouped || 0})` },
      ...data.groups.map((g) => ({ id: g.id, label: `${g.name} (${g.count || 0})` })),
    ];
    for (const opt of options) {
      const chip = el("button", { type: "button", class: "hk-tab", "aria-pressed": opt.id === pickerState.groupID ? "true" : "false" }, opt.label);
      chip.addEventListener("click", () => {
        if (pickerState.groupID === opt.id) return;
        pickerState.groupID = opt.id;
        for (const sibling of bar.querySelectorAll("button")) sibling.setAttribute("aria-pressed", String(sibling === chip));
        loadPicker(true);
      });
      bar.append(chip);
    }
    bar.hidden = false;
  }

  // openMediaPicker({ title, actions: [{ label, handler(media), inlineOnly, primary }], generation, imagesOnly })
  function openMediaPicker(options) {
    const dialog = document.querySelector("#media-library");
    if (!dialog || typeof dialog.showModal !== "function") return;
    pickerState.session++;
    pickerState.busy = false;
    pickerState.selecting = false;
    pickerState.groupID = "";
    pickerState.options = { ...options, openedAt: typeof options.generation === "function" ? options.generation() : undefined };
    const title = dialog.querySelector("#media-library-title");
    if (title) title.textContent = options.title || "圖片庫";
    document.querySelector("#media-library-items")?.replaceChildren();
    const searchInput = document.querySelector("#media-library-search");
    if (searchInput) searchInput.value = "";
    const groupBar = document.querySelector("#media-library-groups");
    if (groupBar) {
      groupBar.replaceChildren();
      groupBar.hidden = true;
    }
    if (!dialog.open) dialog.showModal();
    loadPicker(true);
  }

  // ----- Reading policy and partial settings forms ---------------------------

  const readingPolicy = {
    current: null,
    loading: null,
    listeners: new Set(),
    async load(force = false) {
      if (this.current && !force) return this.current;
      if (this.loading) return this.loading;
      this.loading = (async () => {
        try {
          const value = await api("/api/v1/admin/reading-settings");
          if (!value || typeof value !== "object") throw new Error("網站設定暫時無法讀取。");
          this.set(value);
          return value;
        } finally {
          this.loading = null;
        }
      })();
      return this.loading;
    },
    async save(patch) {
      const value = await mutate("/api/v1/admin/reading-settings", { method: "PUT", body: patch });
      this.set(value);
      return value;
    },
    set(value) {
      this.current = value;
      if (value && typeof value === "object") {
        if (value.post_url_prefix) document.body.dataset.postUrlPrefix = value.post_url_prefix;
        if (value.post_slug_mode) document.body.dataset.postSlugMode = value.post_slug_mode;
      }
      for (const listener of this.listeners) {
        try { listener(value); } catch {}
      }
    },
    subscribe(listener) {
      this.listeners.add(listener);
      return () => this.listeners.delete(listener);
    },
  };

  // settingsForm wires one card that edits a subset of a settings object.
  // fields: [{ name, type: "bool"|"int"|"select"|"list"|"text", min, max, label, invert }]
  // source: { load(force) -> Promise<object>, save(patch) -> Promise<object>, subscribe?(fn) }
  function settingsForm(form, { fields, source, savedMessage = "設定已保存。", validate, dirtyBadge, onLoaded, onSync, readError = "設定暫時無法讀取。" }) {
    if (!form) return { ensureLoaded: async () => true };
    if (form.hkSettings) return form.hkSettings;
    const status = form.querySelector("[data-settings-status]") || form.querySelector(".hk-form-status");
    const retry = form.querySelector("[data-settings-retry]");
    const save = form.querySelector("[data-settings-save]") || form.querySelector('[type="submit"]');
    const badge = dirtyBadge || form.querySelector(".hk-badge--warn");
    const controls = () => [...form.querySelectorAll("input, select, textarea, button")].filter((node) => !node.matches("[data-settings-retry]") && !node.dataset.permissionHidden);
    let loaded = false;
    let dirty = false;
    let busy = false;
    let loading = null;
    const control = (name) => form.elements.namedItem(name);
    function disable(value) {
      for (const node of controls()) node.disabled = value;
    }
    function syncDirty(next) {
      dirty = !!next;
      if (badge) badge.hidden = !dirty;
      setDirty(form, dirty);
    }
    function show(value) {
      for (const field of fields) {
        const current = value[field.name];
        if (field.type === "list") {
          if (!Array.isArray(current)) throw new Error(readError);
          for (const node of form.querySelectorAll(`[name="${field.name}"]`)) node.checked = current.includes(node.value);
          continue;
        }
        const node = control(field.name);
        if (!node) continue;
        if (field.type === "bool") node.checked = field.invert ? !current : field.defaultTrue ? current !== false : !!current;
        else if (field.type === "int") {
          if (!Number.isInteger(current) || (field.min !== undefined && current < field.min) || (field.max !== undefined && current > field.max)) throw new Error(readError);
          node.value = String(current);
        } else node.value = current ?? "";
      }
    }
    function collect() {
      const patch = {};
      for (const field of fields) {
        if (field.type === "list") {
          patch[field.name] = [...form.querySelectorAll(`[name="${field.name}"]:checked`)].map((node) => node.value);
          continue;
        }
        const node = control(field.name);
        if (!node) continue;
        if (field.type === "bool") patch[field.name] = field.invert ? !node.checked : node.checked;
        else if (field.type === "int") {
          const number = Number(node.value);
          if (!Number.isInteger(number) || (field.min !== undefined && number < field.min) || (field.max !== undefined && number > field.max)) {
            const range = field.min !== undefined && field.max !== undefined ? `${field.min} 至 ${field.max} 的整數` : "整數";
            throw Object.assign(new Error(`${field.label || "數值"}請填入 ${range}。`), { field: node });
          }
          patch[field.name] = number;
        } else patch[field.name] = node.value;
      }
      return patch;
    }
    async function load(force = false) {
      if (loading) return loading;
      loading = (async () => {
        disable(true);
        if (retry) retry.disabled = true;
        setStatus(status, "正在讀取設定…", "loading");
        try {
          const value = await source.load(force);
          show(value);
          loaded = true;
          disable(false);
          onSync?.();
          syncDirty(false);
          if (retry) { retry.hidden = true; retry.disabled = false; }
          setStatus(status, "");
          onLoaded?.(value);
          return true;
        } catch (error) {
          loaded = false;
          disable(true);
          if (retry) { retry.hidden = false; retry.disabled = false; }
          setStatus(status, error.message || readError, "error");
          return false;
        } finally {
          loading = null;
        }
      })();
      return loading;
    }
    function markDirty(event) {
      if (!loaded || busy || event?.target?.dataset?.settingsIgnore !== undefined) return;
      syncDirty(true);
      setStatus(status, "此卡片有尚未保存的變更。", "dirty");
    }
    form.addEventListener("input", markDirty);
    form.addEventListener("change", markDirty);
    retry?.addEventListener("click", () => load(true));
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (busy || !loaded) return;
      let patch;
      try {
        patch = collect();
        const problem = validate?.(patch, form);
        if (problem) throw new Error(problem);
      } catch (error) {
        setStatus(status, error.message, "error");
        error.field?.focus();
        return;
      }
      busy = true;
      disable(true);
      setStatus(status, "正在保存…", "saving");
      try {
        const value = await source.save(patch);
        if (value && typeof value === "object") show(value);
        syncDirty(false);
        setStatus(status, savedMessage, "saved");
        toast(savedMessage, "success");
      } catch (error) {
        setStatus(status, error.message, "error");
      } finally {
        busy = false;
        disable(!loaded);
        if (loaded) onSync?.();
      }
    });
    source.subscribe?.((value) => {
      if (!loaded || dirty || busy) return;
      try { show(value); onSync?.(); } catch {}
    });
    form.hkSettings = { ensureLoaded: () => (loaded ? Promise.resolve(true) : load(false)), reload: () => load(true), isDirty: () => dirty };
    return form.hkSettings;
  }

  // ----- Pager ----------------------------------------------------------------

  // renderPager(nav, { page, pageSize, total, unit, onPage, info, prev, next })
  function renderPager(nav, { page, pageSize, total, unit = "筆", onPage, info, prev, next }) {
    if (!nav) return;
    const pages = Math.max(1, Math.ceil((total || 0) / (pageSize || 1)));
    nav.hidden = !total;
    const infoNode = info || nav.querySelector(".hk-pager__info");
    if (infoNode) infoNode.textContent = `第 ${page} / ${pages} 頁 · 共 ${total || 0} ${unit}`;
    const prevNode = prev || nav.querySelector(".hk-pager__buttons button:first-child");
    const nextNode = next || nav.querySelector(".hk-pager__buttons button:last-child");
    if (prevNode) {
      prevNode.hidden = false;
      prevNode.disabled = page <= 1;
      prevNode.onclick = () => {
        window.scrollTo({ top: 0, behavior: "auto" });
        const scroller = nav.closest?.(".hk-page");
        if (scroller && scroller.scrollHeight > scroller.clientHeight) scroller.scrollTop = 0;
        onPage?.(page - 1);
      };
    }
    if (nextNode) {
      nextNode.hidden = false;
      nextNode.disabled = page >= pages;
      nextNode.onclick = () => {
        window.scrollTo({ top: 0, behavior: "auto" });
        const scroller = nav.closest?.(".hk-page");
        if (scroller && scroller.scrollHeight > scroller.clientHeight) scroller.scrollTop = 0;
        onPage?.(page + 1);
      };
    }
    return pages;
  }

  function emptyState(node, message, actions = []) {
    if (!node) return;
    const text = node.querySelector(".hk-empty__text");
    if (text) text.textContent = message;
    const holder = node.querySelector(".hk-empty__actions");
    if (holder) holder.replaceChildren(...actions);
    node.hidden = false;
  }

  // On narrow screens a row of status chips scrolls sideways. revealChip brings
  // one chip fully into view; a chip that is already visible leaves the row where
  // it is. The pressed chip is revealed when the address pre-selects the last one,
  // the focused chip when the keyboard reaches one the browser left half hidden.
  function revealChip(group, chip) {
    if (!group || !chip || group.scrollWidth <= group.clientWidth) return;
    const box = group.getBoundingClientRect();
    const at = chip.getBoundingClientRect();
    const edge = 16;
    if (at.left < box.left + edge) group.scrollLeft += at.left - box.left - edge;
    else if (at.right > box.right - edge) group.scrollLeft += at.right - box.right + edge;
  }

  function revealPressed(group) {
    revealChip(group, group?.querySelector('[aria-pressed="true"]'));
  }

  // ----- Shell interactions ---------------------------------------------------

  function closeMenus(except) {
    for (const menu of document.querySelectorAll("details.hk-account[open], details.hk-more[open], details.hk-editor__plugins[open], details.hk-nav-group[open]")) {
      if (menu !== except) menu.open = false;
    }
  }

  function findDirtyViewInSection(section) {
    const dirtyNode = document.querySelector(`#admin-app [data-admin-section="${CSS.escape(section)}"] [data-dirty="true"]`);
    const view = dirtyNode?.closest("[data-admin-view]");
    if (view?.dataset.adminView === "entries/editor") {
      return window.HoshikiAdmin?.editor?.route?.() || null;
    }
    return view?.dataset.adminView || null;
  }

  function placeNavMenu(group) {
    const trigger = group?.querySelector(":scope > summary");
    const menu = group?.querySelector(":scope > .hk-nav-group__menu");
    if (!trigger || !menu) return;
    const rect = trigger.getBoundingClientRect();
    const width = menu.offsetWidth || 180;
    const left = Math.round(Math.min(Math.max(8, rect.left), Math.max(8, window.innerWidth - width - 8)));
    menu.style.setProperty("--hk-nav-menu-left", left + "px");
    menu.style.setProperty("--hk-nav-menu-top", Math.round(rect.bottom + 4) + "px");
  }

  function bindShell() {
    const navBar = document.querySelector(".hk-nav");
    navBar?.addEventListener("wheel", (event) => {
      if (!navBar || navBar.scrollWidth <= navBar.clientWidth) return;
      if (Math.abs(event.deltaY) > Math.abs(event.deltaX)) {
        navBar.scrollLeft += event.deltaY;
        event.preventDefault();
      }
    }, { passive: false });
    const closeNavGroups = () => {
      for (const group of document.querySelectorAll("details.hk-nav-group[open]")) group.open = false;
    };
    navBar?.addEventListener("scroll", closeNavGroups, { passive: true });
    window.addEventListener("resize", closeNavGroups);
    for (const group of document.querySelectorAll("details.hk-nav-group")) {
      const summary = group.querySelector(":scope > summary");
      let hoverTimer = 0;
      group.addEventListener("toggle", () => {
        if (group.open) {
          closeMenus(group);
          placeNavMenu(group);
        } else {
          delete group.dataset.hoverOpen;
          clearTimeout(hoverTimer);
        }
      });
      summary?.addEventListener("click", (event) => {
        if (group.open && group.dataset.hoverOpen === "true") {
          event.preventDefault();
          delete group.dataset.hoverOpen;
        } else {
          placeNavMenu(group);
        }
      });
      group.addEventListener("pointerenter", (event) => {
        if (event.pointerType !== "mouse") return;
        clearTimeout(hoverTimer);
        if (!group.open) {
          placeNavMenu(group);
          group.dataset.hoverOpen = "true";
          group.open = true;
        }
      });
      group.addEventListener("pointerleave", (event) => {
        if (event.pointerType !== "mouse") return;
        clearTimeout(hoverTimer);
        hoverTimer = setTimeout(() => {
          if (group.dataset.hoverOpen === "true") group.open = false;
        }, 250);
      });
      group.addEventListener("focusout", (event) => {
        if (group.open && !group.contains(event.relatedTarget)) group.open = false;
      });
      group.addEventListener("keydown", (event) => {
        if (!group.open) return;
        const items = [...group.querySelectorAll('[role="menuitem"]')];
        if (!items.length) return;
        const idx = items.indexOf(document.activeElement);
        if (event.key === "ArrowDown") {
          event.preventDefault();
          items[(idx + 1) % items.length].focus();
        } else if (event.key === "ArrowUp") {
          event.preventDefault();
          items[(idx - 1 + items.length) % items.length].focus();
        } else if (event.key === "Home") {
          event.preventDefault();
          items[0].focus();
        } else if (event.key === "End") {
          event.preventDefault();
          items[items.length - 1].focus();
        }
      });
    }
    document.addEventListener("click", (event) => {
      const open = event.target.closest?.("details.hk-account, details.hk-more, details.hk-editor__plugins, details.hk-nav-group");
      closeMenus(open);
      if (event.target.closest?.(".hk-menu__item")) closeMenus();
      const skip = event.target.closest?.("a.hk-skip");
      if (skip && !event.defaultPrevented && event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) {
        event.preventDefault();
        document.querySelector("#hk-main")?.focus();
        return;
      }
      const link = event.target.closest?.('a[href^="#/"]');
      if (link && !event.defaultPrevented && event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) {
        let targetHref = link.getAttribute("href");
        const sectionID = link.dataset.adminSectionLink;
        if (sectionID && link.dataset.unsaved === "true") {
          const dirtyRoute = findDirtyViewInSection(sectionID);
          if (dirtyRoute) {
            event.preventDefault();
            const targetHash = "#/" + dirtyRoute;
            if (targetHash === location.hash) render({ focus: true });
            else navigate(dirtyRoute);
            return;
          }
        }
        if (targetHref === location.hash) {
          event.preventDefault();
          render({ focus: true });
        } else {
          const parsed = parseHash(targetHref);
          const resolved = resolve(parsed);
          const leavingView = currentView && views.get(currentView);
          if (leavingView?.canLeave && resolved.route && resolved.route !== currentView) {
            event.preventDefault();
            const serial = renderSerial;
            Promise.resolve(leavingView.canLeave(context(currentView, currentRoute))).then((allowed) => {
              if (serial !== renderSerial || allowed === false) return;
              preCheckedLeaveForHash = "#/" + resolved.canonical;
              pendingFocus = true;
              forwardNav = true;
              location.hash = targetHref;
            });
          } else {
            pendingFocus = true;
            forwardNav = true;
          }
        }
      }
    });
    document.addEventListener("focusin", (event) => {
      const chip = event.target;
      const group = chip.closest?.(".hk-tabs");
      if (group && chip !== group) revealChip(group, chip);
    });
    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        const open = document.querySelector("details.hk-account[open], details.hk-more[open], details.hk-editor__plugins[open], details.hk-nav-group[open]");
        if (open) {
          open.open = false;
          open.querySelector("summary")?.focus();
        }
      } else if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "s") {
        if (currentView === "entries/editor" || document.querySelector("dialog[open]")) return;
        const activeRoot = currentView ? viewElement(currentView) : null;
        if (!activeRoot) return;
        const saveBtn = activeRoot.querySelector('.hk-savebar button[type="submit"]:not(:disabled), .hk-savebar .hk-btn--primary:not(:disabled), form [data-settings-save]:not(:disabled)');
        if (!saveBtn) return;
        event.preventDefault();
        saveBtn.click();
      }
    });
    window.addEventListener("popstate", () => { popstateNav = true; });
    window.addEventListener("hashchange", () => {
      const focus = pendingFocus;
      pendingFocus = false;
      render({ focus });
    });
    window.addEventListener("beforeunload", (event) => {
      if (!leaving && hasUnsaved()) {
        event.preventDefault();
        event.returnValue = "";
      }
    });
    document.addEventListener("hoshiki:unauthorized", showSessionExpired);
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") checkSession();
    });
    window.addEventListener("focus", checkSession);
    document.querySelector("[data-session-relogin]")?.addEventListener("click", (event) => {
      runHooks(reloginHooks);
      runHooks(leaveHooks);
      leaving = true;
      event.currentTarget.href = reloginURL();
    });
    document.querySelector("[data-session-relogin-tab]")?.addEventListener("click", () => runHooks(reloginHooks));
    const logout = document.querySelector("#logout");
    logout?.addEventListener("click", async () => {
      for (const guard of logoutGuards) {
        if ((await guard()) === false) return;
      }
      if (
        hasUnsaved() &&
        !(await uiConfirm({
          title: "確定登出",
          message: "還有尚未保存的設定，登出後將失去這些變更。確定登出？",
          confirmLabel: "確定登出",
          tone: "danger",
        }))
      ) {
        return;
      }
      logout.disabled = true;
      try {
        await signOut("/", () => {
          leaving = true;
          runHooks(leaveHooks);
        });
      } catch (error) {
        toast(error.message, "error");
      } finally {
        logout.disabled = false;
      }
    });
    document.querySelector("#media-library-close")?.addEventListener("click", () => document.querySelector("#media-library")?.close());
    document.querySelector("#media-library-more")?.addEventListener("click", () => loadPicker(false));
    const pickerSearch = document.querySelector("#media-library-search");
    let pickerSearchTimer = null;
    pickerSearch?.addEventListener("input", () => {
      clearTimeout(pickerSearchTimer);
      pickerSearchTimer = setTimeout(() => loadPicker(true), 250);
    });
    const pickerUploadBtn = document.querySelector("#media-library-upload");
    const pickerFileInput = document.querySelector("#media-library-file");
    pickerUploadBtn?.addEventListener("click", () => pickerFileInput?.click());
    pickerFileInput?.addEventListener("change", async (event) => {
      const file = event.target.files?.[0];
      event.target.value = "";
      if (!file) return;
      const status = document.querySelector("#media-library-status");
      if (pickerUploadBtn) pickerUploadBtn.disabled = true;
      setStatus(status, "正在上傳圖片…", "loading");
      try {
        const body = new FormData();
        body.append("file", file);
        if (pickerState.groupID && pickerState.groupID !== "ungrouped") body.append("group_id", pickerState.groupID);
        const uploaded = await mutate("/api/v1/admin/media", { method: "POST", body });
        toast(`已上傳「${uploaded.name || file.name}」。`, "success");
        await loadPicker(true);
      } catch (error) {
        setStatus(status, error.message || "上傳失敗。", "error");
      } finally {
        if (pickerUploadBtn) pickerUploadBtn.disabled = false;
      }
    });
  }
  let pendingFocus = false;

  async function start() {
    if (started) return;
    started = true;
    const gate = document.querySelector("#admin-gate");
    const app = document.querySelector("#admin-app");
    bindShell();
    identityLoaded ||= loadIdentity();
    const current = await identityLoaded;
    if (!current?.authenticated) {
      if (gate) {
        gate.textContent = current?.unavailable ? "目前無法確認登入狀態，請稍後重新整理。" : "登入狀態已結束，請重新登入。";
        if (!current?.unavailable) gate.append(" ", el("a", { class: "hk-btn hk-btn--primary hk-btn--sm", href: reloginURL() }, "重新登入"));
      }
      return;
    }
    applyPermissions(document);
    if (gate) gate.hidden = true;
    if (app) app.hidden = false;
    try {
      const savedHash = sessionStorage.getItem(RETURN_HASH_KEY);
      if (savedHash && savedHash.startsWith("#/")) {
        sessionStorage.removeItem(RETURN_HASH_KEY);
        if (!location.hash || location.hash === "#" || location.hash === "#/") {
          history.replaceState(null, "", savedHash);
        }
      }
    } catch {}
    await render({ focus: false });
  }

  window.HoshikiAdmin = {
    registerView(route, handlers) {
      views.set(route, { ...handlers });
      // A view registered after the router started is initialized when shown.
      if (started && currentView === route) render({ focus: false });
    },
    registerAlias(route, resolver) {
      routeAliases.set(route, resolver);
    },
    navigate,
    replaceRoute,
    render: () => render({ focus: false }),
    currentRoute: () => currentRoute,
    onLogout: (guard) => logoutGuards.push(guard),
    onRelogin: (hook) => reloginHooks.push(hook),
    // Runs right before the page leaves on purpose (signed out, re-login here).
    onLeave: (hook) => leaveHooks.push(hook),
    isLeaving: () => leaving,
    sessionExpired: showSessionExpired,
    el,
    icon,
    button: adminButton,
    setStatus,
    toast,
    notify,
    confirm: uiConfirm,
    prompt: uiPrompt,
    alert: uiAlert,
    can,
    canAny,
    applyPermissions,
    setDirty,
    hasUnsaved,
    refreshUnsaved,
    formatDate,
    formatDateTime,
    formatRelative,
    formatBytes,
    mediaThumb,
    openMediaPicker,
    readingPolicy,
    settingsForm,
    renderPager,
    emptyState,
    revealPressed,
    start,
    // Set by admin-entries.js: { active(), insertMedia(media), chooseCover(media), route() }
    editor: null,
  };

  // Deferred section scripts run after this file; DOMContentLoaded fires once
  // all of them have registered their views.
  if (document.readyState === "complete") queueMicrotask(start);
  else document.addEventListener("DOMContentLoaded", start, { once: true });
})();
