(() => {
  const translator = window.Translator;
  const nativeTranslation = typeof translator?.create === "function";
  const chineseLocales = new Map([
    ["zh-Hant", "twp"],
    ["zh", "cn"],
  ]);
  const supportedLanguages = new Set(["zh-Hant", "zh", "en", "ja", "ko"]);
  const languageLabels = {
    "zh-Hant": "繁體中文",
    zh: "简体中文",
    en: "English",
    ja: "日本語",
    ko: "한국어",
  };
  const cookieName = "hoshiki.translation";
  const preferenceKey = "hoshiki.translationLanguage";
  const serverI18n = (() => {
    try {
      const raw = document.documentElement?.dataset?.i18n;
      if (!raw) return null;
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === "object" ? parsed : null;
    } catch {
      return null;
    }
  })();
  const hasServerUI = Boolean(serverI18n && serverI18n._lang);

  const flowBlocks =
    "h1,h2,h3,h4,h5,h6,p,summary,address,article,aside,blockquote,details,div,dl," +
    "dt,dd,figure,figcaption,footer,header,hr,li,nav,ol,section,table,tbody,td,tfoot,th,thead,tr,ul";
  const articleExcluded =
    "pre,code,kbd,samp,script,style,svg,button,input,select,textarea," +
    ".heading-permalink,[translate='no'],[hidden],[aria-hidden='true']";
  const globalExcluded =
    "pre,code,kbd,samp,script,style,noscript,template,svg,input,select,option,textarea," +
    ".heading-permalink,.label-en,.seal,.wordmark-name,.bloom-swatches,.code-copy-block," +
    "[data-translation-controls],[data-global-translation-status],[data-floating-translation-menu],[translate='no'],[hidden],[aria-hidden='true']";

  const chineseConverters = new Map();

  function preferencesAllowed() {
    window.HoshikiConsent?.refresh?.();
    return !window.HoshikiConsent || window.HoshikiConsent.state().preferences;
  }

  function isSupportedLanguage(lang) {
    return supportedLanguages.has(lang);
  }

  function pageEntryLanguages() {
    const raw =
      document.querySelector("[data-entry-languages]")?.dataset?.entryLanguages ||
      document.body?.dataset?.entryLanguages ||
      "";
    return raw
      .split(",")
      .map((item) => item.trim())
      .filter(Boolean);
  }

  function currentAuthoredLanguage() {
    return (
      document.querySelector("article[data-authored-lang]")?.dataset?.authoredLang ||
      document.body?.dataset?.authoredLang ||
      ""
    );
  }

  function authoredLinkFor(lang) {
    if (!lang) return null;
    return document.querySelector(`[data-entry-lang-link="${CSS.escape(lang)}"]`);
  }

  function readCookieLanguage() {
    const entry = document.cookie
      .split(";")
      .map((value) => value.trim())
      .find((value) => value.startsWith(cookieName + "="));
    if (!entry) return "";
    try {
      const value = decodeURIComponent(entry.slice(cookieName.length + 1));
      return supportedLanguages.has(value) ? value : "";
    } catch {
      return "";
    }
  }

  function writeCookieLanguage(lang) {
    const secure = location.protocol === "https:" ? "; Secure" : "";
    if (!lang) {
      try {
        document.cookie = `${cookieName}=; Path=/; SameSite=Lax; Max-Age=0${secure}`;
      } catch {}
      try {
        localStorage.removeItem(preferenceKey);
      } catch {}
      return true;
    }
    if (!preferencesAllowed()) return false;
    let stored = false;
    try {
      document.cookie = `${cookieName}=${encodeURIComponent(lang)}; Path=/; SameSite=Lax; Max-Age=31536000${secure}`;
      stored = true;
    } catch {}
    try {
      localStorage.setItem(preferenceKey, lang);
      stored = true;
    } catch {}
    return stored;
  }

  function chineseConverter(targetLanguage) {
    const preset = targetLanguage === "zh" ? "t2cn" : "cn2t";
    if (!chineseConverters.has(preset)) {
      const pending = import(`/assets/lib/opencc/1.4.2/${preset}.js`)
        .then(({ default: opencc }) =>
          opencc.Converter({
            from: targetLanguage === "zh" ? "twp" : "cn",
            to: chineseLocales.get(targetLanguage),
          }),
        )
        .catch((error) => {
          chineseConverters.delete(preset);
          throw error;
        });
      chineseConverters.set(preset, pending);
    }
    return chineseConverters.get(preset);
  }

  function languageCode(tag = "") {
    const lower = tag.toLowerCase();
    if (/^zh(?:-hans|-cn|-sg)?$/.test(lower)) return "zh";
    if (lower.startsWith("zh-")) return "zh-Hant";
    const base = lower.split("-")[0];
    return ["en", "ja", "ko"].includes(base) ? base : "";
  }

  function collectBlocks(targetRoots, excludeSelector, trackedMap = null) {
    const blocks = [];
    const seen = new Set();
    for (const root of targetRoots) {
      if (!root || !root.isConnected) continue;
      const nodes = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      let block;
      while (nodes.nextNode()) {
        const node = nodes.currentNode;
        if (seen.has(node)) continue;
        seen.add(node);
        const parent = node.parentElement;
        const current = node.data;
        if (!parent || parent.closest(excludeSelector) || !/\p{L}/u.test(current)) continue;
        if (trackedMap) {
          const existing = trackedMap.get(node);
          if (existing && existing.applied === current) continue;
        }
        const [, leading, text, trailing] = current.match(/^(\s*)([\s\S]*?)(\s*)$/);
        const container = parent.closest(flowBlocks) ?? root;
        if (block?.container !== container) {
          block = { container, segments: [] };
          blocks.push(block);
        }
        block.segments.push({ node, original: current, leading, text, trailing });
      }
    }
    return blocks;
  }

  function detectLanguageFromRoots(targetRoots, excludeSelector, declaredTag = "") {
    const declared = languageCode(declaredTag);
    if (declared) return declared;
    const sample = collectBlocks(targetRoots, excludeSelector)
      .slice(0, 24)
      .map(({ segments }) => segments.map(({ text }) => text).join(" "))
      .join(" ")
      .slice(0, 8000);
    const han = (sample.match(/\p{Script=Han}/gu) || []).length;
    const kana = (sample.match(/[\p{Script=Hiragana}\p{Script=Katakana}]/gu) || []).length;
    const hangul = (sample.match(/\p{Script=Hangul}/gu) || []).length;
    if (hangul > kana && hangul * 4 >= han) return "ko";
    if (kana > 0 && kana * 6 >= han) return "ja";
    if (han > 0 && han * 3 >= (sample.match(/\p{Script=Latin}/gu) || []).length) {
      const simplified = (sample.match(/[这个们会国体说点与对为来发现开关简经选择过还让应认题]/g) || []).length;
      const traditional = (sample.match(/[這個們會國體說點與對為來發現開關簡經選擇過還讓應認題]/g) || []).length;
      return simplified > traditional ? "zh" : "zh-Hant";
    }
    if (/\p{Script=Latin}/u.test(sample)) return "en";
    return languageCode(document.documentElement.lang) || "zh-Hant";
  }

  async function translateBlock(segments, convert, signal) {
    if (segments.length === 1) return [await convert(segments[0].text)];
    const texts = segments.map(({ text }) => text);
    // Keep inline links and emphasis mapped to their text nodes.
    const combined = (await convert(texts.join("\n"))).trim().split(/\r?\n/);
    if (combined.length === segments.length && combined.every((line) => line.trim())) return combined;
    const translated = [];
    for (const text of texts) {
      if (signal.aborted) break;
      translated.push(await convert(text));
    }
    return translated;
  }

  // Per-article translation state (present only on posts).
  const article = document.querySelector("[data-article-translation]");
  let articleUI = null;
  if (article) {
    const body = article.querySelector("[data-translation-root]");
    const host = article.closest("article") || article;
    const title = host.querySelector("[data-translation-title]");
    const excerpt = host.querySelector("[data-translation-excerpt]");
    const roots = [title, excerpt, body].filter(Boolean);
    const languages = roots.map((root) => root.getAttribute("lang"));
    const form =
      host.querySelector("[data-translation-controls]") ||
      article.previousElementSibling?.querySelector("[data-translation-controls]");
    if (body && form) {
      articleUI = {
        body,
        host,
        title,
        excerpt,
        roots,
        languages,
        form,
        menu: form.closest("[data-translation-menu]"),
        legacySource: form.elements.namedItem("source"),
        target: form.elements.namedItem("target"),
        start: form.querySelector("[data-translation-start]"),
        reset: form.querySelector("[data-translation-reset]"),
        status:
          form.querySelector("[data-translation-status]") ||
          article.querySelector("[data-translation-status]"),
        active: null,
        replacements: [],
      };
    }
  }

  function clearArticleTranslations() {
    if (!articleUI) return;
    articleUI.active?.abort();
    articleUI.active = null;
    if (articleUI.replacements.length) {
      for (const { node, original } of articleUI.replacements) node.data = original;
      for (const [index, root] of articleUI.roots.entries()) {
        if (articleUI.languages[index] === null) root.removeAttribute("lang");
        else root.setAttribute("lang", articleUI.languages[index]);
      }
      articleUI.replacements = [];
    }
    articleUI.start.disabled = false;
    articleUI.reset.hidden = true;
    articleUI.status.textContent = "";
  }

  // Global site-wide translation state (runs on all non-admin public pages).
  const globalSelects = [...document.querySelectorAll("[data-global-translation-select]")];
  const globalForms = [...document.querySelectorAll("[data-global-translation-form]")];
  const globalStatuses = [...document.querySelectorAll("[data-global-translation-status]")];
  const floatingGroup = document.querySelector("[data-floating-translation]");
  const floatingToggle = floatingGroup?.querySelector("[data-floating-translation-toggle]") || null;
  const floatingMenu = floatingGroup?.querySelector("[data-floating-translation-menu]") || null;
  const floatingOptions = floatingMenu
    ? [...floatingMenu.querySelectorAll("[data-floating-translation-option]")]
    : [];
  let globalLanguage = "";
  let globalActive = null;
  let globalDynamicActive = null;
  let applyingDepth = 0;
  let originalDocTitle = null;
  const globalNodes = new Map();
  const globalPlaceholders = new Map();
  const globalRootLangs = new Map();
  let observer = null;
  let observerTimer = null;
  const pendingRoots = new Set();

  function setGlobalStatus(message) {
    for (const element of globalStatuses) element.textContent = message;
  }

  function syncGlobalSelects(value) {
    for (const select of globalSelects) {
      if ([...select.options].some((option) => option.value === value)) {
        select.value = value;
      }
    }
    if (floatingToggle) {
      const baseAria = serverI18n?.floating_lang_aria || "切換顯示語言";
      if (value) {
        floatingToggle.dataset.active = "true";
        const label = languageLabels[value] || value;
        const caption =
          serverI18n?.floating_lang_aria
            ? `${baseAria} (${label})`
            : value === "zh"
              ? `切换显示语言（当前：${label}）`
              : `切換顯示語言（目前：${label}）`;
        floatingToggle.setAttribute("aria-label", caption);
        floatingToggle.setAttribute("title", caption);
      } else {
        delete floatingToggle.dataset.active;
        floatingToggle.setAttribute("aria-label", baseAria);
        floatingToggle.setAttribute("title", baseAria);
      }
    }
    for (const option of floatingOptions) {
      const checked = (option.dataset.floatingTranslationOption ?? "") === value;
      option.setAttribute("aria-checked", checked ? "true" : "false");
    }
  }

  function closeFloatingMenu({ focusToggle = false } = {}) {
    if (!floatingMenu || floatingMenu.hidden) return;
    floatingMenu.hidden = true;
    floatingToggle?.setAttribute("aria-expanded", "false");
    if (focusToggle) floatingToggle?.focus({ preventScroll: true });
  }

  function openFloatingMenu({ focusOption = false } = {}) {
    if (!floatingMenu || !floatingMenu.hidden) return;
    floatingMenu.hidden = false;
    floatingToggle?.setAttribute("aria-expanded", "true");
    if (focusOption) {
      const active =
        floatingOptions.find(
          (option) => option.isConnected && option.getAttribute("aria-checked") === "true",
        ) || floatingOptions.find((option) => option.isConnected);
      active?.focus({ preventScroll: true });
    }
  }

  function getGlobalRoots() {
    const landmarks = [
      document.querySelector(".site-notices-banner"),
      document.querySelector(".site-header"),
      document.querySelector("main#main"),
      document.querySelector(".site-footer"),
      document.querySelector(".floating-controls"),
      document.querySelector("#settings-dialog"),
      ...document.querySelectorAll(".site-notice-modal"),
    ].filter(Boolean);
    if (landmarks.length) return landmarks;
    return document.body ? [document.body] : [];
  }

  function disconnectObserver() {
    if (observer) {
      observer.disconnect();
      observer = null;
    }
    if (observerTimer) {
      clearTimeout(observerTimer);
      observerTimer = null;
    }
    pendingRoots.clear();
  }

  function restoreGlobalTranslations() {
    globalActive?.abort();
    globalActive = null;
    globalDynamicActive?.abort();
    globalDynamicActive = null;
    disconnectObserver();
    applyingDepth++;
    try {
      for (const [node, record] of globalNodes.entries()) {
        if (node.isConnected && node.data === record.applied) {
          node.data = record.original;
        }
      }
      globalNodes.clear();
      for (const [input, record] of globalPlaceholders.entries()) {
        if (input.isConnected && input.placeholder === record.applied) {
          input.placeholder = record.original;
        }
      }
      globalPlaceholders.clear();
      if (originalDocTitle !== null) {
        document.title = originalDocTitle;
        originalDocTitle = null;
      }
      for (const [root, previous] of globalRootLangs.entries()) {
        if (!root.isConnected) continue;
        if (previous === null) root.removeAttribute("lang");
        else root.setAttribute("lang", previous);
      }
      globalRootLangs.clear();
    } finally {
      applyingDepth--;
    }
  }

  async function translateSearchPlaceholders(roots, convert, signal) {
    const inputs = [];
    for (const root of roots) {
      if (!root?.isConnected) continue;
      if (root.matches?.('input[type="search"][placeholder]')) inputs.push(root);
      for (const input of root.querySelectorAll?.('input[type="search"][placeholder]') || []) {
        inputs.push(input);
      }
    }
    for (const input of inputs) {
      if (signal.aborted) return;
      if (input.closest("[translate='no'],[hidden],[aria-hidden='true']")) continue;
      const current = input.placeholder;
      if (!current || !/\p{L}/u.test(current)) continue;
      const tracked = globalPlaceholders.get(input);
      if (tracked && tracked.applied === current) continue;
      const value = (await convert(current)).trim();
      if (signal.aborted) return;
      if (value && value !== current) {
        applyingDepth++;
        try {
          globalPlaceholders.set(input, { original: current, applied: value });
          input.placeholder = value;
        } finally {
          applyingDepth--;
        }
      }
    }
  }

  async function applyGlobalPass(targetLanguage, roots, { incremental = false, signal, onProgress } = {}) {
    const local = chineseLocales.has(targetLanguage);
    const sourceLang = detectLanguageFromRoots(
      roots,
      globalExcluded,
      document.documentElement.lang,
    );
    if (!local && sourceLang === targetLanguage) {
      return { changed: 0, local, alreadyTarget: true };
    }
    const blocks = collectBlocks(roots, globalExcluded, incremental ? globalNodes : null);
    let session;
    let changed = 0;
    try {
      let convert;
      if (local) {
        convert = await chineseConverter(targetLanguage);
      } else {
        session = await translator.create({
          sourceLanguage: sourceLang,
          targetLanguage,
          signal,
          monitor(monitor) {
            monitor.addEventListener("downloadprogress", (event) => {
              if (!signal.aborted && event.total > 0 && onProgress) {
                onProgress(`下載翻譯模型 ${Math.round((event.loaded / event.total) * 100)}%…`);
              }
            });
          },
        });
        convert = (text) => session.translate(text, { signal });
      }
      if (signal.aborted) return { changed: 0, local, aborted: true };

      const pending = [];
      for (const [index, { segments }] of blocks.entries()) {
        if (signal.aborted) return { changed: 0, local, aborted: true };
        if (onProgress && !incremental) {
          const action = local ? "轉換" : "翻譯";
          onProgress(`${action}中（${index + 1}／${blocks.length}）…`);
        }
        const translated = await translateBlock(segments, convert, signal);
        if (signal.aborted) return { changed: 0, local, aborted: true };
        for (const [part, { node, original, leading, text, trailing }] of segments.entries()) {
          const value = translated[part]?.trim();
          if (value && value !== text) {
            pending.push({ node, original, applied: leading + value + trailing });
          }
        }
      }

      if (pending.length) {
        applyingDepth++;
        try {
          for (const { node, original, applied } of pending) {
            if (!node.isConnected) continue;
            globalNodes.set(node, { original, applied });
            node.data = applied;
            changed++;
          }
        } finally {
          applyingDepth--;
        }
      }

      if (!incremental && document.title && /\p{L}/u.test(document.title)) {
        const titleOriginal = originalDocTitle ?? document.title;
        const translatedTitle = (await convert(titleOriginal)).trim();
        if (!signal.aborted && translatedTitle && translatedTitle !== titleOriginal) {
          applyingDepth++;
          try {
            if (originalDocTitle === null) originalDocTitle = titleOriginal;
            document.title = translatedTitle;
            changed++;
          } finally {
            applyingDepth--;
          }
        }
      }

      await translateSearchPlaceholders(roots, convert, signal);

      if (!signal.aborted && !incremental) {
        const langAttr = targetLanguage === "zh" ? "zh-Hans" : targetLanguage;
        for (const root of roots) {
          if (!root?.isConnected) continue;
          if (!globalRootLangs.has(root)) {
            globalRootLangs.set(root, root.getAttribute("lang"));
          }
          root.setAttribute("lang", langAttr);
        }
      }
      return { changed, local, alreadyTarget: false };
    } finally {
      session?.destroy?.();
    }
  }

  function attachObserver() {
    disconnectObserver();
    if (typeof MutationObserver !== "function" || !globalLanguage) return;
    const targets = [
      document.querySelector("main#main"),
      document.querySelector("#settings-dialog"),
      ...document.querySelectorAll(".site-notice-modal"),
    ].filter(Boolean);
    if (!targets.length && document.body) targets.push(document.body);
    if (!targets.length) return;

    observer = new MutationObserver((mutations) => {
      if (applyingDepth > 0 || !globalLanguage) return;
      for (const mutation of mutations) {
        if (mutation.type === "childList") {
          for (const added of mutation.addedNodes) {
            if (added.nodeType === Node.ELEMENT_NODE) pendingRoots.add(added);
            else if (added.nodeType === Node.TEXT_NODE && added.parentElement) {
              pendingRoots.add(added.parentElement);
            }
          }
        } else if (mutation.type === "characterData" && mutation.target.parentElement) {
          pendingRoots.add(mutation.target.parentElement);
        }
      }
      if (!pendingRoots.size) return;
      if (observerTimer) clearTimeout(observerTimer);
      observerTimer = setTimeout(() => {
        observerTimer = null;
        if (!globalLanguage || !pendingRoots.size) return;
        const batch = [...pendingRoots].filter((el) => el.isConnected);
        pendingRoots.clear();
        if (!batch.length) return;
        translateGlobalSubtree(batch);
      }, 40);
    });
    for (const target of targets) {
      observer.observe(target, { childList: true, subtree: true, characterData: true });
    }
  }

  async function translateGlobalSubtree(roots) {
    if (!globalLanguage) return;
    const target = globalLanguage;
    const list = Array.isArray(roots) ? roots : [roots];
    globalDynamicActive?.abort();
    const controller = new AbortController();
    globalDynamicActive = controller;
    try {
      await applyGlobalPass(target, list, {
        incremental: true,
        signal: controller.signal,
      });
    } catch {
      // Ignore transient incremental failures so primary UI stays responsive.
    } finally {
      if (globalDynamicActive === controller) globalDynamicActive = null;
    }
  }

  function syncArticleUIForGlobal(targetLanguage, active, statusMessage = "") {
    if (!articleUI) return;
    if (active && [...articleUI.target.options].some((o) => o.value === targetLanguage)) {
      articleUI.target.value = targetLanguage;
    }
    articleUI.updateButtonLabel?.();
    articleUI.start.disabled = false;
    articleUI.reset.hidden = !active;
    articleUI.status.textContent = statusMessage;
  }

  const initialCookieLanguage = readCookieLanguage();

  function hasServerMultilingualContent() {
    return Boolean(
      document.querySelector(
        "main#main :is(.post-list, .lead, .archive, .managed-page, article.reading), [data-entry-lang-link]",
      ),
    );
  }

  function hasServerListingContent() {
    return Boolean(
      !document.querySelector("main#main article.reading, [data-article-translation]") &&
        document.querySelector("main#main :is(.post-list, .lead, .archive, .managed-page)"),
    );
  }

  function reloadWithoutLangParam() {
    const nextURL = new URL(location.href);
    if (nextURL.searchParams.has("lang")) {
      nextURL.searchParams.delete("lang");
      location.assign(nextURL.toString());
    } else {
      location.reload();
    }
  }

  async function setGlobalLanguage(targetLanguage, { persist = true, fromInit = false } = {}) {
    if (!targetLanguage) {
      globalLanguage = "";
      restoreGlobalTranslations();
      clearArticleTranslations();
      if (persist) writeCookieLanguage("");
      syncGlobalSelects("");
      setGlobalStatus("已恢復原文顯示。");
      syncArticleUIForGlobal("", false, "");
      if (
        !fromInit &&
        (new URLSearchParams(location.search).has("lang") ||
          (hasServerUI && (initialCookieLanguage || serverI18n._lang !== "zh-Hant")) ||
          (initialCookieLanguage && hasServerMultilingualContent()))
      ) {
        reloadWithoutLangParam();
      }
      return;
    }
    if (!isSupportedLanguage(targetLanguage)) {
      setGlobalStatus("目前的瀏覽器或裝置不支援這個語言。");
      syncGlobalSelects(globalLanguage);
      return;
    }

    restoreGlobalTranslations();
    clearArticleTranslations();
    globalLanguage = targetLanguage;
    syncGlobalSelects(targetLanguage);
    const persisted = persist ? writeCookieLanguage(targetLanguage) : preferencesAllowed();
    const label = languageLabels[targetLanguage] || targetLanguage;

    // If this page provides a native authored version in targetLanguage, switch directly without external APIs.
    const availableLangs = pageEntryLanguages();
    const authoredNow = currentAuthoredLanguage();
    if (availableLangs.includes(targetLanguage)) {
      if (authoredNow !== targetLanguage && !fromInit) {
        const link = authoredLinkFor(targetLanguage);
        if (link?.href) {
          location.assign(link.href);
          return;
        }
        const nextURL = new URL(location.href);
        nextURL.searchParams.set("lang", targetLanguage);
        location.assign(nextURL.toString());
        return;
      }
      if (authoredNow === targetLanguage) {
        const suffix = persisted ? "，並以 Cookie 記住。" : "。";
        setGlobalStatus(`已載入原生「${label}」版本${suffix}`);
        syncArticleUIForGlobal(targetLanguage, true, "原生語言版本");
        return;
      }
    }

    const local = chineseLocales.has(targetLanguage);

    // Server-rendered UI i18n (all 5 built-in languages): reload cleanly on explicit selection
    // so navigation, hero buttons, filters, sort controls, TOC, and native multilingual entries update immediately.
    if (hasServerUI && !fromInit) {
      if (serverI18n._lang !== targetLanguage || new URLSearchParams(location.search).has("lang")) {
        setGlobalStatus(label);
        if (persisted) {
          reloadWithoutLangParam();
        } else {
          const nextURL = new URL(location.href);
          nextURL.searchParams.set("lang", targetLanguage);
          location.assign(nextURL.toString());
        }
        return;
      }
    }
    if (hasServerUI && fromInit && !local && serverI18n._lang === targetLanguage) {
      const uiNotice =
        targetLanguage === "en"
          ? `Site language: ${label}. Authored translations load automatically when available.`
          : targetLanguage === "ja"
            ? `表示言語：${label}。対応する多言語記事は自動で表示されます。`
            : targetLanguage === "ko"
              ? `표시 언어: ${label}. 다국어 버전이 있는 글은 자동으로 불러옵니다.`
              : `已切換顯示語言（${label}）。`;
      setGlobalStatus(uiNotice);
      return;
    }
    if (
      local &&
      !fromInit &&
      persisted &&
      initialCookieLanguage &&
      !chineseLocales.has(initialCookieLanguage) &&
      hasServerMultilingualContent()
    ) {
      reloadWithoutLangParam();
      return;
    }
    // Prefer server-rendered native multilingual entries on listing/feed/archive pages
    // (such as `/`, board, or category pages) even when the browser also exposes Translator API.
    if (
      !local &&
      !fromInit &&
      persisted &&
      targetLanguage !== initialCookieLanguage &&
      hasServerListingContent()
    ) {
      setGlobalStatus(`正在切換至「${label}」…`);
      reloadWithoutLangParam();
      return;
    }
    if (!local && !nativeTranslation) {
      const suffix = persisted
        ? `已記住偏好語言（${label}）。有提供此語言版本的文章會自動載入；此頁目前僅提供原文版本。`
        : `目前僅提供原文版本；瀏覽器不支援自動翻譯至 ${label}。`;
      setGlobalStatus(suffix);
      syncArticleUIForGlobal("", false, "");
      return;
    }

    const controller = new AbortController();
    globalActive = controller;
    setGlobalStatus(local ? "載入站內簡繁字典…" : "準備瀏覽器翻譯模型…");
    if (articleUI) {
      articleUI.start.disabled = true;
      articleUI.reset.hidden = false;
      articleUI.status.textContent = local ? "載入站內簡繁字典…" : "準備瀏覽器翻譯模型…";
    }

    try {
      const roots = getGlobalRoots();
      const result = await applyGlobalPass(targetLanguage, roots, {
        incremental: false,
        signal: controller.signal,
        onProgress: (msg) => {
          setGlobalStatus(msg);
          if (articleUI) articleUI.status.textContent = msg;
        },
      });
      if (controller.signal.aborted) return;

      attachObserver();
      const label = languageLabels[targetLanguage] || targetLanguage;
      const modeLabel = local
        ? targetLanguage === "zh"
          ? "站内简繁转换"
          : "站內簡繁轉換"
        : targetLanguage === "zh"
          ? "浏览器机器翻译"
          : "瀏覽器機器翻譯";
      const suffix = persisted
        ? targetLanguage === "zh"
          ? "，并以 Cookie 记住。"
          : "，並以 Cookie 記住。"
        : targetLanguage === "zh"
          ? "（目前仅套用此页，未写入 Cookie）。"
          : "（目前僅套用此頁，未寫入 Cookie）。";
      if (result.alreadyTarget || (local && result.changed === 0)) {
        setGlobalStatus(
          targetLanguage === "zh"
            ? `当前页面已是${label}${suffix}`
            : `目前頁面已是${label}${suffix}`,
        );
      } else {
        setGlobalStatus(
          targetLanguage === "zh"
            ? `已套用${label}（${modeLabel}）${suffix}`
            : `已套用${label}（${modeLabel}）${suffix}`,
        );
      }
      syncArticleUIForGlobal(targetLanguage, true, modeLabel);
    } catch (error) {
      if (controller.signal.aborted) return;
      restoreGlobalTranslations();
      if (!local && hasServerMultilingualContent() && persisted) {
        globalLanguage = targetLanguage;
        syncGlobalSelects(targetLanguage);
        setGlobalStatus(`已優先顯示站內「${label}」原生版本。`);
        syncArticleUIForGlobal(targetLanguage, true, "原生語言版本");
        return;
      }
      globalLanguage = "";
      syncGlobalSelects("");
      if (local) setGlobalStatus("簡繁轉換暫時無法載入，請重新整理後再試。");
      else if (error.name === "NotSupportedError")
        setGlobalStatus("目前的瀏覽器或裝置無法使用這組翻譯語言，也可選擇站內簡繁轉換。");
      else setGlobalStatus("翻譯中斷，可再試一次或選擇站內簡繁轉換。");
      syncArticleUIForGlobal("", false, "");
    } finally {
      if (globalActive === controller) {
        globalActive = null;
        if (articleUI) articleUI.start.disabled = false;
      }
    }
  }

  // Persist selected language cookie when clicking inline authored language pills.
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.("[data-entry-lang-link]");
    if (!link) return;
    const lang = link.dataset.entryLangLink || "";
    if (lang === "original") writeCookieLanguage("");
    else if (supportedLanguages.has(lang)) writeCookieLanguage(lang);
  });

  // Initialize global settings controls (in /settings and floating settings dialog).
  // Keep all supported languages selectable so native multilingual entry versions work in every browser.
  for (const select of globalSelects) {
    select.addEventListener("change", () => {
      setGlobalLanguage(select.value, { persist: true });
    });
  }
  for (const form of globalForms) {
    form.addEventListener("submit", (event) => event.preventDefault());
  }

  // Initialize floating-dock quick language switcher.
  if (floatingGroup && floatingToggle && floatingMenu) {
    floatingGroup.hidden = false;
    syncGlobalSelects(globalLanguage);

    floatingToggle.addEventListener("click", (event) => {
      event.preventDefault();
      if (floatingMenu.hidden) openFloatingMenu({ focusOption: false });
      else closeFloatingMenu();
    });
    floatingToggle.addEventListener("keydown", (event) => {
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        openFloatingMenu({ focusOption: true });
      } else if (event.key === "Escape" && !floatingMenu.hidden) {
        event.preventDefault();
        closeFloatingMenu({ focusToggle: true });
      }
    });
    floatingMenu.addEventListener("click", (event) => {
      const option = event.target.closest?.("[data-floating-translation-option]");
      if (!option) return;
      const lang = option.dataset.floatingTranslationOption ?? "";
      closeFloatingMenu({ focusToggle: true });
      setGlobalLanguage(lang, { persist: true });
    });
    floatingMenu.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        closeFloatingMenu({ focusToggle: true });
        return;
      }
      const items = floatingOptions.filter((option) => option.isConnected);
      if (!items.length) return;
      const index = items.indexOf(document.activeElement);
      let next = -1;
      if (event.key === "ArrowDown") next = index < 0 ? 0 : (index + 1) % items.length;
      else if (event.key === "ArrowUp") next = index < 0 ? items.length - 1 : (index - 1 + items.length) % items.length;
      else if (event.key === "Home") next = 0;
      else if (event.key === "End") next = items.length - 1;
      if (next >= 0) {
        event.preventDefault();
        items[next].focus();
      }
    });
    document.addEventListener("click", (event) => {
      if (!floatingMenu.hidden && !floatingGroup.contains(event.target)) {
        closeFloatingMenu();
      }
    });
    document.addEventListener("focusin", (event) => {
      if (!floatingMenu.hidden && !floatingGroup.contains(event.target)) {
        closeFloatingMenu();
      }
    });
  }

  // Initialize per-article menu when on a post page.
  if (articleUI) {
    const {
      body,
      host,
      title,
      roots,
      form,
      menu,
      legacySource,
      target,
      start,
      reset,
      status,
    } = articleUI;

    const detectedLanguage = detectLanguageFromRoots(
      roots,
      articleExcluded,
      body.getAttribute("lang") || title?.getAttribute("lang") || host.getAttribute("lang") || "",
    );
    const sourceLanguage = () => legacySource?.value || detectedLanguage;

    function isChineseConversion() {
      return chineseLocales.has(sourceLanguage()) && chineseLocales.has(target.value);
    }

    function updateButtonLabel() {
      start.textContent = isChineseConversion() ? "轉換" : "翻譯";
    }
    articleUI.updateButtonLabel = updateButtonLabel;

    function restoreArticleTarget() {
      if (!window.HoshikiConsent?.state().preferences) return;
      try {
        const saved = readCookieLanguage() || localStorage.getItem(preferenceKey);
        if ([...target.options].some((option) => option.value === saved)) {
          target.value = saved;
        }
      } catch {}
    }

    let articleAvailable = true;
    if (!nativeTranslation) {
      for (const select of [legacySource, target].filter(Boolean)) {
        for (const option of [...select.options]) {
          if (!chineseLocales.has(option.value)) option.remove();
        }
      }
      if (!chineseLocales.has(sourceLanguage())) articleAvailable = false;
    }

    if (articleAvailable) {
      target.value = sourceLanguage() === "zh-Hant" ? "zh" : "zh-Hant";
      restoreArticleTarget();
      updateButtonLabel();
      form.hidden = false;
      if (menu) {
        menu.hidden = false;
        menu.addEventListener("keydown", (event) => {
          if (event.key !== "Escape" || !menu.open) return;
          menu.open = false;
          menu.querySelector("summary").focus();
        });
        document.addEventListener("click", (event) => {
          if (menu.open && !menu.contains(event.target)) menu.open = false;
        });
      }
      form.addEventListener("change", () => {
        if (globalLanguage) {
          globalLanguage = "";
          restoreGlobalTranslations();
          syncGlobalSelects("");
        }
        clearArticleTranslations();
        updateButtonLabel();
      });
      reset.addEventListener("click", () => {
        if (globalLanguage) {
          setGlobalLanguage("", { persist: true });
        } else {
          clearArticleTranslations();
        }
        start.focus();
      });
      form.addEventListener("submit", async (event) => {
        event.preventDefault();
        if (articleUI.active) return;
        if (globalLanguage) {
          globalLanguage = "";
          restoreGlobalTranslations();
          syncGlobalSelects("");
        }
        clearArticleTranslations();
        const originalLanguage = sourceLanguage();
        const targetLanguage = target.value;
        const local = isChineseConversion();
        if (!local && originalLanguage === targetLanguage) {
          status.textContent = "原文已是這個語言。";
          return;
        }
        const blocks = collectBlocks(roots, articleExcluded);
        if (!blocks.length) {
          status.textContent = "這篇文章沒有可翻譯的文字。";
          return;
        }
        if (window.HoshikiConsent?.state().preferences) {
          try {
            localStorage.setItem(preferenceKey, targetLanguage);
          } catch {}
        }

        const controller = new AbortController();
        articleUI.active = controller;
        const { signal } = controller;
        start.disabled = true;
        reset.hidden = false;
        status.textContent = local ? "載入站內簡繁字典…" : "準備瀏覽器翻譯模型…";
        let session;
        try {
          let convert;
          if (local) {
            convert = await chineseConverter(targetLanguage);
          } else {
            session = await translator.create({
              sourceLanguage: originalLanguage,
              targetLanguage,
              signal,
              monitor(monitor) {
                monitor.addEventListener("downloadprogress", (event) => {
                  if (!signal.aborted && event.total > 0)
                    status.textContent = `下載翻譯模型 ${Math.round((event.loaded / event.total) * 100)}%…`;
                });
              },
            });
            convert = (text) => session.translate(text, { signal });
          }
          const action = local ? "轉換" : "翻譯";
          const pending = [];
          for (const [index, { segments }] of blocks.entries()) {
            if (signal.aborted) return;
            status.textContent = `${action}中（${index + 1}／${blocks.length}）…`;
            const translated = await translateBlock(segments, convert, signal);
            if (signal.aborted) return;
            for (const [part, { node, original, leading, text, trailing }] of segments.entries()) {
              const value = translated[part].trim();
              if (value && value !== text)
                pending.push({ node, original, value: leading + value + trailing });
            }
          }
          if (pending.length) {
            articleUI.replacements = pending;
            for (const { node, value } of articleUI.replacements) node.data = value;
            for (const root of roots)
              root.lang = targetLanguage === "zh" ? "zh-Hans" : targetLanguage;
          }
          status.textContent = local
            ? articleUI.replacements.length
              ? "站內簡繁轉換"
              : "這篇文章沒有需要轉換的文字。"
            : articleUI.replacements.length
              ? "瀏覽器機器翻譯"
              : "譯文與原文相同。";
        } catch (error) {
          if (signal.aborted) return;
          if (local) status.textContent = "簡繁轉換暫時無法載入，請重新整理後再試。";
          else if (error.name === "NotSupportedError")
            status.textContent =
              "目前的瀏覽器或裝置無法使用這組翻譯語言。也可選擇站內簡繁轉換。";
          else status.textContent = "翻譯中斷，可再試一次或選擇站內簡繁轉換。";
        } finally {
          session?.destroy?.();
          if (articleUI.active === controller) {
            articleUI.active = null;
            start.disabled = false;
            reset.hidden = articleUI.replacements.length === 0;
          }
        }
      });
    }
  }

  window.addEventListener("hoshiki:consent", (event) => {
    if (!event.detail?.preferences && globalLanguage) {
      setGlobalStatus("偏好目前只套用此頁，不會記住到下次造訪。");
    }
  });

  // Auto-apply saved global translation preference from URL (?lang=) or cookie on page load.
  const initialURLLang = (() => {
    try {
      const value = new URLSearchParams(location.search).get("lang") || "";
      return supportedLanguages.has(value) ? value : "";
    } catch {
      return "";
    }
  })();
  const activeInitLang = initialURLLang || (preferencesAllowed() ? initialCookieLanguage : "");
  if (activeInitLang && isSupportedLanguage(activeInitLang)) {
    setGlobalLanguage(activeInitLang, { persist: false, fromInit: true });
  }

  window.HoshikiTranslation = Object.freeze({
    getLanguage: () => globalLanguage,
    setLanguage: (lang) => setGlobalLanguage(lang, { persist: true }),
    translateSubtree: (root) => translateGlobalSubtree(root),
  });
})();
