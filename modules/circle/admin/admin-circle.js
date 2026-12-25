// Hoshiki admin module: 朋友圈 (RSS 聚合與 Hoshiki Bot 協議).
// Registers circle/sources (links.manage), circle/items (links.manage), and circle/settings (settings.manage).
(() => {
  "use strict";

  const M = window.HoshikiModules;
  const Admin = window.HoshikiAdmin;
  if (!M || M.version !== 1 || !Admin) return;

  const mod = M.forModule("circle");
  const { el, button, setStatus, toast, setDirty, renderPager, emptyState, formatDateTime } = M.ui;

  const PAGE_SIZE = 20;
  const STALE_MS = 45000;

  const STATE_META = {
    fetchable: { label: "可抓取", cls: "hk-badge hk-badge--ok" },
    explicit_rss: { label: "明確 RSS 來源", cls: "hk-badge hk-badge--accent" },
    auto_guess: { label: "自動猜測路徑", cls: "hk-badge hk-badge--warn" },
    disabled: { label: "明確禁用", cls: "hk-badge hk-badge--danger" },
  };

  const DISCOVERY_LABELS = {
    explicit_friend: "友鏈 RSS 欄位",
    explicit_admin: "管理員自訂",
    hoshiki_feed: "Hoshiki-Feed 協議",
    html_alternate: "HTML 自動探索",
    common_path: "常見路徑猜測",
    none: "尚未定位",
  };

  const ROBOTS_LABELS = {
    allowed: "robots.txt 允許",
    not_found: "無 robots.txt（允許）",
    disallowed: "robots.txt／Bot 禁止",
    skipped: "已跳過檢查",
    error: "robots.txt 讀取錯誤",
    unknown: "尚未檢查",
  };

  function stateMeta(state) {
    return STATE_META[state] || { label: state || "未知", cls: "hk-badge" };
  }

  function newKey(prefix) {
    if (window.crypto && typeof window.crypto.randomUUID === "function") {
      return prefix + "-" + window.crypto.randomUUID();
    }
    return prefix + "-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 10);
  }

  function errorText(error) {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入";
    if (error && error.status === 403) return "沒有執行這項操作的權限";
    if (error && error.status === 409) return "資料已被其他操作更新，請重新載入後再試";
    return (error && error.message) || "目前無法完成操作，請稍後重試";
  }

  function safeWebURL(value) {
    if (typeof value !== "string" || !value.trim()) return "";
    try {
      const u = new URL(value.trim());
      return u.protocol === "http:" || u.protocol === "https:" ? u.href : "";
    } catch {
      return "";
    }
  }

  function openModal(dialog) {
    if (dialog.open) return;
    if (typeof dialog.showModal === "function") dialog.showModal();
    else dialog.setAttribute("open", "");
  }

  function shutModal(dialog) {
    if (!dialog.open) return;
    if (typeof dialog.close === "function") dialog.close();
    else dialog.removeAttribute("open");
  }

  function renderSourceFacts(container, src) {
    const items = [];
    const addFact = (label, value, href = "") => {
      if (value === undefined || value === null || value === "") return;
      const safe = href ? safeWebURL(href) : "";
      const dd = safe
        ? el("dd", {}, el("a", { href: safe, target: "_blank", rel: "noopener noreferrer" }, String(value)))
        : el("dd", {}, String(value));
      items.push(el("div", { class: "hk-ci-fact" }, el("dt", {}, label), dd));
    };

    addFact("Bot 狀態", stateMeta(src.state).label);
    if (src.state_reason) addFact("判定說明", src.state_reason);
    addFact("robots.txt 狀態", ROBOTS_LABELS[src.robots_status] || src.robots_status || "尚未檢查");
    if (src.robots_rule) addFact("命中規則", src.robots_rule);
    addFact("來源定位方式", DISCOVERY_LABELS[src.discovery_method] || src.discovery_method || "尚未定位");
    if (src.effective_rss_url) addFact("目前有效 RSS", src.effective_rss_url, src.effective_rss_url);
    if (src.feed_title) addFact("訂閱源標題", src.feed_title);
    if (src.last_http_status) addFact("HTTP 狀態", String(src.last_http_status));
    if (src.last_fetched_at) {
      addFact("抓取路線", src.via_proxy ? "經由設定代理" : "伺服器直連");
      addFact("最後同步", formatDateTime ? formatDateTime(src.last_fetched_at) : src.last_fetched_at);
    }
    if (src.latency_ms) addFact("耗時", `${src.latency_ms} ms`);
    addFact("收錄文章數", String(src.item_count || 0));
    if (src.last_error) addFact("上次錯誤", src.last_error);
    container.replaceChildren(...items);
  }

  // ----- Sources view (circle/sources) ----------------------------------------

  function createSourcesView(root) {
    const listBody = root.querySelector("#admin-circle-sources-list");
    const emptyBox = root.querySelector("[data-circle-sources-empty]");
    const pager = root.querySelector(".hk-pager");
    const pageInfo = root.querySelector("#admin-circle-sources-page");
    const prevBtn = root.querySelector("#admin-circle-sources-prev");
    const nextBtn = root.querySelector("#admin-circle-sources-next");
    const statusEl = root.querySelector("#admin-circle-sources-status");
    const refreshBtn = root.querySelector("#admin-circle-refresh");
    const syncAllBtn = root.querySelector("#admin-circle-sync-all");
    const syncBanner = root.querySelector("#admin-circle-sync-banner");
    const filterBtns = [...root.querySelectorAll("[data-ci-state]")];
    const searchForm = root.querySelector("#admin-circle-source-search");
    const searchInput = root.querySelector("#admin-circle-source-q");
    const searchClear = root.querySelector("#admin-circle-source-clear");
    const dialog = root.querySelector("#admin-circle-source-dialog");
    const form = root.querySelector("#admin-circle-source-form");
    if (!listBody || !dialog || !form) return null;

    const tableWrap = listBody.closest(".hk-table-wrap");
    const dialogTitle = root.querySelector("#admin-circle-dialog-title");
    const dialogBadge = root.querySelector("#admin-circle-dialog-badge");
    const reportBox = root.querySelector("#admin-circle-source-report");
    const reportSummary = root.querySelector("#ci-report-summary");
    const reportFacts = root.querySelector("#ci-report-facts");
    const syncOneBtn = root.querySelector("#admin-circle-source-sync-one");
    const dialogStatus = root.querySelector("#admin-circle-dialog-status");
    const closers = [...root.querySelectorAll("[data-ci-dialog-close]")];
    const field = (name) => form.elements.namedItem(name);
    const controls = [...form.querySelectorAll("input, select, textarea, button")];

    let page = 1;
    let total = 0;
    let stateFilter = "";
    let queryText = "";
    let selected = null;
    let busy = false;
    let loaded = false;
    let loadedAt = 0;
    let pollTimer = null;

    function setBusy(flag) {
      busy = flag;
      for (const ctl of controls) ctl.disabled = flag;
    }

    function updateCounts(counts) {
      if (!counts) return;
      for (const badge of root.querySelectorAll("[data-ci-count]")) {
        const key = badge.dataset.ciCount;
        badge.textContent = String(counts[key] ?? 0);
      }
    }

    function populateDialog(src) {
      selected = src;
      const meta = stateMeta(src.state);
      dialogTitle.textContent = src.friend_name || "管理訂閱來源";
      dialogBadge.textContent = meta.label;
      dialogBadge.className = meta.cls;

      reportBox.classList.remove("hk-ci-report--ok", "hk-ci-report--fail");
      if (src.state === "disabled" || src.last_error) {
        reportBox.classList.add("hk-ci-report--fail");
        reportSummary.textContent = src.last_error || src.state_reason || "目前停用或尚未定位 RSS";
      } else if (src.last_success_at) {
        reportBox.classList.add("hk-ci-report--ok");
        reportSummary.textContent = `已正常收錄 ${src.item_count || 0} 篇文章`;
      } else {
        reportSummary.textContent = src.state_reason || "尚未執行抓取";
      }
      renderSourceFacts(reportFacts, src);

      field("policy_mode").value = src.policy_mode || "";
      field("override_rss_url").value = src.override_rss_url || "";
      field("admin_note").value = src.admin_note || "";
      setStatus(dialogStatus, "");
    }

    function renderRows(items) {
      const hasItems = items.length > 0;
      if (tableWrap) tableWrap.hidden = !hasItems;
      if (emptyBox) emptyBox.hidden = hasItems;
      const rows = items.map((src) => {
        const siteHref = safeWebURL(src.friend_url);
        const nameNode = siteHref
          ? el("a", { class: "hk-ci-site-name", href: siteHref, target: "_blank", rel: "noopener noreferrer" }, src.friend_name)
          : el("span", { class: "hk-ci-site-name" }, src.friend_name);
        const siteWrap = el("div", { class: "hk-ci-site-cell" },
          nameNode,
          el("span", { class: "hk-ci-sub" }, `${src.friend_url}${src.friend_category ? ` · ${src.friend_category}` : ""}`),
        );

        const meta = stateMeta(src.state);
        const statusWrap = el("div", { class: "hk-ci-status-col" },
          el("span", { class: meta.cls }, meta.label),
          el("span", { class: "hk-ci-sub" }, ROBOTS_LABELS[src.robots_status] || src.robots_status || "尚未檢查"),
        );

        const rssWrap = el("div", { class: "hk-ci-site-cell" });
        const rssHref = safeWebURL(src.effective_rss_url);
        if (rssHref) {
          rssWrap.append(el("a", { class: "hk-ci-sub", href: rssHref, target: "_blank", rel: "noopener noreferrer" }, src.effective_rss_url));
        } else {
          rssWrap.append(el("span", { class: "hk-ci-sub" }, "（尚未定位）"));
        }
        rssWrap.append(el("span", { class: "hk-ci-sub" }, DISCOVERY_LABELS[src.discovery_method] || "尚未定位"));
        if (src.last_error) {
          rssWrap.append(el("div", { class: "hk-ci-err" }, src.last_error));
        }

        const timeText = src.last_fetched_at
          ? (formatDateTime ? formatDateTime(src.last_fetched_at) : src.last_fetched_at)
          : "尚未同步";
        const syncWrap = el("div", { class: "hk-ci-site-cell" },
          el("span", {}, `${src.item_count || 0} 篇`),
          el("span", { class: "hk-ci-sub" }, timeText),
        );

        const manageBtn = button("管理", () => {
          populateDialog(src);
          openModal(dialog);
        }, { size: "sm" });

        return el(
          "tr",
          { dataset: { friendId: src.friend_id } },
          el("td", { "data-label": "站點" }, siteWrap),
          el("td", { "data-label": "狀態" }, statusWrap),
          el("td", { "data-label": "RSS 來源" }, rssWrap),
          el("td", { "data-label": "同步" }, syncWrap),
          el("td", { "data-label": "操作", class: "hk-col-actions" }, manageBtn),
        );
      });
      listBody.replaceChildren(...rows);
    }

    async function load(nextPage = page) {
      setStatus(statusEl, "正在載入訂閱來源…", "loading");
      refreshBtn.disabled = true;
      try {
        const params = new URLSearchParams({ page: String(nextPage), limit: String(PAGE_SIZE) });
        if (stateFilter) params.set("state", stateFilter);
        if (queryText) params.set("q", queryText);
        const data = await api("/api/v1/admin/circle/sources?" + params.toString());
        page = data.page || 1;
        total = data.total || 0;
        loaded = true;
        loadedAt = Date.now();
        updateCounts(data.counts);
        renderRows(Array.isArray(data.items) ? data.items : []);
        if (renderPager) {
          renderPager(pager, {
            page,
            total,
            pageSize: data.page_size || PAGE_SIZE,
            unit: "個",
            info: pageInfo,
            previous: prevBtn,
            next: nextBtn,
          });
        }
        setStatus(statusEl, total ? `共 ${total} 個來源，累計收錄 ${data.total_items || 0} 篇文章` : "");
      } catch (error) {
        if (emptyState && emptyBox) emptyState(emptyBox, errorText(error));
        setStatus(statusEl, errorText(error), "error");
      } finally {
        refreshBtn.disabled = false;
      }
    }

    function stopPoll() {
      if (pollTimer) {
        clearTimeout(pollTimer);
        pollTimer = null;
      }
    }

    async function pollSyncStatus() {
      stopPoll();
      try {
        const st = await api("/api/v1/admin/circle/status");
        if (st.running) {
          syncBanner.hidden = false;
          syncBanner.textContent = `正在背景拉取友鏈 RSS（${st.done_sources || 0} / ${st.total_sources || 0}，成功 ${st.succeeded || 0}，禁用 ${st.disabled || 0}，失敗 ${st.failed || 0}）…`;
          syncAllBtn.disabled = true;
          pollTimer = setTimeout(pollSyncStatus, 2000);
          return;
        }
        syncAllBtn.disabled = false;
        if (st.finished_at) {
          syncBanner.hidden = false;
          syncBanner.textContent = `最近全站拉取完成（共 ${st.total_sources || 0} 站：成功 ${st.succeeded || 0}、禁用 ${st.disabled || 0}、未定位／失敗 ${st.failed || 0}，目前收錄 ${st.items_total || 0} 篇文章）`;
          await load(page);
        }
      } catch {
        syncAllBtn.disabled = false;
      }
    }

    syncAllBtn.addEventListener("click", async () => {
      syncAllBtn.disabled = true;
      syncBanner.hidden = false;
      syncBanner.textContent = "正在啟動全站友鏈 RSS 同步…";
      try {
        await api("/api/v1/admin/circle/sync", { method: "POST", body: {}, key: newKey("ci-sync") });
        toast("已啟動背景同步任務");
        pollSyncStatus();
      } catch (error) {
        syncAllBtn.disabled = false;
        syncBanner.textContent = "無法啟動同步：" + errorText(error);
      }
    });

    for (const btn of filterBtns) {
      btn.addEventListener("click", () => {
        stateFilter = btn.dataset.ciState || "";
        for (const b of filterBtns) b.setAttribute("aria-pressed", String(b === btn));
        load(1);
      });
    }

    searchForm.addEventListener("submit", (event) => {
      event.preventDefault();
      queryText = searchInput.value.trim();
      searchClear.hidden = !queryText;
      load(1);
    });

    searchClear.addEventListener("click", () => {
      searchInput.value = "";
      queryText = "";
      searchClear.hidden = true;
      load(1);
    });

    refreshBtn.addEventListener("click", () => load(page));
    prevBtn.addEventListener("click", () => { if (page > 1) load(page - 1); });
    nextBtn.addEventListener("click", () => { if (page * PAGE_SIZE < total) load(page + 1); });
    for (const closer of closers) closer.addEventListener("click", () => { if (!busy) shutModal(dialog); });

    syncOneBtn.addEventListener("click", async () => {
      if (!selected || busy) return;
      setBusy(true);
      setStatus(dialogStatus, "正在依 Hoshiki Bot 協議抓取此站…", "saving");
      try {
        const res = await api(`/api/v1/admin/circle/sources/${encodeURIComponent(selected.friend_id)}/sync`, {
          method: "POST",
          body: { force_rediscovery: true },
          key: newKey("ci-one"),
        });
        if (res.source) populateDialog(res.source);
        toast("單站抓取完成");
        setStatus(dialogStatus, "單站抓取完成", "ok");
        await load(page);
      } catch (error) {
        setStatus(dialogStatus, errorText(error), "error");
      } finally {
        setBusy(false);
      }
    });

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!selected || busy) return;
      setBusy(true);
      setStatus(dialogStatus, "正在儲存來源策略…", "saving");
      try {
        const saved = await api(`/api/v1/admin/circle/sources/${encodeURIComponent(selected.friend_id)}`, {
          method: "PUT",
          body: {
            policy_mode: field("policy_mode").value,
            override_rss_url: field("override_rss_url").value.trim(),
            admin_note: field("admin_note").value.trim(),
          },
          key: newKey("ci-src"),
        });
        populateDialog(saved);
        toast("已儲存來源策略");
        setStatus(dialogStatus, "來源策略已儲存", "ok");
        await load(page);
      } catch (error) {
        setStatus(dialogStatus, errorText(error), "error");
      } finally {
        setBusy(false);
      }
    });

    return {
      show() {
        if (!loaded || Date.now() - loadedAt > STALE_MS) load(page);
      },
      canLeave() {
        stopPoll();
        if (dialog.open) shutModal(dialog);
        return true;
      },
    };
  }

  // ----- Items view (circle/items) --------------------------------------------

  function createItemsView(root) {
    const listBody = root.querySelector("#admin-circle-items-list");
    const emptyBox = root.querySelector("[data-circle-items-empty]");
    const pager = root.querySelector(".hk-pager");
    const pageInfo = root.querySelector("#admin-circle-items-page");
    const prevBtn = root.querySelector("#admin-circle-items-prev");
    const nextBtn = root.querySelector("#admin-circle-items-next");
    const statusEl = root.querySelector("#admin-circle-items-status");
    const refreshBtn = root.querySelector("#admin-circle-items-refresh");
    const filterForm = root.querySelector("#admin-circle-items-filter");
    const friendSelect = root.querySelector("#admin-circle-items-friend");
    const searchInput = root.querySelector("#admin-circle-items-q");
    if (!listBody || !filterForm) return null;

    const tableWrap = listBody.closest(".hk-table-wrap");
    let page = 1;
    let total = 0;
    let friendFilter = "";
    let queryText = "";
    let loaded = false;
    let loadedAt = 0;

    function populateFriends(friends) {
      if (!Array.isArray(friends)) return;
      const current = friendFilter;
      const options = [el("option", { value: "" }, "全部友站")];
      for (const f of friends) {
        options.push(el("option", { value: f.id }, `${f.name}（${f.item_count}）`));
      }
      friendSelect.replaceChildren(...options);
      friendSelect.value = current;
    }

    function renderRows(items) {
      const hasItems = items.length > 0;
      if (tableWrap) tableWrap.hidden = !hasItems;
      if (emptyBox) emptyBox.hidden = hasItems;
      const rows = items.map((it) => {
        const href = safeWebURL(it.url);
        const titleNode = href
          ? el("a", { class: "hk-ci-site-name", href, target: "_blank", rel: "noopener noreferrer" }, it.title)
          : el("span", { class: "hk-ci-site-name" }, it.title);
        const mainWrap = el("div", { class: "hk-ci-site-cell" }, titleNode);
        if (it.summary) mainWrap.append(el("span", { class: "hk-ci-sub" }, it.summary));

        const toggleBtn = button(it.hidden ? "取消隱藏" : "隱藏", async () => {
          try {
            await api(`/api/v1/admin/circle/items/${encodeURIComponent(it.id)}`, {
              method: "PUT",
              body: { revision: it.revision, hidden: !it.hidden },
              key: newKey("ci-vis"),
            });
            toast(it.hidden ? "已恢復顯示文章" : "已隱藏該文章");
            load(page);
          } catch (error) {
            setStatus(statusEl, errorText(error), "error");
          }
        }, { size: "sm" });

        const delBtn = button("刪除", async () => {
          const ok = await Admin.confirm({
            title: "刪除聚合文章",
            message: `確定刪除「${it.title || it.id}」？`,
            confirmLabel: "確定刪除",
            tone: "danger",
          });
          if (!ok) return;
          delBtn.disabled = true;
          try {
            await api(`/api/v1/admin/circle/items/${encodeURIComponent(it.id)}`, {
              method: "DELETE",
              body: { revision: it.revision },
              key: newKey("ci-del"),
            });
            toast("已刪除聚合文章");
            load(page);
          } catch (error) {
            delBtn.disabled = false;
            setStatus(statusEl, errorText(error), "error");
          }
        }, { size: "sm", variant: "danger" });

        return el(
          "tr",
          { dataset: { itemId: it.id } },
          el("td", { "data-label": "文章" }, mainWrap),
          el("td", { "data-label": "來源" }, it.friend_name || ""),
          el("td", { "data-label": "發佈時間" }, formatDateTime ? formatDateTime(it.published_at) : (it.published_at || "")),
          el("td", { "data-label": "狀態" }, el("span", { class: it.hidden ? "hk-badge" : "hk-badge hk-badge--ok" }, it.hidden ? "已隱藏" : "公開中")),
          el("td", { "data-label": "操作", class: "hk-col-actions" }, el("div", { class: "hk-row" }, toggleBtn, delBtn)),
        );
      });
      listBody.replaceChildren(...rows);
    }

    async function load(nextPage = page) {
      setStatus(statusEl, "正在讀取聚合文章…", "loading");
      refreshBtn.disabled = true;
      try {
        const params = new URLSearchParams({ page: String(nextPage), limit: String(PAGE_SIZE) });
        if (friendFilter) params.set("friend", friendFilter);
        if (queryText) params.set("q", queryText);
        const data = await api("/api/v1/admin/circle/items?" + params.toString());
        page = data.page || 1;
        total = data.total || 0;
        loaded = true;
        loadedAt = Date.now();
        populateFriends(data.friends);
        renderRows(Array.isArray(data.items) ? data.items : []);
        if (renderPager) {
          renderPager(pager, {
            page,
            total,
            pageSize: data.page_size || PAGE_SIZE,
            unit: "篇",
            info: pageInfo,
            previous: prevBtn,
            next: nextBtn,
          });
        }
        setStatus(statusEl, total ? `共 ${total} 篇聚合文章` : "");
      } catch (error) {
        setStatus(statusEl, errorText(error), "error");
      } finally {
        refreshBtn.disabled = false;
      }
    }

    filterForm.addEventListener("submit", (event) => {
      event.preventDefault();
      friendFilter = friendSelect.value;
      queryText = searchInput.value.trim();
      load(1);
    });
    friendSelect.addEventListener("change", () => {
      friendFilter = friendSelect.value;
      load(1);
    });
    refreshBtn.addEventListener("click", () => load(page));
    prevBtn.addEventListener("click", () => { if (page > 1) load(page - 1); });
    nextBtn.addEventListener("click", () => { if (page * PAGE_SIZE < total) load(page + 1); });

    return {
      show() {
        if (!loaded || Date.now() - loadedAt > STALE_MS) load(page);
      },
      canLeave() {
        return true;
      },
    };
  }

  // ----- Settings view (circle/settings) --------------------------------------

  function createSettingsView(root) {
    const form = root.querySelector("#admin-circle-settings-form");
    const dirtyBadge = root.querySelector("#ci-settings-dirty");
    const saveBtn = root.querySelector("#admin-circle-settings-save");
    const reloadBtn = root.querySelector("#admin-circle-settings-reload");
    const statusEl = root.querySelector("#admin-circle-settings-status");
    const testForm = root.querySelector("#admin-circle-test-form");
    const testURL = root.querySelector("#admin-circle-test-url");
    const testRSS = root.querySelector("#admin-circle-test-rss");
    const testRunBtn = root.querySelector("#admin-circle-test-run");
    const testResult = root.querySelector("#admin-circle-test-result");
    if (!form) return null;

    const field = (name) => form.elements.namedItem(name);
    let revision = 0;
    let dirty = false;
    let loaded = false;

    function markDirty(flag) {
      dirty = !!flag;
      if (dirtyBadge) dirtyBadge.hidden = !dirty;
      if (setDirty) setDirty(form, dirty);
    }

    function fillForm(cfg) {
      revision = cfg.revision || 0;
      field("enabled").checked = Boolean(cfg.enabled);
      field("scheduler_enabled").checked = Boolean(cfg.scheduler_enabled);
      field("respect_robots").checked = cfg.respect_robots !== false;
      field("allow_auto_guess").checked = cfg.allow_auto_guess !== false;
      field("show_bot_protocol").checked = cfg.show_bot_protocol !== false;
      field("bot_name").value = cfg.bot_name || "HoshikiBot";
      field("sync_interval_minutes").value = String(cfg.sync_interval_minutes ?? 120);
      field("max_items_per_friend").value = String(cfg.max_items_per_friend ?? 5);
      field("max_total_items").value = String(cfg.max_total_items ?? 300);
      field("max_item_age_days").value = String(cfg.max_item_age_days ?? 180);
      field("concurrency").value = String(cfg.concurrency ?? 4);
      field("excluded_categories").value = (cfg.excluded_categories || []).join("\n");
      field("page_title").value = cfg.page_title || "朋友圈";
      field("page_subtitle").value = cfg.page_subtitle || "";
      field("proxy_url").value = cfg.proxy_url || "";
      field("proxy_fallback_direct").checked = Boolean(cfg.proxy_fallback_direct);
      field("timeout_seconds").value = String(cfg.timeout_seconds ?? 15);
      field("max_redirects").value = String(cfg.max_redirects ?? 5);
      field("user_agent").value = cfg.user_agent || "";
      markDirty(false);
    }

    function collectConfigInput() {
      const excluded = field("excluded_categories").value
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean);
      return {
        enabled: field("enabled").checked,
        scheduler_enabled: field("scheduler_enabled").checked,
        respect_robots: field("respect_robots").checked,
        allow_auto_guess: field("allow_auto_guess").checked,
        show_bot_protocol: field("show_bot_protocol").checked,
        bot_name: field("bot_name").value.trim(),
        sync_interval_minutes: parseInt(field("sync_interval_minutes").value, 10) || 120,
        max_items_per_friend: parseInt(field("max_items_per_friend").value, 10) || 5,
        max_total_items: parseInt(field("max_total_items").value, 10) || 300,
        max_item_age_days: parseInt(field("max_item_age_days").value, 10) || 0,
        concurrency: parseInt(field("concurrency").value, 10) || 4,
        excluded_categories: excluded,
        page_title: field("page_title").value.trim(),
        page_subtitle: field("page_subtitle").value.trim(),
        proxy_url: field("proxy_url").value.trim(),
        proxy_fallback_direct: field("proxy_fallback_direct").checked,
        timeout_seconds: parseInt(field("timeout_seconds").value, 10) || 15,
        max_redirects: parseInt(field("max_redirects").value, 10) || 0,
        user_agent: field("user_agent").value.trim(),
      };
    }

    async function load() {
      setStatus(statusEl, "正在讀取設定…", "loading");
      saveBtn.disabled = true;
      reloadBtn.disabled = true;
      try {
        const cfg = await api("/api/v1/admin/circle-settings");
        fillForm(cfg);
        loaded = true;
        setStatus(statusEl, "已載入目前設定");
      } catch (error) {
        setStatus(statusEl, errorText(error), "error");
      } finally {
        saveBtn.disabled = false;
        reloadBtn.disabled = false;
      }
    }

    form.addEventListener("input", () => markDirty(true));
    form.addEventListener("change", () => markDirty(true));
    reloadBtn.addEventListener("click", () => load());

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      saveBtn.disabled = true;
      setStatus(statusEl, "正在儲存設定…", "saving");
      try {
        const saved = await api("/api/v1/admin/circle-settings", {
          method: "PUT",
          body: { revision, ...collectConfigInput() },
          key: newKey("ci-cfg"),
        });
        fillForm(saved);
        toast("已儲存朋友圈設定");
        setStatus(statusEl, "設定已儲存", "ok");
      } catch (error) {
        setStatus(statusEl, errorText(error), "error");
      } finally {
        saveBtn.disabled = false;
      }
    });

    if (testForm) {
      testForm.addEventListener("submit", async (event) => {
        event.preventDefault();
        const urlVal = testURL.value.trim();
        if (!urlVal) return;
        testRunBtn.disabled = true;
        testResult.hidden = false;
        testResult.className = "hk-ci-report";
        testResult.textContent = "正在依 Hoshiki Bot 協議與目前代理探測…";
        try {
          const res = await api("/api/v1/admin/circle-settings/test-source", {
            method: "POST",
            body: { url: urlVal, rss_url: testRSS.value.trim(), config: collectConfigInput() },
            key: newKey("ci-test"),
          });
          const src = res.source || {};
          const items = Array.isArray(res.items) ? res.items : [];
          const ok = src.state !== "disabled" && !src.last_error;
          testResult.className = "hk-ci-report " + (ok ? "hk-ci-report--ok" : "hk-ci-report--fail");
          const head = el("div", { class: "hk-ci-report__head" },
            el("strong", {}, `${stateMeta(src.state).label}：${src.last_error || src.state_reason || `取得 ${items.length} 篇文章`}`),
          );
          const facts = el("dl", { class: "hk-ci-facts" });
          renderSourceFacts(facts, { ...src, item_count: items.length });
          const children = [head, facts];
          if (items.length) {
            const ul = el("ul", { class: "hk-ci-preview-list" });
            for (const it of items.slice(0, 5)) {
              const safe = safeWebURL(it.url);
              ul.append(el("li", {}, safe
                ? el("a", { href: safe, target: "_blank", rel: "noopener noreferrer" }, it.title)
                : it.title));
            }
            children.push(ul);
          }
          testResult.replaceChildren(...children);
        } catch (error) {
          testResult.className = "hk-ci-report hk-ci-report--fail";
          testResult.textContent = "探測失敗：" + errorText(error);
        } finally {
          testRunBtn.disabled = false;
        }
      });
    }

    return {
      show() {
        if (!loaded) load();
      },
      async canLeave() {
        if (!dirty) return true;
        if (!Admin.confirm) return true;
        const leave = await Admin.confirm({
          title: "放棄設定變更",
          message: "還有未保存的朋友圈抓取與代理設定，確定要離開嗎？",
          confirmLabel: "確定放棄",
          tone: "warning",
        });
        if (leave) markDirty(false);
        return leave;
      },
    };
  }

  let sourcesCtrl = null;
  mod.registerView("circle/sources", {
    init({ root }) { sourcesCtrl = createSourcesView(root); },
    show() { sourcesCtrl?.show(); },
    canLeave() { return sourcesCtrl ? sourcesCtrl.canLeave() : true; },
  });

  let itemsCtrl = null;
  mod.registerView("circle/items", {
    init({ root }) { itemsCtrl = createItemsView(root); },
    show() { itemsCtrl?.show(); },
    canLeave() { return itemsCtrl ? itemsCtrl.canLeave() : true; },
  });

  let settingsCtrl = null;
  mod.registerView("circle/settings", {
    init({ root }) { settingsCtrl = createSettingsView(root); },
    show() { settingsCtrl?.show(); },
    canLeave() { return settingsCtrl ? settingsCtrl.canLeave() : true; },
  });
})();
