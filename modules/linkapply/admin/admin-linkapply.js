// Hoshiki admin module: 自助友鏈申請.
// Registers linkapply/applications (links.manage) and linkapply/settings (settings.manage).
(() => {
  "use strict";

  const M = window.HoshikiModules;
  const Admin = window.HoshikiAdmin;
  if (!M || M.version !== 1 || !Admin) return;

  const mod = M.forModule("linkapply");
  const { el, button, setStatus, toast, setDirty, renderPager, emptyState, formatDateTime } = M.ui;

  const PAGE_SIZE = 20;
  const STALE_MS = 45000;

  const STATUS_META = {
    auto_approved: { label: "自動通過", cls: "hk-badge hk-badge--ok" },
    approved: { label: "手動核准", cls: "hk-badge hk-badge--ok" },
    pending: { label: "待審核", cls: "hk-badge hk-badge--warn" },
    failed: { label: "驗證失敗", cls: "hk-badge hk-badge--danger" },
    rejected: { label: "已拒絕", cls: "hk-badge" },
    revoked: { label: "已撤銷", cls: "hk-badge hk-badge--danger" },
  };

  function statusMeta(status) {
    return STATUS_META[status] || { label: status || "未知", cls: "hk-badge" };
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

  function renderCheckFacts(container, check, extra = {}) {
    const items = [];
    const addFact = (label, value, href = "") => {
      if (value === undefined || value === null || value === "") return;
      const safe = href ? safeWebURL(href) : "";
      const dd = safe
        ? el("dd", {}, el("a", { href: safe, target: "_blank", rel: "noopener noreferrer" }, String(value)))
        : el("dd", {}, String(value));
      items.push(el("div", { class: "hk-la-fact" }, el("dt", {}, label), dd));
    };

    if (!check || !check.checked_at) {
      addFact("檢測狀態", "尚未執行回鏈檢測");
    } else {
      addFact("檢測結果", check.verified ? "已驗證通過" : `未通過（${check.failure_code || "unknown"}）`);
      if (check.http_status) addFact("HTTP 狀態", String(check.http_status));
      if (check.final_url) addFact("最終網址", check.final_url, check.final_url);
      if (check.page_title) addFact("頁面標題", check.page_title);
      if (typeof check.checked_links === "number") addFact("掃描連結數", String(check.checked_links));
      if (check.matched_url) addFact("命中連結", check.matched_url, check.matched_url);
      if (check.match_source) addFact("比對來源", ({ anchor: "頁面連結", embedded_data: "頁面內嵌 JSON 資料", data_document: "JSON／文字資料" })[check.match_source] || check.match_source);
      if (check.matched_text) addFact("連結文字", check.matched_text);
      if (check.matched_rel) addFact("連結 rel", check.matched_rel);
      const routeText = check.via_proxy ? "經由設定代理" : (check.used_fallback ? "代理失敗後回退直連" : "伺服器直連");
      addFact("抓取路線", routeText);
      if (check.latency_ms) addFact("抓取耗時", `${check.latency_ms} ms`);
      if (check.checked_at) addFact("最後檢測時間", formatDateTime ? formatDateTime(check.checked_at) : check.checked_at);
    }
    if (extra.checkCount) addFact("累計檢測次數", String(extra.checkCount));
    if (extra.friendID) addFact("關聯友人帳 ID", extra.friendID);
    container.replaceChildren(...items);
  }

  // ----- Applications view (linkapply/applications) ---------------------------

  function createApplicationsView(root) {
    const listBody = root.querySelector("#admin-linkapply-list");
    const emptyBox = root.querySelector("[data-linkapply-empty]");
    const pager = root.querySelector(".hk-pager");
    const pageInfo = root.querySelector("#admin-linkapply-page");
    const prevBtn = root.querySelector("#admin-linkapply-previous");
    const nextBtn = root.querySelector("#admin-linkapply-next");
    const listStatus = root.querySelector("#admin-linkapply-status");
    const refreshBtn = root.querySelector("#admin-linkapply-refresh");
    const filterButtons = [...root.querySelectorAll("[data-la-status]")];
    const searchForm = root.querySelector("#admin-linkapply-search-form");
    const searchInput = root.querySelector("#admin-linkapply-q");
    const searchClear = root.querySelector("#admin-linkapply-search-clear");
    const dialog = root.querySelector("#admin-linkapply-dialog");
    const detailForm = root.querySelector("#admin-linkapply-detail-form");
    if (!listBody || !dialog || !detailForm) return null;

    const tableWrap = listBody.closest(".hk-table-wrap");
    const dialogTitle = root.querySelector("#admin-linkapply-dialog-title");
    const dialogBadge = root.querySelector("#admin-linkapply-dialog-badge");
    const reportBox = root.querySelector(".hk-la-report");
    const reportSummary = root.querySelector("#la-report-summary");
    const reportFacts = root.querySelector("#la-report-facts");
    const privateMeta = root.querySelector("#la-private-meta");
    const contactLine = root.querySelector("#la-contact-line");
    const applicantNote = root.querySelector("#la-applicant-note");
    const detailStatus = root.querySelector("#admin-linkapply-detail-status");
    const recheckBtn = root.querySelector("#admin-linkapply-recheck");
    const approveBtn = root.querySelector("#admin-linkapply-approve");
    const rejectBtn = root.querySelector("#admin-linkapply-reject");
    const revokeBtn = root.querySelector("#admin-linkapply-revoke");
    const deleteBtn = root.querySelector("#admin-linkapply-delete");
    const closers = [...root.querySelectorAll("[data-la-dialog-close]")];

    const field = (name) => detailForm.elements.namedItem(name);
    const controls = [...detailForm.querySelectorAll("input, textarea, button")];

    let page = 1;
    let total = 0;
    let statusFilter = "";
    let queryText = "";
    let selected = null;
    let busy = false;
    let loaded = false;
    let loadedAt = 0;

    function setBusy(flag) {
      busy = flag;
      for (const ctl of controls) ctl.disabled = flag;
    }

    function updateCounts(counts) {
      if (!counts) return;
      for (const badge of root.querySelectorAll("[data-la-count]")) {
        const key = badge.dataset.laCount;
        badge.textContent = String(counts[key] ?? 0);
      }
    }

    function populateDialog(app) {
      selected = app;
      const meta = statusMeta(app.status);
      dialogTitle.textContent = app.name || "申請詳情";
      dialogBadge.textContent = meta.label;
      dialogBadge.className = meta.cls;

      const check = app.last_check || {};
      reportBox.classList.remove("hk-la-report--ok", "hk-la-report--fail");
      if (check.verified) {
        reportBox.classList.add("hk-la-report--ok");
        reportSummary.textContent = `回鏈檢測通過${check.matched_url ? `：命中 ${check.matched_url}` : ""}`;
      } else if (check.failure_message) {
        reportBox.classList.add("hk-la-report--fail");
        reportSummary.textContent = check.failure_message;
      } else {
        reportSummary.textContent = "尚未執行回鏈檢測";
      }
      renderCheckFacts(reportFacts, check, { checkCount: app.check_count, friendID: app.friend_id });

      field("name").value = app.name || "";
      field("url").value = app.url || "";
      field("verify_url").value = app.verify_url || "";
      field("category").value = "";
      field("avatar_url").value = app.avatar_url || "";
      field("rss_url").value = app.rss_url || "";
      field("description").value = app.description || "";
      field("admin_note").value = app.admin_note || "";

      const hasContact = Boolean(app.contact_email);
      const hasNote = Boolean(app.note);
      privateMeta.hidden = !hasContact && !hasNote;
      contactLine.hidden = !hasContact;
      contactLine.textContent = hasContact ? `聯絡信箱：${app.contact_email}` : "";
      applicantNote.hidden = !hasNote;
      applicantNote.textContent = hasNote ? `申請留言：${app.note}` : "";

      revokeBtn.hidden = !app.friend_id;
      approveBtn.textContent = app.friend_id ? "已連結友人帳（更新狀態為核准）" : "核准並加入友人帳";
      setStatus(detailStatus, "");
    }

    function openDialog(app) {
      populateDialog(app);
      openModal(dialog);
    }

    function closeDialog() {
      if (busy) return false;
      shutModal(dialog);
      selected = null;
      return true;
    }

    function readEdits() {
      return {
        revision: selected ? selected.revision : 0,
        name: field("name").value.trim(),
        url: field("url").value.trim(),
        verify_url: field("verify_url").value.trim(),
        description: field("description").value.trim(),
        avatar_url: field("avatar_url").value.trim(),
        rss_url: field("rss_url").value.trim(),
        category: field("category").value.trim(),
        admin_note: field("admin_note").value.trim(),
      };
    }

    function renderRows(items) {
      const hasItems = items.length > 0;
      if (tableWrap) tableWrap.hidden = !hasItems;
      if (emptyBox) emptyBox.hidden = hasItems;
      const rows = items.map((app) => {
        const siteHref = safeWebURL(app.url);
        const siteTitle = siteHref
          ? el("a", { class: "hk-la-site-name", href: siteHref, target: "_blank", rel: "noopener noreferrer" }, app.name)
          : el("span", { class: "hk-la-site-name" }, app.name);
        const siteWrap = el("div", { class: "hk-la-site-cell" },
          siteTitle,
          el("span", { class: "hk-la-url" }, `${app.url}${app.domain ? ` · ${app.domain}` : ""}`),
        );

        const verifyHref = safeWebURL(app.verify_url);
        const verifyLink = verifyHref
          ? el("a", { class: "hk-la-url", href: verifyHref, target: "_blank", rel: "noopener noreferrer" }, app.verify_url)
          : el("span", { class: "hk-la-url" }, app.verify_url);
        const check = app.last_check || {};
        let summaryText = "尚未檢測";
        let summaryCls = "hk-la-check-summary";
        if (check.verified) {
          summaryText = `✓ HTTP ${check.http_status || 200}${check.via_proxy ? " · 代理" : ""}${check.latency_ms ? ` · ${check.latency_ms}ms` : ""}${check.matched_url ? ` · 命中 ${check.matched_url}` : ""}`;
          summaryCls += " hk-la-check-summary--ok";
        } else if (check.failure_message) {
          summaryText = `✕ ${check.failure_message}${check.via_proxy ? "（代理）" : ""}`;
          summaryCls += " hk-la-check-summary--fail";
        }

        const meta = statusMeta(app.status);
        const statusWrap = el("div", { class: "hk-la-status-col" }, el("span", { class: meta.cls }, meta.label));
        if (app.friend_id) {
          statusWrap.append(el("span", { class: "hk-badge hk-badge--accent" }, "已加入友人帳"));
        }

        const createdText = formatDateTime ? formatDateTime(app.created_at) : (app.created_at || "");
        const inspectBtn = button("檢視管理", () => openDialog(app), { size: "sm" });

        return el(
          "tr",
          { dataset: { appId: app.id } },
          el("td", { "data-label": "網站" }, siteWrap),
          el("td", { "data-label": "驗證頁" }, verifyLink, el("div", { class: summaryCls }, summaryText)),
          el("td", { "data-label": "狀態" }, statusWrap),
          el("td", { "data-label": "時間" }, el("div", {}, createdText), el("div", { class: "hk-la-url" }, `檢測 ${app.check_count || 0} 次`)),
          el("td", { "data-label": "操作", class: "hk-col-actions" }, inspectBtn),
        );
      });
      listBody.replaceChildren(...rows);
    }

    async function load(nextPage = page) {
      setStatus(listStatus, "正在讀取申請記錄…", "loading");
      refreshBtn.disabled = true;
      try {
        const params = new URLSearchParams({ page: String(nextPage), limit: String(PAGE_SIZE) });
        if (statusFilter) params.set("status", statusFilter);
        if (queryText) params.set("q", queryText);
        const data = await api("/api/v1/admin/link-apply/applications?" + params.toString());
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
            unit: "筆",
            info: pageInfo,
            previous: prevBtn,
            next: nextBtn,
          });
        }
        setStatus(listStatus, total ? `共 ${total} 筆符合條件的申請記錄` : "");
      } catch (error) {
        if (emptyState && emptyBox) emptyState(emptyBox, errorText(error));
        setStatus(listStatus, errorText(error), "error");
      } finally {
        refreshBtn.disabled = false;
      }
    }

    async function runAction(label, path, method, body) {
      if (!selected || busy) return;
      setBusy(true);
      setStatus(detailStatus, `正在${label}…`, "saving");
      try {
        const opts = { method, key: newKey("la") };
        if (body !== undefined) opts.body = body;
        const result = await api(path, opts);
        if (method === "DELETE") {
          toast("已刪除這筆申請記錄");
          setBusy(false);
          closeDialog();
          await load(page);
          return;
        }
        const updated = result.application || result;
        if (updated && updated.id) {
          populateDialog(updated);
        }
        toast(`已${label}`);
        setStatus(detailStatus, `已${label}`, "ok");
        await load(page);
      } catch (error) {
        setStatus(detailStatus, errorText(error), "error");
      } finally {
        setBusy(false);
      }
    }

    for (const btn of filterButtons) {
      btn.addEventListener("click", () => {
        statusFilter = btn.dataset.laStatus || "";
        for (const b of filterButtons) b.setAttribute("aria-pressed", String(b === btn));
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
    for (const closer of closers) closer.addEventListener("click", closeDialog);

    recheckBtn.addEventListener("click", () => {
      if (!selected) return;
      runAction("重新抓取驗證", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}/recheck`, "POST", {
        revision: selected.revision,
        url: field("url").value.trim(),
        verify_url: field("verify_url").value.trim(),
      });
    });

    approveBtn.addEventListener("click", () => {
      if (!selected) return;
      runAction("核准並加入友人帳", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}/approve`, "POST", readEdits());
    });

    rejectBtn.addEventListener("click", () => {
      if (!selected) return;
      runAction("拒絕申請", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}/reject`, "POST", {
        revision: selected.revision,
        admin_note: field("admin_note").value.trim(),
      });
    });

    revokeBtn.addEventListener("click", async () => {
      if (!selected || busy) return;
      const ok = Admin.confirm
        ? await Admin.confirm({
            title: "撤銷並下架這筆友鏈？",
            message: `將從友人帳移除「${selected.name}」，並把這筆申請標記為已撤銷。`,
            confirmLabel: "撤銷並下架",
            tone: "danger",
          })
        : window.confirm(`確定要撤銷「${selected.name}」並從友人帳下架嗎？`);
      if (!ok) return;
      runAction("撤銷並下架友鏈", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}/revoke`, "POST", {
        revision: selected.revision,
        admin_note: field("admin_note").value.trim(),
        delete_friend: true,
      });
    });

    deleteBtn.addEventListener("click", async () => {
      if (!selected || busy) return;
      const ok = Admin.confirm
        ? await Admin.confirm({
            title: "刪除此筆申請記錄？",
            message: "刪除後無法復原；若此申請已加入友人帳，友人帳中的卡片不受影響。",
            confirmLabel: "刪除記錄",
            tone: "danger",
          })
        : window.confirm("確定要刪除這筆申請記錄嗎？");
      if (!ok) return;
      runAction("刪除記錄", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}`, "DELETE", {
        revision: selected.revision,
      });
    });

    detailForm.addEventListener("submit", (event) => {
      event.preventDefault();
      if (!selected) return;
      runAction("儲存修改", `/api/v1/admin/link-apply/applications/${encodeURIComponent(selected.id)}`, "PUT", readEdits());
    });

    return {
      show() {
        if (!loaded || Date.now() - loadedAt > STALE_MS) load(page);
      },
      canLeave() {
        if (dialog.open) return closeDialog();
        return true;
      },
    };
  }

  // ----- Settings & proxy view (linkapply/settings) ---------------------------

  function createSettingsView(root) {
    const form = root.querySelector("#admin-linkapply-settings-form");
    const dirtyBadge = root.querySelector("#la-settings-dirty");
    const saveBtn = root.querySelector("#admin-linkapply-settings-save");
    const reloadBtn = root.querySelector("#admin-linkapply-settings-reload");
    const statusEl = root.querySelector("#admin-linkapply-settings-status");
    const testForm = root.querySelector("#admin-linkapply-test-form");
    const testURLInput = root.querySelector("#admin-linkapply-test-url");
    const testRunBtn = root.querySelector("#admin-linkapply-test-run");
    const testResultBox = root.querySelector("#admin-linkapply-test-result");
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
      field("auto_approve").checked = Boolean(cfg.auto_approve);
      field("record_failed_attempts").checked = Boolean(cfg.record_failed_attempts);
      field("reject_nofollow").checked = Boolean(cfg.reject_nofollow);
      field("append_from_param").checked = Boolean(cfg.append_from_param);
      field("required_targets").value = (cfg.required_targets || []).join("\n");
      field("match_mode").value = cfg.match_mode || "host";
      field("same_domain_mode").value = cfg.same_domain_mode || "registrable";
      field("default_category").value = cfg.default_category || "friend";
      field("default_sort_order").value = String(cfg.default_sort_order ?? 100);
      field("default_visible").checked = cfg.default_visible !== false;
      field("cooldown_minutes").value = String(cfg.cooldown_minutes ?? 10);
      field("site_name").value = cfg.site_name || "";
      field("site_url").value = cfg.site_url || "";
      field("site_avatar").value = cfg.site_avatar || "";
      field("site_description").value = cfg.site_description || "";
      field("guidelines").value = cfg.guidelines || "";
      field("proxy_url").value = cfg.proxy_url || "";
      field("proxy_fallback_direct").checked = Boolean(cfg.proxy_fallback_direct);
      field("timeout_seconds").value = String(cfg.timeout_seconds ?? 15);
      field("max_redirects").value = String(cfg.max_redirects ?? 5);
      field("user_agent").value = cfg.user_agent || "";
      markDirty(false);
    }

    function collectConfigInput() {
      const targets = field("required_targets").value
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean);
      return {
        enabled: field("enabled").checked,
        auto_approve: field("auto_approve").checked,
        record_failed_attempts: field("record_failed_attempts").checked,
        required_targets: targets,
        match_mode: field("match_mode").value,
        same_domain_mode: field("same_domain_mode").value,
        reject_nofollow: field("reject_nofollow").checked,
        default_category: field("default_category").value.trim(),
        default_visible: field("default_visible").checked,
        default_sort_order: parseInt(field("default_sort_order").value, 10) || 0,
        append_from_param: field("append_from_param").checked,
        site_name: field("site_name").value.trim(),
        site_url: field("site_url").value.trim(),
        site_avatar: field("site_avatar").value.trim(),
        site_description: field("site_description").value.trim(),
        guidelines: field("guidelines").value.trim(),
        proxy_url: field("proxy_url").value.trim(),
        proxy_fallback_direct: field("proxy_fallback_direct").checked,
        timeout_seconds: parseInt(field("timeout_seconds").value, 10) || 15,
        max_redirects: parseInt(field("max_redirects").value, 10) || 0,
        user_agent: field("user_agent").value.trim(),
        cooldown_minutes: parseInt(field("cooldown_minutes").value, 10) || 0,
      };
    }

    async function load() {
      setStatus(statusEl, "正在讀取設定…", "loading");
      saveBtn.disabled = true;
      reloadBtn.disabled = true;
      try {
        const cfg = await api("/api/v1/admin/link-apply-settings");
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
        const saved = await api("/api/v1/admin/link-apply-settings", {
          method: "PUT",
          body: { revision, ...collectConfigInput() },
          key: newKey("la-cfg"),
        });
        fillForm(saved);
        toast("已儲存友鏈申請與代理設定");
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
        const targetURL = testURLInput.value.trim();
        if (!targetURL) return;
        testRunBtn.disabled = true;
        testResultBox.hidden = false;
        testResultBox.className = "hk-la-report";
        testResultBox.textContent = "正在透過目前設定抓取並分析頁面…";
        try {
          const report = await api("/api/v1/admin/link-apply-settings/test-fetch", {
            method: "POST",
            body: { url: targetURL, config: collectConfigInput() },
            key: newKey("la-test"),
          });
          testResultBox.className = "hk-la-report " + (report.verified ? "hk-la-report--ok" : "hk-la-report--fail");
          const head = el("div", { class: "hk-la-report__head" },
            el("strong", {}, report.verified ? `抓取並驗證成功：命中 ${report.matched_url}` : (report.failure_message || "未通過驗證")),
          );
          const facts = el("dl", { class: "hk-la-facts" });
          renderCheckFacts(facts, report);
          testResultBox.replaceChildren(head, facts);
        } catch (error) {
          testResultBox.className = "hk-la-report hk-la-report--fail";
          testResultBox.textContent = "測試失敗：" + errorText(error);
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
          message: "還有未保存的友鏈申請與代理設定，確定要離開嗎？",
          confirmLabel: "確定放棄",
          tone: "warning",
        });
        if (leave) markDirty(false);
        return leave;
      },
    };
  }

  let appsController = null;
  mod.registerView("linkapply/applications", {
    init({ root }) {
      appsController = createApplicationsView(root);
    },
    show() {
      appsController?.show();
    },
    canLeave() {
      return appsController ? appsController.canLeave() : true;
    },
  });

  let settingsController = null;
  mod.registerView("linkapply/settings", {
    init({ root }) {
      settingsController = createSettingsView(root);
    },
    show() {
      settingsController?.show();
    },
    canLeave() {
      return settingsController ? settingsController.canLeave() : true;
    },
  });
})();
