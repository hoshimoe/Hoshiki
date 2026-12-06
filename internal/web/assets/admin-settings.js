// Hoshiki admin: settings and tools (sections "settings/appearance", "settings/home",
// "settings/reading" and "settings/tools"). Every card loads from `show` through an
// idempotent ensureLoaded, keeps its own dirty state and offers a retry when the
// first load fails. Reading-policy cards share HoshikiAdmin.readingPolicy and only
// send the fields they own.
(() => {
  "use strict";

  const admin = window.HoshikiAdmin;
  const { el, button, setStatus, toast, setDirty, readingPolicy } = admin;

  // The session banner already explains an expired login, so panels stay short.
  function errorText(error, fallback = "目前無法完成操作，請稍後重試。") {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    return (error && error.message) || fallback;
  }

  function fillSelect(select, options, value) {
    select.replaceChildren(...options.map(([key, label]) => el("option", { value: key }, label)));
    select.value = value;
    if (select.selectedIndex < 0) select.value = "";
  }

  // ----- Appearance: theme --------------------------------------------------------

  function themeController(root) {
    const select = root.querySelector("#theme-select");
    const status = root.querySelector("#theme-status");
    const retry = root.querySelector("#theme-retry");
    if (!select) return null;
    const state = { loaded: false, loading: null, applied: "" };

    async function load() {
      if (state.loading) return state.loading;
      state.loading = (async () => {
        select.disabled = true;
        if (retry) retry.disabled = true;
        setStatus(status, "正在載入主題…", "loading");
        try {
          const result = await api("/api/v1/admin/themes");
          const items = (result && Array.isArray(result.items)) ? result.items : [];
          fillSelect(select, items.map((theme) => [theme.id, theme.name + (theme.version ? " · " + theme.version : "")]), result.selected);
          state.applied = result.selected;
          select.disabled = false;
          state.loaded = true;
          if (retry) {
            retry.hidden = true;
            retry.disabled = false;
          }
          setStatus(status, "");
          return true;
        } catch (error) {
          state.loaded = false;
          select.disabled = true;
          if (retry) {
            retry.hidden = false;
            retry.disabled = false;
          }
          setStatus(status, "無法載入主題。" + errorText(error), "error");
          return false;
        } finally {
          state.loading = null;
        }
      })();
      return state.loading;
    }

    select.addEventListener("change", async () => {
      if (!state.loaded) return;
      select.disabled = true;
      setStatus(status, "正在套用主題…", "saving");
      try {
        const selected = await mutate("/api/v1/admin/theme", { method: "PUT", body: { id: select.value } });
        state.applied = select.value = selected.id;
        setStatus(status, "已套用。重新整理站前頁面即可查看。", "saved");
        toast("已套用。重新整理站前頁面即可查看。", "success");
      } catch (error) {
        select.value = state.applied;
        setStatus(status, errorText(error), "error");
      } finally {
        select.disabled = !state.loaded;
      }
    });
    retry?.addEventListener("click", () => load());

    return { ensureLoaded: () => (state.loaded ? Promise.resolve(true) : load()) };
  }

  // ----- Appearance: default cover ------------------------------------------------

  function coverController(root) {
    const preview = root.querySelector("#default-cover-preview");
    const input = root.querySelector("#default-cover-media-id");
    const clear = root.querySelector("#default-cover-clear");
    const openButton = root.querySelector("#default-cover-library-open");
    const status = root.querySelector("#default-cover-status");
    if (!preview || !status) return null;
    let loaded = false;
    let loading = null;
    const retry = button("重新載入", () => load(true), { size: "sm" });
    retry.hidden = true;
    retry.dataset.settingsRetry = "";
    status.before(retry);

    function showDefaultCover(id) {
      if (input) input.value = id || "";
      if (clear) clear.hidden = !id;
      preview.replaceChildren();
      preview.hidden = !id;
      if (id) preview.append(el("img", { src: "/media/" + encodeURIComponent(id) + "/cover?width=320", alt: "網站預設封面預覽" }));
    }

    async function setDefaultCover(id) {
      setStatus(status, "正在更新預設封面…", "saving");
      const result = await readingPolicy.save({ default_cover_media_id: id });
      if (!result || typeof result.default_cover_media_id !== "string") throw new Error("無法確認預設封面設定，請重新載入查看。");
      showDefaultCover(result.default_cover_media_id);
      const message = result.default_cover_media_id ? "網站預設封面已更新。" : "網站預設封面已清除。";
      setStatus(status, message, "saved");
      toast(message, "success");
    }

    async function load(force = false) {
      if (loading) return loading;
      loading = (async () => {
        retry.hidden = true;
        setStatus(status, "正在載入預設封面…", "loading");
        try {
          const policy = await readingPolicy.load(force);
          showDefaultCover(policy.default_cover_media_id || "");
          loaded = true;
          setStatus(status, "");
          return true;
        } catch (error) {
          loaded = false;
          retry.hidden = false;
          setStatus(status, "無法載入預設封面。" + errorText(error), "error");
          return false;
        } finally {
          loading = null;
        }
      })();
      return loading;
    }

    openButton?.addEventListener("click", () => {
      admin.openMediaPicker({
        title: "選擇網站預設封面",
        imagesOnly: true,
        actions: [{
          label: "設為預設封面",
          primary: true,
          inlineOnly: true,
          handler: async (media) => {
            try {
              await setDefaultCover(media.id);
            } catch (error) {
              setStatus(status, errorText(error), "error");
              throw error;
            }
          },
        }],
      });
    });

    clear?.addEventListener("click", async () => {
      clear.disabled = true;
      try {
        await setDefaultCover("");
      } catch (error) {
        setStatus(status, errorText(error), "error");
      } finally {
        clear.disabled = false;
      }
    });

    readingPolicy.subscribe((value) => {
      if (loaded && value && typeof value.default_cover_media_id === "string") showDefaultCover(value.default_cover_media_id);
    });

    return { ensureLoaded: () => (loaded ? Promise.resolve(true) : load()) };
  }

  // ----- Home: articles per page --------------------------------------------------

  function homeSizeController(root) {
    const input = root.querySelector("#home-page-size");
    const save = root.querySelector("#reading-settings-save");
    const status = root.querySelector("#reading-settings-status");
    if (!input || !save || !status) return null;
    const retry = root.querySelector("#reading-settings-retry");
    const badge = root.querySelector("#reading-settings-dirty");
    const card = input.closest('[data-settings-card="home-page-size"]') || input;
    save.type = "button";
    input.min = "1";
    input.max = "30";
    input.step = "1";
    let loaded = false;
    let loading = null;
    let busy = false;
    let dirty = false;
    let savedValue = "";

    const validSize = (value) => Number.isInteger(value) && value >= 1 && value <= 30;

    function syncDirty(next) {
      dirty = !!next;
      if (badge) badge.hidden = !dirty;
      setDirty(card, dirty);
    }

    function show(settings) {
      if (!settings || !validSize(settings.home_page_size)) throw new Error("目前無法讀取分頁設定，請稍後重試。");
      savedValue = String(settings.home_page_size);
      input.value = savedValue;
    }

    async function load(force = false) {
      if (loading) return loading;
      loading = (async () => {
        input.disabled = true;
        save.disabled = true;
        if (retry) retry.disabled = true;
        setStatus(status, "正在載入分頁設定…", "loading");
        try {
          show(await readingPolicy.load(force));
          loaded = true;
          input.disabled = false;
          save.disabled = false;
          syncDirty(false);
          if (retry) {
            retry.hidden = true;
            retry.disabled = false;
          }
          setStatus(status, "");
          return true;
        } catch (error) {
          loaded = false;
          input.disabled = true;
          save.disabled = true;
          if (retry) {
            retry.hidden = false;
            retry.disabled = false;
          }
          setStatus(status, "無法載入分頁設定。" + errorText(error), "error");
          return false;
        } finally {
          loading = null;
        }
      })();
      return loading;
    }

    function markDirty() {
      if (!loaded || busy) return;
      const changed = input.value.trim() !== savedValue;
      syncDirty(changed);
      if (changed) setStatus(status, "尚未保存，請點擊「保存文章數」。", "dirty");
      else if (status.dataset.state === "dirty") setStatus(status, "");
    }

    async function submit() {
      if (busy || !loaded) return;
      const size = Number(input.value);
      if (!validSize(size)) {
        setStatus(status, "每頁篇數請填入 1 至 30 的整數。", "error");
        input.focus();
        return;
      }
      busy = true;
      input.disabled = true;
      save.disabled = true;
      setStatus(status, "正在保存分頁設定…", "saving");
      try {
        const settings = await readingPolicy.save({ home_page_size: size });
        show(settings);
        syncDirty(false);
        const message = "每頁篇數已設為 " + settings.home_page_size + "，重新開啟首頁即可查看。";
        setStatus(status, message, "saved");
        toast(message, "success");
      } catch (error) {
        setStatus(status, errorText(error), "error");
      } finally {
        busy = false;
        input.disabled = !loaded;
        save.disabled = !loaded;
      }
    }

    input.addEventListener("input", markDirty);
    input.addEventListener("change", markDirty);
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        event.preventDefault();
        submit();
      }
    });
    save.addEventListener("click", submit);
    retry?.addEventListener("click", () => load(true));
    readingPolicy.subscribe((value) => {
      if (!loaded || busy || dirty) return;
      try { show(value); } catch {}
    });

    return { ensureLoaded: () => (loaded ? Promise.resolve(true) : load()) };
  }

  // ----- Home: site layout (home page, header and footer navigation) ----------------

  function siteLayoutController(root) {
    const form = root.querySelector("#admin-site-layout-form");
    if (!form || !admin.can("settings.manage")) return null;
    const pick = (selector) => root.querySelector(selector);
    const status = pick("#site-layout-status");
    const homeSelect = pick("#site-layout-home-page");
    const homeHint = pick("#site-layout-home-hint");
    const pageSearch = pick("#site-layout-page-search");
    const pageSearchButton = pick("#site-layout-page-search-run");
    const pageMoreButton = pick("#site-layout-page-more");
    const pageOptionsStatus = pick("#site-layout-page-options-status");
    const headerList = pick("#site-layout-header-links");
    const footerList = pick("#site-layout-footer-links");
    const heroList = pick("#site-layout-hero-links");
    const addHeaderButton = pick("#site-layout-add-header-link");
    const addFooterButton = pick("#site-layout-add-footer-link");
    const addHeroButton = pick("#site-layout-add-hero-link");
    const groupSuggestions = pick("#site-layout-group-suggestions");
    const saveButton = pick("#site-layout-save");
    const reloadButton = pick("#site-layout-reload");
    const badge = pick("#site-layout-dirty");
    const headerEnabled = form.elements.namedItem("header_enabled");
    const headerTitle = form.elements.namedItem("header_title");
    const footerEnabled = form.elements.namedItem("footer_enabled");
    const footerText = form.elements.namedItem("footer_text");
    const heroKicker = form.elements.namedItem("hero_kicker");
    const feedHeading = form.elements.namedItem("feed_heading");
    const hideBrandSeal = form.elements.namedItem("hide_brand_seal");

    const maxLinks = 64;
    const pageOptions = new Map();
    const rowSync = new WeakMap();
    let listedPageIDs = [];
    let optionsPage = 1;
    let optionsQuery = "";
    let optionsGeneration = 0;
    let optionsLoading = false;
    let currentLayout = null;
    let dirty = false;
    let busy = false;
    let loadingPromise = null;

    function syncDirty(next) {
      dirty = !!next;
      if (badge) badge.hidden = !dirty;
      setDirty(form, dirty);
    }

    function markDirty() {
      if (!currentLayout) return;
      syncDirty(true);
      setStatus(status, "尚未保存。", "dirty");
    }

    function setBusy(value) {
      busy = value;
      for (const control of form.querySelectorAll("input, select, textarea, button")) {
        if (!currentLayout && !value && control === reloadButton) {
          control.disabled = false;
          continue;
        }
        control.disabled = value || !currentLayout;
      }
      if (reloadButton) reloadButton.textContent = currentLayout ? "重新載入伺服器設定" : "重試載入設定";
      if (!value && currentLayout) {
        refreshLinkList(headerList, addHeaderButton);
        refreshLinkList(footerList, addFooterButton);
        refreshLinkList(heroList, addHeroButton);
      }
    }

    function validLinkURL(value) {
      if (!value || value.length > 2048 || value.trim() !== value || value.includes("\\") || value.startsWith("//")) return false;
      if (/[\u0000-\u001f\u007f]/.test(value)) return false;
      if (value.startsWith("/")) return !value.startsWith("//");
      if (value.startsWith("#")) return value.length > 1;
      try {
        const parsed = new URL(value);
        return (parsed.protocol === "http:" || parsed.protocol === "https:") && !!parsed.hostname && !parsed.username && !parsed.password;
      } catch {
        return false;
      }
    }

    function pageOptionLabel(item) {
      return (item.title || "未命名頁面") + " (" + item.path + ")" + (item.published ? "" : " · 草稿／未發佈");
    }

    // Options for a page selector: the pages listed by the current search plus
    // the page already chosen, so a saved reference never silently disappears.
    function pageChoices(selectedID, placeholder) {
      const options = [["", placeholder]];
      for (const id of listedPageIDs) {
        const item = pageOptions.get(id);
        if (item) options.push([item.id, pageOptionLabel(item)]);
      }
      if (selectedID && !listedPageIDs.includes(selectedID)) {
        const known = pageOptions.get(selectedID);
        options.push([selectedID, known ? pageOptionLabel(known) : "已指定頁面（ID: " + selectedID + "）"]);
      }
      return options;
    }

    function populatePageSelect(select, selectedID = "") {
      if (select) fillSelect(select, pageChoices(selectedID, "請選擇頁面"), selectedID);
    }

    function updateHomeHint() {
      if (!homeHint || !homeSelect) return;
      const selected = homeSelect.value;
      if (!selected) {
        homeHint.textContent = "未指定首頁頁面時，站前首頁會顯示預設文章列表。";
        return;
      }
      const item = pageOptions.get(selected);
      if (!item) {
        homeHint.textContent = "已指定頁面 ID：" + selected + "。";
        return;
      }
      homeHint.textContent = item.published
        ? "站前首頁將顯示「" + (item.title || item.path) + "」（原路徑 " + item.path + "）。"
        : "所選頁面「" + (item.title || item.path) + "」目前為草稿或已撤下；站前將維持正常預設文章列表，發佈後自動套用。";
    }

    function renderHomeOptions(preferredID = (homeSelect ? homeSelect.value : "") || (currentLayout ? currentLayout.home_page_id : "") || "") {
      if (!homeSelect) return;
      fillSelect(homeSelect, pageChoices(preferredID, "預設文章列表首頁"), preferredID);
      updateHomeHint();
    }

    function refreshGroupSuggestions() {
      if (!groupSuggestions) return;
      const groups = new Set();
      for (const input of form.querySelectorAll("[data-link-group]")) {
        const value = input.value.trim();
        if (value) groups.add(value);
      }
      groupSuggestions.replaceChildren(...[...groups].map((group) => el("option", { value: group })));
    }

    const linkRows = (container) => [...container.children].filter((node) => node.classList.contains("hk-nav-item"));

    function refreshLinkList(container, addButton) {
      if (!container) return;
      const rows = linkRows(container);
      const empty = container.querySelector("[data-nav-empty]");
      if (!rows.length) {
        if (!empty) container.append(el("p", { class: "hk-muted", dataset: { navEmpty: "" } }, "目前沒有導覽項目，可點擊下方按鈕新增。"));
      } else if (empty) {
        empty.remove();
      }
      rows.forEach((row, index) => {
        const order = row.querySelector(".hk-nav-item__order");
        if (order) order.textContent = "項目 " + (index + 1);
        const up = row.querySelector("[data-link-up]");
        const down = row.querySelector("[data-link-down]");
        const remove = row.querySelector("[data-link-remove]");
        if (up) {
          up.disabled = busy || index === 0;
          up.setAttribute("aria-label", "上移項目 " + (index + 1));
        }
        if (down) {
          down.disabled = busy || index === rows.length - 1;
          down.setAttribute("aria-label", "下移項目 " + (index + 1));
        }
        if (remove) remove.setAttribute("aria-label", "移除項目 " + (index + 1));
      });
      if (addButton) addButton.disabled = busy || rows.length >= maxLinks;
      refreshGroupSuggestions();
    }

    function createLinkRow(container, addButton, item = {}) {
      const row = el("div", { class: "hk-nav-item" });
      const order = el("strong", { class: "hk-nav-item__order" });

      const upButton = button("上移", () => {
        const previous = row.previousElementSibling;
        if (previous && previous.classList.contains("hk-nav-item")) {
          container.insertBefore(row, previous);
          refreshLinkList(container, addButton);
          markDirty();
          (upButton.disabled ? downButton : upButton).focus({ preventScroll: true });
        }
      }, { size: "sm" });
      upButton.dataset.linkUp = "";

      const downButton = button("下移", () => {
        const following = row.nextElementSibling;
        if (following && following.classList.contains("hk-nav-item")) {
          container.insertBefore(following, row);
          refreshLinkList(container, addButton);
          markDirty();
          (downButton.disabled ? upButton : downButton).focus({ preventScroll: true });
        }
      }, { size: "sm" });
      downButton.dataset.linkDown = "";

      const removeButton = button("移除", () => {
        const sibling = row.nextElementSibling?.classList.contains("hk-nav-item")
          ? row.nextElementSibling
          : row.previousElementSibling?.classList.contains("hk-nav-item")
            ? row.previousElementSibling
            : null;
        row.remove();
        refreshLinkList(container, addButton);
        markDirty();
        (sibling?.querySelector("select, input, button") || addButton)?.focus({ preventScroll: true });
      }, { size: "sm" });
      removeButton.dataset.linkRemove = "";

      const modeSelect = el("select", { class: "hk-select", dataset: { linkMode: "" } });
      fillSelect(modeSelect, [["url", "自訂或外部網址"], ["page", "站內獨立頁面"]], item.page_id ? "page" : "url");
      const pageSelect = el("select", { class: "hk-select", dataset: { linkPage: "" } });
      populatePageSelect(pageSelect, item.page_id || "");
      const urlInput = el("input", { class: "hk-input", type: "text", maxlength: 2048, placeholder: "/archives/ 或 https://example.com", value: item.url || "", dataset: { linkUrl: "" } });
      const nameInput = el("input", { class: "hk-input", type: "text", maxlength: 240, value: item.label || "", dataset: { linkLabel: "" } });
      const groupInput = el("input", { class: "hk-input", type: "text", maxlength: 160, placeholder: "選填，同群組會合併為下拉或區塊", list: "site-layout-group-suggestions", value: item.group || "", dataset: { linkGroup: "" } });
      groupInput.setAttribute("list", "site-layout-group-suggestions");

      const field = (label, control) => el("label", { class: "hk-field" }, el("span", { class: "hk-field__label" }, label), control);
      const pageField = field("參照頁面", pageSelect);
      const urlField = field("連結網址", urlInput);
      const note = el("p", { class: "hk-nav-item__note", hidden: true });

      function syncRowMode() {
        const isPage = modeSelect.value === "page";
        pageField.hidden = !isPage;
        urlField.hidden = isPage;
        nameInput.placeholder = isPage ? "留空則採用頁面公開標題" : "導覽顯示名稱（必填）";
        const info = isPage && pageSelect.value ? pageOptions.get(pageSelect.value) : null;
        const unpublished = !!info && !info.published;
        note.hidden = !unpublished;
        note.textContent = unpublished ? "此頁面目前為草稿或未公開，站前導覽會自動隱藏直到發佈。" : "";
      }
      modeSelect.addEventListener("change", syncRowMode);
      pageSelect.addEventListener("change", syncRowMode);
      groupInput.addEventListener("input", refreshGroupSuggestions);
      rowSync.set(row, syncRowMode);

      row.append(
        el("div", { class: "hk-nav-item__head" }, order, el("div", { class: "hk-nav-item__controls" }, upButton, downButton, removeButton)),
        el("div", { class: "hk-nav-item__fields" }, field("目標類型", modeSelect), pageField, urlField, field("顯示名稱", nameInput), field("群組／板塊", groupInput)),
        note);
      syncRowMode();
      return row;
    }

    function renderLinkContainer(container, addButton, items = []) {
      if (!container) return;
      container.replaceChildren(...items.map((item) => createLinkRow(container, addButton, item)));
      refreshLinkList(container, addButton);
    }

    function applyLayout(layout) {
      currentLayout = layout;
      if (headerEnabled) headerEnabled.checked = !!layout.header_enabled;
      if (headerTitle) headerTitle.value = layout.header_title || "";
      if (footerEnabled) footerEnabled.checked = !!layout.footer_enabled;
      if (footerText) footerText.value = layout.footer_text || "";
      if (heroKicker) heroKicker.value = layout.hero_kicker || "";
      if (feedHeading) feedHeading.value = layout.feed_heading || "";
      if (hideBrandSeal) hideBrandSeal.checked = !!layout.hide_brand_seal;
      renderHomeOptions(layout.home_page_id || "");
      renderLinkContainer(headerList, addHeaderButton, layout.header_links || []);
      renderLinkContainer(footerList, addFooterButton, layout.footer_links || []);
      renderLinkContainer(heroList, addHeroButton, layout.hero_links || []);
      syncDirty(false);
    }

    function refreshAllPageSelects() {
      renderHomeOptions();
      for (const select of form.querySelectorAll("[data-link-page]")) {
        populatePageSelect(select, select.value);
        rowSync.get(select.closest(".hk-nav-item"))?.();
      }
    }

    async function loadPageOptions(reset = true) {
      if (!reset && optionsLoading) return;
      const generation = ++optionsGeneration;
      optionsLoading = true;
      if (pageMoreButton) pageMoreButton.disabled = true;
      const next = reset ? 1 : optionsPage + 1;
      const query = pageSearch ? pageSearch.value.trim() : "";
      const requestedQuery = reset ? query : optionsQuery;
      const params = new URLSearchParams({ page: String(next), limit: "30" });
      if (requestedQuery) params.set("q", requestedQuery);
      setStatus(pageOptionsStatus, "正在載入頁面清單…", "loading");
      try {
        const result = await api("/api/v1/admin/page-options?" + params);
        if (generation !== optionsGeneration) return;
        if (reset) {
          listedPageIDs = [];
          optionsQuery = requestedQuery;
        }
        for (const item of result.items || []) {
          pageOptions.set(item.id, item);
          if (!listedPageIDs.includes(item.id)) listedPageIDs.push(item.id);
        }
        optionsPage = result.page || next;
        if (pageMoreButton) pageMoreButton.hidden = optionsPage * (result.page_size || 30) >= (result.total || 0);
        setStatus(pageOptionsStatus, result.total ? "已載入 " + listedPageIDs.length + " / " + result.total + " 筆頁面。" : "目前沒有可選擇的獨立頁面。");
        refreshAllPageSelects();
      } catch (error) {
        if (generation === optionsGeneration) setStatus(pageOptionsStatus, "頁面清單暫時無法載入：" + errorText(error), "error");
      } finally {
        if (generation === optionsGeneration) {
          optionsLoading = false;
          if (pageMoreButton) pageMoreButton.disabled = busy;
        }
      }
    }

    function fail(message, control) {
      setStatus(status, message, "error");
      control?.focus();
      return null;
    }

    function collectLinks(container, sectionName) {
      const rows = container ? linkRows(container) : [];
      if (rows.length > maxLinks) return fail(sectionName + "最多只能設定 " + maxLinks + " 個導覽項目。");
      const items = [];
      for (const row of rows) {
        const mode = row.querySelector("[data-link-mode]").value;
        const pageSelect = row.querySelector("[data-link-page]");
        const urlInput = row.querySelector("[data-link-url]");
        const labelInput = row.querySelector("[data-link-label]");
        const groupInput = row.querySelector("[data-link-group]");
        const label = labelInput.value.trim();
        const group = groupInput.value.trim();
        if (mode === "page") {
          const pageID = pageSelect.value.trim();
          if (!pageID) return fail(sectionName + "有項目尚未選擇參照頁面。", pageSelect);
          items.push({ label, page_id: pageID, url: "", group });
        } else {
          const url = urlInput.value.trim();
          if (!validLinkURL(url)) return fail(sectionName + "網址請填入站內路徑（如 /archives/、#top）或 http(s) 網址。", urlInput);
          if (!label) return fail(sectionName + "自訂網址項目請填寫顯示名稱。", labelInput);
          items.push({ label, page_id: "", url, group });
        }
      }
      return items;
    }

    async function loadAll() {
      if (loadingPromise) return loadingPromise;
      loadingPromise = (async () => {
        setBusy(true);
        setStatus(status, "正在讀取導覽與版面設定…", "loading");
        try {
          const [response] = await Promise.all([api("/api/v1/admin/site-layout"), loadPageOptions(true)]);
          if (!response || !response.layout) throw new Error("導覽設定暫時無法讀取。");
          applyLayout(response.layout);
          setBusy(false);
          setStatus(status, "");
          return true;
        } catch (error) {
          setBusy(false);
          if (saveButton) saveButton.disabled = !currentLayout;
          setStatus(status, "無法載入導覽與版面設定：" + errorText(error), "error");
          return false;
        } finally {
          loadingPromise = null;
        }
      })();
      return loadingPromise;
    }

    form.addEventListener("input", (event) => {
      if (event.target === pageSearch) return;
      markDirty();
    });
    form.addEventListener("change", (event) => {
      if (event.target === homeSelect) updateHomeHint();
      if (event.target === pageSearch) return;
      markDirty();
    });

    function addRow(container, addButton) {
      if (!currentLayout || busy || linkRows(container).length >= maxLinks) return;
      const row = createLinkRow(container, addButton, {});
      container.append(row);
      refreshLinkList(container, addButton);
      markDirty();
      row.querySelector("[data-link-url]")?.focus();
    }
    addHeaderButton?.addEventListener("click", () => addRow(headerList, addHeaderButton));
    addFooterButton?.addEventListener("click", () => addRow(footerList, addFooterButton));
    addHeroButton?.addEventListener("click", () => addRow(heroList, addHeroButton));

    pageSearchButton?.addEventListener("click", () => loadPageOptions(true));
    pageMoreButton?.addEventListener("click", () => loadPageOptions(false));
    pageSearch?.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        event.preventDefault();
        loadPageOptions(true);
      }
    });

    reloadButton?.addEventListener("click", async () => {
      if (busy) return;
      if (
        dirty &&
        !(await admin.confirm({
          title: "重新載入設定",
          message: "目前有尚未保存的導覽變更，確定重新載入伺服器設定？",
          confirmLabel: "重新載入",
          tone: "warning",
        }))
      ) return;
      await loadAll();
    });

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (busy || !currentLayout || !form.reportValidity()) return;
      const headerLinks = collectLinks(headerList, "頂部導覽");
      if (!headerLinks) return;
      const footerLinks = collectLinks(footerList, "頁尾導覽");
      if (!footerLinks) return;
      const heroLinks = heroList ? collectLinks(heroList, "首頁快速連結") : [];
      if (!heroLinks) return;
      const payload = {
        revision: currentLayout.revision,
        header_enabled: !!(headerEnabled && headerEnabled.checked),
        header_title: headerTitle ? headerTitle.value.trim() : "",
        header_links: headerLinks,
        footer_enabled: !!(footerEnabled && footerEnabled.checked),
        footer_text: footerText ? footerText.value.trim() : "",
        footer_links: footerLinks,
        home_page_id: homeSelect ? homeSelect.value : "",
        ...(heroKicker && heroKicker.value.trim() ? { hero_kicker: heroKicker.value.trim() } : {}),
        ...(feedHeading && feedHeading.value.trim() ? { feed_heading: feedHeading.value.trim() } : {}),
        ...(hideBrandSeal && hideBrandSeal.checked ? { hide_brand_seal: true } : {}),
        ...(heroLinks.length ? { hero_links: heroLinks } : {}),
      };
      setBusy(true);
      setStatus(status, "正在保存版面與導覽設定…", "saving");
      try {
        const saved = await mutate("/api/v1/admin/site-layout", { method: "PUT", body: payload });
        applyLayout(saved && saved.layout ? saved.layout : saved);
        setStatus(status, "版面與導覽設定已保存。", "saved");
        toast("版面與導覽設定已保存。", "success");
      } catch (error) {
        setStatus(status, error && error.status === 409
          ? "版面設定已被其他工作階段更新，目前編輯內容已保留。請點擊「重新載入伺服器設定」後再試。"
          : errorText(error), "error");
      } finally {
        setBusy(false);
      }
    });

    return { ensureLoaded: () => (currentLayout ? Promise.resolve(true) : loadAll()) };
  }

  // ----- Reading ------------------------------------------------------------------

  function readingController(root) {
    const form = root.querySelector("#admin-reading-policy");
    if (!form) return null;
    return admin.settingsForm(form, {
      fields: [
        { name: "open_external_new_tab", type: "bool" },
        { name: "allow_external_target_override", type: "bool" },
        { name: "gravatar_enabled", type: "bool" },
        { name: "archive_sort", type: "select" },
        { name: "archive_direction", type: "select" },
        { name: "post_url_prefix", type: "select" },
        { name: "post_slug_mode", type: "select" },
      ],
      source: readingPolicy,
      savedMessage: "閱讀選項已保存。新的頁面會使用這些設定。",
      dirtyBadge: root.querySelector("#reading-policy-dirty"),
    });
  }

  // ----- Tools --------------------------------------------------------------------

  // The export is an attachment built on demand. Opening it in its own tab keeps
  // the admin screen (and any unsaved edits) intact if the server answers with an
  // error instead of the archive, and a short guard avoids starting two exports.
  function toolsController(root) {
    const link = root.querySelector("[data-admin-export]");
    if (!link) return;
    link.target = "_blank";
    link.rel = "noopener";
    let cooling = false;
    link.addEventListener("click", (event) => {
      if (cooling) {
        event.preventDefault();
        return;
      }
      cooling = true;
      link.setAttribute("aria-disabled", "true");
      toast("正在準備匯出檔…", "info");
      setTimeout(() => {
        cooling = false;
        link.removeAttribute("aria-disabled");
      }, 4000);
    });
  }

  // ----- Views --------------------------------------------------------------------

  const controllers = new WeakMap();
  function controllersOf(ctx, create) {
    let entry = controllers.get(ctx.root);
    if (!entry) {
      entry = create(ctx.root);
      controllers.set(ctx.root, entry);
    }
    return entry;
  }

  admin.registerView("settings/appearance", {
    init: (ctx) => {
      controllersOf(ctx, (root) => ({ theme: themeController(root), cover: coverController(root) }));
    },
    show: async (ctx) => {
      const { theme, cover } = controllersOf(ctx, () => ({}));
      await Promise.all([theme?.ensureLoaded(), cover?.ensureLoaded()]);
    },
  });

  admin.registerView("settings/home", {
    init: (ctx) => {
      controllersOf(ctx, (root) => ({ size: homeSizeController(root), layout: siteLayoutController(root) }));
    },
    show: async (ctx) => {
      const { size, layout } = controllersOf(ctx, () => ({}));
      await Promise.all([size?.ensureLoaded(), layout?.ensureLoaded()]);
    },
  });

  admin.registerView("settings/reading", {
    init: (ctx) => {
      controllersOf(ctx, (root) => ({ form: readingController(root) }));
    },
    show: async (ctx) => {
      const { form } = controllersOf(ctx, () => ({}));
      await form?.ensureLoaded();
    },
  });

  admin.registerView("settings/modules", {
    init: ({ root }) => {
      const list = root.querySelector("#module-list");
      const status = root.querySelector("#module-status");
      const retry = root.querySelector("#module-retry");
      let loading = null;
      root.loadModules = () => loading ||= (async () => {
        retry.hidden = true;
        setStatus(status, "正在載入模組…", "loading");
        try {
          const result = await api("/api/v1/admin/modules");
          const enabledItems = Array.isArray(result.items) ? result.items : [];
          const disabledItems = Array.isArray(result.disabled) ? result.disabled : [];
          const buildCard = (item, enabled) => {
            const card = el("section", { class: "hk-card", dataset: { moduleId: item.id, moduleState: enabled ? "enabled" : "disabled" } });
            const head = el("header", { class: "hk-card__head" },
              el("h2", { class: "hk-card__title" }, item.name),
              el("span", { class: "hk-badge" + (enabled ? "" : " hk-badge--muted") }, enabled ? "已啟用" : "已停用"));
            const body = el("div", { class: "hk-card__body" });
            const dataVersion = item.data?.version ? " · 資料版本 " + item.data.version : "";
            body.append(el("p", {}, item.id + " · " + item.version + dataVersion));
            const collections = Array.isArray(item.data?.collections) ? item.data.collections : [];
            if (collections.length) {
              body.append(el("p", { class: "hk-muted" }, "資料集：" + collections.map(collection => collection.name).join("、")));
            }
            const operations = Array.isArray(item.operations) ? item.operations : [];
            if (enabled && operations.length) {
              const opList = el("ul", {});
              for (const operation of operations) {
                const access = operation.access?.public ? "公開" : operation.access?.admin ? "需後臺權限" : "需登入";
                opList.append(el("li", {}, (operation.kind === "command" ? "操作：" : "查詢：") + operation.title + "（" + access + "）"));
              }
              body.append(opList);
            }
            if (enabled && item.events) body.append(el("p", { class: "hk-muted" }, "支援事件紀錄，可從 API 按游標讀取。"));
            if (!enabled) body.append(el("p", { class: "hk-muted" }, "此模組已透過設定檔 disabled_modules 停用，其原有資料仍保留。"));
            card.append(head, body);
            return card;
          };
          list.replaceChildren(
            ...enabledItems.map(item => buildCard(item, true)),
            ...disabledItems.map(item => buildCard(item, false)),
          );
          const total = enabledItems.length + disabledItems.length;
          setStatus(
            status,
            total
              ? `已啟用 ${enabledItems.length} 個模組${disabledItems.length ? `，已停用 ${disabledItems.length} 個模組` : ""}。停用模組後，其資料仍會保留。`
              : "目前沒有啟用的資料模組。",
            "saved",
          );
        } catch (error) {
          setStatus(status, errorText(error), "error");
          retry.hidden = false;
        } finally { loading = null; }
      })();
      retry.addEventListener("click", root.loadModules);
    },
    show: ({ root }) => root.loadModules(),
  });

  admin.registerView("settings/tools", {
    init: (ctx) => {
      controllersOf(ctx, (root) => {
        toolsController(root);
        return {};
      });
    },
  });
})();
