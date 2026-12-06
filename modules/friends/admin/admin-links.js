// Hoshiki admin module: 友情鏈接. Registers the link list with its editor dialog
// (links/list) and the 友人帳 display settings (links/settings). The markup comes
// from the admin-view-links and admin-view-links-settings templates.
(() => {
  "use strict";

  const Admin = window.HoshikiAdmin;
  if (!Admin) return;
  const { el, button, setStatus, toast, confirm: confirmDialog, setDirty, renderPager, emptyState, readingPolicy } = Admin;

  const PAGE_SIZE = 20;
  // Coming back to the list after this long reloads the page being shown.
  const STALE_MS = 60000;
  const TEXT_FIELDS = ["name", "url", "category", "description", "avatar_url", "icon_url", "preview_url", "rss_url", "card_template"];
  const IMAGE_FIELDS = ["avatar_url", "icon_url", "preview_url", "rss_url"];
  // Where the "sign in again in a new tab" link goes; the runtime adopts the
  // renewed session when this tab regains focus.
  const RELOGIN_TAB_HREF = "/login?" + new URLSearchParams({ return: "/admin#/links/list" });

  function errorText(error) {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    return (error && error.message) || "目前無法完成操作，請稍後重試。";
  }

  function isRecord(value) {
    return !!value && typeof value === "object" && !Array.isArray(value);
  }

  // Only http(s) addresses are shown as images or opened in a new tab.
  function webURL(value) {
    if (typeof value !== "string" || !value.trim()) return "";
    try {
      const url = new URL(value.trim());
      return url.protocol === "https:" || url.protocol === "http:" ? url.href : "";
    } catch {
      return "";
    }
  }

  function hostOf(value) {
    const href = webURL(value);
    if (!href) return String(value || "");
    try {
      return new URL(href).host;
    } catch {
      return String(value || "");
    }
  }

  function glyphOf(name) {
    const [glyph] = Array.from(String(name || "").trim());
    return glyph ? glyph.toUpperCase() : "?";
  }

  // ----- Link list and editor dialog ------------------------------------------

  function createLinks(root) {
    const list = root.querySelector("#admin-links-list");
    const empty = root.querySelector("[data-links-empty]");
    const pager = root.querySelector(".hk-pager");
    const pageInfo = root.querySelector("#admin-links-page");
    const previous = root.querySelector("#admin-links-previous");
    const next = root.querySelector("#admin-links-next");
    const listStatus = root.querySelector("#admin-links-status");
    const refresh = root.querySelector("#admin-links-refresh");
    const create = root.querySelector("#admin-link-new");
    const dialog = root.querySelector("#admin-link-dialog");
    const form = root.querySelector("#admin-link-form");
    if (!list || !listStatus || !refresh || !create || !dialog || !form) return null;
    const tableWrap = list.closest(".hk-table-wrap");
    const title = root.querySelector("#admin-link-editor-title");
    const status = root.querySelector("#admin-link-status");
    const saveButton = root.querySelector("#admin-link-save");
    const deleteButton = root.querySelector("#admin-link-delete");
    const reloadButton = root.querySelector("#admin-link-reload");
    const closers = [...root.querySelectorAll("[data-link-dialog-close]")];
    const images = root.querySelector("[data-link-images]");
    const datalist = root.querySelector("#admin-link-categories");
    const field = (name) => form.elements.namedItem(name);
    if (!field("name") || !field("url") || !field("sort_order") || !field("visible")) return null;
    const controls = [...form.querySelectorAll("input, select, textarea, button")];

    let selected = null; // the record being edited; null while creating a new link
    let dirty = false;
    let busy = false;
    let uncertainSave = false; // the last save may or may not have reached the server
    let page = 1;
    let pageSize = PAGE_SIZE;
    let total = 0;
    let loaded = false;
    let loadedAt = 0;
    let listLoading = false;
    let generation = 0; // record loads: a newer open, reload or close supersedes older ones
    let editVersion = 0; // counts edits of the form, to notice typing while a record loads
    let listGeneration = 0;
    const categories = new Set();

    function disable(value) {
      for (const control of controls) control.disabled = value;
    }
    function syncDirty(value) {
      dirty = !!value;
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

    function markCurrent() {
      for (const row of list.querySelectorAll("tr[data-link-id]")) {
        row.toggleAttribute("data-current", dialog.open && !!selected && row.dataset.linkId === selected.id);
      }
    }

    async function canSwitch() {
      if (busy) {
        setStatus(status, "正在處理友鏈，請稍候。", "saving");
        return false;
      }
      if (uncertainSave) {
        setStatus(status, "前次保存結果尚未確認，請先重試保存。", "error");
        return false;
      }
      if (!dirty) return true;
      return confirmDialog({
        title: "放棄未保存變更",
        message: "還有未保存的友鏈變更，仍要切換嗎？",
        confirmLabel: "仍要切換",
        cancelLabel: "繼續編輯",
        tone: "warning",
      });
    }

    function fill(item) {
      selected = item;
      for (const name of TEXT_FIELDS) field(name).value = item?.[name] || "";
      field("sort_order").value = String(item?.sort_order ?? 0);
      field("visible").checked = item ? !!item.visible : true;
      uncertainSave = false;
      syncDirty(false);
      if (deleteButton) deleteButton.hidden = !item;
      if (reloadButton) reloadButton.hidden = !item;
      if (title) title.textContent = item ? "編輯鏈接" : "新增鏈接";
      if (images) images.open = IMAGE_FIELDS.some((name) => field(name).value.trim() !== "");
      setStatus(status, item ? "已載入鏈接。" : "");
      markCurrent();
    }

    function closeDialog() {
      generation++;
      uncertainSave = false;
      syncDirty(false);
      shutDialog();
      selected = null;
      markCurrent();
    }

    // Asks before throwing away unsaved input; false keeps the dialog open.
    async function requestClose() {
      if (!dialog.open) return true;
      if (!(await canSwitch())) return false;
      closeDialog();
      return true;
    }

    function focusRow(id) {
      const row = id ? [...list.querySelectorAll("tr[data-link-id]")].find((node) => node.dataset.linkId === id) : null;
      (row?.querySelector(".hk-cell-title") || create).focus();
    }

    // ----- List -----

    function renderListPager() {
      renderPager(pager, {
        page,
        pageSize,
        total,
        unit: "筆",
        info: pageInfo,
        prev: previous,
        next,
        onPage: (target) => { refreshList(target); },
      });
    }

    function icon(item) {
      const initial = el("span", { class: "hk-link-icon hk-link-icon--initial", "aria-hidden": "true" }, glyphOf(item.name));
      const source = webURL(item.icon_url) || webURL(item.avatar_url);
      if (!source) return initial;
      const image = el("img", { class: "hk-link-icon", src: source, alt: "", width: 32, height: 32, loading: "lazy", decoding: "async", referrerpolicy: "no-referrer" });
      image.addEventListener("error", () => image.replaceWith(initial), { once: true });
      return image;
    }

    function row(item) {
      const href = webURL(item.url);
      const visible = !!item.visible;
      const name = String(item.name ?? "");
      const open = button(name, () => { openRecord(item.id); }, {});
      open.className = "hk-cell-title";
      const actions = el("div", { class: "hk-row-actions" },
        button("編輯", () => { openRecord(item.id); }, { size: "sm", ariaLabel: "編輯鏈接「" + name + "」" }));
      if (href) actions.append(el("a", { class: "hk-btn hk-btn--sm", href, target: "_blank", rel: "noopener noreferrer", "aria-label": "開啟網站：" + name }, "開啟網站"));
      return el("tr", { dataset: { linkId: item.id } },
        el("td", { class: "hk-col-title", dataset: { label: "鏈接" } },
          el("div", { class: "hk-row hk-link-cell" },
            icon(item),
            el("div", { class: "hk-link-cell__text" }, open, el("div", { class: "hk-cell-sub" }, hostOf(item.url))))),
        el("td", { class: "hk-col-meta", dataset: { label: "分類" } }, item.category ? String(item.category) : el("span", { class: "hk-muted" }, "—")),
        el("td", { class: "hk-col-status", dataset: { label: "狀態" } }, el("span", { class: "hk-badge" + (visible ? "" : " hk-badge--muted") }, visible ? "顯示中" : "已隱藏")),
        el("td", { dataset: { label: "排序" } }, String(item.sort_order ?? 0)),
        el("td", { class: "hk-col-actions", dataset: { label: "操作" } }, actions));
    }

    function showEmpty() {
      if (!empty) return;
      let holder = empty.querySelector(".hk-empty__actions");
      if (!holder) {
        holder = el("div", { class: "hk-empty__actions" });
        empty.append(holder);
      }
      emptyState(empty, "目前沒有友情鏈接。", [button("新增鏈接", () => create.click(), { variant: "primary", size: "sm" })]);
    }

    async function loadList(requested) {
      const request = ++listGeneration;
      listLoading = true;
      refresh.disabled = true;
      if (previous) previous.disabled = true;
      if (next) next.disabled = true;
      setStatus(listStatus, "正在載入鏈接…", "loading");
      try {
        const response = await api("/api/v1/admin/links?" + new URLSearchParams({ page: String(requested), limit: String(PAGE_SIZE) }));
        if (request !== listGeneration) return;
        if (!isRecord(response) || !Array.isArray(response.items)) throw new Error("友鏈清單暫時無法讀取。");
        const count = Number.isInteger(response.total) && response.total >= 0 ? response.total : response.items.length;
        const size = Number.isInteger(response.page_size) && response.page_size > 0 ? response.page_size : PAGE_SIZE;
        const pages = Math.max(1, Math.ceil(count / size));
        // The requested page vanished (the last link on it was deleted): show the last one.
        if (!response.items.length && count > 0 && requested > pages) return await loadList(pages);
        page = Number.isInteger(response.page) && response.page > 0 ? response.page : requested;
        pageSize = size;
        total = count;
        loaded = true;
        loadedAt = Date.now();
        list.replaceChildren(...response.items.map(row));
        for (const item of response.items) {
          if (item.category) categories.add(item.category);
        }
        if (datalist) datalist.replaceChildren(...[...categories].sort().map((value) => el("option", { value })));
        if (tableWrap) tableWrap.hidden = response.items.length === 0;
        if (empty) {
          if (response.items.length) empty.hidden = true;
          else showEmpty();
        }
        markCurrent();
        setStatus(listStatus, "");
      } catch (error) {
        // Only the newest request may report a failure.
        if (request !== listGeneration) return;
        throw error;
      } finally {
        if (request === listGeneration) {
          listLoading = false;
          refresh.disabled = false;
          renderListPager();
        }
      }
    }

    async function refreshList(target = page) {
      try {
        await loadList(target);
      } catch (error) {
        setStatus(listStatus, errorText(error), "error");
      }
    }

    // ----- Editor -----

    // The session banner sits behind the modal dialog, so an expired session is
    // handled here: sign in again in another tab, come back and retry.
    function showDialogError(message, error) {
      if (!error || error.status !== 401 || !status) {
        setStatus(status, message, "error");
        return;
      }
      setStatus(status, "登入狀態已過期。", "error");
      status.append(" ", el("a", { href: RELOGIN_TAB_HREF, target: "_blank", rel: "noopener" }, "在新分頁重新登入"), "，回到這裡再重試。");
    }

    function reportError(error) {
      const message = errorText(error);
      if (dialog.open) {
        showDialogError(message, error);
      } else {
        setStatus(listStatus, message, "error");
        toast(message, "error");
      }
    }

    async function openRecord(id) {
      if (!(await canSwitch())) return;
      const current = ++generation;
      const version = editVersion;
      try {
        const record = await api("/api/v1/admin/links/" + encodeURIComponent(id));
        if (current !== generation) return;
        if (!isRecord(record) || typeof record.id !== "string") throw new Error("這筆友鏈暫時無法讀取。");
        if (version !== editVersion && !(await canSwitch())) return;
        fill(record);
        openDialog();
        markCurrent();
        field("name").focus();
      } catch (error) {
        if (current === generation) reportError(error);
      }
    }

    create.addEventListener("click", () => {
      const openFresh = () => {
        generation++;
        fill(null);
        openDialog();
        field("name").focus();
      };
      if (!busy && !uncertainSave && !dirty) {
        openFresh();
        return;
      }
      canSwitch().then((allowed) => {
        if (allowed) openFresh();
      });
    });

    reloadButton?.addEventListener("click", async () => {
      if (!selected || !(await canSwitch())) return;
      const current = ++generation;
      const version = editVersion;
      setStatus(status, "正在重新載入這筆鏈接…", "loading");
      try {
        const record = await api("/api/v1/admin/links/" + encodeURIComponent(selected.id));
        if (current !== generation) return;
        if (!isRecord(record) || typeof record.id !== "string") throw new Error("這筆友鏈暫時無法讀取。");
        if (version !== editVersion && !(await canSwitch())) return;
        fill(record);
        setStatus(status, "已重新載入這筆鏈接。", "saved");
      } catch (error) {
        if (current === generation) showDialogError(errorText(error), error);
      }
    });

    function markEdited() {
      editVersion++;
      syncDirty(true);
      setStatus(status, "尚未保存。", "dirty");
    }
    form.addEventListener("input", markEdited);
    form.addEventListener("change", markEdited);

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (busy) return;
      // A browser cannot point at an invalid field inside a collapsed section.
      if (images && !images.open && [...images.querySelectorAll("input")].some((node) => !node.checkValidity())) images.open = true;
      if (!form.reportValidity()) return;
      const payload = Object.fromEntries(TEXT_FIELDS.map((name) => [name, field(name).value.trim()]));
      payload.sort_order = Number(field("sort_order").value);
      payload.visible = field("visible").checked;
      if (!Number.isSafeInteger(payload.sort_order)) {
        setStatus(status, "排序權重請填入整數。", "error");
        field("sort_order").focus();
        return;
      }
      if (selected) payload.revision = selected.revision;
      const target = selected?.id;
      busy = true;
      disable(true);
      setStatus(status, "正在保存鏈接…", "saving");
      try {
        const record = await mutate("/api/v1/admin/links" + (target ? "/" + encodeURIComponent(target) : ""), { method: target ? "PUT" : "POST", body: payload });
        const savedId = isRecord(record) && typeof record.id === "string" ? record.id : target;
        closeDialog();
        busy = false;
        disable(false);
        toast("友鏈已保存。", "success");
        await refreshList(page);
        focusRow(savedId);
      } catch (error) {
        // A server or network failure leaves the outcome unknown: only a retry of
        // the very same content (same idempotency key) is safe.
        uncertainSave = !(error.status >= 400 && error.status < 500);
        if (uncertainSave) setStatus(status, "無法確認保存結果。請重試保存，會沿用同一筆內容。", "error");
        else if (error.status === 409) setStatus(status, "這筆友鏈已有其他變更，目前輸入已保留。請重新載入後比較。", "error");
        else showDialogError(errorText(error), error);
      } finally {
        busy = false;
        disable(false);
        if (uncertainSave) {
          for (const control of controls) control.disabled = control !== saveButton;
        }
      }
    });

    deleteButton?.addEventListener("click", async () => {
      if (!selected || busy) return;
      const ok = await confirmDialog({
        title: "刪除友情鏈接",
        message: "確定刪除友鏈「" + selected.name + "」？",
        confirmLabel: "刪除",
        cancelLabel: "取消",
        tone: "danger",
      });
      if (!ok || !selected || busy) return;
      const record = selected;
      busy = true;
      disable(true);
      setStatus(status, "正在刪除鏈接…", "saving");
      try {
        await mutate("/api/v1/admin/links/" + encodeURIComponent(record.id), { method: "DELETE", body: { revision: record.revision } });
        closeDialog();
        busy = false;
        disable(false);
        toast("友鏈已刪除。", "success");
        await refreshList(page);
        focusRow("");
      } catch (error) {
        if (error.status === 409) setStatus(status, "這筆友鏈已有其他變更，請重新載入後再刪除。", "error");
        else showDialogError(errorText(error), error);
      } finally {
        busy = false;
        disable(false);
      }
    });

    for (const node of closers) node.addEventListener("click", () => { requestClose(); });
    // Esc: keep the dialog open until unsaved input is confirmed away.
    dialog.addEventListener("cancel", (event) => {
      event.preventDefault();
      requestClose();
    });

    refresh.addEventListener("click", () => { refreshList(page); });

    fill(null);

    return {
      show() {
        if (!loaded) {
          if (!listLoading) refreshList(1);
          return;
        }
        if (!listLoading && Date.now() - loadedAt > STALE_MS) refreshList(page);
      },
      hide() {
        if (dialog.open) closeDialog();
      },
      async canLeave() {
        if (!dialog.open) return true;
        if (busy) {
          toast("正在處理友鏈，請稍候。", "info");
          return false;
        }
        if (uncertainSave) {
          toast("前次保存結果尚未確認，請先重試保存。", "error");
          return false;
        }
        if (!dirty) return true;
        return confirmDialog({
          title: "尚未保存的變更",
          message: "還有未保存的友鏈變更，仍要離開嗎？",
          confirmLabel: "仍要離開",
          cancelLabel: "留下編輯",
          tone: "warning",
        });
      },
    };
  }

  // ----- 友人帳 display settings ------------------------------------------------

  function settingsController(root) {
    const form = root.querySelector("#admin-links-display");
    if (!form) return null;
    return Admin.settingsForm(form, {
      fields: [
        { name: "links_page_size", type: "int", min: 1, max: 100, label: "每頁數量" },
        { name: "links_sort", type: "select" },
        { name: "links_direction", type: "select" },
        { name: "allowed_links_sorts", type: "list" },
        { name: "allow_links_direction_override", type: "bool" },
        { name: "allow_links_category_filter", type: "bool" },
      ],
      source: readingPolicy,
      savedMessage: "友人帳設定已保存。",
      dirtyBadge: root.querySelector("#links-display-dirty"),
      validate(patch) {
        if (!patch.allowed_links_sorts.length) return "訪客可選排序至少要勾選一項。";
        if (!patch.allowed_links_sorts.includes(patch.links_sort)) return "預設排序必須是訪客可選排序的其中一項。";
        return "";
      },
    });
  }

  // ----- Views ------------------------------------------------------------------

  let links = null;
  Admin.registerView("links/list", {
    init(ctx) {
      links = createLinks(ctx.root);
      if (!links) throw new Error("友鏈畫面缺少必要的元件，請重新整理頁面。");
    },
    show() {
      links?.show();
    },
    hide() {
      links?.hide();
    },
    canLeave() {
      return links ? links.canLeave() : true;
    },
  });

  let settings = null;
  Admin.registerView("links/settings", {
    init(ctx) {
      settings = settingsController(ctx.root);
    },
    async show() {
      await settings?.ensureLoaded();
    },
  });
})();
