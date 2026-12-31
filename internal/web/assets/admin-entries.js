// Hoshiki admin: 文章與頁面. Entry lists (posts, pages), the full-width editor
// and the category manager. Views register with window.HoshikiAdmin (admin.js);
// reads use api(), writes use mutate() or idempotent api() calls from site.js.
(() => {
  "use strict";

  const A = window.HoshikiAdmin;
  if (!A) return;

  const { el } = A;
  const one = (selector, root = document) => (root ? root.querySelector(selector) : null);
  const all = (selector, root = document) => (root ? [...root.querySelectorAll(selector)] : []);
  const INLINE_MIME = ["image/jpeg", "image/png", "image/gif", "image/webp"];
  const STATUS_LABELS = { published: "已發佈", scheduled: "定時發佈", draft: "草稿", trash: "垃圾桶" };
  const KIND_WORD = { post: "文章", page: "頁面" };
  const BUILTIN_TEMPLATES = [
    ["builtin-home", "首頁"],
    ["builtin-archive", "歸檔"],
    ["builtin-friends", "友鏈"],
    ["builtin-about", "關於"],
    ["builtin-section", "分類／板塊"],
    ["wide", "寬版"],
    ["landing", "封面頁"],
  ];

  function optional(name) {
    const fn = globalThis[name];
    return typeof fn === "function" ? fn : null;
  }

  function memberID() {
    try {
      return identity?.member_id || "";
    } catch {
      return "";
    }
  }

  function dispatchInput(field) {
    field.dispatchEvent(new Event("input", { bubbles: true }));
    field.focus({ preventScroll: true });
  }

  function slugify(value) {
    return String(value || "")
      .trim()
      .toLowerCase()
      .replace(/\s+/g, "-")
      .replace(/[^\p{L}\p{N}_-]+/gu, "")
      .replace(/-+/g, "-")
      .replace(/^-|-$/g, "");
  }

  function publicURL(item) {
    if (!item) return "";
    if (item.kind === "page") return item.slug ? "/" + encodeURIComponent(item.slug) : "";
    if (item.legacy_id) return "/archives/" + encodeURIComponent(item.legacy_id) + "/";
    const raw = String(A.readingPolicy?.current?.post_url_prefix || document.body.dataset.postUrlPrefix || "posts")
      .trim()
      .replace(/^\/+|\/+$/g, "")
      .toLowerCase() || "posts";
    const prefix = raw.split("/").filter(Boolean).map(encodeURIComponent).join("/");
    return item.slug ? "/" + prefix + "/" + encodeURIComponent(item.slug) : "";
  }

  function isPublicPublished(item) {
    return !!item && item.status === "published" && (item.visibility || "public") === "public" && !!publicURL(item);
  }

  function hasUnpublishedChanges(item) {
    return !!item && item.status === "published" && !!item.working_revision_id && !!item.published_revision_id && item.working_revision_id !== item.published_revision_id;
  }

  function errorText(error, fallback = "目前無法完成操作，請稍後重試。") {
    if (error?.status === 401) return "登入狀態已結束，請重新登入後再試。";
    return error?.message || fallback;
  }

  function fillSelect(select, options, selected) {
    if (!select) return;
    const settingOptions = optional("settingOptions");
    if (settingOptions) {
      settingOptions(select, options, selected);
      return;
    }
    select.replaceChildren(...options.map(([value, label]) => el("option", { value }, label)));
    select.value = options.some(([value]) => value === selected) ? selected : options[0]?.[0] ?? "";
  }

  // ----- Shared caches ----------------------------------------------------------

  const categories = {
    items: new Map(),
    loaded: false,
    loading: null,
    countsKnown: false,
    listeners: new Set(),
    key(item) {
      return item?.id || item?.slug || item?.name || "";
    },
    list() {
      return [...this.items.values()];
    },
    find(token) {
      const clean = String(token || "").trim();
      if (!clean) return null;
      if (this.items.has(clean)) return this.items.get(clean);
      for (const item of this.items.values()) {
        if (item.slug === clean || item.name === clean) return item;
      }
      return null;
    },
    merge(items = [], { counts = false } = {}) {
      let changed = false;
      for (const item of items || []) {
        if (!item || item.kind !== "category" || !item.name) continue;
        const key = this.key(item);
        if (!key) continue;
        const existing = this.items.get(key);
        const count = counts ? Number(item.count) || 0 : existing?.count;
        if (!existing || (!existing.id && item.id) || existing.name !== item.name || existing.count !== count) {
          this.items.set(key, {
            id: item.id || existing?.id || "",
            kind: "category",
            name: item.name,
            slug: item.slug || existing?.slug || item.name,
            parent_id: item.parent_id || existing?.parent_id || "",
            count,
          });
          changed = true;
        }
      }
      if (changed) this.notify();
      return changed;
    },
    notify() {
      const list = this.list();
      for (const listener of this.listeners) {
        try {
          listener(list);
        } catch {}
      }
    },
    subscribe(listener) {
      this.listeners.add(listener);
      return () => this.listeners.delete(listener);
    },
    async load(force = false) {
      if (this.loaded && !force) return this.list();
      if (this.loading) return this.loading;
      this.loading = (async () => {
        try {
          const result = await api("/api/v1/admin/categories");
          if (Array.isArray(result?.items)) {
            this.countsKnown = this.countsKnown || result.items.some((item) => item && item.count !== undefined);
            this.merge(result.items, { counts: true });
          }
          this.loaded = true;
          this.notify();
          return this.list();
        } finally {
          this.loading = null;
        }
      })();
      return this.loading;
    },
  };

  const tags = {
    items: new Map(),
    loaded: false,
    loading: null,
    listeners: new Set(),
    key(item) {
      return String(item?.name || item?.slug || "").trim().toLowerCase();
    },
    list() {
      return [...this.items.values()].sort((a, b) => (Number(b.count) || 0) - (Number(a.count) || 0) || String(a.name || "").localeCompare(String(b.name || ""), "zh-Hant"));
    },
    find(token) {
      const clean = String(token || "").trim();
      if (!clean) return null;
      const lower = clean.toLowerCase();
      if (this.items.has(lower)) return this.items.get(lower);
      for (const item of this.items.values()) {
        if (String(item.slug || "").toLowerCase() === lower || String(item.name || "").toLowerCase() === lower) return item;
      }
      return null;
    },
    merge(items = [], { counts = false } = {}) {
      let changed = false;
      for (const item of items || []) {
        if (!item || item.kind !== "tag" || !item.name) continue;
        const key = this.key(item);
        if (!key) continue;
        const existing = this.items.get(key);
        const count = counts ? Number(item.count) || 0 : existing?.count;
        if (!existing || (!existing.id && item.id) || existing.name !== item.name || existing.count !== count) {
          this.items.set(key, {
            id: item.id || existing?.id || "",
            kind: "tag",
            name: item.name,
            slug: item.slug || existing?.slug || item.name,
            count,
          });
          changed = true;
        }
      }
      if (changed) this.notify();
      return changed;
    },
    notify() {
      const list = this.list();
      for (const listener of this.listeners) {
        try {
          listener(list);
        } catch {}
      }
    },
    subscribe(listener) {
      this.listeners.add(listener);
      return () => this.listeners.delete(listener);
    },
    async load(force = false) {
      if (this.loaded && !force) return this.list();
      if (this.loading) return this.loading;
      this.loading = (async () => {
        try {
          const result = await api("/api/v1/admin/taxonomies");
          if (Array.isArray(result?.categories)) {
            categories.countsKnown = categories.countsKnown || result.categories.some((item) => item && item.count !== undefined);
            categories.merge(result.categories, { counts: true });
            categories.loaded = true;
          }
          const tagItems = Array.isArray(result?.tags) ? result.tags : Array.isArray(result?.items) ? result.items.filter((item) => item?.kind === "tag") : [];
          this.merge(tagItems, { counts: true });
          this.loaded = true;
          this.notify();
          return this.list();
        } catch {
          return this.list();
        } finally {
          this.loading = null;
        }
      })();
      return this.loading;
    },
  };

  const pageTemplates = {
    items: BUILTIN_TEMPLATES.map(([id, name]) => ({ id, name })),
    loaded: false,
    loading: null,
    listeners: new Set(),
    name(id) {
      if (!id) return "一般頁面";
      return this.items.find((item) => item.id === id)?.name || id;
    },
    subscribe(listener) {
      this.listeners.add(listener);
    },
    async load() {
      if (this.loaded) return this.items;
      if (this.loading) return this.loading;
      this.loading = (async () => {
        try {
          const result = await api("/api/v1/admin/page-templates");
          if (Array.isArray(result?.items)) {
            this.items = result.items;
            this.loaded = true;
            for (const listener of this.listeners) {
              try {
                listener(this.items);
              } catch {}
            }
          }
        } catch {
        } finally {
          this.loading = null;
        }
        return this.items;
      })();
      return this.loading;
    },
  };

  // ----- Lists --------------------------------------------------------------------

  const listControllers = new Set();
  let editorApi = null;

  // Marks every list stale; visible lists reload now, hidden ones on next show.
  function invalidateLists({ counts = true } = {}) {
    const jobs = [];
    for (const controller of listControllers) jobs.push(controller.invalidate({ counts }));
    return Promise.all(jobs);
  }

  function notifyEditorState() {
    for (const controller of listControllers) controller.syncEditorState();
  }

  function createList(root) {
    const kind = root.dataset.entryList === "page" ? "page" : "post";
    const word = KIND_WORD[kind];
    const tabs = one("[data-entry-status-tabs]", root);
    const scopeGroup = one("[data-entry-scope]", root);
    const scopeNote = one("[data-entry-scope-note]", root);
    const filters = one("[data-entry-filters]", root);
    const rows = one("tbody[data-entry-rows]", root);
    const table = one("[data-entry-table]", root);
    const empty = one("[data-entry-empty]", root);
    const pager = one("[data-entry-pager]", root);
    const statusNode = one("[data-entry-status]", root);
    const resume = one("[data-editor-resume]", root);
    const resumeText = one("[data-editor-resume-text]", root);
    const resumeLink = one("[data-editor-resume-link]", root);
    const authorHead = one('th[data-col="author"]', root);
    const authorFilterWrap = one("[data-entry-author-filter]", filters);
    const authorFilter = filters?.elements.namedItem("author") || null;
    const categoryFilter = kind === "post" ? filters?.elements.namedItem("category") : null;
    const state = {
      status: "active",
      scope: "all",
      page: 1,
      generation: 0,
      loaded: false,
      stale: false,
      countsStale: true,
      visible: false,
      supportsActive: true,
      supportsScope: true,
      items: [],
    };
    let searchTimer = null;
    let routeKey = "";

    const canViewAll = () => A.can("entries.edit_all");
    if (scopeNote) scopeNote.hidden = canViewAll();
    if (!canViewAll()) state.scope = "mine";

    function setPressed(group, attribute, value) {
      for (const node of all(`[${attribute}]`, group)) node.setAttribute("aria-pressed", node.getAttribute(attribute) === value ? "true" : "false");
      // The status chips scroll sideways on narrow screens.
      A.revealPressed?.(group);
    }

    function filterValues() {
      const values = {};
      if (!filters) return values;
      for (const name of ["q", "author", "category", "pinned", "sort", "limit"]) {
        const control = filters.elements.namedItem(name);
        if (control) values[name] = String(control.value || "").trim();
      }
      return values;
    }

    function hasActiveFilter() {
      const values = filterValues();
      return !!(values.q || values.author || values.category || values.pinned || values.sort);
    }

    function showAuthor() {
      return canViewAll() && state.scope !== "mine" && state.serverScope !== "mine";
    }

    function mergeAuthors(items = [], serverAuthors = null) {
      if (!state.authors) state.authors = new Map();
      if (Array.isArray(serverAuthors)) {
        state.authors.clear();
        for (const item of serverAuthors) {
          if (item?.id) state.authors.set(item.id, { id: item.id, display_name: item.display_name || item.id, count: item.count });
        }
      } else {
        for (const item of items) {
          if (item?.author_id && !state.authors.has(item.author_id)) {
            state.authors.set(item.author_id, { id: item.author_id, display_name: item.author_name || item.author_id });
          }
        }
      }
      renderAuthorFilter([...state.authors.values()]);
    }

    function renderAuthorFilter(authors) {
      if (!authorFilterWrap || !authorFilter) return;
      const list = Array.isArray(authors) ? authors : state.authors ? [...state.authors.values()] : [];
      const visible = showAuthor() && list.length > 0;
      authorFilterWrap.hidden = !visible;
      if (!visible) {
        if (!showAuthor()) authorFilter.value = "";
        return;
      }
      const selected = authorFilter.value;
      const options = [["", "所有作者"], ...list.map((item) => [item.id, item.display_name + (item.count ? `（${item.count}）` : "")])];
      if (selected && !options.some(([value]) => value === selected)) options.push([selected, selected]);
      fillSelect(authorFilter, options, selected);
    }

    function renderCategoryFilter() {
      if (!categoryFilter) return;
      let selected = categoryFilter.value;
      const list = categories.list();
      const options = [["", "所有分類"], ...list.map((item) => [item.id || item.slug, item.name])];
      if (selected && !options.some(([value]) => value === selected)) {
        const match = categories.find(selected);
        if (match) selected = match.id || match.slug;
        else options.push([selected, selected]);
      }
      fillSelect(categoryFilter, options, selected);
    }

    function selectCategory(token) {
      if (!categoryFilter) return;
      const match = categories.find(token);
      const value = match ? match.id || match.slug : token;
      if (value && ![...categoryFilter.options].some((opt) => opt.value === value)) {
        categoryFilter.append(el("option", { value }, match?.name || token));
      }
      categoryFilter.value = value;
    }

    function applyRouteQuery(query) {
      if (!query || !filters) return false;
      const keys = ["q", "author", "category", "pinned", "sort"];
      const values = keys.map((name) => String(query.get(name) || "").trim());
      const key = values.join("\n");
      if (!values.some(Boolean) || key === routeKey) return false;
      routeKey = key;
      const [q, author, category, pinned, sort] = values;
      const setControl = (name, val) => {
        const ctrl = filters.elements.namedItem(name);
        if (ctrl) ctrl.value = val;
      };
      setControl("q", q);
      setControl("author", author);
      setControl("pinned", pinned);
      setControl("sort", sort);
      if (category) selectCategory(category);
      else if (categoryFilter) categoryFilter.value = "";
      state.status = "active";
      setPressed(tabs, "data-status", "active");
      return true;
    }

    function renderCounts(counts) {
      for (const node of all(".hk-count[data-count]", tabs)) {
        const value = counts ? counts[node.dataset.count] : undefined;
        if (value === undefined || value === null) {
          node.hidden = true;
          node.textContent = "";
        } else {
          node.hidden = false;
          node.textContent = String(value);
        }
      }
    }

    function markCurrent() {
      const current = editorApi?.currentID?.() || "";
      for (const row of all("tr[data-entry-id]", rows)) {
        if (current && row.dataset.entryId === current) row.dataset.current = "true";
        else delete row.dataset.current;
      }
    }

    function syncEditorState() {
      markCurrent();
      if (!resume) return;
      const info = editorApi?.active?.() ? editorApi.summary() : null;
      const active = !!info && !info.pristine;
      resume.hidden = !active;
      if (!active) return;
      const label = info.title || (info.kind === "page" ? "未命名頁面" : "未命名文章");
      if (resumeText) resumeText.textContent = "正在編輯：〈" + label + "〉" + (info.dirty ? "（尚未保存）" : "");
      if (resumeLink) resumeLink.setAttribute("href", "#/" + A.editor.route());
    }

    function categoryText(item) {
      const names = (item.taxonomies || []).filter((term) => term.kind === "category").map((term) => term.name).filter(Boolean);
      return names.length ? names.join("、") : "—";
    }

    function renderRows(items) {
      const author = showAuthor();
      if (authorHead) authorHead.hidden = !author;
      rows.replaceChildren();
      for (const item of items) {
        const id = item.id;
        const status = item.status || "draft";
        const title = item.title || (kind === "page" ? "未命名頁面" : "未命名文章");
        const editHref = "#/entries/edit/" + encodeURIComponent(id);
        const sub = el("span", { class: "hk-cell-sub" }, el("span", { class: "hk-mono" }, "/" + (item.slug || "")));
        if (Number(item.pinned) > 0) {
          sub.append(" ", el("span", { class: "hk-badge hk-badge--pin" }, Number(item.pinned) > 1 ? "置頂 " + item.pinned : "置頂"));
        }
        if (Number(item.priority)) {
          sub.append(" ", el("span", { class: "hk-badge hk-badge--priority" }, "優先級 " + item.priority));
        }
        if (item.visibility === "private") sub.append(" ", el("span", { class: "hk-badge hk-badge--muted" }, "私人"));
        const actions = el("div", { class: "hk-row-actions" });
        if (status === "trash" && A.can("entries.publish")) {
          actions.append(
            A.button(
              "還原",
              async () => {
                try {
                  await mutate("/api/v1/admin/entries/" + encodeURIComponent(id) + "/restore", {
                    method: "POST",
                    body: { revision: item.revision },
                    key: crypto.randomUUID(),
                  });
                  A.toast("已還原〈" + title + "〉。", "success");
                  await invalidateLists({ counts: true });
                } catch (error) {
                  A.toast(errorText(error), "error");
                }
              },
              { size: "sm" },
            ),
          );
        }
        actions.append(el("a", { class: "hk-btn hk-btn--sm", href: editHref }, "編輯"));
        if (status === "trash" && A.can("entries.publish")) {
          actions.append(
            A.button(
              "永久刪除",
              async () => {
                const confirmed = await A.confirm({
                  title: "永久刪除" + word,
                  message: "確定永久刪除〈" + title + "〉？刪除後無法復原，這篇" + word + "的修訂紀錄與所有留言將一併清除。",
                  confirmLabel: "永久刪除",
                  cancelLabel: "取消",
                  tone: "danger",
                });
                if (!confirmed) return;
                try {
                  await mutate("/api/v1/admin/entries/" + encodeURIComponent(id), {
                    method: "DELETE",
                    key: crypto.randomUUID(),
                  });
                  try {
                    localStorage.removeItem("hoshiki:admin:draft:" + memberID() + ":entry:" + id);
                  } catch {}
                  editorApi?.clearIfCurrent?.(id);
                  A.toast("已永久刪除〈" + title + "〉。", "success");
                  await invalidateLists({ counts: true });
                } catch (error) {
                  A.toast(errorText(error), "error");
                }
              },
              { size: "sm", variant: "danger" },
            ),
          );
        }
        if (isPublicPublished(item)) {
          actions.append(el("a", { class: "hk-btn hk-btn--sm hk-btn--ghost", href: publicURL(item), target: "_blank", rel: "noopener" }, "檢視"));
        } else if (status !== "trash") {
          actions.append(el("a", { class: "hk-btn hk-btn--sm hk-btn--ghost", href: "/admin/preview/entry/" + encodeURIComponent(id), target: "_blank", rel: "noopener", title: "在新分頁預覽公開版" }, "預覽"));
        }
        const updated = status === "scheduled" && item.published_at ? item.published_at : item.updated_at || item.published_at;
        const statusCell = el("td", { class: "hk-col-status", "data-label": "狀態" }, el("span", { class: "hk-badge", dataset: { status } }, STATUS_LABELS[status] || status));
        if (status === "scheduled" && item.published_at) {
          statusCell.append(" ", el("span", { class: "hk-cell-sub" }, A.formatDateTime(item.published_at)));
        }
        if (hasUnpublishedChanges(item)) {
          statusCell.append(" ", el("span", { class: "hk-badge hk-badge--warn" }, "有未發佈修改"));
        }
        const authorCell = el("td", { class: "hk-col-author", "data-label": "作者", "data-col": "author", hidden: !author });
        if (item.author_name && item.author_key && /^[a-zA-Z0-9_-]{8,64}$/.test(item.author_key)) {
          authorCell.append(el("a", { class: "hk-link", href: "/people/" + encodeURIComponent(item.author_key), target: "_blank", rel: "noopener" }, item.author_name));
        } else {
          authorCell.textContent = item.author_name || "—";
        }
        const row = el(
          "tr",
          { dataset: { entryId: id, entryStatus: status } },
          el("td", { class: "hk-col-title", "data-label": "標題" }, el("a", { class: "hk-cell-title", href: editHref }, title), sub),
          statusCell,
          authorCell,
          el("td", { class: "hk-col-meta", "data-label": kind === "page" ? "樣板" : "分類" }, kind === "page" ? pageTemplates.name(item.page_template) : categoryText(item)),
          el("td", { class: "hk-col-date", "data-label": "更新" }, el("time", { datetime: updated || "", title: A.formatDateTime(updated) }, A.formatRelative(updated))),
          el("td", { class: "hk-col-actions", "data-label": "操作" }, actions),
        );
        row.addEventListener("click", (event) => {
          if (event.defaultPrevented || event.button !== 0) return;
          if (event.target.closest("a, button, input, select, textarea, label, summary")) return;
          const selection = window.getSelection?.();
          if (selection && String(selection).trim()) return;
          A.navigate("entries/edit/" + id);
        });
        rows.append(row);
      }
      markCurrent();
    }

    function renderEmpty() {
      if (!empty) return;
      if (hasActiveFilter()) {
        A.emptyState(empty, `找不到符合篩選條件的${word}。`, [A.button("清除篩選", clearFilters, { size: "sm" })]);
        return;
      }
      const messages = {
        active: `目前還沒有${word}。`,
        published: `還沒有已發佈的${word}。`,
        scheduled: `目前沒有排程定時發佈的${word}。`,
        draft: `沒有${word}草稿。`,
        trash: "垃圾桶是空的。",
      };
      const actions = [];
      if (state.status !== "trash" && A.can("entries.create")) actions.push(el("a", { class: "hk-btn hk-btn--primary hk-btn--sm", href: "#/entries/new/" + kind }, "新增" + word));
      A.emptyState(empty, messages[state.status] || messages.active, actions);
    }

    function clearFilters() {
      filters?.reset();
      if (state.status !== "active") {
        state.status = "active";
        setPressed(tabs, "data-status", "active");
      }
      load(1);
    }

    async function request(withCounts) {
      const values = filterValues();
      const params = new URLSearchParams({ kind });
      if (state.status !== "active" || state.supportsActive) params.set("status", state.status);
      if (canViewAll() && state.supportsScope && state.scope === "mine") params.set("scope", "mine");
      if (values.q) params.set("q", values.q);
      if (showAuthor() && values.author) params.set("author", values.author);
      if (values.category) params.set("category", values.category);
      if (values.pinned) params.set("pinned", values.pinned);
      if (values.sort) params.set("sort", values.sort);
      if (values.limit) params.set("limit", values.limit);
      if (state.page > 1) params.set("page", String(state.page));
      if (withCounts) params.set("counts", "1");
      try {
        return await api("/api/v1/admin/entries?" + params);
      } catch (error) {
        if ((error.status === 422 || error.status === 400) && (params.get("status") === "active" || params.has("scope"))) {
          if (params.get("status") === "active") state.supportsActive = false;
          if (params.has("scope")) {
            // This server cannot narrow the list; the switch would only mislead.
            state.supportsScope = false;
            state.scope = "all";
            if (scopeGroup) {
              setPressed(scopeGroup, "data-scope", "all");
              scopeGroup.hidden = true;
            }
          }
          params.delete("scope");
          if (params.get("status") === "active") params.delete("status");
          return api("/api/v1/admin/entries?" + params);
        }
        throw error;
      }
    }

    async function load(page = state.page, { counts = false } = {}) {
      clearTimeout(searchTimer);
      state.page = Math.max(1, page || 1);
      const generation = ++state.generation;
      const withCounts = counts || state.countsStale || !state.loaded;
      root.setAttribute("aria-busy", "true");
      table?.setAttribute("aria-busy", "true");
      A.setStatus(statusNode, "正在載入" + word + "…", "loading");
      let data;
      try {
        data = await request(withCounts);
      } catch (error) {
        if (generation !== state.generation) return;
        root.removeAttribute("aria-busy");
        table?.removeAttribute("aria-busy");
        A.setStatus(statusNode, "無法載入" + word + "列表：" + errorText(error), "error");
        statusNode?.append(" ", A.button("重試", () => load(state.page, { counts: withCounts }), { size: "sm" }));
        if (!state.loaded) {
          rows.replaceChildren();
          if (empty) empty.hidden = true;
          if (pager) pager.hidden = true;
        }
        return;
      }
      if (generation !== state.generation) return;
      if (data?.taxonomies) {
        categories.merge(data.taxonomies);
        tags.merge(data.taxonomies);
      }
      const items = Array.isArray(data?.items) ? data.items : [];
      const total = data?.total ?? items.length;
      const pageSize = data?.page_size || Number(filterValues().limit) || 20;
      const lastPage = Math.max(1, Math.ceil(total / pageSize));
      if (state.page > lastPage) {
        state.page = lastPage;
        return load(lastPage, { counts: withCounts });
      }
      state.serverScope = data?.scope === "mine" || data?.scope === "all" ? data.scope : "";
      state.hasMoreAuthors = total > items.length;
      mergeAuthors(items, data?.authors);
      state.loaded = true;
      state.stale = false;
      if (withCounts) state.countsStale = false;
      state.items = items;
      if (data?.counts) renderCounts(data.counts);
      else if (withCounts) renderCounts(null);
      root.removeAttribute("aria-busy");
      table?.removeAttribute("aria-busy");
      renderRows(items);
      if (table) table.hidden = !items.length;
      if (items.length) {
        if (empty) empty.hidden = true;
      } else renderEmpty();
      A.renderPager(pager, { page: state.page, pageSize, total, unit: kind === "page" ? "個頁面" : "篇", onPage: (next) => load(next) });
      for (const node of all(".hk-pager__buttons button", pager)) node.hidden = lastPage <= 1;
      A.setStatus(statusNode, "");
    }

    tabs?.addEventListener("click", (event) => {
      const chip = event.target.closest("[data-status]");
      if (!chip || !tabs.contains(chip)) return;
      state.status = chip.dataset.status;
      setPressed(tabs, "data-status", state.status);
      load(1);
    });
    scopeGroup?.addEventListener("click", (event) => {
      const choice = event.target.closest("[data-scope]");
      if (!choice || !scopeGroup.contains(choice) || !canViewAll()) return;
      if (state.scope === choice.dataset.scope) return;
      state.scope = choice.dataset.scope;
      if (state.scope === "mine" && authorFilter) authorFilter.value = "";
      renderAuthorFilter(state.authors);
      setPressed(scopeGroup, "data-scope", state.scope);
      load(1, { counts: true });
    });
    if (filters) {
      filters.addEventListener("submit", (event) => {
        event.preventDefault();
        load(1);
      });
      filters.addEventListener("input", (event) => {
        if (event.target.name !== "q") return;
        clearTimeout(searchTimer);
        searchTimer = setTimeout(() => load(1), 250);
      });
      filters.addEventListener("change", (event) => {
        if (event.target.matches("select")) load(1);
      });
      authorFilter?.addEventListener("focus", async () => {
        if (!showAuthor() || !state.hasMoreAuthors || state.allAuthorsLoaded) return;
        state.allAuthorsLoaded = true;
        try {
          const extra = await api("/api/v1/admin/entries?" + new URLSearchParams({ kind, authors: "1", limit: "1" }));
          if (Array.isArray(extra?.authors)) mergeAuthors([], extra.authors);
        } catch {}
      });
    }
    setPressed(tabs, "data-status", state.status);
    if (scopeGroup) setPressed(scopeGroup, "data-scope", state.scope);
    renderCounts(null);
    categories.subscribe(renderCategoryFilter);
    pageTemplates.subscribe(() => {
      if (kind === "page" && state.loaded) renderRows(state.items);
    });
    renderCategoryFilter();

    const controller = {
      root,
      kind,
      show(ctx) {
        const repeat = state.visible;
        state.visible = true;
        const filtered = applyRouteQuery(ctx?.query);
        syncEditorState();
        A.revealPressed?.(tabs);
        if (kind === "page") pageTemplates.load();
        if (filtered) return load(1, { counts: true });
        if (!state.loaded || state.stale || repeat) return load(state.page, { counts: !state.loaded || state.countsStale });
        return Promise.resolve();
      },
      hide() {
        state.visible = false;
        routeKey = "";
      },
      invalidate({ counts = true } = {}) {
        state.stale = true;
        if (counts) state.countsStale = true;
        if (state.visible && state.loaded) return load(state.page, { counts }).catch(() => {});
        return Promise.resolve();
      },
      syncEditorState,
    };
    listControllers.add(controller);
    return controller;
  }

  function registerList(route) {
    let controller = null;
    A.registerView(route, {
      init(ctx) {
        const root = ctx.root?.matches?.("[data-entry-list]") ? ctx.root : one("[data-entry-list]", ctx.root);
        if (!root) throw new Error("列表畫面暫時無法載入。");
        controller = createList(root);
        categories.load().catch(() => {});
      },
      show(ctx) {
        return controller?.show(ctx);
      },
      hide() {
        controller?.hide();
      },
    });
  }

  registerList("entries/posts");
  registerList("entries/pages");

  // ----- Editor -------------------------------------------------------------------

  function createEditor(root, ownerID) {
    const form = one("#editor", root) || one("#editor");
    if (!form) throw new Error("編輯器暫時無法載入。");
    form.noValidate = true;
    const field = (name) => form.elements.namedItem(name);
    const owner = ownerID || memberID();
    const previewPanel = one("#editor-preview-panel", form);
    const previewContent = one("#preview-content", form);
    const previewFrame = one("#preview-frame", form);
    const previewButton = one("#preview", form);
    const previewOpenTab = one("#preview-open-tab", form);
    const previewPublicMenu = one("#editor-preview-public", form);
    const previewViewportGroup = one("[data-preview-viewports]", form);
    const previewStatus = one("#editor-preview-status", form);
    const panes = one("[data-editor-panes]", form);
    const sourcePane = one("[data-editor-source]", form);
    const modeGroup = one("[data-editor-modes]", form);
    const splitButton = one('[data-editor-mode="split"]', form);
    const sideToggle = one("[data-editor-side-toggle]", form);
    const focusToggle = one("[data-editor-focus-toggle]", form);
    const headBand = one("[data-editor-head-band]", form);
    const langBar = one("[data-editor-lang-bar]", form);
    const sidePanel = one("#editor-side-panel", form);
    const publishedDateInput = one("[data-published-date]", form);
    const publishedTimeInput = one("[data-published-time]", form);
    const publishedTzLabel = one("[data-published-tz]", form);
    const publishedHint = one("[data-published-hint]", form);
    const scheduleBarButton = one("#schedule", form);
    const scheduleBox = one("[data-editor-schedule-box]", form);
    const scheduleText = one("[data-editor-schedule-text]", form);
    const scheduleSideButton = one("[data-editor-schedule-btn]", form);
    const scheduleSideLabel = one("[data-editor-schedule-btn-label]", form);
    const unscheduleSideButton = one("[data-editor-unschedule-btn]", form);
    const templateSelect = field("page_template");
    const templateHint = one("#page-template-hint", form);
    const pageCategorySelect = one("#editor-page-category", form);
    const pageCategoryWrap = one("[data-page-category-wrap]", form);
    const freeformCategoryWrap = one("[data-categories-freeform]", form);
    const categoryPickerHost = one('[data-taxonomy-picker="category"]', form);
    const tagPickerHost = one('[data-taxonomy-picker="tag"]', form);
    const categoryDialog = one("#editor-category-dialog", form);
    const categoryNameInput = categoryDialog ? one('[name="new_category_name"]', categoryDialog) : null;
    const categorySlugInput = categoryDialog ? one('[name="new_category_slug"]', categoryDialog) : null;
    const categoryStatus = categoryDialog ? one("[data-editor-category-status]", categoryDialog) : null;
    const categoryCreateButton = categoryDialog ? one("[data-editor-category-create]", categoryDialog) : null;
    const reload = one("#editor-reload", form);
    const missingPanel = one("[data-editor-missing]", root);
    const missingTitle = missingPanel ? one(".hk-page__title", missingPanel) : null;
    const missingBody = missingPanel ? one(".hk-empty__text", missingPanel) : null;
    const splitQuery = window.matchMedia ? window.matchMedia("(min-width: 1200px)") : null;

    let entry = null;
    let opened = false;
    let newDraftKind = "post";
    let dirty = false;
    let saving = null;
    let pending = null;
    let timer = null;
    let previewTimer = null;
    let actionBusy = false;
    let actionRequested = false;
    let editorGeneration = 0;
    let revisionGeneration = 0;
    let loadGeneration = 0;
    let previewGeneration = 0;
    let editGeneration = 0;
    let loadingID = "";
    let mode = "write";
    let sideCollapsed = false;
    let focusMode = false;
    const SIDE_PREF_KEY = "hoshiki:admin:editor-side-collapsed";
    try {
      sideCollapsed = window.localStorage?.getItem(SIDE_PREF_KEY) === "1";
    } catch {}

    function syncWorkspaceChrome() {
      form.dataset.sideCollapsed = sideCollapsed ? "true" : "false";
      if (sideToggle) {
        const visible = !sideCollapsed && !focusMode;
        const sideTip = visible ? "隱藏右側文章設定" : "顯示右側文章設定";
        sideToggle.setAttribute("aria-pressed", String(visible));
        sideToggle.setAttribute("aria-label", sideTip);
        sideToggle.title = sideTip;
      }
      if (focusMode) document.body.dataset.editorFocus = "true";
      else delete document.body.dataset.editorFocus;
      if (focusToggle) {
        const focusTip = focusMode ? "收合專注寫作模式" : "展開專注寫作模式";
        focusToggle.setAttribute("aria-pressed", String(focusMode));
        focusToggle.setAttribute("aria-label", focusTip);
        focusToggle.title = focusTip;
      }
    }

    function setSideCollapsed(next, persist = true) {
      sideCollapsed = !!next;
      if (!sideCollapsed && focusMode) focusMode = false;
      if (persist) {
        try {
          window.localStorage?.setItem(SIDE_PREF_KEY, sideCollapsed ? "1" : "0");
        } catch {}
      }
      syncWorkspaceChrome();
    }

    function setFocusMode(next) {
      focusMode = !!next;
      syncWorkspaceChrome();
    }
    let defaultPublishedAt = new Date().toISOString();
    let assignCreatedCategory = false;
    let assignCreatedCategoryToFreeform = false;
    let categorySlugEdited = false;
    let categoryPicker = null;
    let tagPicker = null;
    const mediaByID = new Map();

    function localTimezoneLabel() {
      const offsetMin = -new Date().getTimezoneOffset();
      const sign = offsetMin >= 0 ? "+" : "-";
      const abs = Math.abs(offsetMin);
      const hh = String(Math.floor(abs / 60)).padStart(2, "0");
      const mm = String(abs % 60).padStart(2, "0");
      return `(UTC${sign}${hh}:${mm})`;
    }
    if (publishedTzLabel) publishedTzLabel.textContent = localTimezoneLabel();

    function pad2(n) {
      return String(n).padStart(2, "0");
    }

    function setPublishedDateTime(dateObj) {
      const d = dateObj instanceof Date && !Number.isNaN(dateObj.getTime()) ? dateObj : new Date();
      const dateStr = `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
      const timeStr = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
      if (publishedDateInput) publishedDateInput.value = dateStr;
      if (publishedTimeInput) publishedTimeInput.value = timeStr;
      if (field("published_at")) field("published_at").value = `${dateStr}T${timeStr}`;
      return d;
    }

    function readPublishedDate() {
      const dateVal = String(publishedDateInput?.value || "").trim();
      const timeVal = String(publishedTimeInput?.value || "").trim();
      if (dateVal) {
        const dm = dateVal.match(/^(\d{4})-(\d{2})-(\d{2})$/);
        if (dm) {
          const tm = timeVal.match(/^(\d{2}):(\d{2})(?::(\d{2}))?$/);
          const hh = tm ? Number(tm[1]) : 0;
          const mm = tm ? Number(tm[2]) : 0;
          const ss = tm && tm[3] ? Number(tm[3]) : 0;
          const parsed = new Date(Number(dm[1]), Number(dm[2]) - 1, Number(dm[3]), hh, mm, ss, 0);
          if (!Number.isNaN(parsed.getTime())) return parsed;
        }
      }
      const raw = String(field("published_at")?.value || "").trim();
      if (raw) {
        const parsed = new Date(raw);
        if (!Number.isNaN(parsed.getTime())) return parsed;
      }
      const fallback = new Date(defaultPublishedAt);
      return Number.isNaN(fallback.getTime()) ? new Date() : fallback;
    }

    function syncHiddenPublishedAt() {
      const dateVal = String(publishedDateInput?.value || "").trim();
      const timeVal = String(publishedTimeInput?.value || "").trim() || "00:00";
      if (field("published_at")) {
        field("published_at").value = dateVal ? `${dateVal}T${timeVal}` : "";
      }
    }

    function configuredFuturePublishPolicy() {
      const raw = String(A.readingPolicy?.current?.future_publish_policy || document.body?.dataset?.futurePublishPolicy || "allow").trim();
      return raw === "admins_only" || raw === "disallow" ? raw : "allow";
    }

    function canImmediatePublishFuture() {
      const policy = configuredFuturePublishPolicy();
      if (policy === "disallow") return false;
      if (policy === "admins_only") return A.can("entries.edit_all");
      return true;
    }

    function createTaxonomyPicker({ host, backingField, store, kind, placeholder, emptyText, maxVisiblePool = 16 }) {
      if (!host || !backingField) return null;
      let selectedNames = [];
      let query = "";
      let menuOpen = false;
      let activeIndex = 0;
      let poolExpanded = false;

      const box = el("div", { class: "hk-tax-picker__box" });
      const input = el("input", {
        type: "text",
        class: "hk-tax-picker__input",
        placeholder,
        autocomplete: "off",
        "aria-autocomplete": "list",
        "aria-label": kind === "category" ? "搜尋或新增分類" : "搜尋或新增標籤",
      });
      const menu = el("div", { class: "hk-tax-picker__menu", role: "listbox", hidden: true });
      const control = el("div", { class: "hk-tax-picker__control" }, box, menu);
      const pool = el("div", { class: "hk-tax-picker__pool" });
      host.replaceChildren(control, pool);

      function parseNames(raw) {
        return [...new Set(String(raw || "").split(/[,，、]/).map((v) => v.trim()).filter(Boolean))];
      }

      function hasSelected(name) {
        const lower = String(name || "").trim().toLowerCase();
        return selectedNames.some((item) => item.toLowerCase() === lower);
      }

      function commitToBacking(notifyChange = true) {
        backingField.value = selectedNames.join(", ");
        renderChips();
        renderPool();
        renderMenu();
        if (notifyChange) changed();
      }

      function addTerm(rawName) {
        const parts = parseNames(rawName);
        if (!parts.length) return false;
        let added = false;
        for (const part of parts) {
          if (hasSelected(part)) continue;
          const match = store.find(part);
          selectedNames.push(match ? match.name : part);
          added = true;
        }
        query = "";
        input.value = "";
        activeIndex = 0;
        if (added) commitToBacking(true);
        else renderMenu();
        return added;
      }

      function removeTerm(name) {
        const lower = String(name || "").trim().toLowerCase();
        const next = selectedNames.filter((item) => item.toLowerCase() !== lower);
        if (next.length === selectedNames.length) return;
        selectedNames = next;
        commitToBacking(true);
      }

      function toggleTerm(name) {
        if (hasSelected(name)) removeTerm(name);
        else addTerm(name);
      }

      function buildSuggestions() {
        const q = query.trim();
        const lower = q.toLowerCase();
        const allItems = store.list();
        const matches = allItems
          .filter((item) => {
            if (hasSelected(item.name)) return false;
            if (!lower) return true;
            return String(item.name || "").toLowerCase().includes(lower) || String(item.slug || "").toLowerCase().includes(lower);
          })
          .sort((a, b) => {
            if (lower) {
              const aPrefix = String(a.name || "").toLowerCase().startsWith(lower) ? 0 : 1;
              const bPrefix = String(b.name || "").toLowerCase().startsWith(lower) ? 0 : 1;
              if (aPrefix !== bPrefix) return aPrefix - bPrefix;
            }
            return (Number(b.count) || 0) - (Number(a.count) || 0) || String(a.name || "").localeCompare(String(b.name || ""), "zh-Hant");
          })
          .slice(0, 12);
        const options = matches.map((item) => ({ type: "existing", name: item.name, count: item.count }));
        const exactMatch = q && (hasSelected(q) || allItems.some((item) => String(item.name || "").toLowerCase() === lower));
        if (q && !exactMatch) {
          options.push({ type: "create", name: q });
        }
        return options;
      }

      function renderChips() {
        const chips = selectedNames.map((name) => {
          const removeBtn = el("button", {
            type: "button",
            class: "hk-tax-chip__remove",
            "aria-label": `移除${kind === "category" ? "分類" : "標籤"}「${name}」`,
            title: "移除",
          }, A.icon("close", { size: "xs" }));
          removeBtn.addEventListener("click", (event) => {
            event.stopPropagation();
            removeTerm(name);
            input.focus({ preventScroll: true });
          });
          return el("span", { class: "hk-tax-chip" }, el("span", { class: "hk-tax-chip__label" }, name), removeBtn);
        });
        box.replaceChildren(...chips, input);
      }

      function renderMenu() {
        const options = buildSuggestions();
        if (!menuOpen || !options.length) {
          menu.hidden = true;
          menu.replaceChildren();
          return;
        }
        if (activeIndex >= options.length) activeIndex = 0;
        menu.hidden = false;
        menu.replaceChildren(
          ...options.map((opt, idx) => {
            const btn = el(
              "button",
              {
                type: "button",
                role: "option",
                class: "hk-tax-picker__option" + (opt.type === "create" ? " hk-tax-picker__option--create" : ""),
                dataset: { active: idx === activeIndex ? "true" : "false" },
              },
              el("span", {}, opt.type === "create" ? `新增「${opt.name}」` : opt.name),
              opt.type === "existing" && opt.count ? el("span", { class: "hk-tax-picker__option-count" }, String(opt.count)) : null,
            );
            btn.addEventListener("mousedown", (event) => {
              event.preventDefault();
              addTerm(opt.name);
              menuOpen = true;
              renderMenu();
              input.focus({ preventScroll: true });
            });
            return btn;
          }),
        );
      }

      function renderPool() {
        const allItems = store.list();
        if (!allItems.length) {
          pool.replaceChildren(el("p", { class: "hk-tax-picker__empty" }, emptyText));
          return;
        }
        const limit = poolExpanded || allItems.length <= maxVisiblePool ? allItems.length : maxVisiblePool;
        const visible = allItems.slice(0, limit);
        const nodes = visible.map((item) => {
          const pressed = hasSelected(item.name);
          const chip = el(
            "button",
            {
              type: "button",
              class: "hk-tax-pool-chip",
              "aria-pressed": pressed ? "true" : "false",
              title: pressed ? `取消選取「${item.name}」` : `選取「${item.name}」`,
            },
            el("span", {}, item.name),
            item.count ? el("span", { class: "hk-tax-pool-chip__count" }, String(item.count)) : null,
          );
          chip.addEventListener("click", () => toggleTerm(item.name));
          return chip;
        });
        if (allItems.length > maxVisiblePool) {
          const toggleMore = el(
            "button",
            { type: "button", class: "hk-chip-btn" },
            poolExpanded ? "收合" : `顯示全部 ${allItems.length} 個`,
          );
          toggleMore.addEventListener("click", () => {
            poolExpanded = !poolExpanded;
            renderPool();
          });
          nodes.push(toggleMore);
        }
        pool.replaceChildren(...nodes);
      }

      box.addEventListener("click", () => input.focus({ preventScroll: true }));
      input.addEventListener("focus", () => {
        menuOpen = true;
        activeIndex = 0;
        renderMenu();
      });
      input.addEventListener("blur", () => {
        setTimeout(() => {
          if (!control.contains(document.activeElement)) {
            if (query.trim()) addTerm(query);
            menuOpen = false;
            renderMenu();
          }
        }, 120);
      });
      input.addEventListener("input", () => {
        query = input.value;
        if (/[,，、]/.test(query)) {
          addTerm(query);
          menuOpen = true;
          renderMenu();
          return;
        }
        menuOpen = true;
        activeIndex = 0;
        renderMenu();
      });
      input.addEventListener("keydown", (event) => {
        const options = buildSuggestions();
        if (event.key === "ArrowDown" && options.length) {
          event.preventDefault();
          menuOpen = true;
          activeIndex = (activeIndex + 1) % options.length;
          renderMenu();
          return;
        }
        if (event.key === "ArrowUp" && options.length) {
          event.preventDefault();
          menuOpen = true;
          activeIndex = (activeIndex - 1 + options.length) % options.length;
          renderMenu();
          return;
        }
        if (event.key === "Escape") {
          menuOpen = false;
          renderMenu();
          return;
        }
        if (event.key === "Enter" && !event.isComposing) {
          event.preventDefault();
          event.stopPropagation();
          if (menuOpen && options[activeIndex]) {
            addTerm(options[activeIndex].name);
          } else if (query.trim()) {
            addTerm(query);
          }
          renderMenu();
          return;
        }
        if (event.key === "Backspace" && !input.value && selectedNames.length) {
          event.preventDefault();
          removeTerm(selectedNames[selectedNames.length - 1]);
        }
      });

      return {
        syncFromBacking() {
          selectedNames = parseNames(backingField.value);
          query = "";
          input.value = "";
          renderChips();
          renderPool();
          renderMenu();
        },
        add: addTerm,
        refresh() {
          renderPool();
          renderMenu();
        },
      };
    }

    categoryPicker = createTaxonomyPicker({
      host: categoryPickerHost,
      backingField: field("categories"),
      store: categories,
      kind: "category",
      placeholder: "點選下方或輸入分類…",
      emptyText: "目前還沒有分類，可直接輸入或點擊「新增分類」。",
      maxVisiblePool: 20,
    });
    tagPicker = createTaxonomyPicker({
      host: tagPickerHost,
      backingField: field("tags"),
      store: tags,
      kind: "tag",
      placeholder: "輸入搜尋或新增標籤…",
      emptyText: "目前還沒有已使用的標籤，輸入後按 Enter 新增。",
      maxVisiblePool: 16,
    });

    function setDirtyFlag(value) {
      dirty = !!value;
      A.setDirty(form, dirty);
      notifyEditorState();
    }

    // An address that names an entry which is gone (deleted, or not the member's
    // to edit) shows this panel instead of the editor, so a blank form labelled as
    // a new draft never stands in for it. Anything that fills the editor ends it.
    function showMissing(on, { title = "找不到內容", body = "找不到這篇內容，可能已被刪除或沒有權限。" } = {}) {
      form.hidden = on;
      if (missingPanel) missingPanel.hidden = !on;
      if (on) {
        if (missingTitle) missingTitle.textContent = title;
        if (missingBody) missingBody.textContent = body;
      }
    }

    // ----- Status -----

    function inferSaveState(message, explicitState) {
      if (explicitState) return explicitState;
      if (!message) return "idle";
      if (/保存中|處理/.test(message)) return "saving";
      if (/尚未保存/.test(message)) return "dirty";
      if (/保存失敗|衝突|無法|失敗|必須|補上|請先|錯誤/.test(message)) return "error";
      if (/已保存|完成/.test(message)) return "saved";
      return "idle";
    }

    function status(message, explicitState) {
      const node = one("#save-status", form);
      const state = inferSaveState(message, explicitState);
      if (node) {
        A.setStatus(node, message, state);
        node.dataset.saveState = state;
      }
      const pill = one("#editor-save-pill", form);
      if (pill) {
        pill.dataset.saveState = state;
        pill.title = message || "";
        const labels = {
          saving: "保存中…",
          loading: "載入中…",
          dirty: "尚未保存",
          saved: hasUnpublishedChanges(entry) ? "工作稿已保存" : "已保存",
          error: "需要注意",
          idle: entry ? "已同步" : "新草稿",
        };
        pill.textContent = labels[state] || "已同步";
      }
    }

    // ----- Categories and page templates -----

    function renderCategoryControls() {
      const list = categories.list();
      const suggestions = one("#editor-category-suggestions", form);
      if (suggestions) suggestions.replaceChildren(...list.map((item) => el("option", { value: item.name })));
      if (pageCategorySelect) {
        const selected = pageCategorySelect.value;
        const emptyLabel = templateSelect?.value === "builtin-section" ? "請選擇分類（發佈前必選）" : "全部已發佈文章（不篩選分類）";
        const options = [["", emptyLabel], ...list.map((item) => [categories.key(item), item.name])];
        fillSelect(pageCategorySelect, options, selected);
      }
      categoryPicker?.refresh();
      syncEditorUI();
    }

    function isSingleCategoryPage(kind = field("kind").value, templateID = templateSelect?.value || "") {
      return kind === "page" && ["builtin-home", "builtin-archive", "builtin-section"].includes(templateID);
    }

    function syncPageTemplateUI() {
      const isPage = field("kind").value === "page";
      const selectedID = isPage ? templateSelect?.value || "" : "";
      const templateLabel = templateSelect?.closest("label");
      if (templateLabel) templateLabel.hidden = !isPage;
      if (templateHint) {
        const meta = pageTemplates.items.find((layout) => layout.id === selectedID);
        templateHint.hidden = !(isPage && meta?.description);
        templateHint.textContent = meta?.description || "";
      }
      const single = isSingleCategoryPage(field("kind").value, selectedID) && !!pageCategorySelect;
      if (pageCategoryWrap) pageCategoryWrap.hidden = !single;
      if (freeformCategoryWrap) freeformCategoryWrap.hidden = single;
      if (pageCategorySelect && pageCategorySelect.options.length > 0) {
        pageCategorySelect.options[0].textContent = selectedID === "builtin-section" ? "請選擇分類（發佈前必選）" : "全部已發佈文章（不篩選分類）";
      }
    }

    function selectPageTemplate(value = "") {
      if (!templateSelect) return;
      const options = [["", "一般頁面（主題預設）"], ...pageTemplates.items.map((layout) => [layout.id, layout.name])];
      if (value && !options.some(([id]) => id === value)) options.push([value, value + "（目前主題未提供）"]);
      fillSelect(templateSelect, options, value || "");
      syncPageTemplateUI();
    }

    // ----- Values -----

    function draftKey(id = entry?.id) {
      return "hoshiki:" + location.origin + ":editor:" + owner + ":" + (id || (newDraftKind === "page" ? "new:page" : "new"));
    }

    function bodyFormat() {
      return field("format")?.value || entry?.format || "markdown";
    }

    function syncFormatTools() {
      for (const action of all("[data-markdown-action]", form)) action.hidden = bodyFormat() === "html";
    }

    function downloadDraft() {
      const suffix = bodyFormat() === "html" ? ".html" : ".md";
      const download = optional("download");
      if (download) download((field("slug").value || "draft") + suffix, field("body").value);
    }

    const LANG_LABELS = {
      "zh-Hant": "繁體中文",
      zh: "简体中文",
      en: "English",
      ja: "日本語",
      ko: "한국어",
    };
    const langTabsContainer = one("[data-editor-lang-tabs]", form);
    const langAddSelect = one("[data-editor-lang-add]", form);
    const langRemoveBtn = one("[data-editor-lang-remove]", form);
    let activeLangTab = ""; // "" = primary version; otherwise BCP-47 lang code
    let primaryDraft = { title: "", excerpt: "", body: "" };
    let translationDrafts = new Map(); // lang -> { lang, title, excerpt, body, format }

    function langDisplayName(code) {
      return LANG_LABELS[code] || code || "原文";
    }

    function flushActiveLangTab() {
      const current = {
        title: field("title")?.value || "",
        excerpt: field("excerpt")?.value || "",
        body: field("body")?.value || "",
      };
      if (!activeLangTab) {
        primaryDraft = current;
      } else {
        const existing = translationDrafts.get(activeLangTab) || { lang: activeLangTab, format: "markdown" };
        translationDrafts.set(activeLangTab, { ...existing, ...current, lang: activeLangTab });
      }
    }

    function loadLangTabToFields(lang) {
      activeLangTab = lang || "";
      const source = activeLangTab ? translationDrafts.get(activeLangTab) || { title: "", excerpt: "", body: "" } : primaryDraft;
      if (field("title")) field("title").value = source.title || "";
      if (field("excerpt")) field("excerpt").value = source.excerpt || "";
      if (field("body")) field("body").value = source.body || "";
      renderLangTabs();
      syncEditorUI();
      if (mode !== "write") renderPreview();
    }

    function renderLangTabs() {
      if (!langTabsContainer) return;
      const primaryCode = field("language")?.value || "";
      const primaryLabel = primaryCode ? `原文 (${langDisplayName(primaryCode)})` : "原文";
      const tabs = [{ code: "", label: primaryLabel }];
      for (const [code] of translationDrafts) {
        tabs.push({ code, label: langDisplayName(code) });
      }
      langTabsContainer.replaceChildren(
        ...tabs.map((tab) => {
          const btn = el("button", {
            type: "button",
            role: "tab",
            class: "hk-tab",
            "aria-selected": tab.code === activeLangTab ? "true" : "false",
            "aria-pressed": tab.code === activeLangTab ? "true" : "false",
            dataset: { editorLangTab: tab.code },
          }, tab.label);
          btn.addEventListener("click", () => {
            if (tab.code === activeLangTab) return;
            flushActiveLangTab();
            loadLangTabToFields(tab.code);
          });
          return btn;
        }),
      );
      if (langRemoveBtn) langRemoveBtn.hidden = !activeLangTab;
      const multilingual = tabs.length > 1;
      if (langBar) langBar.dataset.multilingual = multilingual ? "true" : "false";
      if (headBand) headBand.dataset.multilingual = multilingual ? "true" : "false";
      if (langAddSelect) {
        for (const option of [...langAddSelect.options]) {
          if (!option.value) continue;
          option.disabled = option.value === primaryCode || translationDrafts.has(option.value);
        }
        langAddSelect.value = "";
      }
    }

    langAddSelect?.addEventListener("change", () => {
      const code = langAddSelect.value;
      langAddSelect.value = "";
      if (!code) return;
      const primaryCode = field("language")?.value || "";
      if (code === primaryCode) {
        A.toast("該語言已是主要原文語言。", "info");
        return;
      }
      flushActiveLangTab();
      if (!translationDrafts.has(code)) {
        translationDrafts.set(code, {
          lang: code,
          title: primaryDraft.title || "",
          excerpt: "",
          body: "",
          format: "markdown",
        });
      }
      loadLangTabToFields(code);
      changed();
      A.toast(`已新增「${langDisplayName(code)}」語言版本，請填入對應譯文後保存。`, "info");
    });

    langRemoveBtn?.addEventListener("click", async () => {
      if (!activeLangTab) return;
      const target = activeLangTab;
      const ok = await A.confirm({
        title: "刪除語言版本",
        message: `確定刪除「${langDisplayName(target)}」語言版本？`,
        confirmLabel: "確定刪除",
        tone: "danger",
      });
      if (!ok || activeLangTab !== target) return;
      translationDrafts.delete(target);
      loadLangTabToFields("");
      changed();
      A.toast(`已刪除「${langDisplayName(target)}」語言版本。`, "success");
    });

    function values() {
      flushActiveLangTab();
      const terms = (fieldName, kind) => {
        const names = [...new Set(field(fieldName).value.split(/[,，、]/).map((value) => value.trim()).filter(Boolean))];
        return names.map((name) => {
          const existing =
            entry?.taxonomies?.find((term) => term.kind === kind && term.name === name) ||
            (kind === "category" ? categories.find(name) : tags.find(name));
          return existing ? stripTerm(existing) : { kind, name, slug: name };
        });
      };
      const kind = field("kind").value;
      const pageTemplate = kind === "page" ? templateSelect?.value : "";
      let categoryTaxonomies;
      if (isSingleCategoryPage(kind, pageTemplate) && pageCategorySelect) {
        const selected = categories.find(pageCategorySelect.value) || entry?.taxonomies?.find((term) => term.kind === "category" && categories.key(term) === pageCategorySelect.value);
        categoryTaxonomies = selected ? [stripTerm(selected)] : [];
      } else {
        categoryTaxonomies = terms("categories", "category");
      }
      const primaryLang = field("language")?.value || "";
      const translations = [];
      for (const [code, tr] of translationDrafts) {
        if (!code || code === primaryLang) continue;
        if (!String(tr.title || "").trim() && !String(tr.body || "").trim()) continue;
        translations.push({
          lang: code,
          title: String(tr.title || primaryDraft.title || "").trim(),
          excerpt: String(tr.excerpt || ""),
          body: String(tr.body || ""),
          format: tr.format || "markdown",
        });
      }
      return {
        kind,
        ...(primaryLang ? { language: primaryLang } : {}),
        title: primaryDraft.title,
        slug: field("slug").value,
        body: primaryDraft.body,
        excerpt: primaryDraft.excerpt,
        ...(translations.length ? { translations } : {}),
        format: bodyFormat(),
        visibility: field("visibility").value,
        published_at: readPublishedDate().toISOString(),
        allow_comments: field("allow_comments").checked,
        allow_feed: field("allow_feed").checked,
        pinned: Number(field("pinned").value) || 0,
        priority: Number(field("priority")?.value) || 0,
        taxonomies: [...categoryTaxonomies, ...terms("tags", "tag")],
        cover_media_id: field("cover_media_id")?.value ?? entry?.cover_media_id ?? "",
        ...(pageTemplate ? { page_template: pageTemplate } : {}),
        revision: entry?.revision || 0,
      };
    }

    // Cached taxonomy records carry a UI-only count; the API never needs it.
    function stripTerm(term) {
      const copy = { ...term };
      delete copy.count;
      return copy;
    }

    function sameContent(left, right) {
      return JSON.stringify({ ...left, revision: 0 }) === JSON.stringify({ ...right, revision: 0 });
    }

    function remember() {
      return writeDraft(draftKey(), { owner, values: values(), baseRevision: entry?.revision || 0, pending });
    }

    function fillFields(data, defaultKind = "post") {
      form.reset();
      activeLangTab = "";
      primaryDraft = {
        title: data?.title || "",
        excerpt: data?.excerpt || "",
        body: data?.body || "",
      };
      translationDrafts = new Map();
      for (const tr of Array.isArray(data?.translations) ? data.translations : []) {
        if (tr?.lang) {
          translationDrafts.set(tr.lang, {
            lang: tr.lang,
            title: tr.title || "",
            excerpt: tr.excerpt || "",
            body: tr.body || "",
            format: tr.format || "markdown",
          });
        }
      }
      for (const name of ["title", "slug", "body", "excerpt", "kind", "language", "format", "visibility", "pinned", "priority", "cover_media_id"]) {
        if (data?.[name] !== undefined && field(name)) field(name).value = data[name];
      }
      renderLangTabs();
      if (field("is_pinned")) field("is_pinned").checked = (Number(field("pinned")?.value) || 0) > 0;
      if (!data && field("kind")) field("kind").value = defaultKind;
      if (data && data.cover_media_id === undefined && field("cover_media_id")) field("cover_media_id").value = "";
      for (const name of ["allow_comments", "allow_feed"]) field(name).checked = data ? !!data[name] : true;
      categories.merge(data?.taxonomies || []);
      tags.merge(data?.taxonomies || []);
      const categoryItems = (data?.taxonomies || []).filter((item) => item.kind === "category");
      field("categories").value = categoryItems.map((item) => item.name).join(", ");
      if (pageCategorySelect) pageCategorySelect.value = categoryItems[0] ? categories.key(categoryItems[0]) : "";
      updateCharCount(field("body"));
      field("tags").value = (data?.taxonomies || []).filter((item) => item.kind === "tag").map((item) => item.name).join(", ");
      categoryPicker?.syncFromBacking();
      tagPicker?.syncFromBacking();
      updateCoverPreview();
      syncFormatTools();
      selectPageTemplate(data?.page_template);
      const time = data?.published_at ? new Date(data.published_at) : new Date();
      if (!Number.isNaN(time.getTime())) {
        defaultPublishedAt = time.toISOString();
        setPublishedDateTime(time);
      }
    }

    function openAncestorDetails(node) {
      if (node && sidePanel?.contains(node) && (sideCollapsed || focusMode)) {
        setSideCollapsed(false, false);
      }
      let cursor = node?.parentElement;
      while (cursor && cursor !== form) {
        if (cursor.tagName === "DETAILS") cursor.open = true;
        cursor = cursor.parentElement;
      }
    }

    function validateEditorForm() {
      if (form.checkValidity()) return true;
      const invalid = form.querySelector(":invalid");
      if (invalid) openAncestorDetails(invalid);
      form.reportValidity?.();
      invalid?.focus();
      return false;
    }

    // ----- Header, buttons and card summaries -----

    function configuredPostPrefix() {
      const raw = String(A.readingPolicy?.current?.post_url_prefix || document.body?.dataset?.postUrlPrefix || "posts")
        .trim()
        .replace(/^\/+|\/+$/g, "")
        .toLowerCase();
      return "/" + (raw || "posts") + "/";
    }

    function configuredSlugModeLabel() {
      const mode = A.readingPolicy?.current?.post_slug_mode || document.body?.dataset?.postSlugMode || "date_id";
      return (
        {
          date_id: "日期 + 短碼",
          cid: "自動編號 CID",
          short_id: "隨機短碼",
          date: "發佈日期",
          title: "依標題產生",
        }[mode] || "日期 + 短碼"
      );
    }

    function syncEditorUI() {
      const isPage = field("kind")?.value === "page";
      const slugInput = field("slug");
      if (slugInput) slugInput.required = isPage;
      const titleValue = field("title")?.value.trim() || "";
      const slugValue = slugInput?.value.trim() || "";
      const statusValue = entry ? entry.status || "draft" : "new";
      const listKind = entry?.kind || (opened ? (isPage ? "page" : "post") : newDraftKind);
      const back = one("[data-editor-back]", form);
      if (back) {
        back.setAttribute("href", listKind === "page" ? "#/entries/pages" : "#/entries/posts");
        const backLabel = one("[data-editor-back-label]", back);
        if (backLabel) backLabel.textContent = listKind === "page" ? "頁面列表" : "文章列表";
      }
      const kindBadge = one("#editor-kind-badge", form);
      if (kindBadge) kindBadge.textContent = isPage ? "頁面" : "文章";
      const unpublished = statusValue === "published" && hasUnpublishedChanges(entry);
      const stateBadge = one("#editor-state-badge", form);
      if (stateBadge) {
        const labels = { new: "未保存新稿", draft: "草稿", scheduled: "定時發佈", published: "已發佈", trash: "垃圾桶" };
        stateBadge.dataset.entryState = statusValue;
        if (unpublished) stateBadge.dataset.unpublished = "true";
        else delete stateBadge.dataset.unpublished;
        stateBadge.textContent = unpublished
          ? "已發佈 · 有未發佈修改"
          : statusValue === "scheduled" && entry?.published_at
            ? "定時發佈 · " + A.formatDateTime(entry.published_at)
            : (labels[statusValue] || statusValue);
      }
      const heading = one("#editor-current-title", form);
      if (heading) heading.textContent = titleValue || (isPage ? "未命名頁面" : "未命名文章");

      const canPublish = A.can("entries.publish");
      const chosenDate = readPublishedDate();
      const chosenIsFuture = !!chosenDate && chosenDate.getTime() > Date.now() + 30000;
      const futureAllowed = canImmediatePublishFuture();
      if (publishedHint) {
        publishedHint.textContent = futureAllowed
          ? "決定排序與顯示時間，可自由設定過去或未來的日期與時刻；若要到點自動公開，請使用「定時發佈」。"
          : "目前網站設定不允許立即發佈未來時間；若設定未來時間，請使用「定時發佈」於指定時間自動公開。";
      }
      const canScheduleState = canPublish && statusValue !== "published" && statusValue !== "trash";
      const scheduleLabelText = statusValue === "scheduled" ? "更新排程" : "定時發佈";
      if (scheduleBarButton) {
        const showBarSchedule = canScheduleState && (statusValue === "scheduled" || chosenIsFuture);
        scheduleBarButton.hidden = !showBarSchedule;
        scheduleBarButton.disabled = !canScheduleState;
        const barLabel = one("[data-schedule-label]", scheduleBarButton);
        if (barLabel) barLabel.textContent = scheduleLabelText;
      }
      if (scheduleBox) {
        scheduleBox.hidden = !canScheduleState;
        scheduleBox.dataset.scheduled = statusValue === "scheduled" ? "true" : "false";
        if (scheduleText) {
          if (statusValue === "scheduled" && entry?.published_at) {
            scheduleText.textContent = "已排程於 " + A.formatDateTime(entry.published_at) + " 自動公開。";
          } else if (chosenIsFuture) {
            scheduleText.textContent = "已選擇未來時間（" + A.formatDateTime(chosenDate) + "），可點擊定時發佈於到點時自動公開。";
          } else {
            scheduleText.textContent = "選擇晚於目前的未來日期與時刻後，即可排程自動公開。";
          }
        }
        if (scheduleSideLabel) scheduleSideLabel.textContent = scheduleLabelText;
        if (scheduleSideButton) scheduleSideButton.disabled = !canScheduleState;
        if (unscheduleSideButton) unscheduleSideButton.hidden = statusValue !== "scheduled";
      }

      const publishButton = one("#publish", form);
      if (publishButton) {
        if (!canPublish) {
          publishButton.hidden = true;
          publishButton.disabled = true;
        } else if (statusValue === "trash") {
          publishButton.hidden = true;
          publishButton.disabled = false;
        } else {
          publishButton.hidden = false;
          publishButton.disabled = false;
          const pubText = statusValue === "published" ? "更新公開版本" : statusValue === "scheduled" ? "立即發佈" : isPage ? "發佈頁面" : "發佈文章";
          publishButton.textContent = pubText;
          publishButton.title = pubText + " (Ctrl+Enter)";
        }
      }
      const withdrawButton = one("#withdraw", form);
      if (withdrawButton) {
        withdrawButton.hidden = !(canPublish && (statusValue === "published" || statusValue === "scheduled"));
        withdrawButton.disabled = !canPublish;
        withdrawButton.textContent = statusValue === "scheduled" ? "取消排程" : "撤下";
      }
      const trashButton = one("#trash", form);
      if (trashButton) {
        trashButton.hidden = !(canPublish && !!entry && statusValue !== "trash");
        trashButton.disabled = !canPublish;
      }
      const restoreButton = one("#restore", form);
      if (restoreButton) {
        restoreButton.hidden = !(canPublish && statusValue === "trash");
        restoreButton.disabled = !canPublish;
      }
      for (const selector of ["#editor-delete-permanent", "#delete-permanent"]) {
        const deleteButton = one(selector, form);
        if (deleteButton) {
          deleteButton.hidden = !(canPublish && !!entry && statusValue === "trash");
          deleteButton.disabled = !canPublish;
        }
      }
      if (reload) reload.hidden = !entry;
      const viewPublic = one("#editor-view-public", form);
      if (viewPublic) {
        const visible = isPublicPublished(entry);
        viewPublic.hidden = !visible;
        if (visible) viewPublic.setAttribute("href", publicURL(entry));
      }
      const exportButton = one("#export-draft", form);
      if (exportButton) exportButton.hidden = false;

      const saveButton = one("#editor-save", form);
      if (saveButton) {
        const saveLabel = statusValue === "published" ? "保存工作稿" : "保存草稿";
        saveButton.textContent = saveLabel;
        saveButton.title = saveLabel + " (Ctrl+S)";
        saveButton.dataset.saving = saving ? "true" : "false";
        if (saving) saveButton.setAttribute("aria-busy", "true");
        else saveButton.removeAttribute("aria-busy");
      }

      const publishing = one('[data-editor-summary="publishing"]', form);
      if (publishing) {
        const parts = [field("visibility")?.value === "private" ? "私人" : "公開"];
        const pinned = Number(field("pinned")?.value) || 0;
        const priority = Number(field("priority")?.value) || 0;
        if (pinned > 0) parts.push(pinned > 1 ? "置頂 " + pinned : "置頂");
        if (priority) parts.push("優先級 " + priority);
        if (field("allow_comments") && !field("allow_comments").checked) parts.push("關閉留言");
        if (field("allow_feed") && !field("allow_feed").checked) parts.push("不列入 RSS");
        publishing.textContent = parts.join(" · ");
      }
      const slugHint = one("[data-editor-slug-hint]", form);
      if (slugHint) {
        const prefix = configuredPostPrefix();
        const path = !slugValue ? "" : isPage ? "/" + slugValue : entry?.legacy_id ? "/archives/" + entry.legacy_id + "/" : prefix + slugValue;
        slugHint.textContent = path
          ? "公開網址：" + path
          : isPage
            ? "獨立頁面的公開網址路徑，必填。"
            : `留空將在保存時自動產生（目前規則：${prefix}<${configuredSlugModeLabel()}>）。`;
      }
      const url = one('[data-editor-summary="url"]', form);
      if (url) {
        const parts = [slugValue ? "/" + slugValue : isPage ? "尚未填寫網址 slug" : "自動產生網址", isPage ? "頁面" : "文章"];
        if (bodyFormat() === "html") parts.push("HTML");
        if (isPage && templateSelect?.selectedOptions?.[0]?.textContent) parts.push(templateSelect.selectedOptions[0].textContent);
        url.dataset.missingSlug = isPage && !slugValue ? "true" : "false";
        url.textContent = parts.join(" · ");
      }
      const taxonomy = one('[data-editor-summary="taxonomy"]', form);
      if (taxonomy) {
        const parts = [];
        if (field("excerpt")?.value.trim()) parts.push("已填摘要");
        const categoryText =
          isSingleCategoryPage() && pageCategorySelect
            ? pageCategorySelect.value
              ? pageCategorySelect.selectedOptions?.[0]?.textContent || "已選分類"
              : ""
            : field("categories")?.value.trim() || "";
        if (categoryText) parts.push("分類：" + categoryText);
        const tagCount = (field("tags")?.value || "").split(",").map((value) => value.trim()).filter(Boolean).length;
        if (tagCount) parts.push(tagCount + " 個標籤");
        taxonomy.textContent = parts.length ? parts.join(" · ") : "未設定";
      }
      const media = one('[data-editor-summary="media"]', form);
      if (media) media.textContent = field("cover_media_id")?.value ? "已設定封面" : "未設封面";
    }

    // ----- Filling and switching -----

    function fill(data, offerRecovery = true, defaultKind = "post") {
      showMissing(false);
      clearTimeout(timer);
      clearTimeout(previewTimer);
      editorGeneration++;
      revisionGeneration++;
      one("#revisions", form)?.removeAttribute("aria-busy");
      loadGeneration++;
      loadingID = "";
      if (!data) newDraftKind = defaultKind === "page" ? "page" : "post";
      assignCreatedCategory = false;
      categorySlugEdited = false;
      entry = data;
      opened = true;
      pending = null;
      dirty = false;
      fillFields(data, newDraftKind);
      resetPreview();
      const library = document.querySelector("#media-library");
      if (library?.open) library.close();
      if (categoryDialog?.open) categoryDialog.close();
      const recovery = offerRecovery ? readDraft(draftKey()) : null;
      status(
        hasUnpublishedChanges(data)
          ? "已載入工作稿（有未發佈修改，站前仍顯示上次公開版本）。"
          : data
            ? "已載入工作稿"
            : newDraftKind === "page"
              ? "新頁面"
              : "新文章",
        "idle",
      );
      A.setDirty(form, dirty);
      syncEditorUI();
      notifyEditorState();
      if (mode !== "write") {
        if (!data) setMode("write");
        else renderPreview();
      }
      if (recovery?.owner === owner && recovery.values) {
        const currentGen = editorGeneration;
        const currentEdits = editGeneration;
        A.confirm({
          title: "載入恢復稿",
          message: "這個分頁有尚未保存的恢復稿，要載入嗎？",
          confirmLabel: "載入恢復稿",
          cancelLabel: "略過",
          tone: "info",
        }).then((accepted) => {
          if (!accepted || currentGen !== editorGeneration || currentEdits !== editGeneration) return;
          fillFields(recovery.values, newDraftKind);
          if (entry) entry = { ...entry, revision: recovery.baseRevision };
          pending = recovery.pending || null;
          dirty = true;
          status("恢復稿已載入，請核對後保存。", "dirty");
          A.setDirty(form, dirty);
          syncEditorUI();
          notifyEditorState();
          if (mode !== "write") renderPreview();
        });
      }
    }

    async function canSwitch() {
      if (saving || actionBusy || actionRequested) {
        status("正在處理目前文章，請稍候。", "saving");
        return false;
      }
      if (
        dirty &&
        !(await A.confirm({
          title: "切換文章",
          message: "目前有未保存文字，將保留此分頁的恢復稿。仍要切換文章嗎？",
          confirmLabel: "仍要切換",
          cancelLabel: "留下編輯",
          tone: "warning",
        }))
      ) {
        return false;
      }
      if (dirty) remember();
      return true;
    }

    function entryDetailURL(id) {
      return "/api/v1/admin/entries/" + encodeURIComponent(id) + "?revision_history=paged";
    }

    function refuse(ctx) {
      ctx?.revert?.();
      // The runtime keeps showing this view after revert; when the previous
      // address belongs to another screen, render that screen again.
      if (!/^#\/entries\/(edit|new|editor)(\/|\?|$)/.test(location.hash)) A.render();
      else if (opened) A.replaceRoute(route());
    }

    async function openEntry(id, ctx) {
      if (!(await canSwitch())) {
        refuse(ctx);
        return;
      }
      // The switch is approved and the text is in the recovery draft; do not
      // start an autosave that would block the switch once the entry arrives.
      clearTimeout(timer);
      const approvedEdits = editGeneration;
      const resumeAutosave = () => {
        if (!dirty || saving) return;
        clearTimeout(timer);
        timer = setTimeout(() => save(true), 2000);
      };
      const loading = ++loadGeneration;
      loadingID = id;
      showMissing(false);
      form.setAttribute("aria-busy", "true");
      status("正在載入…", "loading");
      try {
        const result = await api(entryDetailURL(id));
        if (loading !== loadGeneration) return;
        form.removeAttribute("aria-busy");
        loadingID = "";
        // Ask again only when something happened during the request.
        let allowed = true;
        if (editGeneration !== approvedEdits || saving || actionBusy || actionRequested) allowed = await canSwitch();
        else if (dirty) remember();
        if (!allowed) {
          if (!saving && !actionBusy && !actionRequested) status(dirty ? "尚未保存" : entry ? "已載入工作稿" : "", dirty ? "dirty" : "idle");
          resumeAutosave();
          if (A.currentRoute()?.route === "entries/editor") refuse(ctx);
          return;
        }
        fill(result.entry);
        revisions(result.revisions, result.revision_history);
        if (A.currentRoute()?.route === "entries/editor" && !form.contains(document.activeElement)) one("#editor-status-bar", form)?.focus({ preventScroll: true });
      } catch (error) {
        if (loading !== loadGeneration) return;
        form.removeAttribute("aria-busy");
        loadingID = "";
        status("無法載入內容：" + errorText(error), "error");
        resumeAutosave();
        if ((error.status === 404 || error.status === 403)) {
          const forbidden = error.status === 403;
          A.toast(forbidden ? "你沒有權限檢視或編輯這篇內容。" : "找不到這篇內容，可能已被刪除或沒有權限。", "error");
          // Nothing is open: say so, with a way out, instead of a blank editor.
          if (!opened) {
            showMissing(
              true,
              forbidden
                ? {
                    title: "沒有編輯權限",
                    body: "你沒有權限檢視或編輯這篇內容，請回到列表或聯繫站主確認權限。",
                  }
                : undefined,
            );
            if (A.currentRoute()?.route === "entries/editor") missingTitle?.focus({ preventScroll: true });
            return;
          }
        }
        if (!opened || entry?.id !== id) one("#save-status", form)?.append(" ", A.button("重試", () => openEntry(id, null), { size: "sm" }));
        // Keep the address on what the editor still shows.
        if (opened && entry?.id !== id && A.currentRoute()?.route === "entries/editor") A.replaceRoute(route());
      }
    }

    function cancelLoading() {
      if (!loadingID) return;
      loadGeneration++;
      loadingID = "";
      form.removeAttribute("aria-busy");
      status(dirty ? "尚未保存" : entry ? "已載入工作稿" : newDraftKind === "page" ? "新頁面" : "新文章", dirty ? "dirty" : "idle");
      if (dirty && !saving) {
        clearTimeout(timer);
        timer = setTimeout(() => save(true), 2000);
      }
    }

    function newDraft(kind) {
      cancelLoading();
      form.removeAttribute("aria-busy");
      fill(null, true, kind);
      revisions([]);
      field("title")?.focus();
    }

    function route() {
      if (entry?.id) return "entries/edit/" + entry.id;
      return "entries/new/" + (newDraftKind === "page" ? "page" : "post") + "?resume=1";
    }

    // ----- Revisions -----

    function revisions(items = [], history = null) {
      revisionGeneration++;
      items = Array.isArray(items) ? items : [];
      const container = one("#revisions", form);
      if (container) {
        container.replaceChildren();
        container.removeAttribute("aria-busy");
      }
      const summary = one('[data-editor-summary="revisions"]', form);
      const total = history?.total ?? items.length;
      if (summary) summary.textContent = total ? `${total} 筆修訂` : "尚無修訂紀錄";
      if (!container) return;
      if (!items.length) {
        container.append(el("p", { class: "hk-muted" }, "目前還沒有修訂歷史。"));
        return;
      }
      const list = el("div", { class: "hk-stack" });
      for (const revision of items) {
        const label = A.formatDateTime(revision.created_at) + " · " + (revision.title || "未命名");
        list.append(A.button(label, () => action("restore-revision", { revision_id: revision.id }), { size: "sm", variant: "ghost", title: "還原這個修訂" }));
      }
      container.append(list);
      if (history?.complete === false) container.append(el("p", { class: "hk-muted" }, "目前儲存服務只提供部分修訂歷史。"));
      if (!history) return;
      const pages = Math.max(1, Math.ceil(total / (history.page_size || 20)));
      if (pages <= 1) return;
      const previous = A.button("較新修訂", () => loadRevisionPage(history.page - 1), { size: "sm" });
      previous.disabled = history.page <= 1;
      const next = A.button("較早修訂", () => loadRevisionPage(history.page + 1), { size: "sm" });
      next.disabled = history.page >= pages;
      container.append(el("nav", { class: "hk-pager", "aria-label": "修訂歷史分頁" }, el("span", { class: "hk-pager__info", "aria-current": "page" }, `第 ${history.page} / ${pages} 頁`), el("div", { class: "hk-pager__buttons" }, previous, next)));
    }

    async function loadRevisionPage(page) {
      if (!entry || actionBusy || actionRequested) return;
      const id = entry.id;
      const generation = editorGeneration;
      const loading = ++revisionGeneration;
      const container = one("#revisions", form);
      container.setAttribute("aria-busy", "true");
      container.querySelector("[data-revision-error]")?.remove();
      try {
        const history = await api(`/api/v1/admin/entries/${encodeURIComponent(id)}/revisions?page=${page}&limit=20`);
        if (loading !== revisionGeneration || generation !== editorGeneration || entry?.id !== id) return;
        revisions(history.items, history);
      } catch (error) {
        if (loading !== revisionGeneration || generation !== editorGeneration || entry?.id !== id) return;
        container.append(el("p", { class: "hk-status", role: "status", dataset: { revisionError: "true", state: "error" } }, errorText(error) + " 請再按分頁重試。"));
      } finally {
        if (loading === revisionGeneration && generation === editorGeneration) container.removeAttribute("aria-busy");
      }
    }

    // ----- Saving -----

    function appendReloginLink(target) {
      if (!target) return;
      const loginURL = "/login?" + new URLSearchParams({ return: "/admin" + (location.hash || "") });
      target.append(" ", el("a", { class: "hk-btn hk-btn--sm hk-btn--primary", href: loginURL, target: "_blank", rel: "noopener" }, "在新分頁重新登入"));
    }

    async function save(automatic = false) {
      clearTimeout(timer);
      clearTimeout(draftTimer);
      if (actionBusy) return false;
      if (saving) {
        const ok = await saving;
        if (!ok) return false;
        return dirty ? save(automatic) : true;
      }
      if (!dirty) {
        if (!automatic && !entry && !form.checkValidity()) {
          validateEditorForm();
          status("恢復稿已保留，補上標題與網址後即可保存。", "error");
          return false;
        }
        if (!automatic && entry) {
          const time = new Date().toLocaleTimeString();
          status("工作稿已同步 · " + time, "saved");
          A.toast("工作稿已同步", "success");
        }
        return true;
      }
      if (automatic && !form.checkValidity()) {
        clearTimeout(draftTimer);
        remember();
        const pill = one("#editor-save-pill", form);
        if (pill) {
          pill.textContent = "本機暫存";
          pill.dataset.saveState = "dirty";
        }
        return false;
      }
      if (!automatic && !validateEditorForm()) {
        status("恢復稿已保留，補上標題與網址後即可保存。", "error");
        return false;
      }
      // Keep the exact failed request until its outcome is resolved, even if typing continues.
      pending ||= { id: entry?.id || null, payload: values(), key: crypto.randomUUID(), autosave: !!automatic };
      const request = pending;
      const originalKey = draftKey(request.id);
      const generation = editorGeneration;
      remember();
      status("保存中…", "saving");
      saving = (async () => {
        try {
          const reqBody = request.id && request.autosave ? { ...request.payload, autosave: true } : request.payload;
          const saved = await api("/api/v1/admin/entries" + (request.id ? "/" + encodeURIComponent(request.id) : ""), {
            method: request.id ? "PUT" : "POST",
            body: reqBody,
            key: request.key,
          });
          if (generation !== editorGeneration) {
            invalidateLists();
            return true;
          }
          const wasNew = !request.id;
          entry = saved;
          pending = null;
          if (Array.isArray(saved?.taxonomies)) {
            categories.merge(saved.taxonomies);
            tags.merge(saved.taxonomies);
          }
          if (!request.payload.slug && saved?.slug && field("slug") && !field("slug").value.trim()) {
            field("slug").value = saved.slug;
            request.payload.slug = saved.slug;
          }
          const latest = values();
          setDirtyFlag(!sameContent(latest, request.payload));
          if (dirty) {
            if (remember() && originalKey !== draftKey()) removeDraft(originalKey);
            status("先前變更已保存，正在保存後續輸入…", "saving");
          } else {
            clearTimeout(draftTimer);
            removeDraft(originalKey);
            removeDraft(draftKey());
            const time = new Date().toLocaleTimeString();
            const isPage = saved?.kind === "page" || field("kind")?.value === "page";
            const publishName = isPage ? "發佈頁面" : "發佈文章";
            const canPublish = A.can("entries.publish");
            if (saved?.status === "published") {
              status(
                "已保存工作稿 · " +
                  time +
                  (canPublish
                    ? "（站前仍顯示上次公開版本，按「更新公開版本」才會公開）"
                    : "（目前帳號無發佈權限，站前仍顯示上次公開版本）"),
                "saved",
              );
            } else {
              status(
                "草稿已保存 · " +
                  time +
                  (canPublish
                    ? `（尚未公開，按「${publishName}」才會公開）`
                    : "（尚未公開，需由具備發佈權限者發佈）"),
                "saved",
              );
            }
          }
          if (wasNew && saved?.id && A.currentRoute()?.route === "entries/editor") A.replaceRoute("entries/edit/" + saved.id);
          invalidateLists();
          return true;
        } catch (error) {
          if (generation !== editorGeneration) return false;
          if (error.status >= 400 && error.status < 500 && error.status !== 429) pending = null;
          remember();
          const saveStatus = one("#save-status", form);
          status(
            (error.status === 409
              ? "發生版本衝突，恢復稿已保留。請下載原稿，再載入伺服器版本比較。 "
              : error.status === 401
                ? "登入狀態已結束，恢復稿已保留。重新登入後再按保存。 "
                : "保存失敗，恢復稿已保留。 ") + (error.status === 401 ? "" : error.message),
            "error",
          );
          if (saveStatus) {
            if (error.status === 409) {
              saveStatus.append(
                " ",
                A.button("下載原稿", downloadDraft, { size: "sm" }),
                " ",
                A.button("載入伺服器版本", () => reload?.click(), { size: "sm" }),
              );
            } else if (error.status === 401) {
              appendReloginLink(saveStatus);
            } else if (!error.status || error.status >= 500 || error.status === 429) {
              saveStatus.append(" ", A.button("重試保存", () => save(false), { size: "sm" }));
            }
          }
          return false;
        }
      })();
      syncEditorUI();
      notifyEditorState();
      const ok = await saving;
      saving = null;
      syncEditorUI();
      notifyEditorState();
      if (ok && dirty && generation === editorGeneration) return save(automatic);
      return ok;
    }

    let draftTimer = null;
    let isComposing = false;
    function scheduleRemember() {
      clearTimeout(draftTimer);
      draftTimer = setTimeout(() => remember(), 400);
    }

    function changed() {
      editGeneration++;
      if (isSingleCategoryPage() && pageCategorySelect && !pageCategorySelect.value) {
        const first = field("categories").value.split(/[,，、]/).map((value) => value.trim()).find(Boolean);
        const matched = categories.find(first);
        if (matched) pageCategorySelect.value = categories.key(matched);
      }
      syncPageTemplateUI();
      syncEditorUI();
      if (mode === "preview") A.setStatus(previewStatus, "內容已變更，可更新預覽。", "dirty");
      else if (mode === "split") {
        clearTimeout(previewTimer);
        previewTimer = setTimeout(() => renderPreview(), 350);
      }
      const wasDirty = dirty;
      dirty = true;
      if (!wasDirty) A.setDirty(form, true);
      scheduleRemember();
      status("尚未保存", "dirty");
      notifyEditorState();
      clearTimeout(timer);
      if (!isComposing) timer = setTimeout(() => save(true), 2000);
    }

    async function action(name, extra = {}) {
      if (actionBusy || actionRequested) {
        status("正在處理目前文章，請稍候。", "saving");
        return;
      }
      if (saving) {
        status("正在完成草稿保存…", "saving");
        const ok = await saving;
        if (!ok) return;
      }
      if (!entry && name !== "publish" && name !== "schedule") {
        status("請先保存文章。", "error");
        return;
      }
      const isPage = field("kind")?.value === "page";
      if ((name === "publish" || name === "schedule") && isPage && templateSelect?.value === "builtin-section") {
        const hasCategory = pageCategorySelect ? !!pageCategorySelect.value : values().taxonomies.some((term) => term.kind === "category");
        if (!hasCategory) {
          openAncestorDetails(pageCategorySelect);
          status("「分類／板塊」頁面在發佈前必須選擇一個分類。", "error");
          pageCategorySelect?.focus();
          return;
        }
      }
      const targetTime = readPublishedDate();
      if (name === "schedule" && (!targetTime || targetTime.getTime() <= Date.now())) {
        openAncestorDetails(publishedDateInput);
        status("定時發佈時間必須晚於目前時間。", "error");
        publishedDateInput?.focus();
        return;
      }
      const label = {
        publish: entry?.status === "published" ? "更新公開版本" : entry?.status === "scheduled" ? "立即發佈" : isPage ? "發佈頁面" : "發佈文章",
        schedule: entry?.status === "scheduled" ? "更新排程時間" : "定時發佈",
        withdraw: entry?.status === "scheduled" ? "取消排程（轉為草稿）" : isPage ? "撤下頁面" : "撤下文章",
        trash: "移至垃圾桶",
        restore: isPage ? "還原頁面" : "還原文章",
        "restore-revision": "還原選取的修訂",
      }[name];
      const confirmMessage =
        name === "schedule"
          ? `確認${label}？內容將於 ${A.formatDateTime(targetTime)} 自動公開。`
          : "確認" + label + "？";
      // Taking an entry out of the trash only brings it back as a draft, so it
      // runs at once; every other action changes what readers see or replaces
      // the working copy.
      if (
        name !== "restore" &&
        !(await A.confirm({
          title: label,
          message: confirmMessage,
          confirmLabel: label,
          cancelLabel: "取消",
          tone: name === "trash" || name === "withdraw" ? "danger" : "default",
        }))
      ) {
        return;
      }
      actionRequested = true;
      syncEditorUI();
      try {
        if (!(await save())) return;
        if (!entry) {
          status("請先填寫並保存文章。", "error");
          return;
        }
        actionBusy = true;
        form.inert = true;
        form.setAttribute("aria-busy", "true");
        status("正在處理…", "saving");
        const request = { revision: entry.revision, ...extra };
        const saved = await mutate("/api/v1/admin/entries/" + encodeURIComponent(entry.id) + "/" + name, {
          method: "POST",
          body: request,
          key: crypto.randomUUID(),
        });
        fill(saved, false);
        if (saved?.id && A.currentRoute()?.route === "entries/editor") A.replaceRoute("entries/edit/" + saved.id);
        status(label + "完成。", "saved");
        A.toast(label + "完成。", "success");
        const refreshed = await Promise.allSettled([invalidateLists({ counts: true }), api(entryDetailURL(saved.id))]);
        if (refreshed[1].status === "fulfilled") revisions(refreshed[1].value.revisions, refreshed[1].value.revision_history);
        if (refreshed.some((result) => result.status === "rejected")) status(label + "完成。列表或修訂紀錄暫時無法更新，可重新載入查看。", "saved");
      } catch (error) {
        if (error.status === 403) {
          status("你沒有執行這項操作的權限，工作稿已保留。", "error");
        } else {
          status(errorText(error), "error");
          const saveStatus = one("#save-status", form);
          if (saveStatus) {
            if (error.status === 401) {
              appendReloginLink(saveStatus);
            } else if (!error.status || error.status >= 500 || error.status === 429) {
              saveStatus.append(" ", A.button("重試", () => action(name, extra), { size: "sm" }));
            }
          }
        }
      } finally {
        actionBusy = false;
        actionRequested = false;
        form.inert = false;
        form.removeAttribute("aria-busy");
        syncEditorUI();
        notifyEditorState();
      }
    }

    // ----- Markdown toolbar and plugin shortcodes -----

    function formatLines(target, prefix, existingPattern) {
      const collapsed = target.selectionStart === target.selectionEnd;
      const start = target.selectionStart === 0 ? 0 : target.value.lastIndexOf("\n", target.selectionStart - 1) + 1;
      const offset = target.selectionStart - start;
      let end = target.selectionEnd > start && target.value[target.selectionEnd - 1] === "\n" ? target.selectionEnd - 1 : target.value.indexOf("\n", target.selectionEnd);
      if (end < 0) end = target.value.length;
      const lines = target.value.slice(start, end).split("\n");
      const nonempty = lines.filter((line) => line.trim());
      const remove = nonempty.length > 0 && nonempty.every((line) => line.startsWith(prefix));
      const transformed = lines.map((line) => (line.trim() || lines.length === 1 ? (remove ? line.slice(prefix.length) : prefix + line.replace(existingPattern, "")) : line));
      const value = transformed.join("\n");
      target.setRangeText(value, start, end, "select");
      if (collapsed) {
        const caret = start + Math.max(0, Math.min(value.length, offset + transformed[0].length - lines[0].length));
        target.setSelectionRange(caret, caret);
      }
      dispatchInput(target);
    }

    function insertCodeBlock(target) {
      const start = target.selectionStart;
      const end = target.selectionEnd;
      const selected = target.value.slice(start, end);
      const runs = selected.match(/`+/g) || [];
      const fence = "`".repeat(Math.max(3, ...runs.map((run) => run.length + 1)));
      const before = start > 0 && target.value[start - 1] !== "\n" ? "\n" : "";
      const after = end < target.value.length && target.value[end] !== "\n" ? "\n" : "";
      const value = before + fence + "\n" + selected + "\n" + fence + after;
      target.setRangeText(value, start, end, "select");
      target.selectionStart = start + before.length + fence.length + 1;
      target.selectionEnd = target.selectionStart + selected.length;
      dispatchInput(target);
    }

    let uploadSeq = 0;

    const UPLOAD_MIME_EXT = {
      "image/png": ".png",
      "image/jpeg": ".jpg",
      "image/gif": ".gif",
      "image/webp": ".webp",
      "application/pdf": ".pdf",
      "text/plain": ".txt",
      "application/zip": ".zip",
    };
    const UPLOAD_EXT_VALID = {
      "image/png": [".png"],
      "image/jpeg": [".jpg", ".jpeg"],
      "image/gif": [".gif"],
      "image/webp": [".webp"],
      "application/pdf": [".pdf"],
      "text/plain": [".txt"],
      "application/zip": [".zip"],
    };

    function formatMediaMarkup(media, altText = "") {
      const alt = String(altText ?? "");
      const inline = !media.mime || INLINE_MIME.includes(media.mime);
      if (bodyFormat() === "html") {
        const tag = document.createElement(inline ? "img" : "a");
        tag.setAttribute(inline ? "src" : "href", media.url);
        if (inline) tag.alt = alt;
        else tag.textContent = alt || media.name || media.url;
        return tag.outerHTML;
      }
      return (inline ? "!" : "") + "[" + alt.replace(/[\\\[\]\r\n]/g, "") + "](" + media.url + ")";
    }

    function normalizeEditorUploadFile(file, { imagesOnly = false } = {}) {
      if (!file) return { error: "無法讀取檔案。" };
      const mime = String(file.type || "").toLowerCase().split(";")[0].trim();
      const rawName = String(file.name || "").trim();
      const dot = rawName.lastIndexOf(".");
      const rawExt = dot > 0 ? rawName.slice(dot).toLowerCase() : "";
      let ext = "";
      if (mime && UPLOAD_MIME_EXT[mime]) {
        const allowed = UPLOAD_EXT_VALID[mime] || [];
        ext = allowed.includes(rawExt) ? rawExt : UPLOAD_MIME_EXT[mime];
      } else if (rawExt) {
        const matched = Object.entries(UPLOAD_EXT_VALID).find(([, list]) => list.includes(rawExt));
        if (matched) ext = rawExt;
      }
      const isImage = INLINE_MIME.includes(mime) || [".png", ".jpg", ".jpeg", ".gif", ".webp"].includes(ext);
      if (!ext || (imagesOnly && !isImage)) {
        return { error: imagesOnly ? "僅支援貼上 PNG、JPEG、GIF 或 WebP 圖片。" : `不支援「${rawName || "檔案"}」的格式。` };
      }
      if (file.size > 10 * 1024 * 1024) {
        return { error: `檔案「${rawName || "圖片"}」超過 10 MB 上限。` };
      }
      const stamp = new Date().toISOString().replace(/[-:T.Z]/g, "").slice(0, 14);
      const base = dot > 0 ? rawName.slice(0, dot).trim() : rawName;
      const stem = !base || /^(blob|image|clipboard)$/i.test(base) ? `pasted-${stamp}-${++uploadSeq}` : base;
      const filename = stem.toLowerCase().endsWith(ext) ? stem : stem + ext;
      return { file, filename, isImage };
    }

    function replaceBodyToken(target, token, replacement) {
      if (!target) return false;
      const idx = target.value.indexOf(token);
      if (idx < 0) return false;
      const prevStart = target.selectionStart;
      const prevEnd = target.selectionEnd;
      const before = target.value.slice(0, idx);
      const after = target.value.slice(idx + token.length);
      target.value = before + replacement + after;
      const delta = replacement.length - token.length;
      const nextStart = prevStart > idx + token.length ? prevStart + delta : prevStart >= idx ? idx + replacement.length : prevStart;
      const nextEnd = prevEnd > idx + token.length ? prevEnd + delta : prevEnd >= idx ? idx + replacement.length : prevEnd;
      try {
        target.setSelectionRange(Math.max(0, nextStart), Math.max(0, nextEnd));
      } catch {}
      return true;
    }

    async function uploadAndInsertFiles(fileList, { imagesOnly = false } = {}) {
      const files = [...(fileList || [])].filter(Boolean);
      if (!files.length) return;
      if (!opened || !canApplyEditorMedia()) return;
      if (!A.can("media.manage")) {
        const message = "你沒有上傳圖片或媒體的權限。";
        status(message, "error");
        A.toast(message, "error");
        return;
      }
      const body = field("body");
      if (!body) return;
      const currentGeneration = editorGeneration;
      const prepared = [];
      for (const file of files) {
        const check = normalizeEditorUploadFile(file, { imagesOnly });
        if (check.error) {
          status(check.error, "error");
          A.toast(check.error, "error");
          continue;
        }
        prepared.push(check);
      }
      if (!prepared.length) return;
      for (const item of prepared) {
        if (editorGeneration !== currentGeneration) return;
        const seq = ++uploadSeq;
        const safeLabel = item.filename.replace(/[\\\[\]\r\n]/g, "");
        const token = bodyFormat() === "html" ? `<!-- uploading:${seq}:${safeLabel} -->` : `![上傳中：${safeLabel}…](uploading:${seq})`;
        const start = typeof body.selectionStart === "number" ? body.selectionStart : body.value.length;
        const end = typeof body.selectionEnd === "number" ? body.selectionEnd : start;
        const prefix = start > 0 && body.value[start - 1] !== "\n" && body.value[start - 1] !== " " ? "\n" : "";
        const suffix = end < body.value.length && body.value[end] !== "\n" ? "\n" : "";
        body.setRangeText(prefix + token + suffix, start, end, "end");
        status(`正在上傳「${item.filename}」…`, "saving");
        const payload = new FormData();
        payload.append("file", item.file, item.filename);
        try {
          const result = await mutate("/api/v1/admin/media", { method: "POST", body: payload });
          mediaByID.set(result.id, result);
          if (editorGeneration !== currentGeneration) {
            A.toast(`「${result.name || item.filename}」已上傳至媒體庫。`, "info");
            return;
          }
          if (actionBusy || actionRequested) {
            replaceBodyToken(body, token, "");
            status("圖片已上傳，文章處理完成後可在圖片庫中選取。", "saving");
            return;
          }
          const markup = formatMediaMarkup(result, result.name || item.filename);
          if (!replaceBodyToken(body, token, markup)) {
            body.setRangeText(markup, body.selectionStart, body.selectionEnd, "end");
          }
          changed();
          A.toast(`已插入「${result.name || item.filename}」。`, "success");
        } catch (error) {
          if (editorGeneration === currentGeneration) {
            replaceBodyToken(body, token, "");
          }
          const msg = errorText(error);
          status(msg, "error");
          A.toast(msg, "error");
        }
      }
    }

    function wrapSelection(target, before, after = before, placeholder = "") {
      const start = target.selectionStart;
      const end = target.selectionEnd;
      const selected = target.value.slice(start, end) || placeholder;
      const value = before + selected + after;
      target.setRangeText(value, start, end, "select");
      target.setSelectionRange(start + before.length, start + before.length + selected.length);
      dispatchInput(target);
    }

    function updateCharCount(target) {
      const countEl = one("[data-editor-char-count]", sourcePane);
      if (!countEl || !target) return;
      const text = target.value || "";
      const chars = text.replace(/\s+/g, "").length;
      const cjk = (text.match(/[\u4e00-\u9fff\u3040-\u30ff\uac00-\ud7af]/g) || []).length;
      const latinWords = (text.replace(/[\u4e00-\u9fff\u3040-\u30ff\uac00-\ud7af]/g, " ").match(/[A-Za-z0-9_'-]+/g) || []).length;
      const totalWords = cjk + latinWords;
      countEl.textContent = totalWords ? `${totalWords} 字 · ${chars} 字元` : "0 字";
    }

    function attachMarkdownToolbar(target) {
      if (!target || target.dataset.markdownToolbar) return;
      target.dataset.markdownToolbar = "ready";
      const toolbar = el("div", { class: "markdown-toolbar hk-md-toolbar", role: "toolbar", "aria-label": "文字格式" });
      const actions = [
        ["粗體", "bold", () => wrapSelection(target, "**", "**", "粗體文字"), "Ctrl+B"],
        ["斜體", "italic", () => wrapSelection(target, "*", "*", "斜體文字"), "Ctrl+I"],
        ["連結", "link", () => wrapSelection(target, "[", "](https://)", "連結文字"), "Ctrl+K"],
        ["標題", "heading-1", () => formatLines(target, "# ", /^#{1,6}\s+/)],
        ["副標題", "heading-2", () => formatLines(target, "## ", /^#{1,6}\s+/)],
        ["引用", "quote", () => formatLines(target, "> ", /^>\s+/)],
        ["清單", "list", () => formatLines(target, "- ", /^[-*+]\s+/)],
        ["程式碼", "code", () => insertCodeBlock(target)],
      ];
      for (const [label, iconName, run, shortcut] of actions) {
        const node = A.button("", run, { size: "sm", title: shortcut ? `${label} (${shortcut})` : label, ariaLabel: label });
        node.replaceChildren(A.icon(iconName), el("span", { class: "hk-sr" }, label));
        node.dataset.markdownAction = "";
        toolbar.append(node);
      }
      const quickFileInput = el("input", {
        type: "file",
        accept: "image/jpeg,image/png,image/gif,image/webp",
        multiple: true,
        hidden: true,
        tabIndex: -1,
        "aria-hidden": "true",
      });
      quickFileInput.addEventListener("change", async (event) => {
        const selected = [...(event.target.files || [])];
        event.target.value = "";
        if (selected.length) await uploadAndInsertFiles(selected, { imagesOnly: true });
      });
      const imageBtn = A.button("", () => quickFileInput.click(), { size: "sm", title: "上傳圖片到游標位置（也支援直接貼上或拖放圖片）", ariaLabel: "圖片" });
      imageBtn.replaceChildren(A.icon("image"), el("span", { class: "hk-sr" }, "圖片"));
      imageBtn.dataset.requires = "media.manage";
      imageBtn.dataset.editorUploadImage = "";
      toolbar.append(imageBtn, quickFileInput);
      const label = target.parentElement?.tagName === "LABEL" ? target.parentElement : target;
      label.before(toolbar);
      A.applyPermissions(toolbar);
      const attachEmojiButton = optional("attachEmojiButton");
      if (attachEmojiButton) {
        try {
          attachEmojiButton(target, toolbar);
          // The shared emoji trigger uses public button styling; restyle it here.
          for (const trigger of all(".emoji-picker-trigger", toolbar)) {
            trigger.classList.remove("secondary");
            trigger.classList.add("hk-btn", "hk-btn--sm");
          }
        } catch {}
      }
      const charCount = el("span", { class: "hk-md-toolbar__count hk-muted", dataset: { editorCharCount: "" } }, "0 字");
      const hint = el("span", { class: "hk-md-toolbar__hint", "aria-hidden": "true" }, "支援貼上或拖放圖片");
      hint.dataset.requires = "media.manage";
      const meta = el("span", { class: "hk-md-toolbar__meta" }, hint, charCount);
      toolbar.append(meta);
      A.applyPermissions(toolbar);
      updateCharCount(target);
      target.addEventListener("input", () => updateCharCount(target));
      target.addEventListener("compositionstart", () => { isComposing = true; clearTimeout(timer); });
      target.addEventListener("compositionend", () => { isComposing = false; changed(); });
      target.addEventListener("keydown", (event) => {
        if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey) {
          const k = String(event.key).toLowerCase();
          if (k === "b") { event.preventDefault(); wrapSelection(target, "**", "**", "粗體文字"); return; }
          if (k === "i") { event.preventDefault(); wrapSelection(target, "*", "*", "斜體文字"); return; }
          if (k === "k") { event.preventDefault(); wrapSelection(target, "[", "](https://)", "連結文字"); return; }
        }
        if (event.key === "Tab" && !event.ctrlKey && !event.metaKey && !event.altKey) {
          const start = target.selectionStart;
          const end = target.selectionEnd;
          if (start !== end || event.shiftKey) {
            event.preventDefault();
            const lineStart = start === 0 ? 0 : target.value.lastIndexOf("\n", start - 1) + 1;
            const lineEndIdx = target.value.indexOf("\n", end);
            const lineEnd = lineEndIdx < 0 ? target.value.length : lineEndIdx;
            const lines = target.value.slice(lineStart, lineEnd).split("\n");
            const out = lines.map((line) => (event.shiftKey ? line.replace(/^(?: {1,2}|\t)/, "") : "  " + line)).join("\n");
            target.setRangeText(out, lineStart, lineEnd, "select");
            dispatchInput(target);
          } else {
            event.preventDefault();
            target.setRangeText("  ", start, end, "end");
            dispatchInput(target);
          }
          return;
        }
        if (event.key === "Enter" && !event.isComposing && !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
          const pos = target.selectionStart;
          if (pos !== target.selectionEnd) return;
          const lineStart = pos === 0 ? 0 : target.value.lastIndexOf("\n", pos - 1) + 1;
          const line = target.value.slice(lineStart, pos);
          const m = line.match(/^(\s*)([-*+]|\d+\.)(\s+)(.*)$/);
          if (!m) return;
          event.preventDefault();
          const [, indent, marker, space, rest] = m;
          if (!rest.trim()) {
            target.setRangeText("", lineStart, pos, "end");
          } else {
            const nextMarker = /^\d+\.$/.test(marker) ? String(parseInt(marker, 10) + 1) + "." : marker;
            target.setRangeText("\n" + indent + nextMarker + space, pos, pos, "end");
          }
          dispatchInput(target);
        }
      });
    }

    function attachDirectMediaUpload(target, dropZone) {
      if (!target || target.dataset.directUploadBound) return;
      target.dataset.directUploadBound = "ready";
      target.addEventListener("paste", (event) => {
        const clipboard = event.clipboardData;
        if (!clipboard) return;
        const files = [];
        for (const item of [...(clipboard.items || [])]) {
          if (item.kind === "file" && /^image\//i.test(item.type || "")) {
            const file = item.getAsFile?.();
            if (file) files.push(file);
          }
        }
        if (!files.length) {
          for (const file of [...(clipboard.files || [])]) {
            if (/^image\//i.test(file.type || "")) files.push(file);
          }
        }
        if (!files.length) return;
        event.preventDefault();
        uploadAndInsertFiles(files, { imagesOnly: true });
      });

      const zone = dropZone || target;
      let dragDepth = 0;
      const hasFiles = (event) => [...(event.dataTransfer?.types || [])].includes("Files");
      zone.addEventListener("dragenter", (event) => {
        if (!hasFiles(event) || !A.can("media.manage")) return;
        event.preventDefault();
        dragDepth++;
        zone.dataset.dropActive = "true";
      });
      zone.addEventListener("dragover", (event) => {
        if (!hasFiles(event) || !A.can("media.manage")) return;
        event.preventDefault();
        if (event.dataTransfer) event.dataTransfer.dropEffect = "copy";
        zone.dataset.dropActive = "true";
      });
      zone.addEventListener("dragleave", (event) => {
        if (!hasFiles(event)) return;
        dragDepth = Math.max(0, dragDepth - 1);
        if (dragDepth === 0) delete zone.dataset.dropActive;
      });
      zone.addEventListener("drop", (event) => {
        if (!hasFiles(event)) return;
        dragDepth = 0;
        delete zone.dataset.dropActive;
        const files = [...(event.dataTransfer?.files || [])];
        if (!files.length) return;
        event.preventDefault();
        uploadAndInsertFiles(files, { imagesOnly: false });
      });
    }

    function attachPluginShortcodes(target) {
      const panel = one("#editor-plugins", form);
      if (!panel) return;
      const toolbar = one(".hk-md-toolbar", sourcePane);
      if (toolbar) {
        const hint = one(".hk-md-toolbar__hint", toolbar);
        if (hint) hint.before(panel);
        else toolbar.append(panel);
      }
      const list = one("#editor-plugin-list", form);
      const pluginStatus = one("#editor-plugin-status", form);
      let loading = false;
      let loaded = false;
      panel.addEventListener("toggle", async () => {
        if (!panel.open || loaded || loading) return;
        loading = true;
        A.setStatus(pluginStatus, "載入中…", "loading");
        try {
          const { items = [] } = (await api("/api/v1/admin/plugins")) || {};
          list.replaceChildren();
          for (const plugin of items) {
            list.append(el("h3", { class: "hk-section-title" }, plugin.name + " · " + plugin.version));
            for (const { id, label } of plugin.shortcodes || []) {
              list.append(
                A.button(
                  label,
                  () => {
                    const start = target.selectionStart;
                    const end = target.selectionEnd;
                    const selection = target.value.slice(start, end);
                    const prefix = (start ? "\n\n" : "") + "[" + id + "]\n";
                    const suffix = "\n[/" + id + "]" + (end < target.value.length ? "\n\n" : "");
                    target.setRangeText(prefix + selection + suffix, start, end);
                    target.setSelectionRange(start + prefix.length, start + prefix.length + selection.length);
                    panel.open = false;
                    dispatchInput(target);
                  },
                  { size: "sm" },
                ),
              );
            }
          }
          loaded = true;
          A.setStatus(pluginStatus, items.length ? "" : "尚未安裝內容外掛。", items.length ? "" : "empty");
        } catch (error) {
          A.setStatus(pluginStatus, errorText(error) + "。可關閉再展開重試。", "error");
        } finally {
          loading = false;
        }
      });
    }

    // ----- Preview -----

    function resetPreview() {
      previewGeneration++;
      clearTimeout(previewTimer);
      previewAbort?.abort();
      if (previewFrame) {
        previewFrame.hidden = true;
        previewFrame.removeAttribute("src");
        previewFrame.dataset.loadedUrl = "";
      }
      if (previewContent) {
        previewContent.hidden = true;
        previewContent.replaceChildren();
      }
      if (previewButton) previewButton.disabled = false;
      A.setStatus(previewStatus, "");
    }

    function splitAvailable() {
      return !splitQuery || splitQuery.matches;
    }

    function setMode(next) {
      if (next === "split" && !splitAvailable()) next = "preview";
      if (!["write", "preview", "split"].includes(next)) next = "write";
      const previous = mode;
      mode = next;
      if (panes) panes.dataset.mode = mode;
      if (previewPanel) previewPanel.hidden = mode === "write";
      if (sourcePane) sourcePane.hidden = mode === "preview";
      for (const button of all("[data-editor-mode]", modeGroup)) button.setAttribute("aria-pressed", button.dataset.editorMode === mode ? "true" : "false");
      if (splitButton) splitButton.hidden = !splitAvailable();
      clearTimeout(previewTimer);
      if (mode === "write") {
        previewGeneration++;
        if (previewButton) previewButton.disabled = false;
      } else if (previous === "write" || (previewFrame?.hidden && previewContent?.hidden)) renderPreview();
    }

    function readOnlyPreview(html) {
      const template = document.createElement("template");
      template.innerHTML = html || "";
      for (const nested of template.content.querySelectorAll("form")) {
        const group = document.createElement("div");
        for (const name of ["class", "role", "aria-label"]) {
          if (nested.hasAttribute(name)) group.setAttribute(name, nested.getAttribute(name));
        }
        group.dataset.previewForm = "";
        for (const control of nested.querySelectorAll("input, select, textarea, button")) control.disabled = true;
        group.append(...nested.childNodes);
        nested.replaceWith(group);
      }
      return template.content;
    }

    function buildPreviewPayload() {
      const current = values();
      return {
        id: entry?.id || "",
        kind: current.kind,
        slug: current.slug,
        language: current.language || "",
        active_lang: activeLangTab || "",
        title: current.title,
        body: current.body,
        format: current.format,
        excerpt: current.excerpt,
        translations: current.translations || [],
        published_at: current.published_at,
        pinned: current.pinned,
        priority: current.priority,
        allow_comments: current.allow_comments,
        page_template: current.kind === "page" ? current.page_template || "" : "",
        cover_media_id: current.cover_media_id || "",
        taxonomies: current.taxonomies,
      };
    }

    function stylesSignature(doc) {
      return [...doc.querySelectorAll('head link[rel="stylesheet"]')].map((n) => n.getAttribute("href") || "").join("|");
    }

    async function updatePreviewFrame(embedURL, signal, generation) {
      if (!previewFrame) return false;
      const alreadyLoaded = !!previewFrame.dataset.loadedUrl && previewFrame.contentDocument?.querySelector("#main");
      if (alreadyLoaded && typeof DOMParser === "function") {
        try {
          const resp = await fetch(embedURL, { credentials: "same-origin", signal });
          if (generation !== previewGeneration) return true;
          if (resp.ok) {
            const html = await resp.text();
            if (generation !== previewGeneration) return true;
            const parsed = new DOMParser().parseFromString(html, "text/html");
            const curDoc = previewFrame.contentDocument;
            const curMain = curDoc?.querySelector("#main");
            const nextMain = parsed.querySelector("#main");
            if (curDoc && curMain && nextMain && stylesSignature(curDoc) === stylesSignature(parsed)) {
              const scroller = curDoc.scrollingElement || curDoc.documentElement;
              const prevTop = scroller ? scroller.scrollTop : 0;
              curDoc.title = parsed.title;
              curDoc.body.className = parsed.body.className;
              curMain.replaceWith(curDoc.importNode(nextMain, true));
              if (scroller) scroller.scrollTop = prevTop;
              try {
                previewFrame.contentWindow?.initializeCodeCopy?.(curDoc.querySelector("#main"));
              } catch {}
              previewFrame.dataset.loadedUrl = embedURL;
              previewFrame.hidden = false;
              if (previewContent) previewContent.hidden = true;
              return true;
            }
          }
        } catch (err) {
          if (err?.name === "AbortError") throw err;
        }
      }
      previewFrame.dataset.loadedUrl = embedURL;
      previewFrame.hidden = false;
      if (previewContent) previewContent.hidden = true;
      previewFrame.src = embedURL;
      return true;
    }

    let previewAbort = null;
    async function renderPreview() {
      if (!previewFrame && !previewContent) return;
      clearTimeout(previewTimer);
      previewAbort?.abort();
      const controller = new AbortController();
      previewAbort = controller;
      const generation = ++previewGeneration;
      const edit = editGeneration;
      if (previewButton) previewButton.disabled = true;
      A.setStatus(previewStatus, "正在產生公開版預覽…", "loading");
      try {
        const payload = buildPreviewPayload();
        let usedRealPreview = false;
        if (previewFrame) {
          try {
            const session = await api("/api/v1/admin/preview/session", {
              method: "POST",
              signal: controller.signal,
              body: payload,
            });
            if (generation !== previewGeneration) return;
            if (session?.embed_url) {
              await updatePreviewFrame(session.embed_url, controller.signal, generation);
              if (generation !== previewGeneration) return;
              usedRealPreview = true;
            }
          } catch (sessionError) {
            if (sessionError?.name === "AbortError") return;
            if (sessionError?.status !== 404) throw sessionError;
          }
        }
        if (!usedRealPreview && previewContent) {
          const current = values();
          const previewTitle = field("title")?.value || current.title;
          const previewExcerpt = field("excerpt")?.value || current.excerpt;
          const previewBody = field("body")?.value ?? current.body;
          const result = await api("/api/v1/admin/preview", {
            method: "POST",
            signal: controller.signal,
            body: {
              body: previewBody,
              format: current.format,
              kind: current.kind,
              title: previewTitle,
              excerpt: previewExcerpt,
              slug: current.slug,
              taxonomies: current.taxonomies,
              page_template: current.kind === "page" ? current.page_template || "" : "",
              cover_media_id: current.cover_media_id || "",
            },
          });
          if (generation !== previewGeneration) return;
          if (previewFrame) previewFrame.hidden = true;
          previewContent.replaceChildren(readOnlyPreview(result?.html));
          previewContent.classList.toggle("prose", !previewContent.querySelector("[data-page-template]"));
          previewContent.hidden = false;
          try {
            optional("initializeCodeCopy")?.(previewContent);
            optional("handleFriendImageErrors")?.();
            optional("enhanceImages")?.();
          } catch {}
        }
        A.setStatus(previewStatus, edit === editGeneration ? "" : "內容已變更，可更新預覽。", edit === editGeneration ? "" : "dirty");
      } catch (error) {
        if (error?.name === "AbortError") return;
        if (generation === previewGeneration) A.setStatus(previewStatus, errorText(error), "error");
      } finally {
        if (previewAbort === controller) previewAbort = null;
        if (generation === previewGeneration && previewButton) previewButton.disabled = false;
      }
    }

    async function openFullPublicPreview() {
      if (!opened) return;
      const popup = window.open("", "_blank");
      try {
        const session = await api("/api/v1/admin/preview/session", {
          method: "POST",
          body: buildPreviewPayload(),
        });
        if (!session?.url) {
          popup?.close();
          A.toast("無法產生公開版預覽。", "error");
          return;
        }
        if (popup) {
          popup.location.href = session.url;
        } else {
          A.toast("瀏覽器封鎖了新分頁，請允許彈出視窗後重試。", "warning");
        }
      } catch (error) {
        popup?.close();
        A.toast("無法產生公開版預覽：" + errorText(error), "error");
      }
    }

    // Proportional scroll sync between editor textarea and preview in split mode.
    (() => {
      const editorField = field("body");
      if (!editorField) return;
      let syncing = false;
      const syncScroll = (from, to) => {
        if (mode !== "split" || syncing || !to) return;
        const maxFrom = from.scrollHeight - from.clientHeight;
        const maxTo = to.scrollHeight - to.clientHeight;
        if (maxFrom <= 0 || maxTo <= 0) return;
        syncing = true;
        to.scrollTop = (from.scrollTop / maxFrom) * maxTo;
        requestAnimationFrame(() => { syncing = false; });
      };
      editorField.addEventListener(
        "scroll",
        () => {
          if (previewFrame && !previewFrame.hidden) {
            const scroller = previewFrame.contentDocument?.scrollingElement || previewFrame.contentDocument?.documentElement;
            if (scroller) syncScroll(editorField, scroller);
          } else if (previewContent && !previewContent.hidden) {
            syncScroll(editorField, previewContent);
          }
        },
        { passive: true },
      );
      previewContent?.addEventListener("scroll", () => syncScroll(previewContent, editorField), { passive: true });
    })();

    // ----- Media -----

    function updateCoverPreview() {
      const preview = one("#cover-preview", form);
      const remove = one("#cover-remove", form);
      const id = field("cover_media_id")?.value || "";
      if (remove && !remove.dataset.permissionHidden) remove.hidden = !id;
      if (!preview) return;
      preview.replaceChildren();
      preview.hidden = !id;
      if (!id) return;
      const media = mediaByID.get(id);
      preview.append(el("img", { src: media?.variants?.["320"] || media?.url || "/media/" + encodeURIComponent(id) + "/cover?width=320", alt: "文章封面預覽" }));
    }

    function canApplyEditorMedia() {
      if (!actionBusy && !actionRequested) return true;
      status("正在處理目前文章，請完成後再插入媒體。", "saving");
      return false;
    }

    function chooseCover(media) {
      if (!opened || !canApplyEditorMedia()) return false;
      if (!field("cover_media_id")) return;
      mediaByID.set(media.id, media);
      field("cover_media_id").value = media.id;
      updateCoverPreview();
      changed();
    }

    async function insertMedia(media, { promptAlt = true } = {}) {
      if (!opened || !canApplyEditorMedia()) return false;
      let alt = media.name || "";
      if (promptAlt) {
        const entered = await A.prompt(
          {
            title: "插入圖片或附件",
            message: "圖片替代文字",
            placeholder: "留空則使用空白替代文字",
            confirmLabel: "插入",
            cancelLabel: "略過",
          },
          media.name || "",
        );
        alt = entered ?? "";
      }
      if (!opened || !canApplyEditorMedia()) return false;
      const markup = formatMediaMarkup(media, alt);
      const body = field("body");
      body.setRangeText(markup, body.selectionStart, body.selectionEnd, "end");
      changed();
    }

    function insertEmote(emote) {
      if (!opened || !canApplyEditorMedia()) return false;
      if (!emote || !/^[a-f0-9]{32}$/.test(String(emote.id || ""))) return false;
      const body = field("body");
      if (!body) return false;
      const token = ":emote_" + emote.id + ":";
      body.setRangeText(token, body.selectionStart, body.selectionEnd, "end");
      changed();
      return true;
    }

    // ----- Category dialog -----

    function closeCategoryDialog() {
      if (categoryDialog?.open) categoryDialog.close();
    }

    async function createCategoryFromDialog() {
      if (!categoryNameInput || !categorySlugInput) return;
      const name = categoryNameInput.value.trim();
      const slug = categorySlugInput.value.trim();
      if (!name) {
        A.setStatus(categoryStatus, "請輸入分類名稱。", "error");
        categoryNameInput.focus();
        return;
      }
      if (!slug || !/^[\p{L}\p{N}_-]+$/u.test(slug)) {
        A.setStatus(categoryStatus, "分類 slug 僅可使用字母、數字、連字號與底線。", "error");
        categorySlugInput.focus();
        return;
      }
      if (categoryCreateButton) categoryCreateButton.disabled = true;
      const categoryGeneration = editorGeneration;
      const originalCategory = pageCategorySelect?.value || "";
      const shouldAssignCategory = assignCreatedCategory || !originalCategory;
      const shouldAssignFreeform = assignCreatedCategoryToFreeform;
      assignCreatedCategory = false;
      assignCreatedCategoryToFreeform = false;
      A.setStatus(categoryStatus, "正在建立分類…", "saving");
      try {
        const created = await mutate("/api/v1/admin/categories", { method: "POST", body: { name, slug } });
        categories.merge([{ ...created, kind: created?.kind || "category" }]);
        if (categoryGeneration === editorGeneration) {
          if (pageCategorySelect && isSingleCategoryPage() && shouldAssignCategory && pageCategorySelect.value === originalCategory) {
            pageCategorySelect.value = categories.key(created);
            field("categories").value = created.name;
            categoryPicker?.syncFromBacking();
            changed();
          } else if (shouldAssignFreeform && !isSingleCategoryPage()) {
            categoryPicker?.add(created.name);
          }
        }
        if (categoryNameInput.value.trim() === name && categorySlugInput.value.trim() === slug) {
          categoryNameInput.value = "";
          categorySlugInput.value = "";
          categorySlugEdited = false;
        }
        A.setStatus(categoryStatus, "已建立分類「" + created.name + "」。", "saved");
        A.toast("已建立分類「" + created.name + "」。", "success");
        closeCategoryDialog();
        categories.load(true).catch(() => {});
      } catch (error) {
        if (categoryGeneration === editorGeneration && shouldAssignCategory) assignCreatedCategory = true;
        A.setStatus(categoryStatus, errorText(error), "error");
      } finally {
        if (categoryCreateButton) categoryCreateButton.disabled = false;
      }
    }

    // ----- Wiring -----

    attachMarkdownToolbar(field("body"));
    attachDirectMediaUpload(field("body"), sourcePane);
    attachPluginShortcodes(field("body"));

    form.addEventListener("input", (event) => {
      if (previewContent?.contains(event.target)) return;
      if (categoryDialog?.contains(event.target)) return;
      if (event.target.closest?.(".hk-tax-picker")) return;
      if (!opened) return;
      if (event.target === publishedDateInput || event.target === publishedTimeInput) {
        syncHiddenPublishedAt();
      }
      if (event.target.name === "is_pinned" && field("pinned")) {
        const current = Number(field("pinned").value) || 0;
        if (event.target.checked && current <= 0) field("pinned").value = "1";
        if (!event.target.checked && current > 0) field("pinned").value = "0";
      } else if (event.target.name === "pinned" && field("is_pinned")) {
        field("is_pinned").checked = (Number(event.target.value) || 0) > 0;
      }
      if (event.target.name === "format") syncFormatTools();
      if (event.target.name === "language") renderLangTabs();
      if (event.target === templateSelect && templateSelect.value === "builtin-section") openAncestorDetails(pageCategorySelect);
      changed();
    });
    form.addEventListener("change", (event) => {
      // Selects and checkboxes already fire input; this keeps older engines covered.
      if (previewContent?.contains(event.target) || categoryDialog?.contains(event.target) || event.target.closest?.(".hk-tax-picker") || !opened) return;
      if (event.target === publishedDateInput || event.target === publishedTimeInput) {
        syncHiddenPublishedAt();
      }
      if (event.target.name === "is_pinned" && field("pinned")) {
        const current = Number(field("pinned").value) || 0;
        if (event.target.checked && current <= 0) field("pinned").value = "1";
        if (!event.target.checked && current > 0) field("pinned").value = "0";
      } else if (event.target.name === "pinned" && field("is_pinned")) {
        field("is_pinned").checked = (Number(event.target.value) || 0) > 0;
      }
      if (event.target.name === "format") syncFormatTools();
      syncEditorUI();
    });
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      if (!opened) return;
      save();
    });
    form.addEventListener("keydown", (event) => {
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && String(event.key).toLowerCase() === "s") {
        event.preventDefault();
        if (opened) save();
        return;
      }
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key === "Enter" && !event.isComposing) {
        if (document.querySelector("dialog[open]") || categoryDialog?.contains(event.target)) return;
        if (!opened || !A.can("entries.publish") || entry?.status === "trash") return;
        const publishBtn = one("#publish", form);
        if (!publishBtn || publishBtn.hidden || publishBtn.disabled) return;
        event.preventDefault();
        action("publish");
      }
    });
    previewContent?.addEventListener("submit", (event) => {
      event.preventDefault();
      event.stopPropagation();
    });
    window.addEventListener("beforeunload", (event) => {
      if (dirty || saving) {
        remember();
        if (A.isLeaving()) return;
        event.preventDefault();
        event.returnValue = "";
      }
    });
    window.addEventListener("pagehide", () => {
      if (dirty || saving) remember();
    });
    window.addEventListener("online", () => {
      if (dirty) save(true);
    });

    async function permanentDelete() {
      if (actionBusy || actionRequested) {
        status("正在處理目前文章，請稍候。", "saving");
        return;
      }
      if (saving) {
        status("正在完成草稿保存…", "saving");
        const ok = await saving;
        if (!ok) return;
      }
      if (!entry || entry.status !== "trash") {
        status("請先將內容移至垃圾桶，再執行永久刪除。", "error");
        return;
      }
      const isPage = field("kind")?.value === "page";
      const word = isPage ? "頁面" : "文章";
      const title = entry.title || field("title")?.value.trim() || "未命名" + word;
      if (
        !(await A.confirm({
          title: "永久刪除" + word,
          message: "確定永久刪除〈" + title + "〉？刪除後無法復原，這篇" + word + "的修訂紀錄與所有留言將一併清除。",
          confirmLabel: "永久刪除",
          cancelLabel: "取消",
          tone: "danger",
        }))
      ) {
        return;
      }
      actionRequested = true;
      syncEditorUI();
      const targetID = entry.id;
      const listKind = entry.kind || (isPage ? "page" : "post");
      const draftStorageKey = draftKey();
      try {
        actionBusy = true;
        form.inert = true;
        form.setAttribute("aria-busy", "true");
        status("正在永久刪除…", "saving");
        await mutate("/api/v1/admin/entries/" + encodeURIComponent(targetID), {
          method: "DELETE",
          key: crypto.randomUUID(),
        });
        clearTimeout(timer);
        clearTimeout(previewTimer);
        removeDraft(draftStorageKey);
        entry = null;
        opened = false;
        setDirtyFlag(false);
        A.toast("已永久刪除〈" + title + "〉。", "success");
        await invalidateLists({ counts: true });
        A.navigate(listKind === "page" ? "entries/pages" : "entries/posts");
      } catch (error) {
        if (error.status === 403) {
          status("你沒有執行這項操作的權限，工作稿已保留。", "error");
        } else {
          status(errorText(error), "error");
        }
      } finally {
        actionBusy = false;
        actionRequested = false;
        form.inert = false;
        form.removeAttribute("aria-busy");
        syncEditorUI();
        notifyEditorState();
      }
    }

    one("#publish", form)?.addEventListener("click", () => action("publish"));
    scheduleBarButton?.addEventListener("click", () => action("schedule"));
    scheduleSideButton?.addEventListener("click", () => action("schedule"));
    unscheduleSideButton?.addEventListener("click", () => action("withdraw"));
    for (const presetBtn of all("[data-published-preset]", form)) {
      presetBtn.addEventListener("click", () => {
        const preset = presetBtn.dataset.publishedPreset;
        const now = new Date();
        let target = now;
        if (preset === "+1h") {
          target = new Date(now.getTime() + 60 * 60 * 1000);
        } else if (preset === "tomorrow9") {
          target = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1, 9, 0, 0, 0);
        }
        setPublishedDateTime(target);
        changed();
      });
    }
    for (const name of ["withdraw", "trash", "restore"]) one("#" + name, form)?.addEventListener("click", () => action(name));
    one("#editor-delete-permanent", form)?.addEventListener("click", permanentDelete);
    one("#delete-permanent", form)?.addEventListener("click", permanentDelete);
    one("#export-draft", form)?.addEventListener("click", downloadDraft);
    reload?.addEventListener("click", async () => {
      if (!entry || saving || actionBusy) return;
      if (
        dirty &&
        !(await A.confirm({
          title: "重新載入伺服器版本",
          message: "目前文字將先下載為原稿，再載入伺服器版本。繼續嗎？",
          confirmLabel: "繼續載入",
          cancelLabel: "取消",
          tone: "warning",
        }))
      ) {
        return;
      }
      if (dirty) downloadDraft();
      const loading = ++loadGeneration;
      const generation = editorGeneration;
      const edits = editGeneration;
      const originalKey = draftKey();
      try {
        const result = await api(entryDetailURL(entry.id));
        if (loading !== loadGeneration || generation !== editorGeneration || edits !== editGeneration) return;
        removeDraft(originalKey);
        fill(result.entry, false);
        revisions(result.revisions, result.revision_history);
        invalidateLists({ counts: false });
      } catch (error) {
        if (loading === loadGeneration && generation === editorGeneration) status(errorText(error), "error");
      }
    });

    one("[data-editor-slug-from-title]", form)?.addEventListener("click", () => {
      const title = field("title");
      const slug = slugify(title.value);
      if (!slug) {
        status("請先輸入標題，再由標題產生網址。", "error");
        title.focus();
        return;
      }
      field("slug").value = slug;
      dispatchInput(field("slug"));
    });
    one("[data-editor-slug-auto]", form)?.addEventListener("click", () => {
      const slug = field("slug");
      if (!slug) return;
      slug.value = "";
      dispatchInput(slug);
    });

    modeGroup?.addEventListener("click", (event) => {
      const button = event.target.closest("[data-editor-mode]");
      if (!button || !modeGroup.contains(button)) return;
      setMode(button.dataset.editorMode);
    });
    sideToggle?.addEventListener("click", () => {
      if (focusMode) setSideCollapsed(false);
      else setSideCollapsed(!sideCollapsed);
    });
    focusToggle?.addEventListener("click", () => {
      setFocusMode(!focusMode);
    });
    syncWorkspaceChrome();
    previewButton?.addEventListener("click", () => {
      if (mode === "write") setMode("preview");
      else renderPreview();
    });
    previewOpenTab?.addEventListener("click", openFullPublicPreview);
    previewPublicMenu?.addEventListener("click", openFullPublicPreview);
    previewViewportGroup?.addEventListener("click", (event) => {
      const btn = event.target.closest("[data-preview-viewport-btn]");
      if (!btn || !previewViewportGroup.contains(btn)) return;
      const vp = btn.dataset.previewViewportBtn === "mobile" ? "mobile" : "desktop";
      if (previewPanel) previewPanel.dataset.previewViewport = vp;
      for (const item of all("[data-preview-viewport-btn]", previewViewportGroup)) {
        item.setAttribute("aria-pressed", item.dataset.previewViewportBtn === vp ? "true" : "false");
      }
    });
    const onSplitChange = () => {
      if (splitButton) splitButton.hidden = !splitAvailable();
      if (mode === "split" && !splitAvailable()) setMode("preview");
    };
    if (splitQuery?.addEventListener) splitQuery.addEventListener("change", onSplitChange);
    else splitQuery?.addListener?.(onSplitChange);

    one("#cover-remove", form)?.addEventListener("click", () => {
      if (!canApplyEditorMedia()) return;
      field("cover_media_id").value = "";
      updateCoverPreview();
      changed();
    });
    one("#media-library-open", form)?.addEventListener("click", () => {
      A.openMediaPicker({
        title: "圖片庫",
        generation: () => editorGeneration,
        actions: [
          { label: (media, inline) => (inline ? "插入正文" : "插入下載連結"), handler: insertMedia, primary: true },
          { label: "設為封面", inlineOnly: true, handler: chooseCover },
        ],
      });
    });
    const upload = one("#upload", form);
    upload?.addEventListener("change", async (event) => {
      const files = [...(event.target.files || [])];
      event.target.value = "";
      if (!files.length) return;
      await uploadAndInsertFiles(files, { imagesOnly: false });
    });

    const syncSelectedCategory = () => {
      const selected = categories.find(pageCategorySelect.value);
      field("categories").value = selected ? selected.name : "";
    };
    pageCategorySelect?.addEventListener("input", syncSelectedCategory);
    pageCategorySelect?.addEventListener("change", syncSelectedCategory);

    const openCategoryDialog = ({ forFreeform = false } = {}) => {
      if (!categoryDialog || typeof categoryDialog.showModal !== "function") return;
      assignCreatedCategory = !forFreeform;
      assignCreatedCategoryToFreeform = !!forFreeform;
      A.setStatus(categoryStatus, "");
      if (!categoryDialog.open) categoryDialog.showModal();
      categoryNameInput?.focus();
    };
    one("#editor-new-category", form)?.addEventListener("click", () => openCategoryDialog({ forFreeform: false }));
    one("[data-editor-open-new-category]", form)?.addEventListener("click", () => openCategoryDialog({ forFreeform: true }));
    if (categoryDialog) {
      for (const close of all("[data-dialog-close]", categoryDialog)) close.addEventListener("click", closeCategoryDialog);
      categoryDialog.addEventListener("close", () => {
        const opener = one("#editor-new-category", form);
        if (opener && !opener.hidden) opener.focus({ preventScroll: true });
      });
      categoryCreateButton?.addEventListener("click", createCategoryFromDialog);
      categoryDialog.addEventListener("keydown", (event) => {
        if (event.key === "Enter" && event.target.matches?.("input")) {
          event.preventDefault();
          createCategoryFromDialog();
        }
      });
      categorySlugInput?.addEventListener("input", () => {
        categorySlugEdited = categorySlugInput.value.trim() !== "";
      });
      categoryNameInput?.addEventListener("input", () => {
        if (categorySlugEdited || !categorySlugInput) return;
        categorySlugInput.value = slugify(categoryNameInput.value);
      });
    }

    categories.subscribe(renderCategoryControls);
    tags.subscribe(() => tagPicker?.refresh());
    pageTemplates.subscribe(() => selectPageTemplate(templateSelect?.value || entry?.page_template || ""));
    A.readingPolicy?.subscribe?.(() => syncEditorUI());
    renderCategoryControls();
    pageTemplates.load();
    categories.load().catch(() => {});
    tags.load().catch(() => {});
    if (splitButton) splitButton.hidden = !splitAvailable();
    setMode("write");
    syncFormatTools();
    syncEditorUI();
    status("尚未編輯", "idle");

    A.onRelogin(() => {
      if (dirty || saving) remember();
    });
    A.onLogout(async () => {
      if (saving || actionBusy || actionRequested) {
        status("正在處理目前文章，請稍候。", "saving");
        A.toast("正在處理目前文章，請稍候再登出。", "info");
        return false;
      }
      if (
        dirty &&
        !(await A.confirm({
          title: "確定登出",
          message: "未保存文字會保留在此帳號的恢復稿。確定登出？",
          confirmLabel: "確定登出",
          cancelLabel: "取消",
          tone: "warning",
        }))
      ) {
        return false;
      }
      if (dirty) {
        remember();
        // The draft is preserved, so the runtime's generic unsaved prompt
        // does not apply to the editor; restore the marker if logout fails.
        A.setDirty(form, false);
        setTimeout(() => {
          if (dirty && !A.isLeaving()) A.setDirty(form, true);
        }, 0);
      }
      return true;
    });
    A.onLeave(() => {
      clearTimeout(timer);
      clearTimeout(previewTimer);
      dirty = false;
      A.setDirty(form, false);
    });

    return {
      async show(ctx) {
        const params = ctx.params || {};
        if (params.id) {
          if (loadingID === params.id) return;
          if (entry?.id === params.id && opened) {
            cancelLoading();
            syncEditorUI();
            return;
          }
          await openEntry(params.id, ctx);
          return;
        }
        if (params.kind) {
          const kind = params.kind === "page" ? "page" : "post";
          if (ctx.query?.get("resume") === "1" && opened && !entry && newDraftKind === kind) {
            syncEditorUI();
            return;
          }
          if (!(await canSwitch())) {
            refuse(ctx);
            return;
          }
          newDraft(kind);
          return;
        }
        // Bare #/entries/editor: resume whatever is open, otherwise a new post.
        if (opened) {
          A.replaceRoute(route());
          syncEditorUI();
          return;
        }
        newDraft("post");
        A.replaceRoute(route());
      },
      hide() {
        if (focusMode) setFocusMode(false);
      },
      active: () => opened,
      currentID: () => (opened ? entry?.id || "" : ""),
      clearIfCurrent(id) {
        if (!entry || entry.id !== id) return;
        clearTimeout(timer);
        clearTimeout(previewTimer);
        entry = null;
        opened = false;
        setDirtyFlag(false);
        syncEditorUI();
        notifyEditorState();
      },
      summary: () => {
        const title = field("title")?.value.trim() || "";
        return {
          title,
          kind: entry?.kind || field("kind")?.value || newDraftKind,
          dirty: dirty || !!saving,
          id: entry?.id || "",
          // An untouched new draft is not worth a resume banner.
          pristine: !entry && !dirty && !saving && !title && !field("body")?.value.trim(),
        };
      },
      insertMedia,
      insertEmote,
      chooseCover,
      route,
      refreshCategories: renderCategoryControls,
    };
  }

  A.editor = {
    active: () => !!editorApi?.active(),
    insertMedia: (media) => (editorApi ? editorApi.insertMedia(media) : false),
    chooseCover: (media) => (editorApi ? editorApi.chooseCover(media) : false),
    route: () => (editorApi ? editorApi.route() : "entries/new/post"),
  };

  A.registerAlias("entries/edit", (parsed) => (parsed.rest[0] ? { route: "entries/editor", params: { id: parsed.rest[0] } } : null));
  A.registerAlias("entries/new", (parsed) => ({ route: "entries/editor", params: { kind: parsed.rest[0] === "page" ? "page" : "post" } }));
  A.registerAlias("entries/editor", () => ({ route: "entries/editor", params: { resume: true } }));

  A.registerView("entries/editor", {
    async init(ctx) {
      if (editorApi) return;
      // Recovery drafts are keyed by member; the runtime already loaded the identity.
      const current = typeof loadIdentity === "function" ? await loadIdentity().catch(() => null) : null;
      if (!editorApi) editorApi = createEditor(ctx.root, current?.member_id || "");
    },
    show(ctx) {
      return editorApi?.show(ctx);
    },
    hide() {
      editorApi?.hide?.();
    },
  });

  // ----- Categories view ----------------------------------------------------------

  let refreshCategoryView = null;
  A.registerView("entries/categories", {
    init(ctx) {
      const root = ctx.root;
      const tbody = one("#admin-category-list", root);
      const total = one("[data-category-total]", root);
      const empty = one("[data-category-empty]", root);
      const listStatus = one("[data-category-status]", root);
      const form = one("#category-create-form", root);
      const nameInput = form?.elements.namedItem("name");
      const slugInput = form?.elements.namedItem("slug");
      const submit = one("#category-create-submit", root);
      const createStatus = one("#category-create-status", root);
      let slugEdited = false;
      let loadSerial = 0;

      function render() {
        if (!tbody) return;
        const list = categories.list();
        const canManage = A.can("entries.edit_all") || A.can("settings.manage");
        tbody.replaceChildren(
          ...list.map((item) => {
            const actions = el("div", { class: "hk-row hk-row--end" });
            actions.append(
              el("a", { class: "hk-btn hk-btn--sm hk-btn--ghost", href: "#/entries/posts?category=" + encodeURIComponent(item.slug || item.name) }, "查看文章"),
            );
            if (canManage && item.id) {
              actions.append(
                A.button(
                  "編輯",
                  async () => {
                    const nextName = await A.prompt({ title: "編輯分類名稱", message: `分類「${item.name}」的新名稱：`, confirmLabel: "下一步" }, item.name);
                    if (!nextName || !nextName.trim()) return;
                    const nextSlug = await A.prompt({ title: "編輯分類 slug", message: "網址 slug（字母、數字、連字號與底線）：", confirmLabel: "保存" }, item.slug || slugify(nextName));
                    if (!nextSlug || !nextSlug.trim()) return;
                    try {
                      const updated = await mutate("/api/v1/admin/categories/" + encodeURIComponent(item.id), {
                        method: "PUT",
                        body: { name: nextName.trim(), slug: nextSlug.trim() },
                      });
                      categories.items.delete(categories.key(item));
                      categories.merge([{ ...updated, kind: "category", count: item.count }], { counts: true });
                      A.toast(`已更新分類「${updated.name}」。`, "success");
                      render();
                      refreshCategoryView(true);
                    } catch (error) {
                      A.toast(errorText(error), "error");
                    }
                  },
                  { size: "sm" },
                ),
                A.button(
                  "刪除",
                  async () => {
                    const ok = await A.confirm({
                      title: "刪除分類",
                      message: `確定刪除分類「${item.name}」？既有文章不會被刪除，只會移除此分類標記。`,
                      confirmLabel: "確定刪除",
                      tone: "danger",
                    });
                    if (!ok) return;
                    try {
                      await mutate("/api/v1/admin/categories/" + encodeURIComponent(item.id), { method: "DELETE" });
                      categories.items.delete(categories.key(item));
                      A.toast(`已刪除分類「${item.name}」。`, "success");
                      render();
                      refreshCategoryView(true);
                    } catch (error) {
                      A.toast(errorText(error), "error");
                    }
                  },
                  { size: "sm", variant: "danger" },
                ),
              );
            }
            return el(
              "tr",
              { dataset: { categoryId: item.id || item.slug } },
              el("td", { "data-label": "名稱" }, item.name),
              el("td", { "data-label": "網址 slug" }, el("span", { class: "hk-mono" }, item.slug || "")),
              el("td", { "data-label": "文章數" }, categories.countsKnown ? String(item.count || 0) : "—"),
              el("td", { "data-label": "操作", class: "hk-col-actions" }, actions),
            );
          }),
        );
        if (total) {
          total.textContent = list.length ? list.length + " 個分類" : "";
          total.hidden = !list.length;
        }
        if (empty) empty.hidden = !!list.length || !categories.loaded;
      }

      refreshCategoryView = async (force = true) => {
        const serial = ++loadSerial;
        root.setAttribute("aria-busy", "true");
        A.setStatus(listStatus, "正在載入分類…", "loading");
        try {
          await categories.load(force);
          if (serial !== loadSerial) return;
          A.setStatus(listStatus, "");
          render();
        } catch (error) {
          if (serial !== loadSerial) return;
          A.setStatus(listStatus, "無法載入分類：" + errorText(error), "error");
          listStatus?.append(" ", A.button("重試", () => refreshCategoryView(true), { size: "sm" }));
        } finally {
          if (serial === loadSerial) root.removeAttribute("aria-busy");
        }
      };

      categories.subscribe(render);
      slugInput?.addEventListener("input", () => {
        slugEdited = slugInput.value.trim() !== "";
      });
      nameInput?.addEventListener("input", () => {
        if (slugEdited || !slugInput) return;
        slugInput.value = slugify(nameInput.value);
      });
      form?.addEventListener("submit", async (event) => {
        event.preventDefault();
        if (!nameInput || !slugInput) return;
        const name = nameInput.value.trim();
        const slug = slugInput.value.trim();
        if (!name) {
          A.setStatus(createStatus, "請輸入分類名稱。", "error");
          nameInput.focus();
          return;
        }
        if (!slug || !/^[\p{L}\p{N}_-]+$/u.test(slug)) {
          A.setStatus(createStatus, "分類 slug 僅可使用字母、數字、連字號與底線。", "error");
          slugInput.focus();
          return;
        }
        if (submit) submit.disabled = true;
        A.setStatus(createStatus, "正在建立分類…", "saving");
        try {
          const created = await mutate("/api/v1/admin/categories", { method: "POST", body: { name, slug } });
          categories.merge([{ ...created, kind: created?.kind || "category" }]);
          if (nameInput.value.trim() === name && slugInput.value.trim() === slug) {
            form.reset();
            slugEdited = false;
          }
          A.setStatus(createStatus, "已建立分類「" + created.name + "」。", "saved");
          A.toast("已建立分類「" + created.name + "」。", "success");
          render();
          refreshCategoryView(true);
        } catch (error) {
          A.setStatus(createStatus, errorText(error), "error");
        } finally {
          if (submit) submit.disabled = false;
        }
      });
      render();
    },
    show() {
      return refreshCategoryView?.(true);
    },
  });
})();
