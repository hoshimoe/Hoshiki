// Hoshiki admin module: 通知與公告. Uses the public HoshikiModules v1 client.
(() => {
  "use strict";

  const M = window.HoshikiModules;
  if (!M || M.version !== 1) return;
  const notices = M.forModule("notices");
  const { el, button, setStatus, toast, setDirty, renderPager, emptyState, formatDateTime } = M.ui;

  const PAGE_SIZE = 20;
  const STALE_MS = 60000;
  const KIND_LABELS = {
    banner: "橫幅通知",
    hero: "首屏通知",
    fullscreen: "全熒幕確認",
  };
  const TONE_LABELS = {
    info: "資訊",
    accent: "重點",
    warning: "提醒",
    danger: "警告",
  };
  const SCOPE_LABELS = {
    all: "全站",
    home: "僅首頁",
    paths: "指定路徑",
  };

  function errorText(error) {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    if (error && error.status === 403) return "沒有管理通知公告的權限。";
    if (error && error.status === 409) return "這筆公告已被其他操作更新，請重新載入後再儲存。";
    return (error && error.message) || "目前無法完成操作，請稍後重試。";
  }

  function newKey() {
    if (window.crypto && typeof window.crypto.randomUUID === "function") {
      return "notice-" + window.crypto.randomUUID();
    }
    return "notice-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 12);
  }

  function toDatetimeLocal(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    const pad = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function fromDatetimeLocal(value) {
    const trimmed = String(value || "").trim();
    if (!trimmed) return null;
    const d = new Date(trimmed);
    if (Number.isNaN(d.getTime())) return null;
    return d.toISOString();
  }

  function noticeStatus(item) {
    if (!item.enabled) return { label: "已停用", cls: "hk-badge" };
    const now = Date.now();
    if (item.start_at && new Date(item.start_at).getTime() > now) {
      return { label: "排程中", cls: "hk-badge hk-badge--warn" };
    }
    if (item.end_at && new Date(item.end_at).getTime() <= now) {
      return { label: "已過期", cls: "hk-badge" };
    }
    return { label: "生效中", cls: "hk-badge hk-badge--ok" };
  }

  function summarize(item) {
    const raw = String(item.body || "").replace(/\s+/g, " ").trim();
    if (!raw) return "";
    return raw.length > 90 ? raw.slice(0, 90) + "…" : raw;
  }

  function safeHTMLFragment(html) {
    const tpl = document.createElement("template");
    tpl.innerHTML = html || "";
    return tpl.content;
  }

  function createView(root) {
    const list = root.querySelector("#admin-notices-list");
    const empty = root.querySelector("[data-notices-empty]");
    const pager = root.querySelector(".hk-pager");
    const pageInfo = root.querySelector("#admin-notices-page");
    const previous = root.querySelector("#admin-notices-previous");
    const next = root.querySelector("#admin-notices-next");
    const listStatus = root.querySelector("#admin-notices-status");
    const refresh = root.querySelector("#admin-notices-refresh");
    const createBtn = root.querySelector("#admin-notice-new");
    const filterButtons = [...root.querySelectorAll("[data-notice-kind-filter]")];
    const dialog = root.querySelector("#admin-notice-dialog");
    const form = root.querySelector("#admin-notice-form");
    if (!list || !listStatus || !refresh || !createBtn || !dialog || !form) return null;

    const tableWrap = list.closest(".hk-table-wrap");
    const editorTitle = root.querySelector("#admin-notice-editor-title");
    const status = root.querySelector("#admin-notice-status");
    const deleteBtn = root.querySelector("#admin-notice-delete");
    const reloadBtn = root.querySelector("#admin-notice-reload");
    const previewBtn = root.querySelector("#admin-notice-preview-btn");
    const previewBox = root.querySelector("[data-notice-preview]");
    const pathsField = root.querySelector("[data-notice-paths-field]");
    const confirmField = root.querySelector("[data-notice-confirm-field]");
    const repromptField = root.querySelector("[data-notice-reprompt-field]");
    const dismissLabel = root.querySelector("[data-notice-dismiss-label]");
    const scheduleDetails = root.querySelector("[data-notice-schedule]");
    const closers = [...root.querySelectorAll("[data-notice-dialog-close]")];
    const field = (name) => form.elements.namedItem(name);
    const controls = [...form.querySelectorAll("input, select, textarea, button")];

    let selected = null;
    let dirty = false;
    let busy = false;
    let pendingKey = "";
    let page = 1;
    let total = 0;
    let kindFilter = "";
    let loaded = false;
    let loadedAt = 0;
    let listGen = 0;
    let previewGen = 0;
    let previewTimer = null;

    function disable(v) {
      for (const c of controls) c.disabled = v;
    }

    function syncDirty(v) {
      dirty = !!v;
      setDirty(form, dirty);
    }

    function openDialog() {
      if (dialog.open) return;
      if (typeof dialog.showModal === "function") dialog.showModal();
      else dialog.setAttribute("open", "");
    }

    function shutDialog() {
      if (!dialog.open) return;
      if (typeof dialog.close === "function") dialog.close();
      else dialog.removeAttribute("open");
    }

    function syncFieldVisibility() {
      const kind = field("kind").value;
      const scope = field("scope").value;
      if (pathsField) pathsField.hidden = scope !== "paths";
      if (confirmField) confirmField.hidden = kind !== "fullscreen";
      if (dismissLabel) {
        dismissLabel.textContent =
          kind === "fullscreen"
            ? "允許按 Esc 或背景略過（未勾選時必須點擊確認按鈕）"
            : "允許訪客關閉此通知";
      }
      field("title").required = kind === "fullscreen";
    }

    function readFormInput() {
      const scope = field("scope").value;
      const paths =
        scope === "paths"
          ? String(field("paths").value || "")
              .split(/\r?\n/)
              .map((line) => line.trim())
              .filter(Boolean)
          : [];
      const payload = {
        title: String(field("title").value || "").trim(),
        body: String(field("body").value || ""),
        kind: field("kind").value,
        tone: field("tone").value,
        scope,
        action_label: String(field("action_label").value || "").trim(),
        action_url: String(field("action_url").value || "").trim(),
        confirm_label: String(field("confirm_label").value || "").trim(),
        dismissible: !!field("dismissible").checked,
        enabled: !!field("enabled").checked,
        sort_order: parseInt(field("sort_order").value || "0", 10) || 0,
      };
      if (paths.length) payload.paths = paths;
      const startAt = fromDatetimeLocal(field("start_at").value);
      const endAt = fromDatetimeLocal(field("end_at").value);
      if (startAt) payload.start_at = startAt;
      if (endAt) payload.end_at = endAt;
      return payload;
    }

    function renderPreviewCard(data) {
      if (!previewBox) return;
      if (!data || (!data.title && !data.html)) {
        previewBox.replaceChildren(
          el("p", { class: "hk-notice-preview__empty" }, "輸入標題或內文後會顯示連結與版面渲染預覽。"),
        );
        return;
      }
      const card = el("div", {
        class: "hk-notice-preview__card hk-notice-preview__card--" + data.kind,
        dataset: { tone: data.tone || "info" },
      });
      const badge = el("span", { class: "hk-notice-preview__badge" }, KIND_LABELS[data.kind] || data.kind);
      const head = el("div", { class: "hk-notice-preview__head" }, badge);
      if (data.title) head.append(el("strong", { class: "hk-notice-preview__title" }, data.title));
      card.append(head);
      if (data.html) {
        const body = el("div", { class: "hk-notice-preview__body prose" });
        body.append(safeHTMLFragment(data.html));
        for (const a of body.querySelectorAll("a[href]")) {
          a.setAttribute("target", "_blank");
          a.setAttribute("rel", "noopener noreferrer");
        }
        card.append(body);
      }
      const actions = el("div", { class: "hk-notice-preview__actions" });
      if (data.action_label && data.action_url) {
        actions.append(
          el(
            "a",
            {
              class: "hk-btn hk-btn--sm",
              href: data.action_url,
              target: "_blank",
              rel: "noopener noreferrer",
            },
            data.action_label,
          ),
        );
      }
      if (data.kind === "fullscreen") {
        actions.append(
          el("span", { class: "hk-btn hk-btn--primary hk-btn--sm" }, data.confirm_label || "我已知悉"),
        );
      }
      if (actions.childNodes.length) card.append(actions);
      previewBox.replaceChildren(card);
    }

    async function updatePreview() {
      const gen = ++previewGen;
      const input = readFormInput();
      if (!input.title && !input.body.trim()) {
        renderPreviewCard(null);
        return;
      }
      try {
        const result = await notices.query("preview", {
          title: input.title,
          body: input.body,
          kind: input.kind,
          tone: input.tone,
          action_label: input.action_label,
          action_url: input.action_url,
          confirm_label: input.confirm_label,
          dismissible: input.dismissible,
        });
        if (gen !== previewGen) return;
        renderPreviewCard(result);
      } catch (error) {
        if (gen !== previewGen) return;
        previewBox.replaceChildren(el("p", { class: "hk-notice-preview__empty" }, errorText(error)));
      }
    }

    function schedulePreview() {
      clearTimeout(previewTimer);
      previewTimer = setTimeout(updatePreview, 220);
    }

    function fill(item) {
      selected = item;
      pendingKey = "";
      field("kind").value = item ? item.kind : kindFilter || "banner";
      field("tone").value = item ? item.tone : "info";
      field("scope").value = item ? item.scope : field("kind").value === "hero" ? "home" : "all";
      field("paths").value = item && Array.isArray(item.paths) ? item.paths.join("\n") : "";
      field("title").value = item ? item.title || "" : "";
      field("body").value = item ? item.body || "" : "";
      field("action_label").value = item ? item.action_label || "" : "";
      field("action_url").value = item ? item.action_url || "" : "";
      field("confirm_label").value = item ? item.confirm_label || "" : "我已知悉";
      field("sort_order").value = String(item ? item.sort_order ?? 0 : 0);
      field("enabled").checked = item ? !!item.enabled : true;
      field("dismissible").checked = item ? !!item.dismissible : field("kind").value !== "fullscreen";
      field("reprompt").checked = false;
      field("start_at").value = item ? toDatetimeLocal(item.start_at) : "";
      field("end_at").value = item ? toDatetimeLocal(item.end_at) : "";
      if (scheduleDetails) scheduleDetails.open = !!(item && (item.start_at || item.end_at));
      if (deleteBtn) deleteBtn.hidden = !item;
      if (reloadBtn) reloadBtn.hidden = true;
      if (repromptField) repromptField.hidden = !item;
      if (editorTitle) editorTitle.textContent = item ? "編輯公告" : "新增公告";
      syncFieldVisibility();
      syncDirty(false);
      setStatus(status, item ? `目前確認版本 v${item.ack_version || 1}。` : "");
      updatePreview();
    }

    async function requestClose() {
      if (!dialog.open) return true;
      if (busy) {
        setStatus(status, "正在儲存公告，請稍候。", "saving");
        return false;
      }
      if (
        dirty &&
        !(await Admin.confirm({
          title: "放棄公告變更",
          message: "還有未保存的公告變更，確定要放棄嗎？",
          confirmLabel: "確定放棄",
          tone: "warning",
        }))
      ) return false;
      syncDirty(false);
      shutDialog();
      selected = null;
      return true;
    }

    function renderRows(items) {
      if (!items.length) {
        list.replaceChildren();
        if (tableWrap) tableWrap.hidden = true;
        if (empty) empty.hidden = false;
        return;
      }
      if (tableWrap) tableWrap.hidden = false;
      if (empty) empty.hidden = true;
      const rows = items.map((item) => {
        const st = noticeStatus(item);
        const titleNode = el("div", { class: "hk-notices-cell-main" },
          el("strong", { class: "hk-cell-title" }, item.title || "（無標題）"),
          el("p", { class: "hk-notices-cell-excerpt" }, summarize(item) || "（無內文）"),
        );
        const kindMeta = el("div", { class: "hk-notices-kind-cell" },
          el("span", { class: "hk-badge" }, KIND_LABELS[item.kind] || item.kind),
          el("span", { class: "hk-notices-tone hk-notices-tone--" + (item.tone || "info") }, TONE_LABELS[item.tone] || item.tone),
        );
        let scopeText = SCOPE_LABELS[item.scope] || item.scope;
        if (item.scope === "paths" && Array.isArray(item.paths) && item.paths.length) {
          scopeText += ` (${item.paths.slice(0, 2).join(", ")}${item.paths.length > 2 ? "…" : ""})`;
        }
        const statusCell = el("div", { class: "hk-notices-status-cell" }, el("span", { class: st.cls }, st.label));
        if (item.start_at || item.end_at) {
          const range = [item.start_at ? formatDateTime(item.start_at) : "立即", item.end_at ? formatDateTime(item.end_at) : "無期限"].join(" → ");
          statusCell.append(el("span", { class: "hk-notices-schedule-note" }, range));
        }
        const editButton = button("編輯", async () => {
          try {
            const fresh = await notices.query("get", { id: item.id });
            fill(fresh);
            openDialog();
          } catch (error) {
            setStatus(listStatus, errorText(error), "error");
          }
        }, "hk-btn hk-btn--sm");
        return el(
          "tr",
          { dataset: { noticeId: item.id } },
          el("td", {}, titleNode),
          el("td", {}, kindMeta),
          el("td", {}, scopeText),
          el("td", {}, statusCell),
          el("td", {}, String(item.sort_order ?? 0)),
          el("td", { class: "hk-col-actions" }, editButton),
        );
      });
      list.replaceChildren(...rows);
    }

    async function loadList(targetPage = page) {
      const gen = ++listGen;
      setStatus(listStatus, "正在載入公告…", "loading");
      try {
        const result = await notices.query("list", {
          page: targetPage,
          limit: PAGE_SIZE,
          kind: kindFilter,
        });
        if (gen !== listGen) return;
        page = result.page || targetPage;
        total = result.total || 0;
        loaded = true;
        loadedAt = Date.now();
        renderRows(Array.isArray(result.items) ? result.items : []);
        renderPager(pager, {
          page,
          pageSize: result.page_size || PAGE_SIZE,
          total,
          unit: "則",
          info: pageInfo,
          previous,
          next,
        });
        setStatus(listStatus, total ? `共 ${total} 則公告。` : "目前沒有符合條件的公告。");
      } catch (error) {
        if (gen !== listGen) return;
        setStatus(listStatus, errorText(error), "error");
      }
    }

    refresh.addEventListener("click", () => loadList(page));
    createBtn.addEventListener("click", () => {
      fill(null);
      openDialog();
      field("title").focus();
    });
    if (previous) previous.addEventListener("click", () => { if (page > 1) loadList(page - 1); });
    if (next) next.addEventListener("click", () => { if (page * PAGE_SIZE < total) loadList(page + 1); });

    for (const btn of filterButtons) {
      btn.addEventListener("click", () => {
        kindFilter = btn.dataset.noticeKindFilter || "";
        for (const other of filterButtons) {
          other.setAttribute("aria-pressed", other === btn ? "true" : "false");
        }
        loadList(1);
      });
    }

    for (const btn of closers) {
      btn.addEventListener("click", () => requestClose());
    }
    dialog.addEventListener("cancel", (event) => {
      event.preventDefault();
      requestClose();
    });

    field("kind").addEventListener("change", () => {
      if (!selected) {
        const k = field("kind").value;
        field("scope").value = k === "hero" ? "home" : "all";
        field("dismissible").checked = k !== "fullscreen";
      }
      syncFieldVisibility();
      syncDirty(true);
      schedulePreview();
    });
    field("scope").addEventListener("change", () => {
      syncFieldVisibility();
      syncDirty(true);
    });
    form.addEventListener("input", () => {
      pendingKey = "";
      syncDirty(true);
      schedulePreview();
    });
    form.addEventListener("change", () => {
      pendingKey = "";
      syncDirty(true);
      schedulePreview();
    });
    if (previewBtn) previewBtn.addEventListener("click", () => updatePreview());

    if (reloadBtn) {
      reloadBtn.addEventListener("click", async () => {
        if (!selected) return;
        try {
          const fresh = await notices.query("get", { id: selected.id });
          fill(fresh);
          setStatus(status, "已重新載入最新公告版本。");
        } catch (error) {
          setStatus(status, errorText(error), "error");
        }
      });
    }

    if (deleteBtn) {
      deleteBtn.addEventListener("click", async () => {
        if (!selected || busy) return;
        if (
          !(await Admin.confirm({
            title: "刪除公告",
            message: `確定要刪除公告「${selected.title || selected.id}」嗎？`,
            confirmLabel: "確定刪除",
            tone: "danger",
          }))
        ) return;
        busy = true;
        disable(true);
        setStatus(status, "正在刪除公告…", "saving");
        try {
          await notices.command("delete", { id: selected.id, revision: selected.revision }, { key: newKey() });
          syncDirty(false);
          shutDialog();
          selected = null;
          toast("已刪除公告。");
          await loadList(page);
        } catch (error) {
          if (error && error.status === 409 && reloadBtn) reloadBtn.hidden = false;
          setStatus(status, errorText(error), "error");
        } finally {
          busy = false;
          disable(false);
        }
      });
    }

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (busy) return;
      const input = readFormInput();
      if (!input.title && !input.body.trim()) {
        setStatus(status, "請至少填寫標題或內文。", "error");
        return;
      }
      if (input.kind === "fullscreen" && !input.title) {
        setStatus(status, "全熒幕確認通知必須填寫標題。", "error");
        return;
      }
      if ((input.action_label && !input.action_url) || (!input.action_label && input.action_url)) {
        setStatus(status, "按鈕文字與按鈕連結需同時填寫，或同時留空。", "error");
        return;
      }
      if (input.scope === "paths" && (!input.paths || !input.paths.length)) {
        setStatus(status, "指定路徑模式需至少填寫一個以 / 開頭的路徑前綴。", "error");
        return;
      }
      busy = true;
      disable(true);
      setStatus(status, "正在保存公告…", "saving");
      if (!pendingKey) pendingKey = newKey();
      try {
        if (selected) {
          const updated = await notices.command(
            "update",
            { id: selected.id, revision: selected.revision, input, reprompt: !!field("reprompt").checked },
            { key: pendingKey },
          );
          selected = updated;
          toast("已更新公告。");
        } else {
          await notices.command("create", input, { key: pendingKey });
          toast("已新增公告。");
        }
        pendingKey = "";
        syncDirty(false);
        shutDialog();
        selected = null;
        await loadList(1);
      } catch (error) {
        if (error && error.status === 409 && reloadBtn) reloadBtn.hidden = false;
        setStatus(status, errorText(error), "error");
      } finally {
        busy = false;
        disable(false);
      }
    });

    return {
      show() {
        if (!loaded || Date.now() - loadedAt > STALE_MS) loadList(page);
      },
      canLeave() {
        return requestClose();
      },
    };
  }

  let controller = null;
  notices.registerView("notices/list", {
    init({ root }) {
      controller = createView(root);
    },
    show() {
      controller?.show();
    },
    canLeave() {
      return controller ? controller.canLeave() : true;
    },
  });
})();
