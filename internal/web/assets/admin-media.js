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
    let loading = null;
    let generation = 0;
    let loaded = false;
    let loadedAt = 0;
    // The filters of the last request. Pagination and refresh reuse them, so text
    // typed but not yet applied never changes which results a page belongs to.
    let applied = { q: "", kind: "", limit: limit.value };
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
    const snapshot = () => ({ q: query.value.trim(), kind: kind.value, limit: limit.value });
    const filterKey = () => Object.values(snapshot()).join("\u0000");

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
      if (applied.q || applied.kind) {
        emptyState(empty, "沒有符合條件的媒體。", [button("清除篩選", () => {
          query.value = "";
          kind.value = "";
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
          params.set("limit", applied.limit);
          const result = await api("/api/v1/admin/media?" + params);
          if (request !== generation) return true;
          if (!isRecord(result) || !Array.isArray(result.items)) throw new Error("媒體庫暫時無法讀取。");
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
    const endpoint = "/api/v1/emotes/pack?scope=" + encodeURIComponent(scope);

    let page = 0;
    let total = 0;
    let hasMore = false;
    let busy = false;
    let started = false;
    let named = false;
    const retry = button("重新載入", () => { firstLoad(); }, { size: "sm" });
    retry.hidden = true;
    retry.dataset.emoteRetry = "";
    status.after(retry);

    function setControls(disabled) {
      const selector = "[data-emote-name] button, [data-emote-upload] button, [data-emote-more], .hk-sticker button, [data-emote-retry]";
      for (const node of root.querySelectorAll(selector)) node.disabled = disabled;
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
      const tile = el("div", { class: "hk-sticker", dataset: { emoteId: item.id } },
        el("img", { src: url, alt: "", loading: "lazy", decoding: "async" }),
        el("span", { class: "hk-sticker__label", title }, title));
      if (item.can_delete) {
        const remove = button("刪除", () => {
          if (busy || !confirm(emoteDeleteMessage)) return;
          action(async () => {
            await mutate("/api/v1/emotes/" + item.id, { method: "DELETE" });
            await reload();
          }, "已刪除貼圖。").then((done) => {
            // The grid was redrawn: keep keyboard focus inside it.
            if (done) (grid.querySelector(".hk-sticker button") || file).focus();
          });
        }, { variant: "danger", size: "sm", ariaLabel: "刪除貼圖「" + title + "」" });
        remove.disabled = busy;
        tile.append(remove);
      }
      return tile;
    }

    async function fetchPage(next) {
      const pack = await api(endpoint + "&page=" + next);
      if (!isRecord(pack) || !Array.isArray(pack.items)) throw new Error("貼圖暫時無法讀取。");
      if (next === 1) {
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
        const result = await mutate(endpoint, { method: "PUT", body: { name: value } });
        name.value = isRecord(result) && typeof result.name === "string" ? result.name : value;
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
        await uploadEmote(scope, label.value, image);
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
