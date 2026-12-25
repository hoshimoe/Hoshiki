(() => {
  const _i18n = (() => {
    try { return JSON.parse(document.documentElement.dataset.i18n || "{}"); } catch { return {}; }
  })();
  const tr = (key, fallback) => _i18n[key] || fallback;
  const trf = (key, fallback, ...args) => {
    let i = 0;
    return tr(key, fallback).replace(/%[ds]/g, () => String(args[i++] ?? ""));
  };
  const root = document.querySelector("[data-public-search]");
  if (!root) return;
  const form = root.querySelector("form");
  const field = form.elements.namedItem("q");
  const status = root.querySelector("[data-search-status]");
  const results = root.querySelector("[data-search-results]");
  const retry = root.querySelector("[data-search-retry]");
  const nav = root.querySelector("[data-search-pagination]");
  const previous = root.querySelector("[data-search-previous]");
  const next = root.querySelector("[data-search-next]");
  const label = root.querySelector("[data-search-page]");
  const empty = root.querySelector("[data-search-empty]");
  const emptyAll = root.querySelector("[data-search-empty-all]");
  const emptyClear = root.querySelector("[data-search-empty-clear]");
  const all = root.querySelector("[data-search-all]");
  const clear = root.querySelector("[data-search-clear]");
  const initial = root.querySelector("[data-search-initial]");
  const scopes = root.querySelector("[data-search-scopes]");
  const scopeLabel = root.querySelector("[data-search-scope-label]");
  const retryWrap = root.querySelector("[data-search-retry-wrap]");
  const authorSelect = root.querySelector("[data-search-author]");
  const pinnedSelect = root.querySelector("[data-search-pinned]");
  const sortSelect = root.querySelector("[data-search-sort]");
  let generation = 0, activeQuery = "", timer, worker, localIndex, loading, version = "", refreshed = 0, currentPage = 1, requestedPage = 1, editingHistory = false, composing = false, workerDisabled = false;
  function setState(state) {
    root.dataset.searchState = state;
    if (initial) initial.hidden = state !== "initial";
    if (empty) empty.hidden = state !== "empty";
    if (retryWrap) retryWrap.hidden = state !== "error";
    retry.hidden = state !== "error";
    if (state === "loading") results.setAttribute("aria-busy", "true");
    else results.removeAttribute("aria-busy");
  }
  function syncClear() {
    if (clear) clear.hidden = !field.value;
  }
  function setHiddenInput(name, value) {
    let input = form.querySelector(`input[type="hidden"][name="${name}"]`);
    if (value) {
      if (!input) {
        input = document.createElement("input");
        input.type = "hidden";
        input.name = name;
        form.append(input);
      }
      input.value = value;
    } else if (input) {
      input.remove();
    }
  }
  function syncScopeInputsFromURL(params) {
    for (const name of ["category", "tag", "year", "month", "author", "pinned"]) {
      setHiddenInput(name, params.get(name) || "");
    }
    const sortVal = params.get("sort") || "";
    setHiddenInput("sort", sortVal && sortVal !== "relevance" ? sortVal : "");
    if (authorSelect) authorSelect.value = params.get("author") || "";
    if (pinnedSelect) pinnedSelect.value = params.get("pinned") === "1" || params.get("pinned") === "pinned" ? "pinned" : "";
    if (sortSelect) sortSelect.value = ["relevance", "priority", "newest", "oldest"].includes(sortVal) ? sortVal : "relevance";
  }
  function scopeDescription(params) {
    const parts = [];
    const category = params.get("category");
    const tag = params.get("tag");
    const year = params.get("year");
    const month = params.get("month");
    const author = params.get("author");
    const pinned = params.get("pinned");
    if (category) {
      let display = category;
      if (scopes) {
        for (const link of scopes.querySelectorAll("a[data-search-scope]")) {
          if (link.dataset.searchScope === category || (link.dataset.searchScopeId && link.dataset.searchScopeId === category)) {
            display = link.dataset.searchScopeName || link.textContent.trim() || category;
            break;
          }
        }
      }
      parts.push(tr("search_cat_prefix", "分類：") + display);
    } else if (tag) {
      parts.push(tr("search_tag_prefix", "標籤：") + tag);
    }
    if (year) parts.push(`${tr("search_date_prefix", "日期：")}${year}` + (month ? `-${String(month).padStart(2, "0")}` : ""));
    if (author) {
      const label = authorSelect?.selectedOptions?.[0]?.textContent?.trim() || author;
      parts.push(tr("search_author_prefix", "作者：") + label);
    }
    if (pinned === "1" || pinned === "pinned") parts.push(tr("filter_pinned_only", "僅看置頂"));
    return parts.length ? trf("search_scope_prefix", "搜尋範圍：%s。", parts.join(" · ")) : tr("search_scope_default", "搜尋已公開的文章與說明頁面標題及正文。");
  }
  function updateScopeUI(params, query) {
    const scoped = ["category", "tag", "year", "month", "author", "pinned"].some(name => !!params.get(name));
    const allHref = "/search" + (query ? "?" + new URLSearchParams({ q: query }) : "");
    if (all) {
      all.href = allHref;
      if (all.closest("[data-search-scope-note]")) all.hidden = !scoped;
    }
    if (emptyAll) {
      emptyAll.href = allHref;
      emptyAll.hidden = !scoped;
    }
    if (scopeLabel) scopeLabel.textContent = scopeDescription(params);
    if (scopes) {
      const category = params.get("category") || "";
      const categoryScoped = ["category", "tag", "year", "month"].some(name => !!params.get(name));
      for (const link of scopes.querySelectorAll("a[data-search-scope]")) {
        const slug = link.dataset.searchScope || "";
        const linkParams = new URLSearchParams();
        if (slug) linkParams.set("category", slug);
        if (query) linkParams.set("q", query);
        if (params.get("author")) linkParams.set("author", params.get("author"));
        if (params.get("pinned")) linkParams.set("pinned", params.get("pinned"));
        if (params.get("sort")) linkParams.set("sort", params.get("sort"));
        link.href = "/search" + (linkParams.size ? "?" + linkParams : "");
        const active = !slug
          ? !categoryScoped
          : category === slug || (!!link.dataset.searchScopeId && category === link.dataset.searchScopeId);
        if (active) link.setAttribute("aria-current", "true");
        else link.removeAttribute("aria-current");
      }
    }
  }
  function fail(message) {
    status.textContent = message;
    results.replaceChildren();
    nav.hidden = true;
    setState("error");
  }
  function highlight(element, value, query = activeQuery) {
    const text = String(value || "");
    let offset = 0;
    for (const [from, to] of HoshikiSearchCore.matchRanges(text, query)) {
      element.append(document.createTextNode(text.slice(offset, from)));
      const mark = document.createElement("mark");
      mark.textContent = text.slice(from, to);
      element.append(mark);
      offset = to;
    }
    element.append(document.createTextNode(text.slice(offset)));
  }
  async function localSearch(options) {
    if (!localIndex || Date.now() - refreshed >= 30000) {
      loading ||= fetch("/search/index.json", { credentials: "omit", cache: "no-cache" }).then(async response => {
        if (!response.ok) throw new Error("index unavailable");
        const payload = await response.json();
        if (!Array.isArray(payload.items) || typeof payload.version !== "string") throw new Error("invalid index");
        if (!localIndex || version !== payload.version) {
          localIndex = HoshikiSearchCore.createIndex(payload.items);
          version = payload.version;
        }
        refreshed = Date.now();
      }).finally(() => { loading = null; });
      await loading;
    }
    return HoshikiSearchCore.search(localIndex, options);
  }
  function show(result) {
    results.replaceChildren();
    currentPage = result.page;
    requestedPage = result.page;
    const canonical = new URL(location.href);
    if (result.page > 1) canonical.searchParams.set("page", String(result.page)); else canonical.searchParams.delete("page");
    history.replaceState(null, "", canonical.pathname + canonical.search);
    const pages = Math.max(1, Math.ceil(result.total / result.page_size));
    status.textContent = result.total ? trf("search_status_found", "找到 %d 筆內容。", result.total) : tr("search_status_empty", "沒有找到符合條件的內容。");
    setState(result.total ? "results" : "empty");
    for (const item of result.items) {
      let url;
      try { url = new URL(item.url, location.origin); } catch { continue; }
      if (url.origin !== location.origin || !/^https?:$/.test(url.protocol)) continue;
      const article = document.createElement("article");
      article.className = "post";
      const body = document.createElement("div");
      body.className = "post-body";
      const heading = document.createElement("h2");
      heading.className = "post-title";
      const link = document.createElement("a");
      link.href = url.pathname + url.search + url.hash;
      highlight(link, item.title, activeQuery);
      heading.append(link);
      const excerpt = document.createElement("p");
      excerpt.className = "post-excerpt";
      highlight(excerpt, item.excerpt, activeQuery);
      const meta = document.createElement("p");
      meta.className = "entry-meta";
      if (Number(item.pinned) > 0) {
        const pinBadge = document.createElement("span");
        pinBadge.className = "entry-pin-badge";
        pinBadge.textContent = tr("badge_pinned", "置頂");
        meta.append(pinBadge);
      }
      if (item.kind === "page") {
        const kindBadge = document.createElement("span");
        kindBadge.className = "search-result-kind";
        kindBadge.textContent = tr("badge_page", "頁面");
        meta.append(kindBadge);
      }
      const date = document.createElement("time");
      date.textContent = String(item.date || "").replaceAll("-", ".");
      if (item.published_at) date.dateTime = item.published_at;
      meta.append(date);
      if (item.author_name) {
        if (item.author_key && /^[a-zA-Z0-9_-]{8,64}$/.test(item.author_key)) {
          const authorLink = document.createElement("a");
          authorLink.className = "entry-author-link";
          authorLink.href = "/people/" + encodeURIComponent(item.author_key);
          authorLink.textContent = item.author_name;
          meta.append(authorLink);
        } else {
          const authorSpan = document.createElement("span");
          authorSpan.className = "entry-author-name";
          authorSpan.textContent = item.author_name;
          meta.append(authorSpan);
        }
      }
      for (const term of item.taxonomies || []) {
        if (!["category", "tag"].includes(term.kind)) continue;
        const tag = document.createElement("a");
        tag.href = `/${term.kind}/${encodeURIComponent(term.slug)}/`;
        tag.textContent = term.name;
        if (term.kind === "tag") tag.className = "tag";
        meta.append(tag);
      }
      body.append(heading, excerpt, meta);
      article.append(body);
      results.append(article);
    }
    nav.hidden = pages <= 1;
    label.textContent = trf("page_of", "第 %d / %d 頁", result.page, pages);
    previous.disabled = result.page <= 1;
    next.disabled = result.page >= pages;
  }
  function receive({ data }) {
    if (data.id !== generation) return;
    if (data.error) fail(data.error);
    else show(data.result);
  }
  async function run(page = 1, navigation = "replace") {
    clearTimeout(timer);
    requestedPage = page;
    const id = ++generation;
    const query = field.value.trim();
    activeQuery = query;
    syncClear();
    const params = new URLSearchParams(new FormData(form));
    if (query) params.set("q", query); else params.delete("q");
    const author = authorSelect ? authorSelect.value : (params.get("author") || "");
    const pinned = pinnedSelect ? pinnedSelect.value : (params.get("pinned") || "");
    const sort = sortSelect ? sortSelect.value : (params.get("sort") || "relevance");
    if (author) params.set("author", author); else params.delete("author");
    if (pinned) params.set("pinned", pinned); else params.delete("pinned");
    if (sort && sort !== "relevance") params.set("sort", sort); else params.delete("sort");
    setHiddenInput("author", author);
    setHiddenInput("pinned", pinned);
    setHiddenInput("sort", sort && sort !== "relevance" ? sort : "");
    if (page > 1) params.set("page", String(page)); else params.delete("page");
    updateScopeUI(params, query);
    const hasSearch = !!query || !!author || !!pinned;
    if (!hasSearch) {
      results.replaceChildren();
      nav.hidden = true;
      setState("initial");
      status.textContent = tr("search_status_init", "輸入關鍵字搜尋公開文章與說明頁面。");
    }
    const target = "/search" + (params.size ? "?" + params : "");
    if (navigation !== "none") {
      if (target !== location.pathname + location.search) {
        const method = navigation === "push" || !editingHistory ? "pushState" : "replaceState";
        history[method](null, "", target);
      }
      editingHistory = navigation !== "push";
    }
    if (!hasSearch) return;
    if (new TextEncoder().encode(query).length > 500) { fail(tr("search_status_long", "搜尋文字過長，請縮短後重試。")); return; }
    const options = { query, page, limit: Number(root.dataset.pageSize) || 20,
      taxonomy: params.get("category") || params.get("tag") || "", taxonomyKind: params.has("category") ? "category" : params.has("tag") ? "tag" : "",
      year: Number(params.get("year")) || 0, month: Number(params.get("month")) || 0,
      author, pinned, sort };
    status.textContent = tr("search_status_busy", "正在搜尋…");
    setState("loading");
    try {
      if (typeof Worker === "function" && !workerDisabled) {
        if (!worker) {
          try { worker = new Worker("/assets/search-worker.js"); }
          catch { workerDisabled = true; }
        }
        if (worker) {
          const activeWorker = worker;
          worker.onmessage = receive;
          worker.onerror = () => {
            if (worker !== activeWorker) return;
            activeWorker.terminate(); worker = null;
            workerDisabled = true;
            if (!composing) run(requestedPage, "none");
          };
          worker.postMessage({ id, options });
          return;
        }
      }
      const result = await localSearch(options);
      if (id === generation) show(result);
    } catch { if (id === generation) fail(tr("search_status_err", "目前無法載入搜尋資料，請稍後重試。")); }
  }
  form.addEventListener("submit", event => { event.preventDefault(); if (!composing) run(1, "push"); });
  function edited(event) {
    syncClear();
    generation++; clearTimeout(timer);
    if (!composing && !event?.isComposing) timer = setTimeout(() => run(), 250);
  }
  function clearQuery() {
    clearTimeout(timer);
    field.value = "";
    syncClear();
    field.focus({ preventScroll: true });
    run(1, "push");
  }
  function plainClick(event) {
    return event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey;
  }
  field.addEventListener("compositionstart", () => { composing = true; generation++; clearTimeout(timer); });
  field.addEventListener("compositionend", () => { composing = false; edited(); });
  field.addEventListener("input", edited);
  field.addEventListener("blur", () => { editingHistory = false; });
  clear?.addEventListener("click", clearQuery);
  emptyClear?.addEventListener("click", clearQuery);
  scopes?.addEventListener("click", event => {
    const link = event.target.closest?.("a[data-search-scope]");
    if (!link || !scopes.contains(link) || !plainClick(event)) return;
    event.preventDefault();
    const slug = link.dataset.searchScope || "";
    const nextParams = new URLSearchParams();
    if (slug) nextParams.set("category", slug);
    if (authorSelect?.value) nextParams.set("author", authorSelect.value);
    if (pinnedSelect?.value) nextParams.set("pinned", pinnedSelect.value);
    if (sortSelect?.value && sortSelect.value !== "relevance") nextParams.set("sort", sortSelect.value);
    syncScopeInputsFromURL(nextParams);
    run(1, "push");
  });
  for (const control of [authorSelect, pinnedSelect, sortSelect].filter(Boolean)) {
    control.addEventListener("change", () => run(1, "push"));
  }
  for (const resetScope of [all, emptyAll].filter(Boolean)) {
    resetScope.addEventListener("click", event => {
      if (!plainClick(event)) return;
      event.preventDefault();
      syncScopeInputsFromURL(new URLSearchParams());
      run(1, "push");
    });
  }
  previous.addEventListener("click", () => {
    run(currentPage - 1, "push");
    root.scrollIntoView?.({ behavior: "smooth", block: "start" });
  });
  next.addEventListener("click", () => {
    run(currentPage + 1, "push");
    root.scrollIntoView?.({ behavior: "smooth", block: "start" });
  });
  retry.addEventListener("click", () => run(requestedPage, "none"));
  window.addEventListener("popstate", () => {
    editingHistory = false;
    const params = new URLSearchParams(location.search);
    field.value = params.get("q") || "";
    syncScopeInputsFromURL(params);
    syncClear();
    run(Number(params.get("page")) || 1, "none");
  });
  const initialParams = new URLSearchParams(location.search);
  syncScopeInputsFromURL(initialParams);
  syncClear();
  run(Number(initialParams.get("page")) || 1, "none");
  if (!initialParams.get("q") && document.activeElement === document.body && !window.matchMedia?.("(pointer: coarse)").matches) {
    field.focus({ preventScroll: true });
  }
  root.addEventListener("keydown", (event) => {
    if (event.isComposing || composing) return;
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const links = [...results.querySelectorAll("a[href]")];
    if (!links.length) return;
    const currentIndex = links.indexOf(document.activeElement);
    if (event.target === field && event.key === "ArrowDown") {
      event.preventDefault();
      links[0].focus();
    } else if (currentIndex >= 0) {
      event.preventDefault();
      if (event.key === "ArrowDown") links[(currentIndex + 1) % links.length].focus();
      else if (currentIndex === 0) field.focus();
      else links[currentIndex - 1].focus();
    }
  });
})();
