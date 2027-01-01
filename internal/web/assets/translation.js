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
  const langPromptDismissedKey = "hoshiki.langPromptDismissed";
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
    "[data-translation-controls],[data-global-translation-status],[data-floating-translation-menu],[data-lang-prompt],[translate='no'],[hidden],[aria-hidden='true']";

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

  const sharedPrefs = window.HoshikiConsent?.sharedPrefs?.() || null;
  const sharedLangCookie = sharedPrefs?.language_cookie || "";
  const sharedLangAllowlist =
    Array.isArray(sharedPrefs?.shared_languages) && sharedPrefs.shared_languages.length
      ? new Set(sharedPrefs.shared_languages)
      : null;
  const isPublicOnly = document.documentElement?.dataset?.publicOnly === "1";

  function isSharedLanguage(lang) {
    return !sharedLangAllowlist || sharedLangAllowlist.has(lang);
  }

  function toSharedLangValue(lang) {
    if (lang === "zh-Hant") return "zh-TW";
    if (lang === "zh") return "zh-CN";
    return lang;
  }

  function fromSharedLangValue(value) {
    const lower = String(value || "").trim().toLowerCase().replace(/_/g, "-");
    if (lower === "zh-tw" || lower === "zh-hant") return "zh-Hant";
    if (lower === "zh-cn" || lower === "zh-hans" || lower === "zh") return "zh";
    return supportedLanguages.has(lower) ? lower : "";
  }

  function readHostLanguageCookie() {
    const entry = document.cookie
      .split(";")
      .map((value) => value.trim())
      .find((value) => value.startsWith(cookieName + "="));
    if (!entry) return "";
    try {
      const value = fromSharedLangValue(decodeURIComponent(entry.slice(cookieName.length + 1)));
      return supportedLanguages.has(value) ? value : "";
    } catch {
      return "";
    }
  }

  function readCookieLanguage() {
    if (sharedLangCookie) {
      const consented = window.HoshikiConsent?.hasSharedConsent?.() ?? false;
      if (!consented) return "";
      const hostVal = readHostLanguageCookie();
      if (sharedLangAllowlist && hostVal && !sharedLangAllowlist.has(hostVal)) {
        return hostVal;
      }
      const sharedVal = fromSharedLangValue(window.HoshikiConsent?.readSharedCookie?.(sharedLangCookie) || "");
      if (sharedVal) return sharedVal;
      return hostVal;
    }
    return readHostLanguageCookie();
  }

  function writeCookieLanguage(lang) {
    const secure = location.protocol === "https:" ? "; Secure" : "";
    if (!lang) {
      try {
        document.cookie = `${cookieName}=; Path=/; SameSite=Lax; Max-Age=0${secure}`;
      } catch {}
      if (sharedLangCookie) window.HoshikiConsent?.removeSharedCookie?.(sharedLangCookie);
      try {
        localStorage.removeItem(preferenceKey);
      } catch {}
      return true;
    }
    if (!preferencesAllowed()) return false;
    let stored = false;
    if (sharedLangCookie) {
      window.HoshikiConsent?.ensureSharedConsent?.();
      if (isSharedLanguage(lang)) {
        if (window.HoshikiConsent?.writeSharedCookie?.(sharedLangCookie, toSharedLangValue(lang))) {
          stored = true;
        }
        try {
          document.cookie = `${cookieName}=; Path=/; SameSite=Lax; Max-Age=0${secure}`;
        } catch {}
      } else {
        try {
          document.cookie = `${cookieName}=${encodeURIComponent(lang)}; Path=/; SameSite=Lax; Max-Age=31536000${secure}`;
          stored = true;
        } catch {}
      }
    } else {
      try {
        document.cookie = `${cookieName}=${encodeURIComponent(lang)}; Path=/; SameSite=Lax; Max-Age=31536000${secure}`;
        stored = true;
      } catch {}
    }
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
    const lower = String(tag || "").trim().toLowerCase().replace(/_/g, "-");
    if (!lower) return "";
    if (lower === "zh" || lower.startsWith("zh-")) {
      return classifyChineseTag(lower) || "zh";
    }
    const base = lower.split("-")[0];
    return ["en", "ja", "ko"].includes(base) ? base : "";
  }

  function classifyChineseTag(tag) {
    const parts = tag.split("-");
    if (parts[0] !== "zh") return "";
    const subtags = [];
    for (let i = 1; i < parts.length; i += 1) {
      if (parts[i].length === 1) break;
      subtags.push(parts[i]);
    }
    // BCP-47 script subtags override region subtags (e.g. zh-Hans-TW -> zh).
    if (subtags.includes("hans")) return "zh";
    if (subtags.includes("hant")) return "zh-Hant";
    if (subtags.includes("tw") || subtags.includes("hk") || subtags.includes("mo")) {
      return "zh-Hant";
    }
    if (subtags.includes("cn") || subtags.includes("sg") || subtags.includes("my")) {
      return "zh";
    }
    return "";
  }

  function matchBrowserLanguage(candidates) {
    if (!candidates) return "";
    const normalized = [];
    for (const raw of candidates) {
      const tag = String(raw || "").trim().toLowerCase().replace(/_/g, "-");
      if (tag) normalized.push(tag);
    }
    for (let i = 0; i < normalized.length; i += 1) {
      const tag = normalized[i];
      if (tag === "zh" || tag.startsWith("zh-")) {
        const exact = classifyChineseTag(tag);
        if (exact) return exact;
        // Bare "zh" carries no script hint; look ahead for a specific zh-* tag
        // before defaulting to Simplified Chinese ("zh").
        for (let j = i + 1; j < normalized.length; j += 1) {
          if (normalized[j].startsWith("zh-")) {
            const specific = classifyChineseTag(normalized[j]);
            if (specific) return specific;
          }
        }
        return "zh";
      }
      const base = tag.split("-")[0];
      if (base === "en" || base === "ja" || base === "ko") return base;
    }
    return "";
  }

  function detectBrowserLanguage() {
    const list =
      navigator.languages && navigator.languages.length > 0
        ? navigator.languages
        : navigator.language
          ? [navigator.language]
          : [];
    return matchBrowserLanguage(list);
  }

  function isLangPromptDismissed() {
    try {
      return typeof sessionStorage !== "undefined" && sessionStorage.getItem(langPromptDismissedKey) === "1";
    } catch {
      return false;
    }
  }

  function dismissLangPrompt() {
    try {
      if (typeof sessionStorage !== "undefined") sessionStorage.setItem(langPromptDismissedKey, "1");
    } catch {}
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
  const langPrompt = document.querySelector("[data-lang-prompt]");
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

  function navigateForLanguage(targetLanguage, persisted) {
    if (persisted && !isPublicOnly) {
      reloadWithoutLangParam();
      return;
    }
    const nextURL = new URL(location.href);
    if (targetLanguage) {
      nextURL.searchParams.set("lang", targetLanguage);
    } else {
      nextURL.searchParams.delete("lang");
    }
    location.assign(nextURL.toString());
  }

  function hideLangPrompt({ dismiss = false, restoreFocus = false } = {}) {
    if (dismiss) dismissLangPrompt();
    if (!langPrompt || langPrompt.hidden) return;
    const hadFocus = langPrompt.contains(document.activeElement);
    langPrompt.hidden = true;
    langPrompt.classList.remove("is-floating");
    langPrompt.replaceChildren();
    if (restoreFocus && hadFocus) {
      const main = document.querySelector("main#main") || document.querySelector("main");
      if (main) {
        if (!main.hasAttribute("tabindex")) main.setAttribute("tabindex", "-1");
        main.focus({ preventScroll: true });
      }
    }
  }

  async function setGlobalLanguage(targetLanguage, { persist = true, fromInit = false } = {}) {
    if (!fromInit) hideLangPrompt({ dismiss: true });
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
      const currentQueryLang = new URLSearchParams(location.search).get("lang") || "";
      const needsCleanURL = !isPublicOnly && currentQueryLang !== "";
      const needsQueryLang = isPublicOnly && currentQueryLang !== targetLanguage;
      if (serverI18n._lang !== targetLanguage || needsCleanURL || needsQueryLang) {
        setGlobalStatus(label);
        navigateForLanguage(targetLanguage, persisted);
        return;
      }
    }
    if (
      hasServerUI &&
      fromInit &&
      isPublicOnly &&
      serverI18n._lang !== targetLanguage &&
      !new URLSearchParams(location.search).has("lang")
    ) {
      const nextURL = new URL(location.href);
      nextURL.searchParams.set("lang", targetLanguage);
      location.replace(nextURL.toString());
      return;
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
      navigateForLanguage(targetLanguage, persisted);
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
      navigateForLanguage(targetLanguage, persisted);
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
    hideLangPrompt({ dismiss: true });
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

  function hasScrolledHashTarget() {
    if (!location.hash || location.hash.length <= 1) return false;
    const raw = location.hash.slice(1);
    let id = raw;
    try {
      id = decodeURIComponent(raw);
    } catch {
      id = raw;
    }
    if (!id || id === "main" || id === "page-top") return false;
    const target = document.getElementById(id);
    if (!target) return false;
    return target.getBoundingClientRect().top + (window.scrollY || 0) > 120;
  }

  function currentSiteHeaderHeight() {
    const header = document.querySelector(".site-header");
    if (!header) return 64;
    const rect = header.getBoundingClientRect();
    return rect.height > 0 ? Math.ceil(rect.height) : 64;
  }

  function initLanguagePrompt() {
    if (!langPrompt) return;
    try {
      if (new URLSearchParams(location.search).has("lang")) return;
    } catch {}
    if (readCookieLanguage() || isLangPromptDismissed()) return;

    let copyMap;
    try {
      const parsed = JSON.parse(langPrompt.dataset.copy || "{}");
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return;
      copyMap = parsed;
    } catch {
      return;
    }

    const current =
      langPrompt.dataset.current ||
      serverI18n?._lang ||
      languageCode(document.documentElement.lang) ||
      "zh-Hant";
    const target = detectBrowserLanguage();
    if (!target || target === current || !Object.prototype.hasOwnProperty.call(copyMap, target)) {
      return;
    }
    const copy = copyMap[target];
    if (!copy || !copy.message || !copy.switchLabel) return;

    langPrompt.lang = copy.htmlLang || (target === "zh" ? "zh-Hans" : target);
    langPrompt.setAttribute("aria-label", copy.label || copy.message);

    const svgNS = "http://www.w3.org/2000/svg";
    const globe = document.createElementNS(svgNS, "svg");
    globe.setAttribute("class", "lang-prompt__icon");
    globe.setAttribute("viewBox", "0 0 24 24");
    globe.setAttribute("fill", "none");
    globe.setAttribute("stroke", "currentColor");
    globe.setAttribute("stroke-width", "1.7");
    globe.setAttribute("stroke-linecap", "round");
    globe.setAttribute("stroke-linejoin", "round");
    globe.setAttribute("aria-hidden", "true");
    globe.setAttribute("focusable", "false");
    const circle = document.createElementNS(svgNS, "circle");
    circle.setAttribute("cx", "12");
    circle.setAttribute("cy", "12");
    circle.setAttribute("r", "9");
    const lines = document.createElementNS(svgNS, "path");
    lines.setAttribute(
      "d",
      "M3 12h18M12 3c2.3 2.5 3.5 5.5 3.5 9s-1.2 6.5-3.5 9M12 3c-2.3 2.5-3.5 5.5-3.5 9s1.2 6.5 3.5 9",
    );
    globe.append(circle, lines);

    const text = document.createElement("p");
    text.className = "lang-prompt__text";
    text.textContent = copy.message;

    const actions = document.createElement("div");
    actions.className = "lang-prompt__actions";

    const switchBtn = document.createElement("button");
    switchBtn.type = "button";
    switchBtn.className = "lang-prompt__switch";
    switchBtn.dataset.langPromptSwitch = target;
    switchBtn.textContent = copy.switchLabel;
    switchBtn.addEventListener("click", () => {
      hideLangPrompt({ dismiss: true });
      setGlobalLanguage(target, { persist: true });
    });

    const dismissBtn = document.createElement("button");
    dismissBtn.type = "button";
    dismissBtn.className = "lang-prompt__dismiss";
    dismissBtn.dataset.langPromptDismiss = "";
    dismissBtn.textContent = copy.dismissLabel || "Dismiss";
    dismissBtn.addEventListener("click", () => {
      hideLangPrompt({ dismiss: true, restoreFocus: true });
    });

    langPrompt.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        hideLangPrompt({ dismiss: true, restoreFocus: true });
      }
    });

    const headerHeight = currentSiteHeaderHeight();
    langPrompt.style.setProperty("--hk-lang-header-h", `${headerHeight}px`);
    const shouldFloat = (window.scrollY || 0) > 40 || hasScrolledHashTarget();
    if (shouldFloat) langPrompt.classList.add("is-floating");

    actions.append(switchBtn, dismissBtn);
    langPrompt.replaceChildren(globe, text, actions);
    langPrompt.hidden = false;

    if (!shouldFloat && typeof requestAnimationFrame === "function") {
      requestAnimationFrame(() => {
        if (
          !langPrompt.hidden &&
          (hasScrolledHashTarget() || (window.scrollY || 0) > 40) &&
          langPrompt.getBoundingClientRect().bottom <= currentSiteHeaderHeight()
        ) {
          langPrompt.style.setProperty("--hk-lang-header-h", `${currentSiteHeaderHeight()}px`);
          langPrompt.classList.add("is-floating");
        }
      });
    }
  }

  initLanguagePrompt();

  window.HoshikiTranslation = Object.freeze({
    getLanguage: () => globalLanguage,
    setLanguage: (lang) => setGlobalLanguage(lang, { persist: true }),
    translateSubtree: (root) => translateGlobalSubtree(root),
  });
})();
