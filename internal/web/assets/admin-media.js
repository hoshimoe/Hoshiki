// Hoshiki admin: media library (媒體庫) and sticker packs (網站貼圖, 我的貼圖).
// The markup comes from the admin-view-media and admin-sticker-manager
// templates; this file registers the three views with the runtime in admin.js.
(() => {
  "use strict";

  const Admin = window.HoshikiAdmin;
  if (!Admin) return;
  const { el, button, setStatus, toast, formatDate, formatBytes, mediaThumb, renderPager, emptyState } = Admin;

  const MAX_UPLOAD_BYTES = 10 * 1024 * 1024;
  const INLINE_MIME = ["image/jpeg", "image/png", "image/gif", "image/webp"];
  const FILTER_DEBOUNCE_MS = 300;
  // Coming back to the library after this long reloads the page being shown.
  const STALE_MS = 60000;

  function errorText(error) {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    return (error && error.message) || "目前無法完成操作，請稍後重試。";
  }

  function isRecord(value) {
    return !!value && typeof value === "object" && !Array.isArray(value);
  }

  // Only http(s) addresses are linked or copied; the server sends "/media/…".
  function absoluteURL(value) {
    if (typeof value !== "string" || !value.trim()) return "";
    try {
      const url = new URL(value, location.href);
      return url.protocol === "https:" || url.protocol === "http:" ? url.href : "";
    } catch {
      return "";
    }
  }

  function kindLabel(mime) {
    const type = String(mime || "").split("/")[0];
    if (type === "image") return "圖片";
    if (type === "audio") return "音訊";
    if (type === "video") return "影片";
    return "文件";
  }

  async function copyLink(href) {
    try {
      if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(href);
      toast("已複製連結", "success");
    } catch {
      toast("瀏覽器無法自動複製，請按「開啟」後從網址列複製連結。", "error");
    }
  }

  // ----- Media library ------------------------------------------------------

  function createLibrary(root) {
    const upload = root.querySelector("#admin-media-upload-form");
    const filters = root.querySelector("#admin-media-filters");
    const items = root.querySelector("#admin-media-items");
    const status = root.querySelector("#admin-media-status");
    const refresh = root.querySelector("#admin-media-refresh");
    const previous = root.querySelector("#admin-media-prev");
    const more = root.querySelector("#admin-media-more");
    const pageInfo = root.querySelector("#admin-media-page");
    const pager = more ? more.closest(".hk-pager") : null;
    const empty = root.querySelector("[data-media-empty]");
    const groupBar = root.querySelector("[data-media-groups]");
    const groupTabs = root.querySelector("[data-media-group-tabs]");
    const groupAdd = root.querySelector("[data-media-group-add]");
    const groupRename = root.querySelector("[data-media-group-rename]");
    const groupDelete = root.querySelector("[data-media-group-delete]");
    if (!upload || !filters || !items || !status || !refresh || !previous || !more) return null;
    const query = filters.elements.namedItem("q");
    const kind = filters.elements.namedItem("kind");
    const limit = filters.elements.namedItem("limit");
    const input = upload.elements.namedItem("file");
    const progress = upload.querySelector("[data-dropzone-file]");
    const choose = upload.querySelector("[data-dropzone-choose]");
    if (!query || !kind || !limit || !input) return null;

    let page = 1;
    let total = 0;
    let pageSize = Number(limit.value) || 24;
    let list = [];
    let groups = [];
    let ungroupedCount = 0;
    let groupsSupported = false;
    let selectedGroup = "";
    let loading = null;
    let generation = 0;
    let loaded = false;
    let loadedAt = 0;
    // The filters of the last request. Pagination and refresh reuse them, so text
    // typed but not yet applied never changes which results a page belongs to.
    let applied = { q: "", kind: "", limit: limit.value, group: "" };
    let appliedKey = "";
    let renderedEditor = false;
    let uploading = false;
    let dragDepth = 0;
    let timer = 0;

    const editorActive = () => {
      try {
        return !!(Admin.editor && Admin.editor.active && Admin.editor.active());
      } catch {
        return false;
      }
    };
    const snapshot = () => ({ q: query.value.trim(), kind: kind.value, limit: limit.value, group: selectedGroup });
    const filterKey = () => Object.values(snapshot()).join("\u0000");

    function renderGroupBar() {
      if (!groupBar || !groupTabs) return;
      if (!groupsSupported) {
        groupBar.hidden = true;
        return;
      }
      groupBar.hidden = false;
      const chips = [
        { id: "", label: "全部" },
        { id: "ungrouped", label: `未分組 (${ungroupedCount})` },
        ...groups.map((g) => ({ id: g.id, label: `${g.name} (${g.count || 0})` })),
      ];
      groupTabs.replaceChildren(
        ...chips.map((chip) => {
          const btn = el("button", { type: "button", class: "hk-tab", "aria-pressed": chip.id === selectedGroup ? "true" : "false", dataset: { mediaGroupId: chip.id } }, chip.label);
          btn.addEventListener("click", () => {
            if (selectedGroup === chip.id) return;
            selectedGroup = chip.id;
            renderGroupBar();
            applyFilters(true);
          });
          return btn;
        }),
      );
      const customActive = selectedGroup !== "" && selectedGroup !== "ungrouped" && groups.some((g) => g.id === selectedGroup);
      if (groupRename) groupRename.hidden = !customActive;
      if (groupDelete) groupDelete.hidden = !customActive;
    }

    groupAdd?.addEventListener("click", async () => {
      const entered = await Admin.prompt({ title: "新增媒體分組", message: "請輸入分組名稱", placeholder: "例如：封面圖、教學截圖", confirmLabel: "建立分組" });
      const trimmed = (entered || "").trim();
      if (!trimmed) return;
      try {
        const res = await mutate("/api/v1/admin/media-groups", { method: "POST", body: { name: trimmed } });
        if (res?.group?.id) selectedGroup = res.group.id;
        toast(`已建立媒體分組「${trimmed}」。`, "success");
        applyFilters(true);
      } catch (error) {
        toast(errorText(error), "error");
      }
    });

    groupRename?.addEventListener("click", async () => {
      const current = groups.find((g) => g.id === selectedGroup);
      if (!current) return;
      const entered = await Admin.prompt({ title: "重新命名媒體分組", message: "新的分組名稱", confirmLabel: "儲存名稱" }, current.name);
      const trimmed = (entered || "").trim();
      if (!trimmed || trimmed === current.name) return;
      try {
        await mutate("/api/v1/admin/media-groups/" + encodeURIComponent(current.id), { method: "PUT", body: { name: trimmed } });
        toast(`已將分組改名為「${trimmed}」。`, "success");
        await load(page);
      } catch (error) {
        toast(errorText(error), "error");
      }
    });

    groupDelete?.addEventListener("click", async () => {
      const current = groups.find((g) => g.id === selectedGroup);
      if (!current) return;
      const ok = await Admin.confirm({
        title: "刪除媒體分組",
        message: `確定刪除分組「${current.name}」？此操作不會刪除任何媒體檔案，原本的分組項目會移回「未分組」。`,
        confirmLabel: "刪除分組",
        tone: "danger",
      });
      if (!ok) return;
      try {
        await mutate("/api/v1/admin/media-groups/" + encodeURIComponent(current.id), { method: "DELETE" });
        selectedGroup = "";
        toast(`已刪除分組「${current.name}」。`, "success");
        applyFilters(true);
      } catch (error) {
        toast(errorText(error), "error");
      }
    });

    function openEditor(handler, media) {
      const editor = Admin.editor;
      if (!editor) return;
      try {
        if (editor[handler](media) !== false) Admin.navigate(editor.route());
      } catch (error) {
        toast(errorText(error), "error");
      }
    }

    function tile(media) {
      const href = absoluteURL(media.url);
      const inline = !media.mime || INLINE_MIME.includes(media.mime);
      const meta = [kindLabel(media.mime), formatBytes(media.size), formatDate(media.created_at)].filter(Boolean).join(" · ");
      const actions = el("div", { class: "hk-media-tile__actions" });
      if (href) {
        actions.append(
          el("a", { class: "hk-btn hk-btn--sm", href, target: "_blank", rel: "noopener noreferrer" }, "開啟"),
          button("複製連結", () => copyLink(href), { size: "sm" }),
        );
      }
      if (editorActive()) {
        actions.append(button(inline ? "插入目前文章" : "插入目前文章的下載連結", () => openEditor("insertMedia", media), { size: "sm" }));
        if (inline) actions.append(button("設為封面", () => openEditor("chooseCover", media), { size: "sm" }));
      }
      if (groupsSupported && groups.length > 0) {
        const select = el("select", { class: "hk-select hk-media-tile__group", "aria-label": `調整「${media.name}」的分組` },
          el("option", { value: "" }, "未分組"),
          ...groups.map((g) => el("option", { value: g.id }, g.name)),
        );
        select.value = media.group_id || "";
        select.addEventListener("change", async () => {
          const nextGroup = select.value;
          select.disabled = true;
          try {
            await mutate("/api/v1/admin/media/group", { method: "PUT", body: { media_ids: [media.id], group_id: nextGroup } });
            toast("已更新媒體分組。", "success");
            await load(page);
          } catch (error) {
            select.value = media.group_id || "";
            toast(errorText(error), "error");
          } finally {
            select.disabled = false;
          }
        });
        actions.append(select);
      }
      if (!Admin.can || Admin.can("media.manage")) {
        const remove = button("刪除", async () => {
          const ok = await Admin.confirm({
            title: "永久刪除檔案",
            message: `確定永久刪除「${media.name}」？刪除後無法復原；若仍被文章、貼圖、預設封面或模組使用，系統會拒絕刪除。文章的舊版本不算使用中，還原後會缺少這個檔案。`,
            confirmLabel: "永久刪除",
            tone: "danger",
          });
          if (!ok) return;
          remove.disabled = true;
          try {
            await mutate("/api/v1/admin/media/" + encodeURIComponent(media.id), {
              method: "DELETE",
              key: crypto.randomUUID(),
            });
            toast(`已刪除「${media.name}」。`, "success");
            await applyFilters(true);
          } catch (error) {
            toast(errorText(error), "error");
            remove.disabled = false;
          }
        }, { variant: "danger", size: "sm", ariaLabel: `刪除檔案「${media.name}」` });
        actions.append(remove);
      }
      return el("article", { class: "hk-media-tile", dataset: { mediaId: media.id } },
        el("div", { class: "hk-media-tile__thumb" }, mediaThumb(media)),
        el("p", { class: "hk-media-tile__name", title: media.name }, media.name),
        el("p", { class: "hk-media-tile__meta" }, meta),
        actions);
    }

    function showEmpty() {
      if (!empty) return;
      let holder = empty.querySelector(".hk-empty__actions");
      if (!holder) {
        holder = el("div", { class: "hk-empty__actions" });
        empty.append(holder);
      }
      if (applied.q || applied.kind || applied.group) {
        emptyState(empty, "沒有符合條件的媒體。", [button("清除篩選", () => {
          query.value = "";
          kind.value = "";
          selectedGroup = "";
          renderGroupBar();
          applyFilters(true);
          query.focus();
        }, { size: "sm" })]);
      } else {
        emptyState(empty, "媒體庫目前沒有檔案。", []);
      }
    }

    function renderItems() {
      items.replaceChildren(...list.map(tile));
      renderedEditor = editorActive();
      items.hidden = list.length === 0;
      if (empty) {
        if (list.length) empty.hidden = true;
        else showEmpty();
      }
    }

    function renderPage() {
      renderPager(pager, {
        page,
        pageSize,
        total,
        unit: "個",
        info: pageInfo,
        prev: previous,
        next: more,
        onPage: (target) => { load(target, { supersede: false }); },
      });
    }

    // A new filter or refresh supersedes the query in flight; pagination waits
    // for it. Resolves true unless the request itself failed.
    function load(target = 1, { supersede = true } = {}) {
      if (loading && !supersede) return loading;
      const request = ++generation;
      const run = (async () => {
        refresh.disabled = previous.disabled = more.disabled = true;
        setStatus(status, "正在載入媒體…", "loading");
        try {
          const params = new URLSearchParams({ page: String(target) });
          if (applied.q) params.set("q", applied.q);
          if (applied.kind) params.set("kind", applied.kind);
          if (applied.group) params.set("group_id", applied.group);
          params.set("limit", applied.limit);
          const result = await api("/api/v1/admin/media?" + params);
          if (request !== generation) return true;
          if (!isRecord(result) || !Array.isArray(result.items)) throw new Error("媒體庫暫時無法讀取。");
          if (result.groups_supported) {
            groupsSupported = true;
            groups = Array.isArray(result.groups) ? result.groups : [];
            ungroupedCount = Number.isInteger(result.ungrouped) ? result.ungrouped : 0;
            if (selectedGroup && selectedGroup !== "ungrouped" && !groups.some((g) => g.id === selectedGroup)) {
              selectedGroup = "";
              applied.group = "";
            }
            renderGroupBar();
          }
          const count = Number.isInteger(result.total) && result.total >= 0 ? result.total : result.items.length;
          const size = Number.isInteger(result.limit) && result.limit > 0 ? result.limit : Number(applied.limit) || 24;
          const pages = Math.max(1, Math.ceil(count / size));
          // The requested page no longer exists (the library shrank): show the last one.
          if (!result.items.length && count > 0 && target > pages) return await load(pages);
          list = result.items;
          total = count;
          pageSize = size;
          page = Number.isInteger(result.page) && result.page > 0 ? result.page : target;
          loaded = true;
          loadedAt = Date.now();
          renderItems();
          setStatus(status, "");
          return true;
        } catch (error) {
          if (request === generation) {
            appliedKey = "";
            setStatus(status, errorText(error), "error");
          }
          return false;
        } finally {
          if (request === generation) {
            loading = null;
            refresh.disabled = false;
            renderPage();
          }
        }
      })();
      loading = run;
      return run;
    }

    // force reloads page 1 even when the filters did not change.
    function applyFilters(force = false) {
      clearTimeout(timer);
      const key = filterKey();
      if (!force && key === appliedKey) return;
      appliedKey = key;
      applied = snapshot();
      load(1);
    }

    filters.addEventListener("submit", (event) => {
      event.preventDefault();
      applyFilters(true);
    });
    filters.addEventListener("change", () => applyFilters(false));
    query.addEventListener("input", () => {
      clearTimeout(timer);
      timer = setTimeout(() => applyFilters(false), FILTER_DEBOUNCE_MS);
    });
    refresh.addEventListener("click", () => {
      // Typed-but-unapplied filters count as a new search; otherwise stay on this page.
      if (filterKey() !== appliedKey) applyFilters(true);
      else load(page);
    });

    // ----- Upload -----
    // Choosing or dropping files uploads them at once. The API takes one file per
    // request, so they go one after another; a file that is too large or that the
    // server refuses is reported by name and does not stop the rest. One summary
    // (status line and toast) follows the batch, then page 1 is read once.

    const hasFiles = (event) => !!event.dataTransfer && [...(event.dataTransfer.types || [])].includes("Files");
    const MAX_NAMED_FAILURES = 3;

    function setUploading(on) {
      uploading = on;
      input.disabled = on;
      if (choose) choose.disabled = on;
      if (on) upload.setAttribute("aria-busy", "true");
      else upload.removeAttribute("aria-busy");
      // Closing the tab now would drop the files still waiting, so it asks first.
      Admin.setDirty(upload, on);
    }

    // The progress line is also repeated beside the button: the status line sits
    // below the whole library, out of sight on a long page.
    function showProgress(message) {
      setStatus(status, message, message ? "saving" : "");
      if (progress) progress.textContent = message;
    }

    function failureReason(error) {
      if (error && error.status === 413) return "檔案超過 10 MB";
      if (error && error.status === 422) return "檔案格式不支援或內容無效";
      return errorText(error);
    }

    // 「已上傳 4 個檔案，1 個失敗：bad.png（檔案超過 10 MB）。」 Failures are named,
    // the first few only when there are many; the toast leaves the reasons out.
    function batchSummary({ added, failed, unsent }, withReasons) {
      const named = failed.slice(0, MAX_NAMED_FAILURES).map((item) => (withReasons ? item.name + "（" + item.reason + "）" : item.name));
      const names = named.join("、") + (failed.length > named.length ? "，另有 " + (failed.length - named.length) + " 個" : "");
      let text = added ? "已上傳 " + added + " 個檔案" : "沒有檔案上傳成功";
      if (failed.length) text += "，" + failed.length + " 個失敗：" + names;
      text += "。";
      if (unsent) text += "另有 " + unsent + " 個檔案尚未上傳，請重新登入後再試。";
      return text;
    }

    async function uploadFiles(files) {
      if (uploading || !files.length) return;
      setUploading(true);
      const result = { added: 0, failed: [], unsent: 0 };
      try {
        for (let index = 0; index < files.length; index++) {
          const file = files[index];
          if (file.size > MAX_UPLOAD_BYTES) {
            result.failed.push({ name: file.name, reason: "超過 10 MB，已略過" });
            continue;
          }
          showProgress("正在上傳 " + (index + 1) + "/" + files.length + "：" + file.name);
          try {
            const body = new FormData();
            body.append("file", file);
            if (selectedGroup && selectedGroup !== "ungrouped") body.append("group_id", selectedGroup);
            await mutate("/api/v1/admin/media", { method: "POST", body });
            result.added++;
          } catch (error) {
            result.failed.push({ name: file.name, reason: failureReason(error) });
            // Every file after an ended session would fail the same way.
            if (error && error.status === 401) {
              result.unsent = files.length - index - 1;
              break;
            }
          }
        }
        showProgress("");
        const reloaded = result.added ? await load(1) : true;
        const problem = result.failed.length > 0 || result.unsent > 0;
        if (reloaded) setStatus(status, batchSummary(result, true), problem ? "error" : "saved");
        toast(batchSummary(result, false), problem ? "error" : "success");
      } finally {
        setUploading(false);
      }
    }

    input.addEventListener("change", () => {
      // Copy the list first: clearing the field empties it, and clearing lets the
      // same file be chosen again.
      const files = [...(input.files || [])];
      input.value = "";
      uploadFiles(files);
    });
    choose?.addEventListener("click", () => {
      if (!uploading) input.click();
    });
    upload.addEventListener("dragenter", (event) => {
      if (!hasFiles(event)) return;
      event.preventDefault();
      dragDepth++;
      if (!uploading) upload.dataset.dragover = "true";
    });
    upload.addEventListener("dragover", (event) => {
      if (!hasFiles(event)) return;
      event.preventDefault();
      event.dataTransfer.dropEffect = uploading ? "none" : "copy";
      if (!uploading) upload.dataset.dragover = "true";
    });
    upload.addEventListener("dragleave", () => {
      dragDepth = Math.max(0, dragDepth - 1);
      if (!dragDepth) delete upload.dataset.dragover;
    });
    upload.addEventListener("drop", (event) => {
      if (!hasFiles(event)) return;
      // Always cancelled: an unhandled drop would make the browser open the file.
      event.preventDefault();
      dragDepth = 0;
      delete upload.dataset.dragover;
      const files = [...(event.dataTransfer.files || [])];
      if (!files.length) return;
      if (uploading) {
        toast("正在上傳檔案，請等這一批完成後再加入。", "info");
        return;
      }
      uploadFiles(files);
    });
    // There is no submit button any more; keep stray submits from navigating.
    upload.addEventListener("submit", (event) => event.preventDefault());

    return {
      show() {
        if (!loaded) {
          if (!loading) applyFilters(true);
          return;
        }
        // The editor may have been opened or closed since the tiles were drawn.
        if (renderedEditor !== editorActive()) renderItems();
        if (!loading && Date.now() - loadedAt > STALE_MS) load(page, { supersede: false });
      },
    };
  }

  // ----- Sticker packs ------------------------------------------------------

  function createStickers(root) {
    const scope = root.dataset.stickerManager || "site";
    const packBar = root.querySelector("[data-emote-packs]");
    const packTabs = root.querySelector("[data-emote-pack-tabs]");
    const packAdd = root.querySelector("[data-emote-pack-add]");
    const packDelete = root.querySelector("[data-emote-pack-delete]");
    const nameForm = root.querySelector("[data-emote-name]");
    const upload = root.querySelector("[data-emote-upload]");
    const grid = root.querySelector("[data-emote-items]");
    const more = root.querySelector("[data-emote-more]");
    const status = root.querySelector("[data-emote-status]");
    const totalNode = root.querySelector("[data-emote-total]");
    if (!nameForm || !upload || !grid || !more || !status) return null;
    const name = nameForm.elements.namedItem("name");
    const label = upload.elements.namedItem("label");
    const file = upload.elements.namedItem("file");
    if (!name || !label || !file) return null;
    const defaultLabel = scope === "site" ? "本站貼圖" : "我的貼圖";

    let page = 0;
    let total = 0;
    let hasMore = false;
    let busy = false;
    let started = false;
    let named = false;
    let multiPack = false;
    let packs = [];
    let currentPackID = "default";
    const retry = button("重新載入", () => { firstLoad(); }, { size: "sm" });
    retry.hidden = true;
    retry.dataset.emoteRetry = "";
    status.after(retry);

    function packEndpoint(extra = {}) {
      const params = new URLSearchParams({ scope, ...extra });
      if (currentPackID && currentPackID !== "default") params.set("pack_id", currentPackID);
      return "/api/v1/emotes/pack?" + params;
    }

    function setControls(disabled) {
      const selector = "[data-emote-name] button, [data-emote-upload] button, [data-emote-more], .hk-sticker button, .hk-sticker select, [data-emote-retry], [data-emote-packs] button";
      for (const node of root.querySelectorAll(selector)) node.disabled = disabled;
    }

    function renderPackBar() {
      if (!packBar || !packTabs) return;
      if (!multiPack) {
        packBar.hidden = true;
        if (packDelete) packDelete.hidden = true;
        return;
      }
      packBar.hidden = false;
      packTabs.replaceChildren(
        ...packs.map((pack) => {
          const display = pack.name || defaultLabel;
          const btn = el("button", {
            type: "button",
            class: "hk-tab",
            "aria-pressed": pack.id === currentPackID ? "true" : "false",
            dataset: { emotePackId: pack.id },
          }, `${display} (${pack.count || 0})`);
          btn.addEventListener("click", () => {
            if (busy || currentPackID === pack.id) return;
            currentPackID = pack.id;
            named = false;
            renderPackBar();
            action(reload);
          });
          return btn;
        }),
      );
      if (packDelete) packDelete.hidden = currentPackID === "default";
    }

    packAdd?.addEventListener("click", async () => {
      if (busy) return;
      const entered = await Admin.prompt({ title: "新增貼圖組", message: "請輸入新貼圖組名稱", placeholder: "例如：星穹表情包、日常互動", confirmLabel: "建立貼圖組" });
      const trimmed = (entered || "").trim();
      if (!trimmed) return;
      action(async () => {
        const created = await mutate("/api/v1/emotes/packs?scope=" + encodeURIComponent(scope), { method: "POST", body: { name: trimmed } });
        if (created?.pack?.id) {
          currentPackID = created.pack.id;
          named = false;
        }
        return reload();
      }, `已建立貼圖組「${trimmed}」。`);
    });

    packDelete?.addEventListener("click", async () => {
      if (busy || currentPackID === "default") return;
      const current = packs.find((p) => p.id === currentPackID);
      const ok = await Admin.confirm({
        title: "刪除貼圖組",
        message: `確定刪除貼圖組「${current?.name || currentPackID}」？組內的貼圖不會消失，會移回「${defaultLabel}」。`,
        confirmLabel: "刪除貼圖組",
        tone: "danger",
      });
      if (!ok) return;
      action(async () => {
        await mutate("/api/v1/emotes/packs/" + encodeURIComponent(currentPackID) + "?scope=" + encodeURIComponent(scope), { method: "DELETE" });
        currentPackID = "default";
        named = false;
        return reload();
      }, "已刪除貼圖組，原貼圖已移回預設分組。");
    });

    async function useSticker(item) {
      const token = ":emote_" + item.id + ":";
      if (Admin.editor?.active?.() && typeof Admin.editor.insertEmote === "function") {
        if (Admin.editor.insertEmote(item) !== false) {
          toast(`已插入貼圖「${item.label || "貼圖"}」到目前文章。`, "success");
          Admin.navigate(Admin.editor.route());
          return;
        }
      }
      try {
        if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") throw new Error("clipboard unavailable");
        await navigator.clipboard.writeText(token);
        toast(`已複製貼圖「${item.label || "貼圖"}」，可直接貼上使用。`, "success");
      } catch {
        toast(`貼圖代碼：${token}`, "info");
      }
    }

    // One operation at a time. operation may resolve to a note shown when no
    // completion message is given (for example the empty-pack hint).
    async function action(operation, message = "") {
      if (busy) return false;
      busy = true;
      root.setAttribute("aria-busy", "true");
      setControls(true);
      setStatus(status, "處理中…", "loading");
      try {
        const note = await operation();
        const done = message || (typeof note === "string" ? note : "");
        setStatus(status, done, message ? "saved" : done ? "empty" : "");
        if (message) toast(message, "success");
        return true;
      } catch (error) {
        setStatus(status, errorText(error), "error");
        return false;
      } finally {
        busy = false;
        root.removeAttribute("aria-busy");
        setControls(false);
      }
    }

    function sticker(item) {
      if (!isRecord(item)) return null;
      const url = emoteURL(item.url);
      if (!url || typeof item.id !== "string" || !/^[a-f0-9]{32}$/.test(item.id)) return null;
      const title = String(item.label ?? "");
      const hasEditor = !!(Admin.editor?.active?.());
      const pick = el("button", {
        type: "button",
        class: "hk-sticker__pick",
        title: hasEditor ? `點擊插入「${title}」到目前文章` : `點擊複製「${title}」貼圖代碼`,
        "aria-label": hasEditor ? `插入貼圖「${title}」` : `複製貼圖「${title}」`,
      },
        el("img", { src: url, alt: "", loading: "lazy", decoding: "async" }),
        el("span", { class: "hk-sticker__label", title }, title),
      );
      pick.addEventListener("click", () => useSticker(item));
      const controls = el("div", { class: "hk-sticker__controls" });
      if (multiPack && packs.length > 1 && item.can_delete) {
        const move = el("select", { class: "hk-select hk-sticker__move", "aria-label": `移動貼圖「${title}」到其他分組` },
          ...packs.map((pack) => el("option", { value: pack.id }, pack.name || defaultLabel)),
        );
        move.value = currentPackID;
        move.addEventListener("change", () => {
          const targetPack = move.value;
          if (targetPack === currentPackID) return;
          action(async () => {
            await mutate("/api/v1/emotes/items/" + item.id + "/pack", { method: "PUT", body: { scope, pack_id: targetPack } });
            await reload();
          }, "已移動貼圖到所選分組。");
        });
        controls.append(move);
      }
      if (item.can_delete) {
        const remove = button("刪除", async () => {
          if (
            busy ||
            !(await Admin.confirm({
              title: "刪除貼圖",
              message: emoteDeleteMessage,
              confirmLabel: "確定刪除",
              tone: "danger",
            }))
          ) return;
          action(async () => {
            await mutate("/api/v1/emotes/" + item.id, { method: "DELETE" });
            await reload();
          }, "已刪除貼圖。").then((done) => {
            // The grid was redrawn: keep keyboard focus inside it.
            if (done) (grid.querySelector(".hk-sticker button") || file).focus();
          });
        }, { variant: "danger", size: "sm", ariaLabel: "刪除貼圖「" + title + "」" });
        remove.disabled = busy;
        controls.append(remove);
      }
      return el("div", { class: "hk-sticker", dataset: { emoteId: item.id } }, pick, controls);
    }

    async function fetchPage(next) {
      const pack = await api(packEndpoint({ page: String(next) }));
      if (!isRecord(pack) || !Array.isArray(pack.items)) throw new Error("貼圖暫時無法讀取。");
      if (next === 1) {
        if (pack.multi_pack && Array.isArray(pack.packs)) {
          multiPack = true;
          packs = pack.packs;
          if (!packs.some((p) => p.id === currentPackID)) currentPackID = "default";
          renderPackBar();
        }
        // The name field keeps what the member is typing across later reloads.
        if (!named) {
          name.value = typeof pack.name === "string" ? pack.name : "";
          named = true;
        }
        grid.replaceChildren();
      }
      page = Number.isInteger(pack.page) && pack.page > 0 ? pack.page : next;
      total = Number.isInteger(pack.total) && pack.total >= 0 ? pack.total : grid.children.length + pack.items.length;
      for (const item of pack.items) {
        const node = sticker(item);
        if (node) grid.append(node);
      }
      const size = Number.isInteger(pack.page_size) && pack.page_size > 0 ? pack.page_size : pack.items.length;
      hasMore = size > 0 && page * size < total;
      more.hidden = !hasMore;
      if (totalNode) totalNode.textContent = total + " 張";
    }

    // Reloads from the first page back to the page that was showing, so rows
    // shifted by a delete or an upload are never skipped.
    async function reload() {
      const upto = Math.max(page, 1);
      await fetchPage(1);
      for (let next = 2; next <= upto && hasMore; next++) await fetchPage(next);
      return total ? "" : "貼圖組目前沒有圖片。";
    }

    async function firstLoad() {
      started = true;
      const ok = await action(reload);
      started = ok;
      retry.hidden = ok;
    }

    more.addEventListener("click", () => { action(() => fetchPage(page + 1)); });
    nameForm.addEventListener("submit", (event) => {
      event.preventDefault();
      const value = name.value.trim();
      if (!value) {
        setStatus(status, "請填寫貼圖組名稱。", "error");
        name.focus();
        return;
      }
      action(async () => {
        const result = await mutate(packEndpoint(), { method: "PUT", body: { name: value, pack_id: currentPackID } });
        name.value = isRecord(result) && typeof result.name === "string" ? result.name : value;
        if (multiPack) {
          const matched = packs.find((p) => p.id === currentPackID);
          if (matched) matched.name = name.value;
          renderPackBar();
        }
      }, "已儲存貼圖組名稱。");
    });
    upload.addEventListener("submit", (event) => {
      event.preventDefault();
      const image = file.files && file.files[0];
      if (!image) {
        setStatus(status, "請先選擇要上傳的圖片。", "error");
        file.focus();
        return;
      }
      action(async () => {
        await uploadEmote(scope, label.value, image, currentPackID);
        upload.reset();
        return reload();
      }, "貼圖已加入公開表情選單。");
    });

    return {
      show() {
        // Members under a posting restriction cannot add stickers.
        upload.hidden = !!(typeof identity !== "undefined" && identity && identity.restriction && identity.restriction.active);
        if (started || busy) return;
        firstLoad();
      },
    };
  }

  // ----- Views ----------------------------------------------------------------

  let library = null;
  Admin.registerView("media/library", {
    init(ctx) {
      library = createLibrary(ctx.root);
      if (!library) throw new Error("媒體庫畫面缺少必要的元件，請重新整理頁面。");
    },
    show() {
      library?.show();
    },
  });

  for (const route of ["media/stickers", "media/my-stickers"]) {
    let controller = null;
    Admin.registerView(route, {
      init(ctx) {
        const manager = ctx.root.querySelector("[data-sticker-manager]");
        controller = manager ? createStickers(manager) : null;
        if (!controller) throw new Error("貼圖畫面缺少必要的元件，請重新整理頁面。");
      },
      show() {
        controller?.show();
      },
    });
  }
})();
