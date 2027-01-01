(() => {
  // Ask automatic darkeners to leave this site's native appearance in charge.
  // Also covers older/custom templates that already load this bootstrap.
  if (!document.head.querySelector('meta[name="darkreader-lock"]')) {
    const lock = document.createElement("meta");
    lock.name = "darkreader-lock";
    document.head.append(lock);
  }
  const _i18n = (() => {
    try { return JSON.parse(document.documentElement.dataset.i18n || "{}"); } catch { return {}; }
  })();
  const tr = (key, fallback) => _i18n[key] || fallback;
  const trf = (key, fallback, ...args) => {
    let i = 0;
    return tr(key, fallback).replace(/%[ds]/g, () => String(args[i++] ?? ""));
  };
  const storageKey = "hoshiki.colorMode";
  const bloomStorageKey = "hoshiki.bloom";
  const bloomRandomCookie = "hoshiki.bloom_random";
  const modes = ["light", "dark", "auto"];
  const blooms = ["astral", "lilac", "rose", "sky", "peach", "mint"];
  const labels = {
    light: tr("appearance_light", "日間"),
    dark: tr("appearance_dark", "夜間"),
    auto: tr("appearance_auto", "跟隨系統"),
  };
  const bloomLabels = {
    astral: tr("bloom_astral", "星穹"),
    lilac: tr("bloom_lilac", "暮紫"),
    rose: tr("bloom_rose", "緋櫻"),
    sky: tr("bloom_sky", "晴空"),
    peach: tr("bloom_peach", "朝霞"),
    mint: tr("bloom_mint", "翠微"),
  };
  const icons = { light: "☀", dark: "☾", auto: "◐" };
  const system = window.matchMedia("(prefers-color-scheme: dark)");
  const root = document.documentElement;
  const frame =
    window.requestAnimationFrame?.bind(window) ||
    ((callback) => setTimeout(callback, 16));
  let mode = "auto";
  let bloom = "";
  let bloomRandom = false;
  let opened = null;
  let sequence = 0;
  let generatedID = 0;
  let rememberAllowed =
    !window.HoshikiConsent || window.HoshikiConsent.state().preferences;

  const sharedPrefs = window.HoshikiConsent?.sharedPrefs?.() || null;
  const sharedThemeCookie = sharedPrefs?.theme_cookie || "";

  function readSharedTheme() {
    if (!sharedThemeCookie || !window.HoshikiConsent?.hasSharedConsent?.()) return "";
    const val = window.HoshikiConsent.readSharedCookie?.(sharedThemeCookie) || "";
    return val === "light" || val === "dark" ? val : "";
  }

  function writeSharedTheme(nextMode) {
    if (!sharedThemeCookie || !rememberAllowed) return;
    if (!window.HoshikiConsent?.ensureSharedConsent?.()) return;
    if (nextMode === "light" || nextMode === "dark") {
      window.HoshikiConsent.writeSharedCookie?.(sharedThemeCookie, nextMode);
    } else {
      window.HoshikiConsent.removeSharedCookie?.(sharedThemeCookie);
    }
  }

  function bloomPersistAllowed() {
    return (
      rememberAllowed &&
      (!sharedPrefs?.consent_cookie ||
        Boolean(window.HoshikiConsent?.hasSharedConsent?.()))
    );
  }

  function sharedCookieDomain() {
    if (sharedPrefs?.cookie_domain) return "";
    const host = location.hostname || "";
    if (host === "hoshiki.moe" || host.endsWith(".hoshiki.moe")) return ".hoshiki.moe";
    return "";
  }

  function readRandomBloomCookie() {
    for (const part of document.cookie.split(";")) {
      const trimmed = part.trim();
      if (trimmed === bloomRandomCookie + "=1") return "1";
      if (trimmed === bloomRandomCookie + "=0") return "0";
    }
    return "";
  }

  function writeRandomBloomCookie(enabled) {
    const domain = sharedCookieDomain();
    const secure = location.protocol === "https:" ? "; Secure" : "";
    const val = enabled ? "1" : "0";
    if (domain) {
      document.cookie = bloomRandomCookie + "=; Path=/; SameSite=Lax; Max-Age=0" + secure;
    }
    document.cookie =
      bloomRandomCookie +
      "=" +
      val +
      "; Path=/; SameSite=Lax; Max-Age=31536000" +
      (domain ? "; Domain=" + domain : "") +
      secure;
  }

  function pickRandomBloom(exclude) {
    const pool = exclude ? blooms.filter((item) => item !== exclude) : blooms;
    const choices = pool.length ? pool : blooms;
    return choices[Math.floor(Math.random() * choices.length)];
  }

  try {
    const sharedTheme = rememberAllowed ? readSharedTheme() : "";
    const saved = localStorage.getItem(storageKey);
    if (rememberAllowed && sharedTheme) mode = sharedTheme;
    else if (rememberAllowed && modes.includes(saved)) mode = saved;
    const savedBloom = localStorage.getItem(bloomStorageKey);
    const randomState = rememberAllowed ? readRandomBloomCookie() : "";
    if (
      rememberAllowed &&
      (randomState === "1" || (randomState === "" && !blooms.includes(savedBloom)))
    ) {
      bloomRandom = true;
      bloom = pickRandomBloom("");
      if (randomState === "" && bloomPersistAllowed()) writeRandomBloomCookie(true);
    } else if (rememberAllowed && blooms.includes(savedBloom)) {
      bloom = savedBloom;
    }
  } catch {}

  function resolvedMode() {
    return mode === "auto" ? (system.matches ? "dark" : "light") : mode;
  }

  function defaultBloomForTheme() {
    const theme = document.body?.dataset?.theme || "";
    if (theme === "celestia") return "astral";
    return "";
  }

  function suppressTransitionsBriefly() {
    root.classList.add("appearance-updating");
    const current = ++sequence;
    frame(() =>
      frame(() => {
        if (current === sequence)
          root.classList.remove("appearance-updating");
      }),
    );
  }

  function renderBloomControls() {
    const active = bloom || defaultBloomForTheme();
    for (const option of document.querySelectorAll("[data-bloom-option]")) {
      option.setAttribute(
        "aria-checked",
        String(option.dataset.bloomOption === active),
      );
    }
    for (const label of document.querySelectorAll("[data-bloom-name]")) {
      label.textContent = active ? bloomLabels[active] || active : "";
    }
    for (const toggle of document.querySelectorAll("[data-bloom-random]")) {
      toggle.setAttribute("aria-checked", String(bloomRandom));
    }
  }

  function applyBloom(suppressTransitions) {
    if (suppressTransitions) suppressTransitionsBriefly();
    if (bloom) root.dataset.bloom = bloom;
    else delete root.dataset.bloom;
    renderBloomControls();
  }

  function selectBloom(value, persist) {
    if (persist) refreshAppearance();
    const canPersist = persist && bloomPersistAllowed();
    if (persist) {
      bloomRandom = false;
      if (canPersist) writeRandomBloomCookie(false);
    }
    bloom = blooms.includes(value) ? value : "";
    if (canPersist) {
      try {
        if (bloom) localStorage.setItem(bloomStorageKey, bloom);
        else localStorage.removeItem(bloomStorageKey);
      } catch {}
    }
    applyBloom(true);
  }

  function toggleRandomBloom(next) {
    refreshAppearance();
    const canPersist = bloomPersistAllowed();
    bloomRandom = Boolean(next);
    if (bloomRandom) {
      bloom = pickRandomBloom(bloom || defaultBloomForTheme());
      if (canPersist) writeRandomBloomCookie(true);
    } else {
      if (canPersist) {
        writeRandomBloomCookie(false);
        if (bloom) {
          try {
            localStorage.setItem(bloomStorageKey, bloom);
          } catch {}
        }
      }
    }
    applyBloom(true);
  }

  function renderControls() {
    for (const trigger of document.querySelectorAll(
      "button[data-color-mode]",
    )) {
      const selector = prepare(trigger);
      trigger.dataset.colorMode = mode;
      const label = trigger.querySelector("[data-color-mode-label]");
      const icon = trigger.querySelector("[data-color-mode-icon]");
      if (label) label.textContent = labels[mode];
      else trigger.textContent = labels[mode];
      if (icon) icon.textContent = icons[mode];
      trigger.setAttribute("aria-label", trf("appearance_aria", "外觀，目前%s", labels[mode]));
      trigger.title = tr("appearance_title", "選擇外觀");
      for (const option of selector.querySelectorAll("[data-color-option]")) {
        option.setAttribute(
          "aria-checked",
          String(option.dataset.colorOption === mode),
        );
      }
    }
    renderBloomControls();
  }

  function apply(suppressTransitions) {
    const resolved = resolvedMode();
    const changed =
      root.dataset.colorMode !== mode || root.dataset.colorScheme !== resolved;
    if (changed && suppressTransitions) suppressTransitionsBriefly();
    root.dataset.colorMode = mode;
    root.dataset.colorScheme = resolved;
    renderControls();
  }

  function select(value, persist) {
    if (persist) refreshAppearance();
    if (!modes.includes(value)) value = "auto";
    mode = value;
    if (persist && rememberAllowed) {
      try {
        localStorage.setItem(storageKey, mode);
      } catch {}
      writeSharedTheme(mode);
    }
    apply(true);
  }

  function readSharedAppearance() {
    if (!rememberAllowed) return;
    let saved, savedBloom;
    try {
      saved = localStorage.getItem(storageKey);
      savedBloom = localStorage.getItem(bloomStorageKey);
    } catch { return; }
    const sharedTheme = readSharedTheme();
    const nextMode = sharedTheme || (modes.includes(saved) ? saved : "auto");
    const modeChanged = nextMode !== mode;
    mode = nextMode;
    if (modeChanged || root.dataset.colorScheme !== resolvedMode()) apply(true);

    const nextRandomState = readRandomBloomCookie();
    if (nextRandomState === "1") {
      if (!bloomRandom) {
        bloomRandom = true;
        if (!bloom) bloom = pickRandomBloom("");
        applyBloom(true);
      } else {
        renderBloomControls();
      }
    } else {
      const randomChanged = bloomRandom !== false;
      bloomRandom = false;
      const nextBloom = blooms.includes(savedBloom) ? savedBloom : "";
      const bloomChanged = nextBloom !== bloom;
      bloom = nextBloom;
      if (bloomChanged || randomChanged) applyBloom(true);
    }
  }

  function refreshAppearance() {
    window.HoshikiConsent?.refresh?.();
    if (window.HoshikiConsent)
      rememberAllowed = window.HoshikiConsent.state().preferences;
    readSharedAppearance();
  }

  function prepare(trigger) {
    let selector = trigger.closest("[data-appearance]");
    if (!selector) {
      selector = document.createElement("div");
      selector.className = "appearance-selector";
      selector.dataset.appearance = "";
      trigger.before(selector);
      selector.append(trigger);
    }
    let menu = selector.querySelector("[data-appearance-menu]");
    if (!menu) {
      menu = document.createElement("div");
      menu.className = "appearance-menu";
      menu.dataset.appearanceMenu = "";
      menu.hidden = true;
      for (const value of modes) {
        const option = document.createElement("button");
        option.type = "button";
        option.dataset.colorOption = value;
        option.textContent = labels[value];
        menu.append(option);
      }
      selector.append(menu);
    }
    if (!menu.id) menu.id = "appearance-menu-" + ++generatedID;
    menu.setAttribute("role", "menu");
    menu.setAttribute("aria-label", tr("appearance_menu", "外觀模式"));
    trigger.type = "button";
    trigger.setAttribute("aria-haspopup", "menu");
    trigger.setAttribute("aria-controls", menu.id);
    trigger.setAttribute("aria-expanded", String(selector === opened));
    for (const option of menu.querySelectorAll("[data-color-option]")) {
      option.type = "button";
      option.setAttribute("role", "menuitemradio");
      option.setAttribute(
        "aria-checked",
        String(option.dataset.colorOption === mode),
      );
      option.tabIndex = -1;
    }
    return selector;
  }

  function close(returnFocus) {
    if (!opened) return;
    const selector = opened;
    opened = null;
    selector.querySelector("[data-appearance-menu]").hidden = true;
    selector.closest(".settings-section, fieldset")?.classList.remove("is-appearance-open");
    const trigger = selector.querySelector("button[data-color-mode]");
    trigger.setAttribute("aria-expanded", "false");
    if (returnFocus || selector.contains(document.activeElement))
      trigger.focus({ preventScroll: true });
  }

  function open(trigger, edge) {
    const selector = prepare(trigger);
    close(false);
    opened = selector;
    selector.querySelector("[data-appearance-menu]").hidden = false;
    selector.closest(".settings-section, fieldset")?.classList.add("is-appearance-open");
    trigger.setAttribute("aria-expanded", "true");
    renderControls();
    const options = [...selector.querySelectorAll("[data-color-option]")];
    const index =
      edge === "first"
        ? 0
        : edge === "last"
          ? options.length - 1
          : options.findIndex((option) => option.dataset.colorOption === mode);
    options[Math.max(0, index)]?.focus({ preventScroll: true });
  }

  if (bloom) root.dataset.bloom = bloom;
  apply(false);
  document.addEventListener("DOMContentLoaded", renderControls, { once: true });
  document.addEventListener("click", (event) => {
    const randomToggle = event.target.closest?.("[data-bloom-random]");
    if (randomToggle) {
      event.preventDefault();
      toggleRandomBloom(!bloomRandom);
      return;
    }
    const bloomOption = event.target.closest?.("[data-bloom-option]");
    if (bloomOption) {
      event.preventDefault();
      selectBloom(bloomOption.dataset.bloomOption, true);
      return;
    }
    const option = event.target.closest?.("[data-color-option]");
    if (option && option.closest("[data-appearance]") === opened) {
      event.preventDefault();
      select(option.dataset.colorOption, true);
      close(true);
      return;
    }
    const trigger = event.target.closest?.("button[data-color-mode]");
    if (trigger) {
      event.preventDefault();
      const selector = prepare(trigger);
      if (selector === opened) close(false);
      else open(trigger);
      return;
    }
    if (opened && !opened.contains(event.target)) close(false);
  });
  document.addEventListener("keydown", (event) => {
    const trigger = event.target.closest?.("button[data-color-mode]");
    if (trigger && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      event.preventDefault();
      open(trigger, event.key === "ArrowDown" ? "first" : "last");
      return;
    }
    if (!opened) return;
    if (event.key === "Escape") {
      event.preventDefault();
      close(true);
      return;
    }
    if (event.key === "Tab") {
      const trigger = opened.querySelector("button[data-color-mode]");
      close(false);
      trigger.focus({ preventScroll: true });
      return;
    }
    const option = event.target.closest?.("[data-color-option]");
    if (!option || !opened.contains(option)) return;
    const options = [...opened.querySelectorAll("[data-color-option]")];
    const current = options.indexOf(option);
    let target;
    if (event.key === "ArrowDown" || event.key === "ArrowRight")
      target = (current + 1) % options.length;
    if (event.key === "ArrowUp" || event.key === "ArrowLeft")
      target = (current - 1 + options.length) % options.length;
    if (event.key === "Home") target = 0;
    if (event.key === "End") target = options.length - 1;
    if (target !== undefined) {
      event.preventDefault();
      options[target].focus();
    }
  });
  document.addEventListener("focusin", (event) => {
    if (opened && !opened.contains(event.target)) close(false);
  });
  window.addEventListener("storage", (event) => {
    if (event.key !== storageKey && event.key !== bloomStorageKey && event.key !== null) return;
    // Storage events can have waited while this page was in the background.
    // Read the current shared value and consent, rather than replaying old data.
    refreshAppearance();
  });
  window.addEventListener("hoshiki:consent", (event) => {
    const allowed = event.detail.preferences;
    const wasAllowed = rememberAllowed;
    rememberAllowed = allowed;
    if (allowed && !wasAllowed && event.detail.source !== "refresh") {
      try {
        localStorage.setItem(storageKey, mode);
        if (bloomRandom) {
          writeRandomBloomCookie(true);
        } else if (bloom) {
          writeRandomBloomCookie(false);
          localStorage.setItem(bloomStorageKey, bloom);
        }
      } catch {}
    }
    if (allowed && event.detail.source === "refresh") readSharedAppearance();
  });
  window.addEventListener("focus", refreshAppearance);
  window.addEventListener("pageshow", refreshAppearance);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refreshAppearance();
  });
  system.addEventListener("change", () => apply(true));
})();
