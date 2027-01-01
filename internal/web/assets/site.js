const $ = (selector, root = document) => root.querySelector(selector);
const _siteI18n = (() => {
  try { return JSON.parse(document.documentElement?.dataset?.i18n || "{}"); } catch { return {}; }
})();
const tr = (key, fallback) => _siteI18n[key] || fallback;
const trf = (key, fallback, ...args) => {
  let i = 0;
  return tr(key, fallback).replace(/%[ds]/g, () => String(args[i++] ?? ""));
};
const text = (element, value) => {
  if (element) element.textContent = value;
};
const setFormStatus = (element, value, tone = "") => {
  if (!element) return;
  element.textContent = value;
  if (tone) element.dataset.statusTone = tone;
  else delete element.dataset.statusTone;
};

// Core global notification cards & modal dialogs (theme-aware across public, admin & modules).
const HoshikiUI = (() => {
  let dialogQueue = Promise.resolve();
  let idSeq = 0;

  function toastRegion() {
    let region = document.querySelector("[data-admin-toasts], [data-hoshiki-toasts]");
    if (!region && document.body) {
      region = document.createElement("div");
      region.className = "hoshiki-toasts";
      region.dataset.hoshikiToasts = "";
      region.setAttribute("role", "status");
      region.setAttribute("aria-live", "polite");
      region.setAttribute("aria-atomic", "false");
      document.body.append(region);
    }
    return region;
  }

  function notify(message, options = {}) {
    if (typeof options === "string") options = { tone: options };
    const textValue = typeof message === "string" ? message : message?.message || "";
    const titleValue = typeof message === "object" && message !== null ? message.title || "" : options.title || "";
    const tone = ["info", "success", "warning", "error"].includes(options.tone) ? options.tone : "info";
    const timeout = typeof options.timeout === "number" ? options.timeout : tone === "error" ? 8000 : 4000;
    const action = options.action && typeof options.action.onClick === "function" ? options.action : null;
    const region = toastRegion();
    if (!region || (!textValue && !titleValue)) return { dismiss() {} };

    const card = document.createElement("div");
    card.className = "hoshiki-toast hoshiki-toast--" + tone + " hk-toast hk-toast--" + tone;
    card.dataset.hoshikiToast = tone;
    if (tone === "error" || tone === "warning") card.setAttribute("role", "alert");

    const dot = document.createElement("span");
    dot.className = "hoshiki-toast__dot";
    dot.setAttribute("aria-hidden", "true");

    const content = document.createElement("div");
    content.className = "hoshiki-toast__content";
    if (titleValue) {
      const heading = document.createElement("p");
      heading.className = "hoshiki-toast__title";
      heading.textContent = titleValue;
      content.append(heading);
    }
    if (textValue) {
      const body = document.createElement("p");
      body.className = "hoshiki-toast__text hk-toast__text";
      body.textContent = textValue;
      content.append(body);
    }
    if (action) {
      const actions = document.createElement("div");
      actions.className = "hoshiki-toast__actions";
      const actBtn = document.createElement("button");
      actBtn.type = "button";
      actBtn.className = "hoshiki-toast__action";
      actBtn.textContent = action.label || "查看";
      actBtn.addEventListener("click", () => {
        dismiss();
        action.onClick();
      });
      actions.append(actBtn);
      content.append(actions);
    }

    let timerId = 0;
    let dismissed = false;
    function dismiss() {
      if (dismissed) return;
      dismissed = true;
      clearTimeout(timerId);
      card.remove();
    }

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "hoshiki-toast__close";
    closeBtn.setAttribute("aria-label", "關閉通知");
    closeBtn.textContent = "×";
    closeBtn.addEventListener("click", dismiss);

    card.append(dot, content, closeBtn);
    region.append(card);
    while (region.children.length > 4) region.firstElementChild.remove();

    function schedule() {
      if (timeout > 0 && !dismissed) {
        clearTimeout(timerId);
        timerId = setTimeout(dismiss, timeout);
      }
    }
    card.addEventListener("mouseenter", () => clearTimeout(timerId));
    card.addEventListener("mouseleave", schedule);
    card.addEventListener("focusin", () => clearTimeout(timerId));
    card.addEventListener("focusout", schedule);
    schedule();

    return { dismiss };
  }

  function toast(message, tone = "info", options = {}) {
    return notify(message, { ...options, tone });
  }

  function normalizeDialogInput(kind, input, extra) {
    const opts =
      typeof input === "string"
        ? typeof extra === "object" && extra !== null
          ? { ...extra, message: input }
          : { message: input }
        : { ...(input || {}) };
    const extraDefault = typeof extra === "object" && extra !== null ? extra.defaultValue : extra;
    const tone = ["default", "info", "warning", "danger"].includes(opts.tone) ? opts.tone : "default";
    const defaultTitle =
      kind === "prompt"
        ? "輸入內容"
        : kind === "alert"
          ? tone === "danger"
            ? "注意"
            : "提示"
          : tone === "danger"
            ? "請確認操作"
            : "請確認";
    return {
      title: opts.title || defaultTitle,
      message: opts.message || "",
      detail: opts.detail || "",
      tone,
      confirmLabel: opts.confirmLabel || (kind === "alert" ? "我知道了" : "確定"),
      cancelLabel: opts.cancelLabel || "取消",
      defaultValue: opts.defaultValue !== undefined ? String(opts.defaultValue) : extraDefault !== undefined ? String(extraDefault) : "",
      placeholder: opts.placeholder || "",
    };
  }

  function openDialog(kind, input, extraDefault) {
    const opts = normalizeDialogInput(kind, input, extraDefault);
    const run = () =>
      new Promise((resolve) => {
        if (typeof document === "undefined" || !document?.body) {
          resolve(kind === "confirm" ? false : kind === "prompt" ? null : undefined);
          return;
        }
        const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        const seq = ++idSeq;
        const titleID = "hoshiki-dialog-title-" + seq;
        const descID = "hoshiki-dialog-desc-" + seq;

        const dialog = document.createElement("dialog");
        dialog.className = "hoshiki-dialog hoshiki-dialog--" + kind + " hoshiki-dialog--" + opts.tone;
        dialog.dataset.hoshikiDialog = kind;
        dialog.dataset.hoshikiDialogTone = opts.tone;
        dialog.setAttribute("role", kind === "prompt" ? "dialog" : "alertdialog");
        dialog.setAttribute("aria-modal", "true");
        dialog.setAttribute("aria-labelledby", titleID);
        if (opts.message) dialog.setAttribute("aria-describedby", descID);

        const head = document.createElement("header");
        head.className = "hoshiki-dialog__head";
        const heading = document.createElement("h2");
        heading.id = titleID;
        heading.className = "hoshiki-dialog__title";
        heading.textContent = opts.title;
        const closeIcon = document.createElement("button");
        closeIcon.type = "button";
        closeIcon.className = "hoshiki-dialog__btn hoshiki-dialog__btn--icon";
        closeIcon.setAttribute("aria-label", "關閉對話框");
        closeIcon.dataset.hoshikiDialogCancel = "";
        closeIcon.textContent = "×";
        head.append(heading, closeIcon);

        const body = document.createElement("div");
        body.className = "hoshiki-dialog__body";
        if (opts.message) {
          const messageNode = document.createElement("p");
          messageNode.id = descID;
          messageNode.className = "hoshiki-dialog__message";
          messageNode.textContent = opts.message;
          body.append(messageNode);
        }
        if (opts.detail) {
          const detailNode = document.createElement("p");
          detailNode.className = "hoshiki-dialog__detail";
          detailNode.textContent = opts.detail;
          body.append(detailNode);
        }

        let inputEl = null;
        if (kind === "prompt") {
          inputEl = document.createElement("input");
          inputEl.type = "text";
          inputEl.className = "hoshiki-dialog__input";
          inputEl.dataset.hoshikiDialogInput = "";
          inputEl.value = opts.defaultValue;
          if (opts.placeholder) inputEl.placeholder = opts.placeholder;
          inputEl.setAttribute("aria-label", opts.message || opts.title);
          body.append(inputEl);
        }

        const foot = document.createElement("footer");
        foot.className = "hoshiki-dialog__foot";
        let cancelBtn = null;
        if (kind !== "alert") {
          cancelBtn = document.createElement("button");
          cancelBtn.type = "button";
          cancelBtn.className = "hoshiki-dialog__btn hoshiki-dialog__btn--cancel";
          cancelBtn.dataset.hoshikiDialogCancel = "";
          cancelBtn.textContent = opts.cancelLabel;
          foot.append(cancelBtn);
        }

        const confirmBtn = document.createElement("button");
        confirmBtn.type = "button";
        confirmBtn.className = "hoshiki-dialog__btn hoshiki-dialog__btn--confirm";
        confirmBtn.dataset.hoshikiDialogConfirm = "";
        confirmBtn.textContent = opts.confirmLabel;
        foot.append(confirmBtn);

        dialog.append(head, body, foot);
        document.body.append(dialog);

        let settled = false;
        function finish(accepted) {
          if (settled) return;
          settled = true;
          const result = kind === "confirm" ? Boolean(accepted) : kind === "prompt" ? (accepted ? inputEl.value : null) : undefined;
          try {
            if (dialog.open) dialog.close();
          } catch {}
          dialog.remove();
          if (previousFocus && previousFocus.isConnected) {
            try { previousFocus.focus({ preventScroll: true }); } catch {}
          }
          resolve(result);
        }

        confirmBtn.addEventListener("click", () => finish(true));
        cancelBtn?.addEventListener("click", () => finish(false));
        closeIcon.addEventListener("click", () => finish(false));
        dialog.addEventListener("cancel", (event) => {
          event.preventDefault();
          finish(false);
        });
        dialog.addEventListener("close", () => finish(false));
        dialog.addEventListener("click", (event) => {
          if (event.target === dialog) finish(false);
        });
        inputEl?.addEventListener("keydown", (event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            finish(true);
          }
        });

        try {
          if (typeof dialog.showModal === "function") dialog.showModal();
          else dialog.setAttribute("open", "");
        } catch {
          dialog.setAttribute("open", "");
        }

        if (inputEl) {
          inputEl.focus({ preventScroll: true });
          inputEl.select?.();
        } else if (opts.tone === "danger" && cancelBtn) {
          cancelBtn.focus({ preventScroll: true });
        } else {
          confirmBtn.focus({ preventScroll: true });
        }

        document.dispatchEvent(
          new CustomEvent("hoshiki:dialog-open", {
            detail: { kind, dialog, title: opts.title, message: opts.message, tone: opts.tone, defaultValue: opts.defaultValue },
          }),
        );
      });

    const next = dialogQueue.then(run, run);
    dialogQueue = next.then(() => undefined, () => undefined);
    return next;
  }

  return {
    notify,
    toast,
    confirm: (input, options) => openDialog("confirm", input, options),
    prompt: (input, defaultValue = "") => openDialog("prompt", input, defaultValue),
    alert: (input, options) => openDialog("alert", input, options),
  };
})();
window.HoshikiUI = HoshikiUI;
let identity = null;
let identityRequest = null;

async function loadIdentity() {
  if (identity) return identity;
  identityRequest ||= api("/api/v1/me")
    .catch(() => ({ authenticated: false, unavailable: true }))
    .then((result) => (identity = result));
  return identityRequest;
}
const notificationToken = (() => {
  if (!document.querySelector("#notification-page")) return "";
  const token = location.hash.slice(1);
  if (token)
    history.replaceState(null, "", location.pathname + location.search);
  return token;
})();

async function api(url, { method = "GET", body, key, ...options } = {}) {
  const headers = { ...options.headers };
  if (identity?.csrf_token) headers["X-CSRF-Token"] = identity.csrf_token;
  if (key) headers["Idempotency-Key"] = key;
  if (body && !(body instanceof FormData)) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(body);
  }
  let response;
  try {
    response = await fetch(url, {
      ...options,
      method,
      headers,
      body,
      credentials: "same-origin",
    });
  } catch (error) {
    if (error?.name === "AbortError") throw error;
    throw new Error("網路連線失敗，請檢查連線後再試。");
  }
  if (response.status === 401)
    document.dispatchEvent(new CustomEvent("hoshiki:unauthorized", { detail: { url } }));
  if (response.status === 204) return null;
  let data;
  try {
    data = await response.json();
  } catch {
    const error = new Error("伺服器回應無法確認，請稍後重試。");
    error.status = response.status;
    throw error;
  }
  if (!response.ok) {
    const error = new Error(
      data.error?.message || "目前無法完成操作，請稍後重試。",
    );
    error.status = response.status;
    throw error;
  }
  return data;
}

function readDraft(key) {
  try {
    const saved = JSON.parse(sessionStorage.getItem(key));
    if (saved && Date.now() - saved.time < 86400000) return saved;
    sessionStorage.removeItem(key);
  } catch {}
  return null;
}

function writeDraft(key, value) {
  try {
    sessionStorage.setItem(key, JSON.stringify({ ...value, time: Date.now() }));
    return true;
  } catch {
    return false;
  }
}

function removeDraft(key) {
  try {
    sessionStorage.removeItem(key);
  } catch {}
}

const mutationJournals = new Map();

async function mutate(url, { method = "POST", body, slot, ...options } = {}) {
  const owner = identity?.member_id || "visitor";
  const storageKey = "hoshiki:" + location.origin + ":mutations:" + owner;
  if (!mutationJournals.has(owner)) {
    const saved = readDraft(storageKey);
    mutationJournals.set(
      owner,
      (saved?.items || []).filter(
        (item) => Date.now() - item.created < 86400000,
      ),
    );
  }
  const items = mutationJournals.get(owner);
  const form = body instanceof FormData;
  const description = form
    ? [...body.entries()].map(([name, value]) => [
        name,
        typeof value === "string"
          ? value
          : [value.name, value.size, value.lastModified],
      ])
    : body;
  const operation =
    slot || method + " " + url + " " + JSON.stringify(description);
  let pending = items.find((item) => item.operation === operation);
  if (!pending) {
    pending = {
      operation,
      key: crypto.randomUUID(),
      created: Date.now(),
      form,
      body: form ? null : JSON.parse(JSON.stringify(body ?? null)),
    };
    items.push(pending);
    writeDraft(storageKey, { items });
  }
  function clearPending() {
    const index = items.indexOf(pending);
    if (index !== -1) items.splice(index, 1);
    if (items.length) writeDraft(storageKey, { items });
    else removeDraft(storageKey);
  }
  try {
    const result = await api(url, {
      ...options,
      method,
      body: form ? body : pending.body,
      key: pending.key,
    });
    clearPending();
    return result;
  } catch (error) {
    if (error.status >= 400 && error.status < 500 && error.status !== 429)
      clearPending();
    throw error;
  }
}

// Signs out of this site. When the identity provider can end its own session
// too, the browser continues there and the provider sends it back to
// `returnTo`; otherwise it goes to `returnTo` directly.
async function signOut(returnTo, beforeLeave = () => {}) {
  const here = location.pathname + location.search + location.hash;
  const result = await mutate("/auth/logout", {
    method: "POST",
    body: { return: returnTo },
  });
  beforeLeave();
  if (result?.end_session_url) location.assign(result.end_session_url);
  else if (returnTo === here) location.reload();
  else location.assign(returnTo);
}

function button(label, action, className = "secondary") {
  const element = document.createElement("button");
  element.type = "button";
  element.className = className;
  element.textContent = label;
  element.addEventListener("click", action);
  return element;
}

function download(name, value) {
  const link = document.createElement("a");
  const url = URL.createObjectURL(
    new Blob([value], { type: "text/plain;charset=utf-8" }),
  );
  link.href = url;
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const visitorPreferenceKey = "hoshiki.readingPreferences";
const readingLabels = {
  comment_order: {
    oldest: tr("settings_ord_oldest", "最早在前"),
    newest: tr("settings_ord_newest", "最新在前"),
  },
  links_sort: {
    order: tr("friends_sort_order", "預設順序"),
    name: tr("friends_sort_name", "名稱"),
    created: tr("friends_sort_created", "加入時間"),
    category: tr("friends_sort_cat", "分類"),
    random: tr("friends_sort_random", "隨機"),
  },
  links_direction: {
    asc: tr("sort_asc", "升序"),
    desc: tr("sort_desc", "降序"),
  },
};
let readingPolicy = null;
let readingPolicyRequest = null;
let effectiveReading = null;
const originalLinkRel = new WeakMap();
let temporaryReadingPreferences = {};
let rememberedPreferencesAllowed =
  !window.HoshikiConsent || window.HoshikiConsent.state().preferences;

function preferenceStorageAllowed() {
  window.HoshikiConsent?.refresh?.();
  return !window.HoshikiConsent || window.HoshikiConsent.state().preferences;
}

function thirdPartyAvatarsAllowed() {
  return (
    !window.HoshikiConsent || window.HoshikiConsent.state().third_party_avatars
  );
}

function initializeConsentUI() {
  const consent = window.HoshikiConsent;
  if (!consent) return;
  const form = $("#cookie-preferences-form");
  const formStatus = $("#cookie-preferences-status");
  let card = null;
  if (
    !consent.sharedPrefs?.()?.disable_consent_banner &&
    !consent.state().decided &&
    (!form || form.closest("[data-settings-dialog]")) &&
    !$("#admin-gate") &&
    !$("#notification-page")
  ) {
    card = document.createElement("section");
    card.className = "cookie-card";
    card.setAttribute("role", "region");
    card.setAttribute("aria-labelledby", "cookie-card-title");
    const title = document.createElement("h2");
    title.id = "cookie-card-title";
    title.textContent = tr("consent_title", "Cookie 與偏好");
    const description = document.createElement("p");
    description.textContent = tr(
      "consent_body",
      "本站以必要 Cookie 維持登入，並預設記住你的外觀、閱讀偏好與顯示由本站代理快取的頭像。",
    );
    const actions = document.createElement("div");
    actions.className = "form-actions";
    actions.append(
      button(tr("consent_ok", "知道了"), () =>
        consent.update({ preferences: true, third_party_avatars: true }),
      ),
    );
    actions.append(
      button(
        tr("consent_essential", "只用必要項目"),
        () =>
          consent.update({ preferences: false, third_party_avatars: false }),
        "secondary",
      ),
    );
    const settings = document.createElement("a");
    settings.href = "/settings#privacy";
    settings.dataset.settingsOpen = "";
    settings.textContent = tr("consent_adjust", "調整選項");
    const privacy = document.createElement("a");
    privacy.href = "/privacy";
    privacy.textContent = tr("consent_privacy", "資料使用說明");
    const links = document.createElement("div");
    links.className = "cookie-card-links";
    links.append(settings, privacy);
    card.append(title, description, actions, links);
    document.body.append(card);
  }
  function show(state) {
    if (state.decided) card?.remove();
    if (form) {
      form.elements.namedItem("preferences").checked = state.preferences;
      form.elements.namedItem("third_party_avatars").checked =
        state.third_party_avatars;
    }
  }
  show(consent.state());
  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    consent.update({
      preferences: form.elements.namedItem("preferences").checked,
      third_party_avatars: form.elements.namedItem("third_party_avatars")
        .checked,
    });
    text(formStatus, tr("settings_cookie_saved", "Cookie 選擇已更新。"));
  });
  window.addEventListener("hoshiki:consent", (event) => {
    const allowed = event.detail.preferences;
    if (allowed && !rememberedPreferencesAllowed && event.detail.source !== "refresh")
      saveReadingPreferences(temporaryReadingPreferences);
    rememberedPreferencesAllowed = allowed;
    show(event.detail);
    const readingStatus = $("#visitor-settings-status");
    if (readingStatus)
      text(
        readingStatus,
        allowed
          ? tr("settings_saved_auto_full", "閱讀偏好會自動保存。")
          : tr("settings_page_only_next", "偏好目前只套用此頁，不會記住到下次造訪。"),
      );
  });
}

function savedReadingPreferences() {
  if (!preferenceStorageAllowed()) return { ...temporaryReadingPreferences };
  let value = null;
  try {
    value = JSON.parse(localStorage.getItem(visitorPreferenceKey));
  } catch {}
  if (!value) {
    const cookie = document.cookie
      .split(";")
      .map((item) => item.trim())
      .find((item) => item.startsWith("hoshiki.preferences="));
    if (cookie) {
      try {
        value = JSON.parse(
          decodeURIComponent(cookie.slice("hoshiki.preferences=".length)),
        );
      } catch {}
    }
  }
  return value && typeof value === "object" && !Array.isArray(value)
    ? value
    : {};
}

function permittedPreferences(policy, saved) {
  const clean = {};
  if (
    policy.allow_external_target_override === true &&
    typeof saved.open_external_new_tab === "boolean"
  )
    clean.open_external_new_tab = saved.open_external_new_tab;
  if (policy.allowed_comment_orders.includes(saved.comment_order))
    clean.comment_order = saved.comment_order;
  if (policy.allowed_links_sorts.includes(saved.links_sort))
    clean.links_sort = saved.links_sort;
  if (
    policy.allow_links_direction_override === true &&
    ["asc", "desc"].includes(saved.links_direction)
  )
    clean.links_direction = saved.links_direction;
  if (
    policy.allow_links_category_filter === true &&
    typeof saved.links_category === "string" &&
    saved.links_category.length <= 120
  )
    clean.links_category = saved.links_category;
  return clean;
}

function resolveReadingPreferences(policy, saved = savedReadingPreferences()) {
  const allowed = permittedPreferences(policy, saved);
  return {
    open_external_new_tab: policy.open_external_new_tab,
    comment_order: policy.comment_order,
    links_sort: policy.links_sort,
    links_direction: policy.links_direction,
    links_category: "",
    ...allowed,
  };
}

function saveReadingPreferences(value) {
  temporaryReadingPreferences = { ...value };
  if (!preferenceStorageAllowed()) return false;
  const serialized = JSON.stringify(value);
  const present = Object.keys(value).length > 0;
  let stored = false;
  try {
    if (present) localStorage.setItem(visitorPreferenceKey, serialized);
    else localStorage.removeItem(visitorPreferenceKey);
    stored = true;
  } catch {}
  try {
    document.cookie =
      "hoshiki.preferences=" +
      (present ? encodeURIComponent(serialized) : "") +
      "; Path=/; SameSite=Lax; Max-Age=" +
      (present ? "31536000" : "0") +
      (location.protocol === "https:" ? "; Secure" : "");
    stored =
      stored || document.cookie.includes("hoshiki.preferences=") || !present;
  } catch {}
  return stored;
}

function validReadingPolicy(value) {
  return (
    value &&
    typeof value.open_external_new_tab === "boolean" &&
    ["oldest", "newest"].includes(value.comment_order) &&
    Array.isArray(value.allowed_comment_orders) &&
    ["order", "name", "created", "category", "random"].includes(value.links_sort) &&
    ["asc", "desc"].includes(value.links_direction) &&
    Array.isArray(value.allowed_links_sorts)
  );
}

async function loadReadingPolicy(force = false) {
  if (readingPolicyRequest && !force) return readingPolicyRequest;
  readingPolicyRequest = (async () => {
    const value = await api("/api/v1/reading-settings");
    if (!validReadingPolicy(value)) throw new Error("閱讀設定暫時無法使用。");
    readingPolicy = value;
    const saved = savedReadingPreferences();
    const clean = permittedPreferences(value, saved);
    saveReadingPreferences(clean);
    effectiveReading = resolveReadingPreferences(value, clean);
    applyExternalLinks();
    return value;
  })();
  try {
    return await readingPolicyRequest;
  } catch (error) {
    readingPolicyRequest = null;
    throw error;
  }
}

function applyExternalLinks(root = document) {
  if (!effectiveReading) return;
  if (document.body?.hasAttribute("data-admin-app") && !root.closest?.("#preview-content")) return;
  for (const link of root.querySelectorAll("a[href]")) {
    let url;
    try {
      url = new URL(link.getAttribute("href"), location.href);
    } catch {
      continue;
    }
    if (
      !["https:", "http:"].includes(url.protocol) ||
      url.origin === location.origin
    )
      continue;
    if (!originalLinkRel.has(link))
      originalLinkRel.set(link, link.getAttribute("rel") || "");
    if (effectiveReading.open_external_new_tab) {
      link.target = "_blank";
      const tokens = new Set(
        originalLinkRel.get(link).split(/\s+/).filter(Boolean),
      );
      tokens.add("noopener");
      tokens.add("noreferrer");
      link.rel = [...tokens].join(" ");
    } else {
      link.removeAttribute("target");
      if (originalLinkRel.get(link))
        link.setAttribute("rel", originalLinkRel.get(link));
      else link.removeAttribute("rel");
    }
  }
}

function initializeSettingsDialog() {
  const dialog = $("[data-settings-dialog]");
  if (!dialog || typeof dialog.showModal !== "function") return;
  const close = dialog.querySelector("[data-settings-close]");
  let opener = null;
  let initialization = null;
  function initialize() {
    initialization ||= (async () => {
      await visitorReadingSettings();
      await loadIdentity();
      await visitorAccountSettings();
    })().catch(() => {
      text($("#visitor-account-status"), tr("settings_acct_partial_err", "設定暫時無法完整載入，閱讀偏好仍可使用。"));
    });
    return initialization;
  }
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.("[data-settings-open]");
    if (!link || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey)
      return;
    event.preventDefault();
    if (dialog.open) return;
    opener = link;
    dialog.showModal();
    document.documentElement.classList.add("settings-dialog-open");
    const section = new URL(link.href, location.href).hash === "#privacy"
      ? dialog.querySelector("[data-settings-privacy]")
      : null;
    if (section) section.scrollIntoView?.({ block: "start" });
    else dialog.querySelector(".settings-dialog-content").scrollTop = 0;
    close.focus({ preventScroll: true });
    initialize();
  });
  close.addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => {
    document.documentElement.classList.remove("settings-dialog-open");
    const returnFocus = opener?.isConnected ? opener : $(".floating-controls [data-settings-open]");
    returnFocus?.focus({ preventScroll: true });
    opener = null;
  });
}

let codeCopyModule;
function initializeCodeCopy(root = document) {
  if (!root.querySelector("pre") && !root.matches?.("pre")) return;
  codeCopyModule ||= import("/assets/code-copy.js");
  return codeCopyModule.then(({ initialize }) => initialize(root)).catch(() => {
    codeCopyModule = null;
  });
}

function initializeNavGroups() {
  const groups = [...document.querySelectorAll("details[data-nav-group]")];
  if (!groups.length) return;
  const closeOthers = (active) => {
    for (const group of groups) {
      if (group !== active) group.open = false;
    }
  };
  for (const group of groups) {
    const summary = group.querySelector("summary");
    const menu = group.querySelector(".nav-group-menu");
    group.addEventListener("toggle", () => {
      if (group.open) closeOthers(group);
    });
    group.addEventListener("keydown", (event) => {
      if (event.key === "Escape" && group.open) {
        event.preventDefault();
        group.open = false;
        summary?.focus({ preventScroll: true });
        return;
      }
      if (!menu) return;
      const items = [...menu.querySelectorAll("a[href]")];
      if (!items.length) return;
      if (event.target === summary && event.key === "ArrowDown") {
        event.preventDefault();
        group.open = true;
        items[0].focus();
        return;
      }
      const index = items.indexOf(document.activeElement);
      if (index < 0) return;
      let next = -1;
      if (event.key === "ArrowDown") next = (index + 1) % items.length;
      else if (event.key === "ArrowUp") next = (index - 1 + items.length) % items.length;
      else if (event.key === "Home") next = 0;
      else if (event.key === "End") next = items.length - 1;
      if (next >= 0) {
        event.preventDefault();
        items[next].focus();
      }
    });
  }
  document.addEventListener("click", (event) => {
    for (const group of groups) {
      if (group.open && !group.contains(event.target)) group.open = false;
    }
  });
  document.addEventListener("focusin", (event) => {
    for (const group of groups) {
      if (group.open && !group.contains(event.target)) group.open = false;
    }
  });
}

// The sticky header and the floating controls follow the reading position:
// .is-scrolled shows the header surface once the page moves under it,
// --site-header-height keeps anchors and the outline clear of the bar, the
// home page returns its name to the bar after the masthead leaves the view,
// and the back-to-top control waits until there is somewhere to return from.
function initializePageChrome() {
  const root = document.documentElement;
  const header = document.querySelector("body > .site-header");
  const floating = document.querySelector(".floating-controls");
  if (!header && !floating) return;
  const masthead = header && document.querySelector(".has-masthead .masthead-title");
  let headerHeight = 0;
  let scrolled = null;
  let nearTop = null;
  let brand = null;
  const update = () => {
    const offset = window.scrollY || root.scrollTop || 0;
    const moved = offset > 2;
    if (header && moved !== scrolled) {
      scrolled = moved;
      header.classList.toggle("is-scrolled", moved);
    }
    const near = offset < Math.min(480, window.innerHeight * 0.6);
    if (floating && near !== nearTop) {
      nearTop = near;
      floating.toggleAttribute("data-near-top", near);
    }
    const passed = !!masthead && masthead.getBoundingClientRect().bottom <= headerHeight;
    if (masthead && passed !== brand) {
      brand = passed;
      header.classList.toggle("shows-brand", passed);
    }
  };
  const measure = () => {
    if (!header) return;
    const position = getComputedStyle(header).position;
    headerHeight = position === "sticky" || position === "fixed"
      ? Math.ceil(header.getBoundingClientRect().height) : 0;
    root.style.setProperty("--site-header-height", headerHeight + "px");
  };
  measure();
  update();
  window.addEventListener("scroll", update, { passive: true });
  window.addEventListener("resize", update, { passive: true });
  // Older theme templates put #page-top on the header itself. A sticky
  // target never leaves the view, so "back to top" scrolls explicitly there.
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.('a[href="#page-top"]');
    const target = document.getElementById("page-top");
    if (!link || !target || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    if (!["sticky", "fixed"].includes(getComputedStyle(target).position)) return;
    event.preventDefault();
    window.scrollTo({ top: 0 });
    target.focus({ preventScroll: true });
  });
  if (!header) return;
  if (typeof ResizeObserver === "function") new ResizeObserver(measure).observe(header);
  else window.addEventListener("resize", measure, { passive: true });
  // A long navigation row scrolls sideways on narrow screens; keep the
  // current page in view without moving the document, and mark the ends
  // that still hide links so they can fade out.
  const nav = header.querySelector(".site-nav");
  if (!nav) return;
  const current = nav.querySelector('[aria-current="page"], .is-current');
  if (current && nav.scrollWidth > nav.clientWidth + 1) {
    const frame = nav.getBoundingClientRect();
    const box = current.getBoundingClientRect();
    if (box.left < frame.left || box.right > frame.right)
      nav.scrollLeft += box.left - frame.left - (frame.width - box.width) / 2;
  }
  const edges = () => {
    const rest = nav.scrollWidth - nav.clientWidth;
    const start = rest > 1 && nav.scrollLeft > 1;
    const end = rest > 1 && nav.scrollLeft < rest - 1;
    const state = start && end ? "both" : start ? "start" : end ? "end" : "";
    if (state) nav.dataset.overflow = state;
    else delete nav.dataset.overflow;
  };
  edges();
  nav.addEventListener("scroll", edges, { passive: true });
  window.addEventListener("resize", edges, { passive: true });
}

function initializeSectionShare() {
  if (!document.querySelector(".prose")) return;
  let toast = null;
  let hideTimer = null;
  const showToast = (message) => {
    if (!toast) {
      toast = document.createElement("p");
      toast.className = "reader-toast";
      toast.dataset.readerToast = "";
      toast.setAttribute("role", "status");
      toast.setAttribute("aria-live", "polite");
      toast.hidden = true;
      document.body.append(toast);
    }
    toast.textContent = message;
    toast.hidden = false;
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => {
      if (toast) toast.hidden = true;
    }, 2400);
  };
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.(".prose a.heading-text-link, .prose a.heading-permalink");
    if (!link || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    const href = link.getAttribute("href");
    if (!href || !href.startsWith("#")) return;
    let targetURL;
    try {
      targetURL = new URL(href, location.href).href;
    } catch {
      return;
    }
    if (typeof navigator.clipboard?.writeText !== "function") return;
    navigator.clipboard.writeText(targetURL).then(() => showToast("已複製章節連結")).catch(() => {});
  });
}

function hydrateHeaderAccount() {
  const link = $("[data-header-account]");
  if (!link || !identity) return;
  if (identity.authenticated) {
    const label = "我的帳號：" + (identity.display_name || "已登入");
    link.href = "/account";
    link.setAttribute("aria-label", label);
    link.title = label;
    link.classList.add("is-signed-in");
    link.replaceChildren(
      createCommentAvatar(identity.display_name || "你", identity.avatar_url),
    );
  } else if (identity.login_available === false) {
    link.hidden = true;
  } else if (identity.unavailable) {
    link.href = "/account";
    link.setAttribute("aria-label", "我的帳號");
    link.title = "我的帳號";
    link.classList.remove("is-signed-in");
  } else {
    const onAccount = location.pathname === "/account" || location.pathname === "/account/";
    if (!onAccount) {
      link.href =
        "/login?" +
        new URLSearchParams({
          return: location.pathname + location.search + location.hash,
        });
    }
    link.setAttribute("aria-label", "登入帳號");
    link.title = "登入帳號";
    link.classList.remove("is-signed-in");
  }
}

function initializeEntryFilters() {
  for (const form of document.querySelectorAll("[data-entry-filters]")) {
    const submit = form.querySelector(".entry-filters-submit");
    if (submit) submit.hidden = true;
    form.addEventListener("change", (event) => {
      if (!event.target.matches("select")) return;
      const params = new URLSearchParams(new FormData(form));
      for (const [key, value] of [...params.entries()]) {
        if (!value || (key === "sort" && value === "priority")) params.delete(key);
      }
      const action = form.getAttribute("action") || "/";
      const [basePath, hash] = action.split("#");
      const query = params.size ? "?" + params : "";
      location.href = (basePath || "/") + query + (hash ? "#" + hash : "");
    });
  }
}

async function init() {
  // The management shell is driven by admin.js and its section scripts.
  if (document.body?.hasAttribute("data-admin-app")) return;
  initializePageChrome();
  initializeNavGroups();
  initializeEntryFilters();
  initializeSectionShare();
  initializeCodeCopy();
  initializeSettingsDialog();
  initializeConsentUI();
  if ($("#notification-page")) {
    await notificationLanding();
    return;
  }
  handleFriendImageErrors();
  enhanceImages();
  if (!$("#admin-gate")) {
    try {
      await loadReadingPolicy();
    } catch {}
  }
  const standaloneSettings = $("#visitor-settings") && !$("[data-settings-dialog]");
  if (standaloneSettings) await visitorReadingSettings();
  const hasHeaderAccount = !!$("[data-header-account]");
  const hasAccountPage = !!$("[data-account-page]");
  if (
    !$(".comments") &&
    !$("#admin-gate") &&
    !$("#compose-entry") &&
    !standaloneSettings &&
    !hasHeaderAccount &&
    !hasAccountPage
  )
    return;
  await loadIdentity();
  hydrateHeaderAccount();
  const account = $("[data-account]");
  if (identity.authenticated) {
    text(account, identity.display_name || "帳號");
  } else if (!identity.login_available) {
    if (account) account.hidden = true;
  }
  for (const link of document.querySelectorAll("[data-login]")) {
    link.hidden = !!identity.authenticated || !identity.login_available;
  }
  const loginResult = new URL(location.href).searchParams.get("login");
  if (loginResult === "failed" || loginResult === "cancelled") {
    const notice = document.createElement("p");
    notice.className = "login-notice";
    notice.setAttribute("role", "status");
    notice.textContent =
      loginResult === "cancelled"
        ? "已取消登入，未送出的文字保留在這個分頁。"
        : "登入尚未完成，未送出的文字保留在這個分頁，請重試。";
    $("main").prepend(notice);
  }
  if ($(".comments")) await comments();
  if (standaloneSettings) await visitorAccountSettings();
  if (hasAccountPage) await accountPage();
  if ($("#compose-entry")) await initializeCompose();
}

function accountCommentMessage() {
  if (identity?.global_comments_enabled === false)
    return tr("comment_msg_closed", "網站目前未開放留言。");
  if (identity?.comments_paused) return tr("comment_msg_paused", "網站目前暫停新增留言。");
  if (identity?.session_expired)
    return tr("comment_msg_expired", "登入狀態已過期，文字與回覆對象已保留，重新登入後即可送出。");
  if (!identity?.authenticated)
    return identity?.login_available
      ? tr("comment_msg_signin_to_post", "登入後即可送出留言；未登入時仍可先填寫文字或選擇回覆對象。")
      : tr("comment_msg_login_closed", "目前尚未開放留言登入。");
  if (identity.can_comment === false) {
    if (identity.restriction?.active) {
      const until = new Date(identity.restriction.until);
      let message =
        Number.isFinite(until.getTime()) && until.getUTCFullYear() > 1970
          ? trf(
              "comment_msg_restricted_until",
              "這個帳號目前暫停留言，至 %s。",
              until.toLocaleString(_siteI18n._lang === "zh" ? "zh-Hans" : (_siteI18n._lang || "zh-Hant")),
            )
          : tr("comment_msg_restricted", "這個帳號目前暫停留言。");
      if (identity.restriction.reason)
        message += " " + identity.restriction.reason;
      return message;
    }
    return identity.can_reply
      ? tr("comment_msg_reply_only", "此帳號可以回覆現有留言。")
      : tr("comment_msg_cannot_post", "這個帳號目前無法新增留言。");
  }
  return tr("comment_msg_can_post", "已登入，可送出留言。");
}

function commentSubmissionBlocked() {
  return (
    !!identity?.comments_paused ||
    (!!identity?.authenticated && ($("#comment-form [name=parent_id]")?.value ? identity.can_reply === false : identity.can_comment === false))
  );
}

function createCommentAvatar(name, avatarURL, onMissing = null) {
  const avatar = document.createElement("span");
  avatar.className = "comment-avatar";
  avatar.setAttribute("aria-hidden", "true");
  const fallback = document.createElement("span");
  fallback.className = "comment-avatar-initial";
  fallback.textContent = [...String(name || "訪客").trim()][0] || "?";
  avatar.append(fallback);
  if (!avatarURL) return avatar;
  let url;
  try {
    url = new URL(avatarURL, location.origin);
  } catch {
    return avatar;
  }
  const restored = url.origin === location.origin && (/^\/comment-avatars\/[0-9a-f]{32}$/.test(url.pathname) || /^\/avatars\/[0-9a-f]{64}$/.test(url.pathname));
  const gravatar = url.protocol === "https:" && /(^|\.)gravatar\.com$/i.test(url.hostname) && url.pathname.startsWith("/avatar/");
  if (!restored && !(gravatar && thirdPartyAvatarsAllowed())) return avatar;
  const image = document.createElement("img");
  image.className = "comment-avatar-image is-loading";
  image.alt = "";
  image.width = image.height = 40;
  image.loading = "lazy";
  image.decoding = "async";
  image.referrerPolicy = "no-referrer";
  image.addEventListener("load", () => {
    image.classList.remove("is-loading");
    fallback.hidden = true;
  });
  image.addEventListener("error", () => {
    image.remove();
    fallback.hidden = false;
    if (avatar.isConnected) onMissing?.();
  });
  image.src = url.href;
  avatar.append(image);
  return avatar;
}

function orderCommentThreads(items, order) {
  const byID = new Map(items.map((item) => [item.id, item]));
  const groups = new Map();
  const roots = new Map();
  for (const item of byID.values()) {
    let ancestor = item;
    let depth = 0;
    const path = [];
    const seen = new Map();
    while (true) {
      if (seen.has(ancestor.id)) {
        const cycle = path.slice(seen.get(ancestor.id)).sort();
        ancestor = byID.get(cycle[0]);
        depth = 0;
        break;
      }
      seen.set(ancestor.id, path.length);
      path.push(ancestor.id);
      if (!ancestor.parent_id || !byID.has(ancestor.parent_id)) break;
      ancestor = byID.get(ancestor.parent_id);
      depth++;
    }
    roots.set(ancestor.id, ancestor);
    if (!groups.has(ancestor.id)) groups.set(ancestor.id, []);
    groups.get(ancestor.id).push({ item, depth });
  }
  const timeOrder = (a, b) => {
    const difference = Date.parse(a.created_at) - Date.parse(b.created_at);
    if (difference) return difference;
    const fraction = (item) => (String(item.created_at).match(/\.(\d+)(?:Z|[+-]\d\d:\d\d)$/)?.[1] || "").padEnd(9, "0").slice(3, 9);
    const left = fraction(a), right = fraction(b);
    if (left !== right) return left < right ? -1 : 1;
    return 0;
  };
  const byIDOrder = (a, b) => a.id === b.id ? 0 : a.id < b.id ? -1 : 1;
  const chronological = (a, b) => timeOrder(a, b) || byIDOrder(a, b);
  const orderedRoots = [...roots.values()].sort((a, b) => order === "newest" ? chronological(b, a) : chronological(a, b));
  const result = [];
  for (const root of orderedRoots) {
    result.push({ item: root, depth: 0 });
    const replies = groups.get(root.id).filter(({ item }) => item.id !== root.id);
    replies.sort((a, b) => {
      return timeOrder(a.item, b.item) || a.depth - b.depth || byIDOrder(a.item, b.item);
    });
    for (const reply of replies) result.push(reply);
  }
  return result;
}

async function comments() {
  const section = $(".comments");
  const list = $("#comment-list");
  const form = $("#comment-form");
  const entryID = section.dataset.entry;
  const endpoint =
    "/api/v1/entries/" + encodeURIComponent(entryID) + "/comments";
  const status = document.createElement("p");
  status.className = "form-status";
  status.setAttribute("role", "status");
  list.after(status);
  let loaded = [];
  let page = Math.max(1, Number(section.dataset.commentPage) || 1);
  let total = Math.max(0, Number(section.dataset.commentTotal) || 0);
  let pageSize = Math.max(1, Number(section.dataset.commentPageSize) || 8);
  let pages = Math.max(1, Number(section.dataset.commentPages) || 1);
  let pagination = $("#comment-pagination", section);
  const independentPage = section.dataset.commentIndependentPage === "true";
  let renderedOrder = null;
  let followedLocation = location.href;
  let requestGeneration = 0;
  let loading = false;
  let cancelReply = null;
  let orderControl = null;
  let selectedOrder = null;
  let replyTrigger = null;
  let composer = null;
  let composerHome = null;
  let owner = identity.authenticated ? identity.member_id : "visitor";
  let key =
    "hoshiki:" + location.origin + ":comment:" + owner + ":" + entryID;
  const visitorKey =
    "hoshiki:" + location.origin + ":comment:visitor:" + entryID;
  let pending = null;
  let replyAuthor = "";
  function remember() {
    if (!form) return true;
    return writeDraft(key, {
      owner,
      body: $("[name=body]", form).value,
      parent_id: $("[name=parent_id]", form).value,
      parent_author: replyAuthor,
      pending,
    });
  }
  function loginReturnTarget() {
    const url = new URL(location.href);
    const parentID = $("[name=parent_id]", form)?.value || "";
    const item = parentID ? loaded.find((comment) => comment.id === parentID) : null;
    url.hash = item ? "comment-" + (item.legacy_id || item.id) : parentID ? "comment-" + parentID : "comments";
    return url.pathname + url.search + url.hash;
  }
  function syncLoginLinks() {
    if (!form) return;
    const href = "/login?" + new URLSearchParams({ return: loginReturnTarget() });
    for (const link of form.querySelectorAll("[data-login]")) link.href = href;
    const reloginTab = form.querySelector("[data-comment-relogin-tab]");
    if (reloginTab) reloginTab.href = href;
  }
  if (form) {
    composer = form.closest("[data-comment-composer]");
    if (!composer) {
      composer = document.createElement("div");
      composer.className = "comment-composer";
      composer.dataset.commentComposer = "";
      form.before(composer);
      composer.append(form);
    }
    composerHome = $("[data-comment-composer-home]", section);
    if (!composerHome) {
      composerHome = document.createElement("div");
      composerHome.className = "comment-composer-home";
      composerHome.dataset.commentComposerHome = "";
      composer.before(composerHome);
    }
  }
  function commentOrder() {
    if (selectedOrder) return selectedOrder;
    if (!readingPolicy) return "newest";
    const requested = new URL(location.href).searchParams.get("order");
    return readingPolicy.allowed_comment_orders.includes(requested)
      ? requested
      : effectiveReading.comment_order;
  }

  function commentAnchor() {
    try { return decodeURIComponent(location.hash.slice(1)); }
    catch { return ""; }
  }

  function requestedCommentPage() {
    const url = new URL(location.href);
    const value = url.searchParams.get("comment_page") ||
      (!independentPage ? url.searchParams.get("page") : null) ||
      section.dataset.commentPage;
    if (!/^\d+$/.test(value || "")) return 1;
    const number = Number(value);
    return Number.isSafeInteger(number) ? Math.max(1, number) : value;
  }

  function commentURL(mode, anchor = location.hash) {
    const url = new URL(location.href);
    url.searchParams.set("comment_page", String(page));
    url.searchParams.set("order", commentOrder());
    url.searchParams.delete("anchor");
    if (!independentPage) url.searchParams.delete("page");
    url.hash = anchor;
    history[mode === "push" ? "pushState" : "replaceState"](null, "", url);
    followedLocation = location.href;
  }

  function renderPagination() {
    if (!pagination) {
      pagination = document.createElement("nav");
      pagination.id = "comment-pagination";
      pagination.className = "pagination comment-pagination";
      pagination.setAttribute("aria-label", "留言分頁");
      status.before(pagination);
    }
    pagination.hidden = pages <= 1;
    const previous = button("上一頁", () => changePage(page - 1), "secondary");
    const next = button("下一頁", () => changePage(page + 1), "secondary");
    previous.dataset.commentPage = "previous";
    next.dataset.commentPage = "next";
    previous.disabled = loading || page <= 1;
    next.disabled = loading || page >= pages;
    const position = document.createElement("span");
    position.setAttribute("aria-current", "page");
    position.textContent = `第 ${page} / ${pages} 頁 · ${total} 串留言`;
    pagination.replaceChildren(previous, position, next);
  }

  async function changePage(number) {
    if (loading || number < 1 || number > pages) return;
    if (form) remember();
    try {
      await loadComments(true, { page: number, anchor: "", history: "push" });
      section.scrollIntoView?.({ block: "start" });
      text(status, "");
    } catch (error) {
      text(status, error.message);
    }
  }

  function syncReplyContext() {
    if (!form) return;
    const id = $("[name=parent_id]", form).value;
    const item = loaded.find((comment) => comment.id === id);
    if (item?.author_name) replyAuthor = item.author_name;
    if (!id) replyAuthor = "";
    const target = [...list.children].find((node) => node.dataset.id === id);
    const label = item?.author_name || replyAuthor || "較早的留言";
    text(
      $("#reply-status"),
      id ? "回覆 " + label + (loaded.length && !target ? "（位於其他分頁）" : "") : "",
    );
    if (cancelReply) cancelReply.hidden = !id;
    const submit = form.querySelector("[type=submit]");
    if (submit) submit.disabled = commentSubmissionBlocked();
    if (id && target) {
      composer.dataset.depth = String(Number(target.dataset.depth || 0) + 1);
      target.after(composer);
    } else {
      delete composer.dataset.depth;
      composerHome.after(composer);
    }
    syncLoginLinks();
  }

  function reply(id, trigger = null) {
    if (!form) return;
    replyTrigger = trigger;
    const item = loaded.find((comment) => comment.id === id);
    replyAuthor = item?.author_name || "";
    $("[name=parent_id]", form).value = id;
    syncReplyContext();
    const submit = form.querySelector("[type=submit]");
    if (submit) submit.disabled = commentSubmissionBlocked();
    remember();
    const field = $("[name=body]", form);
    const start = field.selectionStart, end = field.selectionEnd;
    field.focus({ preventScroll: true });
    field.setSelectionRange(start, end);
  }

  function renderComments() {
    const focused = form?.contains(document.activeElement) ? document.activeElement : null;
    const selection = focused?.tagName === "TEXTAREA"
      ? [focused.selectionStart, focused.selectionEnd, focused.selectionDirection] : null;
    if (composer) composerHome.after(composer);
    const ordered = orderCommentThreads(loaded, commentOrder());
    const anchors = new Map(
      loaded.map((item) => [item.id, "comment-" + (item.legacy_id || item.id)]),
    );
    const fragment = document.createDocumentFragment();
    for (const { item, depth } of ordered) {
      const article = document.createElement("article");
      article.className = item.legacy_id ? "comment comment--legacy" : "comment";
      if (item.parent_id) article.classList.add("is-reply");
      article.id = anchors.get(item.id);
      article.dataset.id = item.id;
      article.dataset.depth = String(depth);
      if (item.legacy_id) {
        const alias = document.createElement("span");
        alias.id = "comment-" + item.id;
        alias.className = "comment-anchor";
        article.append(alias);
      }
      const header = document.createElement("header");
      header.className = "comment-header";
      const author = document.createElement("strong");
      author.textContent = item.author_name || "訪客";
      const visible = item.status === "published" || item.status === "pending";
      const hasProfile = visible && typeof item.author_key === "string" && /^[a-zA-Z0-9_-]{8,64}$/.test(item.author_key);
      const profileHref = hasProfile ? "/people/" + encodeURIComponent(item.author_key) : "";
      let avatarNode = createCommentAvatar(item.author_name, item.avatar_url);
      if (hasProfile) {
        const avatarLink = document.createElement("a");
        avatarLink.className = "comment-avatar comment-avatar-link";
        avatarLink.href = profileHref;
        avatarLink.setAttribute("aria-label", "檢視 " + (item.author_name || "成員") + " 的主頁");
        avatarLink.append(...avatarNode.childNodes);
        avatarNode = avatarLink;
      }
      const permalink = document.createElement("a");
      permalink.className = "comment-permalink";
      permalink.href = "#" + encodeURIComponent(article.id);
      const meta = document.createElement("div");
      meta.className = "comment-meta";
      if (hasProfile) {
        const authorLink = document.createElement("a");
        authorLink.className = "comment-author-link";
        authorLink.href = profileHref;
        authorLink.append(author);
        meta.append(authorLink);
        if (item.display_time) {
          const date = document.createElement("time");
          date.dateTime = item.display_datetime || item.created_at;
          date.textContent = item.display_time;
          permalink.append(date);
        } else {
          const mark = document.createElement("span");
          mark.className = "comment-permalink-mark";
          mark.setAttribute("aria-label", "留言固定連結");
          mark.textContent = "#";
          permalink.append(mark);
        }
        meta.append(permalink);
      } else {
        permalink.append(author);
        if (item.display_time) {
          const date = document.createElement("time");
          date.dateTime = item.display_datetime || item.created_at;
          date.textContent = item.display_time;
          permalink.append(date);
        }
        meta.append(permalink);
      }
      header.append(avatarNode, meta);
      article.append(header);
      if (item.parent_id) {
        const parent = document.createElement("a");
        parent.className = "comment-parent";
        parent.href =
          "#" + encodeURIComponent(anchors.get(item.parent_id) || "comment-" + item.parent_id);
        const parentComment = loaded.find(
          (candidate) => candidate.id === item.parent_id,
        );
        parent.textContent =
          "回覆 " + (parentComment?.author_name || "較早的留言") + (depth > 4 ? ` · 第 ${depth} 層` : "");
        article.append(parent);
      }
      const body = document.createElement("div");
      body.className = "comment-body";
      if (visible) appendCommentContent(body, item.body, item.body_parts);
      else body.textContent = "這則留言目前不公開。";
      if (!visible) body.classList.add("muted");
      article.append(body);
      if (item.status === "pending") {
        const pending = document.createElement("small");
        pending.className = "comment-pending-badge";
        pending.textContent = "等待審核，只有你能看見這則留言。";
        article.append(pending);
      }
      const actions = document.createElement("div");
      actions.className = "comment-actions";
      if (form && item.status === "published")
        actions.append(button("回覆", (event) => reply(item.id, event.currentTarget), "text-button reply"));
      if (item.can_withdraw) {
        const withdraw = button(
          "撤回",
          async () => {
            if (
              !(await HoshikiUI.confirm({
                title: "撤回留言",
                message: "確定撤回這則留言？撤回後會永久刪除。",
                confirmLabel: "確定撤回",
                tone: "danger",
              }))
            )
              return;
            withdraw.disabled = true;
            try {
              await mutate("/api/v1/comments/" + encodeURIComponent(item.id), {
                method: "DELETE",
                body: { revision: item.revision },
                key: crypto.randomUUID(),
              });
              await loadComments(true);
              text(status, "留言已撤回。");
            } catch (error) {
              text(status, error.message);
              withdraw.disabled = false;
            }
          },
          "text-button",
        );
        actions.append(withdraw);
      }
      article.append(actions);
      fragment.append(article);
    }
    if (!loaded.length) {
      const empty = document.createElement("p");
      empty.className = "muted";
      empty.textContent = form ? "歡迎留下你的想法。" : "目前還沒有公開的留言。";
      fragment.append(empty);
    }
    list.replaceChildren(fragment);
    applyExternalLinks(list);
    // Ordering only matters once there is something to order.
    if (orderControl) orderControl.parentElement.hidden = !loaded.length && total === 0;
    syncReplyContext();
    if (focused?.isConnected) {
      focused.focus({ preventScroll: true });
      if (selection) focused.setSelectionRange(...selection);
    }
    renderPagination();
  }

  async function loadComments(reset, options = {}) {
    if (loading && !reset) return;
    const generation = ++requestGeneration;
    const requestedPage = options.page ?? (loaded.length ? page : requestedCommentPage());
    loading = true;
    if (orderControl) orderControl.disabled = true;
    renderPagination();
    list.setAttribute("aria-busy", "true");
    try {
      const order = commentOrder();
      const anchor = options.anchor ?? commentAnchor();
      const queryAnchor = options.anchor === undefined && !anchor.startsWith("comment-")
        ? new URL(location.href).searchParams.get("anchor") : null;
      const targetKey = queryAnchor ?? (anchor.startsWith("comment-") ? anchor.slice(8) : "");
      const query = new URLSearchParams({ page: String(requestedPage), order });
      if (targetKey) query.set("anchor", targetKey);
      const result = await api(endpoint + "?" + query);
      if (generation !== requestGeneration) return;
      loaded = [...new Map((result.items || []).map((item) => [item.id, item])).values()];
      total = Math.max(0, Number(result.total) || 0);
      const configuredSize = readingPolicy?.comment_page_size ?? 8;
      pageSize = Number.isInteger(result.page_size) && result.page_size > 0 ? result.page_size : configuredSize;
      pages = Math.max(1, Math.ceil(total / pageSize));
      page = Number.isSafeInteger(result.page) && result.page > 0 ? result.page : requestedPage;
      renderedOrder = order;
      if (orderControl) orderControl.value = order;
      renderComments();
      const candidates = targetKey.startsWith("comment-") ? [targetKey, targetKey.slice(8)] : [targetKey];
      const target = candidates.map((id) => loaded.find((item) => item.id === id)).find(Boolean) ||
        loaded.find((item) => item.legacy_id && candidates.includes(item.legacy_id));
      const resolvedAnchor = target ? encodeURIComponent("comment-" + (target.legacy_id || target.id)) :
        (anchor.startsWith("comment-") ? anchor : location.hash);
      const locationAnchor = options.history || options.anchor === "" ? "comments" : resolvedAnchor || location.hash;
      // A visit that asks for nothing in particular keeps its clean address;
      // paging, sorting, anchors and older comment links still record state.
      const current = new URL(location.href).searchParams;
      const untouched = !options.history && options.page === undefined && options.anchor === undefined &&
        !targetKey && !selectedOrder && page === 1 &&
        !["comment_page", "order", "anchor"].some((name) => current.has(name)) &&
        (independentPage || !current.has("page"));
      if (!untouched) commentURL(options.history || "replace", locationAnchor);
      syncLoginLinks();
    } finally {
      if (generation === requestGeneration) {
        loading = false;
        list.removeAttribute("aria-busy");
        renderPagination();
        if (orderControl) orderControl.disabled =
          new Set([readingPolicy.comment_order, ...readingPolicy.allowed_comment_orders]).size < 2;
      }
    }
  }

  if (readingPolicy) {
    const wrapper = document.createElement("label");
    wrapper.className = "comment-order";
    wrapper.textContent = "留言串順序";
    orderControl = document.createElement("select");
    const options = [
      ...new Set([
        readingPolicy.comment_order,
        ...readingPolicy.allowed_comment_orders,
      ]),
    ];
    settingOptions(
      orderControl,
      options.map((value) => [value, readingLabels.comment_order[value]]),
      commentOrder(),
    );
    orderControl.disabled = options.length < 2;
    wrapper.append(orderControl);
    wrapper.hidden = total === 0 && !list.querySelector(".comment");
    list.before(wrapper);
    orderControl.addEventListener("change", async () => {
      orderControl.disabled = true;
      if (form) remember();
      try {
        const saved = savedReadingPreferences();
        saved.comment_order = orderControl.value;
        const clean = permittedPreferences(readingPolicy, saved);
        saveReadingPreferences(clean);
        effectiveReading = resolveReadingPreferences(readingPolicy, clean);
        selectedOrder = effectiveReading.comment_order;
        announceReadingPreferences();
        orderControl.value = effectiveReading.comment_order;
        if (pages === 1) {
          page = 1;
          renderedOrder = selectedOrder;
          renderComments();
          commentURL("replace");
          syncLoginLinks();
        } else {
          await loadComments(true, { page: 1, anchor: "" });
          syncLoginLinks();
        }
      } catch (error) {
        text(status, error.message);
      } finally {
        orderControl.disabled =
          [
            ...new Set([
              readingPolicy.comment_order,
              ...readingPolicy.allowed_comment_orders,
            ]),
          ].length < 2;
      }
    });
  }

  if (form) {
    const jumpLink = $(".comment-jump-compose", section);
    jumpLink?.addEventListener("click", (event) => {
      event.preventDefault();
      composer.scrollIntoView?.({ behavior: "smooth", block: "start" });
      $("#comment-body", form)?.focus?.({ preventScroll: true });
    });
    const identityBar = document.createElement("div");
    identityBar.className = "comment-identity-bar";
    const identityMain = document.createElement("div");
    identityMain.className = "comment-identity-main";
    const availability = document.createElement("p");
    availability.className = "comment-account-status muted";
    availability.textContent = accountCommentMessage();
    let identityLinks = null;
    if (identity.authenticated) {
      identityMain.append(
        createCommentAvatar(identity.display_name || "你", identity.avatar_url),
      );
      const whoWrap = document.createElement("div");
      whoWrap.className = "comment-identity-meta";
      const name = document.createElement("strong");
      name.textContent = identity.display_name || "已登入帳號";
      whoWrap.append(name, availability);
      identityMain.append(whoWrap);
      identityLinks = document.createElement("div");
      identityLinks.className = "comment-identity-links";
      const accountLink = document.createElement("a");
      accountLink.className = "text-button";
      accountLink.href = "/account";
      accountLink.textContent = "帳號與通知";
      const logout = button(
        "登出",
        async () => {
          const draft = $("#comment-body");
          if (
            draft?.value &&
            !(await HoshikiUI.confirm({
              title: "確定登出",
              message: "尚未送出的留言會保留在此帳號的恢復稿。確定登出？",
              confirmLabel: "確定登出",
              tone: "warning",
            }))
          )
            return;
          logout.disabled = true;
          try {
            await signOut(location.pathname + location.search + location.hash);
          } catch (error) {
            const notice = document.createElement("p");
            notice.className = "login-notice";
            notice.setAttribute("role", "status");
            notice.textContent = error.message;
            $("main").prepend(notice);
            logout.disabled = false;
          }
        },
        "text-button",
      );
      identityLinks.append(accountLink, logout);
      identityBar.append(identityMain, identityLinks);
    } else {
      identityMain.append(availability);
      identityBar.append(identityMain);
    }
    composer.prepend(identityBar);
    const submit = $("[type=submit]", form);
    const submitDefaultLabel = submit?.textContent || "送出留言";
    if (submit && commentSubmissionBlocked()) submit.disabled = true;
    const field = $("[name=body]", form);
    const parent = $("[name=parent_id]", form);
    const formStatus = $(".form-status", form);
    let sessionExpired = false;
    let checkingSession = false;
    const applyLoginPromptStyle = (prompting) => {
      for (const link of form.querySelectorAll("[data-login]")) {
        link.classList.toggle("secondary", !prompting);
      }
      submit?.classList.toggle("secondary", prompting);
    };
    const handleSessionExpired = () => {
      pending = null;
      remember();
      if (sessionExpired) return;
      sessionExpired = true;
      if (identity) {
        identity.authenticated = false;
        identity.session_expired = true;
      }
      availability.textContent = accountCommentMessage();
      if (identityLinks) identityLinks.hidden = true;
      for (const link of form.querySelectorAll("[data-login]")) {
        link.hidden = false;
        link.textContent = "重新登入並繼續";
      }
      if (identity?.login_available !== false) applyLoginPromptStyle(true);
      if (identity?.login_available !== false && !form.querySelector("[data-comment-relogin-tab]")) {
        const actions = $(".form-actions", form);
        if (actions) {
          const tab = document.createElement("a");
          tab.className = "text-button comment-relogin-link";
          tab.dataset.commentReloginTab = "";
          tab.target = "_blank";
          tab.rel = "noopener";
          tab.textContent = "在新分頁登入";
          tab.addEventListener("click", () => remember());
          actions.append(tab);
        }
      }
      syncLoginLinks();
      setFormStatus(formStatus, "登入狀態已過期，你的文字與回覆對象已保留在此分頁。請重新登入後再送出。", "error");
    };
    const checkCommentSession = async () => {
      if (!sessionExpired || checkingSession) return;
      checkingSession = true;
      try {
        identity = null;
        identityRequest = null;
        await loadIdentity();
        if (identity.authenticated) {
          sessionExpired = false;
          if (identity.member_id && identity.member_id !== owner) {
            owner = identity.member_id;
            key = "hoshiki:" + location.origin + ":comment:" + owner + ":" + entryID;
            pending = null;
            remember();
          }
          availability.textContent = accountCommentMessage();
          if (identityLinks) identityLinks.hidden = false;
          for (const link of form.querySelectorAll("[data-login]")) {
            link.hidden = true;
            link.textContent = "登入後留言";
          }
          form.querySelector("[data-comment-relogin-tab]")?.remove();
          applyLoginPromptStyle(false);
          if (submit) submit.disabled = commentSubmissionBlocked();
          setFormStatus(formStatus, "已重新登入，可以繼續送出留言。", "success");
        }
      } finally {
        checkingSession = false;
      }
    };
    document.addEventListener("hoshiki:unauthorized", handleSessionExpired);
    window.addEventListener("focus", checkCommentSession);
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") checkCommentSession();
    });
    for (const link of form.querySelectorAll("[data-login]")) {
      link.addEventListener("click", () => remember());
    }
    if (
      !identity.login_available &&
      !identity.authenticated &&
      !identity.unavailable
    ) {
      submit.disabled = true;
      submit.textContent = "留言暫停新增";
      field.placeholder = "新留言暫停開放，你仍可閱讀既有留言。";
      setFormStatus(formStatus, "新留言暫停開放，現有留言仍可閱讀。");
    } else if (identity.authenticated) {
      // Signed-in readers no longer need the sign-in hint, only the house rule.
      field.placeholder = field.placeholder.replace(/^登入後送出留言[，,]\s*/, "");
    } else if (identity.login_available) {
      // Visitors can draft first, but signing in is their next step.
      applyLoginPromptStyle(true);
    }
    let saved = readDraft(key);
    if ((!saved || (!saved.body && !saved.parent_id)) && identity.authenticated) {
      const visitorDraft = readDraft(visitorKey);
      if (
        visitorDraft &&
        (visitorDraft.body || visitorDraft.parent_id) &&
        (await HoshikiUI.confirm({
          title: "載入恢復稿",
          message: "要接續登入前在這個分頁撰寫的留言嗎？",
          confirmLabel: "載入留言",
          cancelLabel: "略過",
        }))
      ) {
        saved = visitorDraft;
        removeDraft(visitorKey);
      }
    }
    if (saved && (saved.owner === owner || saved.owner === "visitor")) {
      field.value = saved.body || "";
      parent.value = saved.parent_id || "";
      replyAuthor = saved.parent_author || "";
      pending = saved.owner === owner ? saved.pending : null;
      if (parent.value) text($("#reply-status"), "回覆 " + (replyAuthor || "先前選取的留言"));
      remember();
    }
    attachEmojiButton(field);
    field.addEventListener("input", () => {
      if (!remember())
        setFormStatus(formStatus, "此瀏覽器無法保存恢復稿，關閉分頁前請複製文字。", "error");
    });
    cancelReply = button(
      "取消回覆",
      () => {
        const x = window.scrollX, y = window.scrollY;
        const target = [...list.children].find((node) => node.dataset.id === parent.value);
        const returnFocus = replyTrigger?.isConnected ? replyTrigger : target?.querySelector(".reply") || section.querySelector("h2");
        parent.value = "";
        replyAuthor = "";
        syncReplyContext();
        remember();
        if (returnFocus) {
          if (returnFocus.tagName === "H2") returnFocus.tabIndex = -1;
          returnFocus.focus({ preventScroll: true });
        }
        if (window.scrollX !== x || window.scrollY !== y) window.scrollTo({ left: x, top: y, behavior: "instant" });
        replyTrigger = null;
      },
      "text-button",
    );
    $("#reply-status").after(cancelReply);
    syncReplyContext();
    for (const element of document.querySelectorAll(".reply")) {
      element.addEventListener("click", () => reply(element.dataset.parent, element));
    }
    let sending = false;
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (sending) return;
      if (commentSubmissionBlocked()) {
        setFormStatus(formStatus, accountCommentMessage(), "error");
        return;
      }
      if (!identity.authenticated) {
        remember();
        syncLoginLinks();
        setFormStatus(
          formStatus,
          identity.unavailable
            ? "目前無法確認登入狀態，請重新整理後重試，文字已保留。"
            : sessionExpired
              ? "登入狀態已過期，請重新登入後再送出，文字與回覆對象已保留。"
              : identity.login_available
                ? "請先登入，文字與回覆對象已留在這個分頁。"
                : "新留言暫停開放，文字已保留。",
          "error",
        );
        return;
      }
      pending ||= {
        body: field.value,
        parent_id: parent.value,
        key: crypto.randomUUID(),
      };
      const submission = pending;
      remember();
      sending = true;
      submit.disabled = true;
      submit.textContent = "送出中…";
      submit.setAttribute("aria-busy", "true");
      setFormStatus(formStatus, "正在送出公開留言…", "loading");
      try {
        const result = await api(endpoint, {
          method: "POST",
          body: { body: submission.body, parent_id: submission.parent_id },
          key: submission.key,
        });
        pending = null;
        if (
          field.value === submission.body &&
          parent.value === submission.parent_id
        ) {
          field.value = "";
          parent.value = "";
          replyAuthor = "";
          text($("#reply-status"), "");
          removeDraft(key);
          removeDraft(visitorKey);
        } else {
          remember();
        }
        setFormStatus(
          formStatus,
          result.status === "pending"
            ? "留言已送出，等待審核。審核通過前僅你自己可見。"
            : "公開留言已送出。",
          result.status === "pending" ? "pending" : "success",
        );
        try {
          await loadComments(true, { anchor: "comment-" + result.id });
          document
            .getElementById("comment-" + result.id)
            ?.scrollIntoView?.({ behavior: "smooth", block: "nearest" });
        } catch {
          text(status, "留言已送出。列表暫時無法更新，重新整理即可查看。");
        }
      } catch (error) {
        if (error.status === 401) {
          handleSessionExpired();
          return;
        }
        if (error.status >= 400 && error.status < 500 && error.status !== 429)
          pending = null;
        remember();
        setFormStatus(formStatus, error.message + "（草稿與回覆對象已保留）", "error");
      } finally {
        sending = false;
        submit.textContent = submitDefaultLabel;
        submit.removeAttribute("aria-busy");
        submit.disabled = commentSubmissionBlocked();
      }
    });
  }
  try {
    await loadComments(true);
    const anchor = commentAnchor();
    if (anchor.startsWith("comment-"))
      document.getElementById(anchor)?.scrollIntoView?.({ block: "center" });
  } catch (error) {
    text(status, error.message);
    const retry = button("重試載入留言", async () => {
      retry.disabled = true;
      try {
        await loadComments(true);
        text(status, "");
        retry.remove();
      } catch (error) {
        text(status, error.message);
        retry.disabled = false;
      }
    });
    status.after(retry);
  }
  async function followCommentLocation() {
    if (followedLocation === location.href) return;
    followedLocation = location.href;
    let anchor = commentAnchor();
    selectedOrder = null;
    const requested = requestedCommentPage();
    const samePage = requested === page && commentOrder() === renderedOrder;
    const queryAnchor = new URL(location.href).searchParams.get("anchor");
    if (!samePage || queryAnchor || (anchor.startsWith("comment-") && !document.getElementById(anchor))) {
      try {
        await loadComments(true, { page: requested, ...(anchor.startsWith("comment-") ? { anchor } : {}) });
        anchor = commentAnchor();
        text(status, "");
      } catch (error) {
        text(status, error.message);
        return;
      }
    }
    if (anchor.startsWith("comment-"))
      document.getElementById(anchor)?.scrollIntoView?.({ block: "nearest" });
  }
  window.addEventListener("hashchange", followCommentLocation);
  window.addEventListener("popstate", followCommentLocation);
  let previouslyAllowedAvatars = thirdPartyAvatarsAllowed();
  window.addEventListener("hoshiki:consent", async () => {
    const allowed = thirdPartyAvatarsAllowed();
    renderComments();
    if (allowed && !previouslyAllowedAvatars) {
      try {
        await loadComments(true);
      } catch (error) {
        text(status, error.message);
      }
    }
    previouslyAllowedAvatars = allowed;
  });
}

function announceReadingPreferences() {
  applyExternalLinks();
  document.dispatchEvent(
    new CustomEvent("hoshiki:reading-preferences", {
      detail: effectiveReading,
    }),
  );
}

async function changeReadingPreference(name, value) {
  const policy = await loadReadingPolicy(true);
  const saved = savedReadingPreferences();
  if (value === "" || value === undefined) delete saved[name];
  else
    saved[name] =
      name === "open_external_new_tab"
        ? value === true || value === "true"
        : value;
  const clean = permittedPreferences(policy, saved);
  const stored = saveReadingPreferences(clean);
  effectiveReading = resolveReadingPreferences(policy, clean);
  announceReadingPreferences();
  return stored;
}

window.addEventListener("storage", async (event) => {
  if (document.body?.hasAttribute("data-admin-app")) return;
  if (event.key !== visitorPreferenceKey && event.key !== null) return;
  try {
    await loadReadingPolicy(true);
    announceReadingPreferences();
  } catch {}
});

document.addEventListener("click", (event) => {
  const topLink = event.target.closest?.('a[href="#page-top"]');
  if (!topLink || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  window.scrollTo({ top: 0, behavior: window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
  document.querySelector("#page-top")?.focus({ preventScroll: true });
});

document.addEventListener("keydown", (event) => {
  if (document.body?.hasAttribute("data-admin-app")) return;
  if (document.querySelector("dialog[open]")) return;
  const target = event.target;
  const typing = target && (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName));
  const isSlash = event.key === "/" && !typing && !event.ctrlKey && !event.metaKey && !event.altKey;
  const isCmdK = (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && String(event.key).toLowerCase() === "k";
  if (!isSlash && !isCmdK) return;
  const searchInput = document.querySelector("#public-search-input, #journal-search, #archive-search-input");
  if (searchInput) {
    event.preventDefault();
    searchInput.focus();
    searchInput.select?.();
  } else if (isCmdK) {
    const searchLink = document.querySelector(".header-search-link[href]");
    if (searchLink) {
      event.preventDefault();
      location.href = searchLink.href;
    }
  }
});

function settingOptions(select, options, value) {
  select.replaceChildren();
  for (const [key, label] of options) {
    const option = document.createElement("option");
    option.value = key;
    option.textContent = label;
    select.append(option);
  }
  select.value = value;
  if (select.selectedIndex < 0) select.value = "";
}

async function visitorReadingSettings() {
  const form = $("#visitor-reading-settings");
  const status = $("#visitor-settings-status");
  const reset = $("#visitor-settings-reset");
  if (!form) return;
  let categories = null;
  function populate() {
    const policy = readingPolicy;
    const saved = permittedPreferences(policy, savedReadingPreferences());
    const control = (name) => form.elements.namedItem(name);
    const canExternal = policy.allow_external_target_override === true;
    const canCommentOrder =
      new Set([policy.comment_order, ...(policy.allowed_comment_orders || [])].filter(Boolean)).size >= 2;
    const canLinksSort =
      new Set([policy.links_sort, ...(policy.allowed_links_sorts || [])].filter(Boolean)).size >= 2;
    const canLinksDirection = policy.allow_links_direction_override === true;
    const canLinksCategory = policy.allow_links_category_filter === true;

    const externalTarget = control("open_external_new_tab");
    if (externalTarget) {
      const curTabLabel = tr("settings_cur_tab", "目前分頁");
      const newTabLabel = tr("settings_new_tab", "新分頁");
      settingOptions(
        externalTarget,
        [
          [
            "",
            trf("settings_default_fmt", "網站預設（%s）", policy.open_external_new_tab ? newTabLabel : curTabLabel),
          ],
          ...(canExternal
            ? [
                ["false", curTabLabel],
                ["true", newTabLabel],
              ]
            : []),
        ],
        typeof saved.open_external_new_tab === "boolean"
          ? String(saved.open_external_new_tab)
          : "",
      );
      externalTarget.disabled = !canExternal;
    }
    for (const name of ["comment_order", "links_sort", "links_direction"]) {
      const field = control(name);
      if (!field) continue;
      const values =
        name === "comment_order"
          ? policy.allowed_comment_orders
          : name === "links_sort"
            ? policy.allowed_links_sorts
            : canLinksDirection
              ? ["asc", "desc"]
              : [];
      settingOptions(
        field,
        [
          ["", trf("settings_default_fmt", "網站預設（%s）", readingLabels[name][policy[name]])],
          ...values.map((value) => [value, readingLabels[name][value]]),
        ],
        saved[name] || "",
      );
      field.disabled =
        name === "comment_order"
          ? !canCommentOrder
          : name === "links_sort"
            ? !canLinksSort
            : !canLinksDirection;
    }
    const category = control("links_category");
    if (category) {
      settingOptions(
        category,
        [["", tr("friends_all_cats", "所有分類")], ...(categories || []).map((name) => [name, name])],
        saved.links_category || "",
      );
      category.disabled = !canLinksCategory || categories === null;
    }
    const allowedByField = {
      open_external_new_tab: canExternal,
      comment_order: canCommentOrder,
      links_sort: canLinksSort,
      links_direction: canLinksDirection,
      links_category: canLinksCategory,
    };
    for (const [fieldName, allowed] of Object.entries(allowedByField)) {
      const field = control(fieldName);
      if (!field) continue;
      const label = field.closest("label");
      if (label) label.hidden = !allowed;
      const note = form.querySelector('[data-setting-note="' + fieldName + '"]');
      if (note) {
        if (fieldName === "links_category") {
          const msg = allowed && categories === null ? tr("settings_cat_load_err", "分類暫時無法載入。") : "";
          text(note, msg);
          note.hidden = !msg;
        } else {
          text(note, "");
          note.hidden = true;
        }
      }
    }
    for (const group of form.querySelectorAll("fieldset")) {
      const hasVisibleField = [...group.querySelectorAll("label")].some((label) => !label.hidden);
      group.hidden = !hasVisibleField;
    }
    const hasVisibleGroup = [...form.querySelectorAll("fieldset")].some((group) => !group.hidden);
    form.hidden = !hasVisibleGroup;
  }
  try {
    await loadReadingPolicy();
    if (
      readingPolicy.allow_links_category_filter &&
      form.elements.namedItem("links_category")
    ) {
      try {
        const result = await api("/api/v1/links?page=1");
        if (Array.isArray(result.categories))
          categories = result.categories.filter(
            (name) => typeof name === "string",
          );
      } catch {}
    }
    if (categories) {
      const saved = savedReadingPreferences();
      if (saved.links_category && !categories.includes(saved.links_category)) {
        delete saved.links_category;
        saveReadingPreferences(saved);
        effectiveReading = resolveReadingPreferences(readingPolicy, saved);
      }
    }
    populate();
    text(
      status,
      preferenceStorageAllowed()
        ? tr("settings_saved_auto", "偏好會自動保存。")
        : tr("settings_page_only_hint", "偏好目前只套用此頁。你可在 Cookie 設定中允許記住偏好。"),
    );
  } catch (error) {
    text(status, tr("settings_load_err", "閱讀設定暫時無法載入。") + error.message);
    reset.disabled = true;
    return;
  }
  form.addEventListener("submit", (event) => event.preventDefault());
  form.addEventListener("change", async (event) => {
    const field = event.target;
    if (!field.name || field.disabled) return;
    field.disabled = true;
    try {
      const stored = await changeReadingPreference(field.name, field.value);
      populate();
      text(
        status,
        stored
          ? tr("settings_saved_now", "閱讀偏好已保存。")
          : preferenceStorageAllowed()
            ? tr("settings_applied_no_storage", "已套用於此頁，瀏覽器未允許保存偏好。")
            : tr("settings_applied_allow_cookie", "已套用於此頁。允許記住偏好後，可在下次使用。"),
      );
    } catch (error) {
      text(status, error.message);
      populate();
    }
  });
  reset.addEventListener("click", async () => {
    reset.disabled = true;
    try {
      await loadReadingPolicy(true);
      const stored = saveReadingPreferences({});
      effectiveReading = resolveReadingPreferences(readingPolicy, {});
      populate();
      announceReadingPreferences();
      text(
        status,
        stored
          ? tr("settings_reset_done", "已恢復網站預設。")
          : tr("settings_reset_page_only", "此頁已恢復網站預設，瀏覽器未允許保存。"),
      );
    } catch (error) {
      text(status, error.message);
    } finally {
      reset.disabled = false;
    }
  });
}

async function visitorAccountSettings() {
  const status = $("#visitor-account-status");
  const actions = $("#visitor-account-actions");
  const preferences = $("#visitor-account-preferences");
  if (!status || !actions || !preferences) return;
  actions.replaceChildren();
  preferences.replaceChildren();
  if (!identity.authenticated) {
    text(
      status,
      identity.unavailable
        ? tr("settings_acct_unavail", "目前無法確認登入狀態，閱讀偏好仍可使用。")
        : identity.login_available
          ? tr("settings_acct_signin_desc", "登入後可在帳號頁查看角色、留言權限、頭像與回覆通知信箱。")
          : tr("settings_acct_closed", "目前尚未開放帳號登入，閱讀偏好仍可使用。"),
    );
    if (identity.login_available) {
      const login = document.createElement("a");
      login.className = "button";
      login.href =
        "/login?" +
        new URLSearchParams({
          return: location.pathname + location.search + location.hash,
        });
      login.textContent = tr("settings_acct_login", "登入");
      actions.append(login);
      const accountLink = document.createElement("a");
      accountLink.className = "button secondary";
      accountLink.href = "/account";
      accountLink.textContent = tr("settings_acct_goto", "前往帳號頁");
      actions.append(accountLink);
    }
    return;
  }
  const summary = document.createElement("div");
  summary.className = "visitor-account-summary";
  summary.append(
    createCommentAvatar(identity.display_name || "你", identity.avatar_url),
  );
  const info = document.createElement("div");
  info.className = "visitor-account-info";
  const name = document.createElement("strong");
  name.textContent = identity.display_name || tr("settings_acct_default_name", "已登入帳號");
  const roles = document.createElement("span");
  roles.className = "muted";
  roles.textContent = Array.isArray(identity.role_names) && identity.role_names.length
    ? identity.role_names.join(" · ")
    : tr("settings_acct_member_role", "一般成員");
  info.append(name, roles);
  summary.append(info);
  preferences.append(summary);
  text(
    status,
    trf("settings_acct_signed_in_as", "已登入 %s。", identity.display_name || tr("settings_acct_this_acct", "此帳號")) +
      accountCommentMessage(),
  );
  const manage = document.createElement("a");
  manage.href = "/account";
  manage.className = "button";
  manage.textContent = tr("settings_acct_manage", "管理帳號與通知");
  actions.append(manage);
  for (const [permission, href, label] of [
    ["admin.access", "/admin", tr("settings_acct_admin", "進入後臺")],
    ["entries.create", hasPermission("admin.access") ? "/admin#/entries/new/post" : "/write", tr("settings_acct_write", "發表文章")],
  ]) {
    if (hasPermission(permission)) {
      const link = document.createElement("a");
      link.href = href;
      link.className = "button secondary";
      link.textContent = label;
      actions.append(link);
    }
  }
  actions.append(
    button(
      tr("settings_acct_logout", "登出"),
      async () => {
        try {
          await signOut(location.pathname + location.search + location.hash);
        } catch (error) {
          text(status, error.message);
        }
      },
      "secondary",
    ),
  );
}

async function accountPage() {
  const root = $("[data-account-page]");
  if (!root) return;
  const loading = $("#account-loading", root);
  const signedOut = $("#account-signed-out", root);
  const dashboard = $("#account-dashboard", root);
  if (loading) loading.hidden = true;
  if (!identity?.authenticated) {
    if (signedOut) signedOut.hidden = false;
    const note = $("[data-account-signed-out-note]", root);
    const login = $("[data-account-login]", root);
    if (identity?.unavailable) {
      text(note, "目前無法確認登入狀態，請稍後重新整理再試。");
    } else if (identity?.login_available === false) {
      text(note, "本站目前尚未開放帳號登入。");
      if (login) login.hidden = true;
    }
    return;
  }
  if (dashboard) dashboard.hidden = false;
  const heroAvatar = $("[data-account-avatar-hero]", root);
  const heroName = $("[data-account-name]", root);
  const heroRoles = $("[data-account-roles]", root);
  const heroEmailLine = $("[data-account-email-line]", root);
  const heroActions = $("[data-account-actions]", root);
  const actionStatus = $("#account-action-status", root);
  const standingBadge = $("[data-account-standing-badge]", root);
  const standingDetail = $("[data-account-standing-detail]", root);
  const emailValue = $("[data-account-email-value]", root);
  const avatarSummary = $("[data-account-avatar-summary]", root);
  const notifySummary = $("[data-account-notify-summary]", root);
  const avatarSlot = $("[data-account-avatar-slot]", root);
  const notifySlot = $("[data-account-notify-slot]", root);
  const visibilitySummary = $("[data-account-visibility-summary]", root);
  const visibilitySlot = $("[data-account-visibility-slot]", root);

  const renderHeroAvatar = (avatarURL) => {
    if (!heroAvatar) return;
    heroAvatar.replaceChildren(
      createCommentAvatar(identity.display_name || "你", avatarURL),
    );
  };
  renderHeroAvatar(identity.avatar_url);
  text(heroName, identity.display_name || "已登入帳號");
  if (heroRoles) {
    heroRoles.replaceChildren();
    const names =
      Array.isArray(identity.role_names) && identity.role_names.length
        ? identity.role_names
        : identity.admin
          ? ["網站管理員"]
          : ["一般成員"];
    for (const label of names) {
      const chip = document.createElement("span");
      chip.className = "account-role-chip";
      chip.textContent = label;
      heroRoles.append(chip);
    }
  }
  if (heroActions) {
    heroActions.replaceChildren();
    if (typeof identity.public_key === "string" && /^[a-zA-Z0-9_-]{8,64}$/.test(identity.public_key)) {
      const profileLink = document.createElement("a");
      profileLink.href = "/people/" + encodeURIComponent(identity.public_key);
      profileLink.className = "button secondary";
      profileLink.textContent = "檢視公開主頁";
      heroActions.append(profileLink);
    }
    for (const [permission, href, label] of [
      ["admin.access", "/admin", "進入後臺"],
      ["entries.create", hasPermission("admin.access") ? "/admin#/entries/new/post" : "/write", "發表文章"],
    ]) {
      if (hasPermission(permission)) {
        const link = document.createElement("a");
        link.href = href;
        link.className = "button secondary";
        link.textContent = label;
        heroActions.append(link);
      }
    }
    const logout = button(
      "登出",
      async () => {
        logout.disabled = true;
        try {
          await signOut("/account");
        } catch (error) {
          text(actionStatus, error.message);
          logout.disabled = false;
        }
      },
      "secondary",
    );
    heroActions.append(logout);
  }

  // Comment standing card
  let badgeLabel = "可以留言";
  let badgeTone = "ok";
  if (identity.global_comments_enabled === false) {
    badgeLabel = "留言未開放";
    badgeTone = "warn";
  } else if (identity.comments_paused || identity.restriction?.paused) {
    badgeLabel = "全站暫停中";
    badgeTone = "warn";
  } else if (identity.restriction?.active) {
    badgeLabel = "已禁言";
    badgeTone = "blocked";
  } else if (identity.can_comment === false && identity.can_reply) {
    badgeLabel = "僅可回覆";
    badgeTone = "warn";
  } else if (identity.can_comment === false) {
    badgeLabel = "無法留言";
    badgeTone = "blocked";
  }
  if (standingBadge) {
    standingBadge.textContent = badgeLabel;
    standingBadge.dataset.tone = badgeTone;
  }
  text(standingDetail, accountCommentMessage());

  let notifState = null;
  let avatarState = null;
  const syncSummaries = () => {
    const email = notifState?.email || identity.email || "";
    const verified =
      notifState?.email
        ? !!notifState.verified
        : !!identity.email_verified;
    const pending = !!notifState?.pending_verification;
    if (email) {
      const stateLabel = verified
        ? "由登入帳號同步"
        : pending
          ? "等待驗證"
          : "未驗證";
      text(heroEmailLine, email + "（" + stateLabel + "，不會公開顯示）");
      if (emailValue) {
        emailValue.replaceChildren();
        const addr = document.createElement("span");
        addr.textContent = email;
        const tag = document.createElement("span");
        tag.className = "account-inline-badge";
        tag.dataset.tone = verified ? "ok" : "warn";
        tag.textContent = stateLabel;
        emailValue.append(addr, tag);
      }
    } else {
      text(heroEmailLine, "尚未同步登入帳號信箱（重新登入即可同步）");
      text(emailValue, "尚未同步");
    }

    if (avatarState) {
      renderHeroAvatar(avatarState.effective ? avatarState.avatar_url : "");
      if (identity) {
        identity.avatar_url = avatarState.effective ? avatarState.avatar_url : "";
        hydrateHeaderAccount();
      }
      text(
        avatarSummary,
        !avatarState.available
          ? "站點目前停用 Gravatar，顯示名稱縮寫。"
          : avatarState.effective
            ? "使用 Gravatar 頭像（由本站代理與快取，瀏覽器不會直接連線 Gravatar）。"
            : !avatarState.can_enable
              ? "顯示名稱縮寫（尚未有已驗證信箱可對應 Gravatar）。"
              : "已關閉 Gravatar，目前顯示名稱縮寫。",
      );
    }

    if (notifState) {
      if (!notifState.available) {
        text(
          notifySummary,
          notifState.email
            ? "回覆通知目前由站主暫停寄送。你的信箱 " +
                notifState.email +
                " 已保存且不會公開顯示。"
            : "回覆通知目前由站主暫停寄送。",
        );
      } else if (notifState.replies && notifState.verified && notifState.email) {
        text(
          notifySummary,
          "有人回覆你的留言時，通知信會寄到 " + notifState.email + "。",
        );
      } else if (notifState.pending_verification && notifState.email) {
        text(
          notifySummary,
          "驗證信已寄到 " +
            notifState.email +
            "，完成驗證後回覆通知就會寄到此信箱。",
        );
      } else if (notifState.email) {
        text(
          notifySummary,
          "目前未開啟回覆通知（已保存信箱：" +
            notifState.email +
            "，勾選下方選項並保存即可開啟）。",
        );
      } else {
        text(
          notifySummary,
          "目前尚未從登入帳號同步到信箱。請重新登入以自動同步。",
        );
      }
    }
  };
  syncSummaries();

  let refreshAvatar = null;
  if (avatarSlot) {
    refreshAvatar = await avatarSettings(avatarSlot, {
      hideHeading: true,
      onUpdate: (value) => {
        avatarState = value;
        syncSummaries();
      },
    });
  }
  if (notifySlot) {
    await notificationSettings(notifySlot, {
      collapsible: false,
      onUpdate: async (value) => {
        notifState = value;
        syncSummaries();
        if (refreshAvatar) await refreshAvatar();
      },
    });
  }
  if (visibilitySlot) {
    await profileVisibilitySettings(visibilitySlot, {
      onUpdate: (value) => {
        const parts = [];
        parts.push(value.effective_show_posts ? "公開主頁會顯示你發佈的文章" : "公開主頁已隱藏你發佈的文章");
        if (!value.comments_available) {
          parts.push("站點目前預設關閉在個人主頁顯示留言紀錄");
        } else {
          parts.push(value.effective_show_comments ? "並顯示你的公開留言" : "並隱藏你的公開留言");
        }
        text(visibilitySummary, parts.join("，") + "。");
      },
      onError: () => {
        text(visibilitySummary, "公開主頁顯示設定暫時無法載入。");
      },
    });
  }
}

async function profileVisibilitySettings(container, options = {}) {
  const section = document.createElement("section");
  section.className = "profile-visibility-settings settings-section";
  const form = document.createElement("form");
  form.className = "profile-visibility-form";
  const postsLabel = document.createElement("label");
  postsLabel.className = "check";
  const showPosts = document.createElement("input");
  showPosts.type = "checkbox";
  showPosts.name = "show_posts";
  postsLabel.append(showPosts, document.createTextNode("在我的公開主頁顯示「發佈的文章」"));
  const commentsLabel = document.createElement("label");
  commentsLabel.className = "check";
  const showComments = document.createElement("input");
  showComments.type = "checkbox";
  showComments.name = "show_comments";
  commentsLabel.append(showComments, document.createTextNode("在我的公開主頁顯示「公開留言」"));
  const hint = document.createElement("p");
  hint.className = "muted";
  const submit = document.createElement("button");
  submit.type = "submit";
  submit.textContent = "保存主頁顯示設定";
  const status = document.createElement("p");
  status.className = "form-status";
  status.setAttribute("role", "status");
  form.append(postsLabel, commentsLabel, hint, submit, status);
  section.append(form);
  container.replaceChildren(section);

  const apply = (value) => {
    showPosts.checked = !!value.show_posts;
    showComments.checked = !!value.show_comments;
    showComments.disabled = !value.comments_available;
    text(
      hint,
      value.comments_available
        ? "開啟公開留言後，訪客可從你的公開主頁瀏覽並前往對應文章留言；關閉則無法從主頁追溯。"
        : "站點管理員目前未開放於個人主頁顯示留言紀錄（預設關閉以避免從主頁追溯留言）。",
    );
    options.onUpdate?.(value);
  };

  try {
    apply(await api("/api/v1/profile-preferences"));
  } catch (error) {
    showPosts.disabled = true;
    showComments.disabled = true;
    submit.disabled = true;
    text(status, error.message);
    options.onError?.(error);
    return;
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    submit.disabled = true;
    try {
      const saved = await mutate("/api/v1/profile-preferences", {
        method: "PUT",
        body: {
          show_posts: showPosts.checked,
          show_comments: showComments.checked,
        },
      });
      apply(saved);
      text(status, "主頁顯示設定已保存。");
    } catch (error) {
      text(status, error.message);
    } finally {
      submit.disabled = false;
    }
  });
}

async function avatarSettings(container, options = {}) {
  const section = document.createElement("section");
  section.className = "avatar-settings settings-section";
  if (!options.hideHeading) {
    const title = document.createElement("h3");
    title.textContent = "頭像";
    section.append(title);
  }
  const form = document.createElement("form");
  const label = document.createElement("label");
  label.className = "check";
  const enabled = document.createElement("input");
  enabled.type = "checkbox";
  label.append(enabled, document.createTextNode("使用 Gravatar 頭像"));
  const description = document.createElement("p");
  description.className = "muted";
  description.textContent =
    "由本站以你已驗證的信箱代為取得並快取 Gravatar 頭像，瀏覽器不會直接連線 Gravatar。可隨時關閉。";
  const preview = document.createElement("div");
  preview.className = "avatar-preview";
  const submit = document.createElement("button");
  submit.type = "submit";
  submit.textContent = "保存頭像設定";
  const status = document.createElement("p");
  status.className = "form-status";
  status.setAttribute("role", "status");
  const refresh = button("重新檢查信箱狀態", async () => {
    refresh.disabled = true;
    try {
      show(await api("/api/v1/avatar-preferences"));
    } catch (error) {
      text(status, error.message);
    } finally {
      refresh.disabled = false;
    }
  });
  const formActions = document.createElement("div");
  formActions.className = "form-actions";
  formActions.append(submit, refresh);
  form.append(label, description, preview, formActions);
  section.append(form, status);
  container.append(section);
  let latest = null;
  function show(value) {
    latest = value;
    enabled.checked = !!value.enabled;
    refresh.hidden = !value.available || value.can_enable;
    enabled.disabled = !value.can_enable && !value.enabled;
    submit.disabled = enabled.disabled;
    preview.replaceChildren();
    if (value.effective && value.avatar_url && (value.avatar_url.startsWith("/avatars/") || thirdPartyAvatarsAllowed())) {
      preview.append(createCommentAvatar(identity?.display_name || "你", value.avatar_url, () => {
        text(status, "目前找不到對應的 Gravatar 頭像，先顯示名稱縮寫。設定好後可重新檢查。");
      }));
    } else {
      preview.append(createCommentAvatar(identity?.display_name || "你", ""));
    }
    text(
      status,
      !value.available
        ? "網站目前未開放 Gravatar。"
        : !value.can_enable
          ? "尚未有已驗證的信箱；請先在回覆通知中設定並驗證信箱。"
          : value.enabled
            ? value.avatar_url?.startsWith("/avatars/") || thirdPartyAvatarsAllowed()
              ? "Gravatar 已啟用，由本站代理與快取。"
              : "Gravatar 已啟用，此瀏覽器目前已停用頭像顯示。"
            : "頭像目前顯示名稱縮寫。",
    );
    options.onUpdate?.(value);
  }
  const reload = async () => {
    try {
      show(await api("/api/v1/avatar-preferences"));
    } catch (error) {
      text(status, error.message);
    }
  };
  window.addEventListener("hoshiki:consent", async () => {
    if (thirdPartyAvatarsAllowed()) {
      await reload();
    } else if (latest) show(latest);
  });
  try {
    show(await api("/api/v1/avatar-preferences"));
  } catch (error) {
    enabled.disabled = submit.disabled = true;
    text(status, error.message);
    return reload;
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    submit.disabled = true;
    try {
      show(
        await mutate("/api/v1/avatar-preferences", {
          method: "PUT",
          body: { enabled: enabled.checked },
        }),
      );
    } catch (error) {
      text(status, error.message);
    } finally {
      submit.disabled = enabled.disabled;
    }
  });
  return reload;
}

async function notificationLanding() {
  const page = $("#notification-page");
  const status = $("#notification-status");
  const confirmButton = $("#notification-confirm");
  const action = page.dataset.action;
  if (!notificationToken || !["verify", "unsubscribe"].includes(action)) {
    text(status, "請使用通知信中的完整連結開啟這一頁。");
    if (confirmButton) confirmButton.hidden = true;
    return;
  }
  const key = crypto.randomUUID();
  confirmButton.addEventListener("click", async () => {
    confirmButton.disabled = true;
    text(status, "正在處理…");
    try {
      await api("/api/v1/notifications/" + action, {
        method: "POST",
        body: { token: notificationToken },
        key,
      });
      text(
        status,
        action === "verify"
          ? "信箱已確認。你可以回到留言頁調整通知偏好。"
          : "已取消留言通知。你仍可照常閱讀與留言。",
      );
      confirmButton.hidden = true;
    } catch (error) {
      text(
        status,
        error.status >= 400 && error.status < 500
          ? "這個連結已失效或無法使用。請回到留言頁確認通知設定。"
          : error.message,
      );
      confirmButton.disabled = error.status >= 400 && error.status < 500;
    }
  });
}

async function notificationSettings(section, options = {}) {
  const collapsible = options.collapsible !== false;
  const wrapper = document.createElement(collapsible ? "details" : "div");
  wrapper.className = collapsible
    ? "notification-settings"
    : "notification-settings notification-settings--inline";
  if (collapsible) {
    const summary = document.createElement("summary");
    summary.textContent = "Email 通知";
    wrapper.append(summary);
  }
  const status = document.createElement("p");
  status.className = "form-status";
  status.setAttribute("role", "status");
  const form = document.createElement("form");
  const emailRow = document.createElement("p");
  emailRow.className = "muted";
  const emailLabel = document.createElement("label");
  emailLabel.textContent = "通知信箱";
  const email = document.createElement("input");
  email.type = "email";
  email.name = "email";
  email.autocomplete = "email";
  email.maxLength = 254;
  emailLabel.append(email);
  const choice = document.createElement("label");
  choice.className = "check";
  const replies = document.createElement("input");
  replies.type = "checkbox";
  replies.name = "replies";
  choice.append(
    replies,
    document.createTextNode("有人回覆我的留言時，寄 Email 通知我"),
  );
  const privacy = document.createElement("p");
  privacy.className = "muted";
  privacy.textContent =
    "信箱由你的登入帳號同步提供，不會公開顯示。你可以隨時關閉回覆通知。";
  const save = document.createElement("button");
  save.type = "submit";
  save.textContent = "保存通知設定";
  const resync = document.createElement("a");
  resync.className = "button secondary";
  resync.href = "/auth/login?return=%2Faccount";
  resync.textContent = "重新登入以同步信箱";
  resync.hidden = true;
  const actions = document.createElement("div");
  actions.className = "form-actions";
  actions.append(save, resync);
  form.append(emailRow, emailLabel, choice, privacy, actions);
  wrapper.append(form, status);
  section.append(wrapper);
  let available = false;
  let managedByOIDC = true;
  let currentEmail = "";
  let currentReplies = false;
  async function show(result) {
    available = !!result.available;
    managedByOIDC = result.managed_by_oidc !== false;
    currentEmail = result.email || "";
    currentReplies = !!result.replies;
    email.value = currentEmail;
    emailLabel.hidden = managedByOIDC;
    emailRow.hidden = !managedByOIDC;
    if (managedByOIDC) {
      text(
        emailRow,
        currentEmail
          ? "同步自登入帳號：" + currentEmail + "（如需變更信箱，請前往帳號中心修改後重新登入。）"
          : "尚未取得登入帳號的電子郵件。請重新登入以同步。",
      );
    }
    resync.hidden = !managedByOIDC || !!currentEmail;
    replies.checked = currentReplies;
    email.disabled = managedByOIDC || !available;
    replies.disabled = (!available && !currentReplies) || (managedByOIDC && !currentEmail && !currentReplies);
    save.disabled = (!available && !currentReplies) || (managedByOIDC && !currentEmail && !currentReplies);
    text(
      status,
      !available
        ? "Email 通知目前暫停寄送。"
        : !currentEmail
          ? "尚未同步電子郵件，暫無法開啟回覆通知。"
          : result.pending_verification
            ? "請先打開驗證信確認信箱，確認後才會寄送回覆通知。"
            : result.verified
              ? currentReplies ? "回覆通知已開啟。" : "已同步信箱，尚未開啟回覆通知。"
              : "你尚未啟用 Email 通知。",
    );
    await options.onUpdate?.(result);
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!available && replies.checked) {
      text(status, "通知目前暫停寄送，你仍可取消既有訂閱。");
      return;
    }
    const targetEmail = managedByOIDC ? currentEmail : email.value.trim();
    if (replies.checked && !targetEmail) {
      text(status, managedByOIDC ? "尚未從登入帳號同步電子郵件，請先重新登入。" : "請填寫接收通知的信箱。");
      return;
    }
    if (!managedByOIDC && !form.reportValidity()) return;
    save.disabled = true;
    try {
      const submitted = { email: targetEmail, replies: replies.checked };
      const result = await mutate("/api/v1/notifications/preferences", {
        method: "PUT",
        body: submitted,
      });
      await show(result);
      if (!result.pending_verification)
        text(status, result.replies ? "通知偏好已保存。" : "已關閉回覆通知。");
    } catch (error) {
      text(status, error.message);
    } finally {
      save.disabled = (!available && !currentReplies) || (managedByOIDC && !currentEmail && !currentReplies);
    }
  });
  try {
    await show(await api("/api/v1/notifications/preferences"));
  } catch (error) {
    form.hidden = true;
    text(status, "通知設定暫時無法載入。" + error.message);
  }
}

function dispatchTextInput(field) {
  field.dispatchEvent(new Event("input", { bubbles: true }));
  field.focus({ preventScroll: true });
}

let emotePicker = null;
function attachEmojiButton(field, toolbar) {
  if (!field || field.dataset.emojiPicker) return;
  field.dataset.emojiPicker = "ready";
  const trigger = button(
    "表情",
    () => {
      emotePicker ||= createEmotePicker();
      emotePicker.open(field, trigger);
    },
    "secondary emoji-picker-trigger",
  );
  if (toolbar) toolbar.append(trigger);
  else {
    const controls = document.createElement("div");
    controls.className = "comment-tools";
    controls.append(trigger);
    field.before(controls);
  }
}

function appendCommentContent(element, original, parts) {
  if (!Array.isArray(parts) || parts.length === 0 || parts.length > 500) {
    element.textContent = String(original || "").replace(/\r\n?/g, "\n").replace(/\n{3,}/g, "\n\n").replace(/^\n+|\n+$/g, "");
    return;
  }
  for (const part of parts) {
    if (typeof part.text === "string") {
      element.append(document.createTextNode(part.text.replace(/\r\n?/g, "\n").replace(/\n{3,}/g, "\n\n")));
      continue;
    }
    if (part.link && typeof part.link.url === "string") {
      const safeURL = safeCommentLinkURL(part.link.url);
      const label = typeof part.link.text === "string" && part.link.text ? part.link.text : part.link.url;
      if (!safeURL) {
        element.append(document.createTextNode(label));
        continue;
      }
      const anchor = document.createElement("a");
      anchor.className = part.link.external ? "comment-link comment-link--external" : "comment-link";
      anchor.href = safeURL;
      anchor.textContent = label;
      if (part.link.external) {
        anchor.rel = "noopener noreferrer ugc nofollow";
        if (effectiveReading?.open_external_new_tab) anchor.target = "_blank";
        if (typeof part.link.hint === "string" && part.link.hint) {
          anchor.dataset.externalHint = part.link.hint;
        }
      } else {
        anchor.rel = "ugc";
      }
      element.append(anchor);
      continue;
    }
    const item = part.emote;
    const url =
      item && /^[a-f0-9]{32}$/.test(item.id) ? emoteURL(item.url) : null;
    if (!url) {
      if (item?.id)
        element.append(document.createTextNode(":emote_" + item.id + ":"));
      continue;
    }
    const image = document.createElement("img");
    image.className = "inline-emote";
    image.src = url;
    image.alt = item.label || "表情";
    image.width = image.height = 24;
    image.loading = "lazy";
    image.decoding = "async";
    element.append(image);
  }
}

function safeCommentLinkURL(value) {
  if (typeof value !== "string" || !value.trim()) return null;
  try {
    const url = new URL(value);
    return ["https:", "http:"].includes(url.protocol) ? url.href : null;
  } catch {
    return null;
  }
}

function emoteURL(value) {
  if (typeof value !== "string" || !value.trim()) return null;
  try {
    const url = new URL(value, location.href);
    return url.origin === location.origin &&
      ["https:", "http:"].includes(url.protocol)
      ? url.href
      : null;
  } catch {
    return null;
  }
}

function uploadEmote(scope, label, file, packID = "") {
  const body = new FormData();
  body.append("scope", scope);
  body.append("file", file);
  body.append("label", label.trim() || file.name);
  if (packID && packID !== "default") body.append("pack_id", packID);
  return mutate("/api/v1/emotes/upload", { method: "POST", body });
}

const emoteDeleteMessage = "刪除後，已發佈內容中的這個表情會顯示為已移除。確定刪除？";

function createEmotePicker() {
  const dialog = document.createElement("dialog");
  dialog.className = "emoji-picker";
  dialog.setAttribute("aria-label", "選擇表情");
  const heading = document.createElement("h2");
  heading.textContent = "表情";
  const close = button("", () => dialog.close(), "secondary dialog-dismiss");
  close.setAttribute("aria-label", "關閉表情選單");
  const cross = document.createElement("span");
  cross.textContent = "×";
  cross.setAttribute("aria-hidden", "true");
  close.append(cross);
  const header = document.createElement("header");
  header.className = "emoji-picker-header";
  header.append(heading, close);
  const search = document.createElement("input");
  search.type = "search";
  search.autocomplete = "off";
  search.placeholder = "搜尋表情";
  search.setAttribute("aria-label", search.placeholder);
  const groups = document.createElement("nav");
  groups.className = "emoji-groups";
  groups.setAttribute("aria-label", "表情分類");
  const grid = document.createElement("div");
  grid.className = "emoji-grid";
  const more = button(
    "載入更多表情",
    () => loadCatalog(catalog.page + 1),
    "secondary",
  );
  more.hidden = true;
  const status = document.createElement("p");
  status.className = "form-status";
  status.setAttribute("role", "status");
  const upload = document.createElement("form");
  upload.className = "emoji-upload";
  const uploadTitle = document.createElement("h3");
  uploadTitle.textContent = "上傳自己的表情";
  const label = document.createElement("input");
  label.placeholder = "表情名稱";
  label.setAttribute("aria-label", "表情名稱");
  label.maxLength = 64;
  const file = document.createElement("input");
  file.type = "file";
  file.accept = "image/png,image/jpeg,image/gif,image/webp";
  file.required = true;
  file.setAttribute("aria-label", "表情圖片");
  const send = document.createElement("button");
  send.type = "submit";
  send.textContent = "上傳並插入";
  upload.append(uploadTitle, label, file, send);
  const uploadOptions = document.createElement("details");
  uploadOptions.className = "emoji-upload-options";
  const uploadSummary = document.createElement("summary");
  uploadSummary.textContent = "快速上傳";
  uploadOptions.append(uploadSummary, upload);
  const content = document.createElement("div");
  content.className = "emoji-picker-content";
  content.append(search, groups, grid, status, more, uploadOptions);
  dialog.append(header, content);
  document.body.append(dialog);
  let catalog = null;
  let groupID = "all";
  let field = null;
  let opener = null;
  let inserted = false;
  let opening = 0;
  let selection = null;
  let loading = false;

  function choose(item) {
    if (!field?.isConnected || field.value !== selection.value) {
      text(status, "文字已變更，請重新開啟表情選單。");
      return;
    }
    let value;
    if (item.url && emoteURL(item.url) && /^[a-f0-9]{32}$/.test(item.id))
      value = ":emote_" + item.id + ":";
    else if (
      !item.url &&
      typeof item.text === "string" &&
      item.text.length <= 1024
    )
      value = item.text;
    if (!value) return;
    field.setRangeText(value, selection.start, selection.end, "end");
    dispatchTextInput(field);
    inserted = true;
    dialog.close();
  }

  function renderItems() {
    grid.replaceChildren();
    const query = search.value.trim().toLocaleLowerCase();
    const categories = catalog?.groups || [];
    const choices = groupID === "all"
      ? categories.flatMap((item) => item.items)
      : (categories.find((item) => item.id === groupID)?.items || []);
    const items = choices.filter(
      (item) =>
        !query ||
        [item.label, item.text].some((value) => typeof value === "string" && value.toLocaleLowerCase().includes(query)),
    );
    for (const item of items) {
      const pick = button("", () => choose(item), "emoji-option");
      pick.title = item.label || item.text || "表情";
      pick.setAttribute("aria-label", pick.title);
      if (item.url) {
        const url = emoteURL(item.url);
        if (!url) continue;
        const image = document.createElement("img");
        image.src = url;
        image.alt = item.label || "表情";
        image.loading = "lazy";
        pick.append(image);
      } else if (typeof item.text === "string") {
        const glyph = document.createElement("span");
        glyph.textContent = item.text;
        if (Array.from(item.text).length >= 6) pick.classList.add("emoji-long");
        else glyph.className = "emoji-symbol";
        pick.append(glyph);
      } else {
        continue;
      }
      if (item.can_delete === true && /^[a-f0-9]{32}$/.test(item.id)) {
        const tile = document.createElement("div");
        tile.className = "emoji-tile";
        const remove = button(
          "刪除",
          () => deleteItem(item, remove),
          "secondary",
        );
        remove.setAttribute(
          "aria-label",
          "刪除表情「" + (item.label || "表情") + "」",
        );
        tile.append(pick, remove);
        grid.append(tile);
      } else {
        grid.append(pick);
      }
    }
    more.hidden = !(catalog?.page * catalog?.page_size < catalog?.total);
    text(
      status,
      items.length ? "" : query ? "找不到符合的表情。" : "這個分類還沒有表情。",
    );
  }

  function renderGroups() {
    groups.replaceChildren();
    const categories = [{ id: "all", label: "全部" }, ...(catalog?.groups || []).filter((item) => item.items.length > 0)];
    for (const item of categories) {
      const trigger = button(
        item.label || item.id,
        () => {
          groupID = item.id;
          for (const sibling of groups.querySelectorAll("button")) {
            sibling.setAttribute("aria-pressed", String(sibling === trigger));
          }
          renderItems();
        },
        "secondary",
      );
      trigger.setAttribute("aria-pressed", String(item.id === groupID));
      groups.append(trigger);
    }
  }

  async function loadCatalog(page = 1) {
    if (loading) return;
    loading = true;
    more.disabled = true;
    text(status, "正在載入表情…");
    try {
      const next = await api(
        "/api/v1/emotes" + (page > 1 ? "?page=" + page : ""),
      );
      if (
        !Array.isArray(next.groups) ||
        next.groups.some((item) => !Array.isArray(item.items))
      )
        throw new Error("表情清單暫時無法讀取。");
      if (page > 1) {
        for (const nextGroup of next.groups) {
          const oldGroup = catalog.groups.find(
            (item) => item.id === nextGroup.id,
          );
          if (oldGroup) {
            const known = new Set(oldGroup.items.map((item) => item.id));
            oldGroup.items.push(
              ...nextGroup.items.filter((item) => !known.has(item.id)),
            );
          } else {
            catalog.groups.push(nextGroup);
          }
        }
        catalog.page = next.page;
        catalog.page_size = next.page_size;
        catalog.total = next.total;
      } else {
        catalog = next;
      }
      if (groupID !== "all" && !catalog.groups.some((item) => item.id === groupID && item.items.length))
        groupID = "all";
      renderGroups();
      renderItems();
    } catch (error) {
      text(status, error.message);
    } finally {
      loading = false;
      more.disabled = false;
    }
  }

  async function deleteItem(item, remove) {
    if (
      loading ||
      !(await HoshikiUI.confirm({
        title: "刪除貼圖",
        message: emoteDeleteMessage,
        confirmLabel: "確定刪除",
        tone: "danger",
      }))
    )
      return;
    loading = true;
    remove.disabled = true;
    try {
      await mutate("/api/v1/emotes/" + item.id, { method: "DELETE" });
      // Deletion shifts subsequent pages, so restart from page one.
      for (const category of catalog.groups)
        category.items = category.items.filter(
          (candidate) => candidate.id !== item.id,
        );
      renderItems();
      loading = false;
      await loadCatalog();
    } catch (error) {
      text(status, error.message);
    } finally {
      loading = false;
      remove.disabled = false;
    }
  }

  search.addEventListener("input", renderItems);
  grid.addEventListener("keydown", (event) => {
    const choices = [...grid.querySelectorAll(".emoji-option")];
    const current = choices.indexOf(document.activeElement);
    if (current < 0) return;
    const columns =
      getComputedStyle(grid).gridTemplateColumns.split(" ").filter(Boolean)
        .length || 8;
    const movement = {
      ArrowRight: 1,
      ArrowLeft: -1,
      ArrowDown: columns,
      ArrowUp: -columns,
    }[event.key];
    let next =
      movement === undefined
        ? undefined
        : (current + movement + choices.length) % choices.length;
    if (event.key === "Home") next = 0;
    if (event.key === "End") next = choices.length - 1;
    if (next !== undefined) {
      event.preventDefault();
      choices[next].focus();
    }
  });
  dialog.addEventListener("close", () => {
    (inserted ? field : opener)?.focus({ preventScroll: true });
  });
  upload.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!file.files[0] || !upload.reportValidity()) return;
    const scope = field?.closest("#editor") ? "site" : "personal";
    const session = opening;
    send.disabled = true;
    text(status, "正在上傳表情…");
    try {
      const result = await uploadEmote(scope, label.value, file.files[0]);
      const item = result.item || result;
      await loadCatalog();
      if (opening === session) {
        upload.reset();
        if (dialog.open) choose(item);
      }
    } catch (error) {
      if (opening === session) text(status, error.message);
    } finally {
      send.disabled = false;
    }
  });
  return {
    open(target, trigger) {
      opening++;
      field = target;
      opener = trigger;
      inserted = false;
      selection = {
        start: field.selectionStart,
        end: field.selectionEnd,
        value: field.value,
      };
      search.value = "";
      groupID = "all";
      upload.hidden =
        !identity?.authenticated || !hasPermission("emotes.manage") || !field?.closest("#editor");
      uploadOptions.hidden = upload.hidden;
      uploadOptions.open = false;
      dialog.showModal();
      if (catalog) {
        renderGroups();
        renderItems();
      }
      loadCatalog();
      // On touch screens the dialog keeps its first control focused, so the
      // keyboard does not cover the choices before the reader asks to search.
      if (!window.matchMedia?.("(pointer: coarse)").matches) search.focus();
    },
  };
}

let imageViewer = null;

function handleFriendImageErrors() {
  for (const image of document.querySelectorAll(
    ".friend-avatar, .friend-preview",
  )) {
    const showFallback = () => {
      if (image.classList.contains("friend-preview")) {
        const link = image.closest("a");
        if (link) link.hidden = true;
        else image.hidden = true;
        return;
      }
      const fallback = document.createElement("span");
      fallback.className = "friend-placeholder";
      fallback.setAttribute("aria-hidden", "true");
      const name = image
        .closest(".friend-heading")
        ?.querySelector("h3")
        ?.textContent.trim();
      fallback.textContent = Array.from(name || "✦")[0];
      image.replaceWith(fallback);
    };
    image.addEventListener("error", showFallback, { once: true });
    if (image.complete && !image.naturalWidth) showFallback();
  }
}

function enhanceImages() {
  const selector =
    ".prose img:not(.inline-emote):not(.emote), img[data-lightbox]";
  for (const image of document.querySelectorAll(selector)) {
    if (image.closest("a[href]")) continue;
    image.tabIndex = 0;
    image.setAttribute("role", "button");
    image.setAttribute(
      "aria-label",
      image.alt ? "放大圖片：" + image.alt : "放大圖片",
    );
    if (!image.loading) image.loading = "lazy";
    image.decoding = "async";
  }
  if (document.documentElement.dataset.imageViewer === "ready") return;
  document.documentElement.dataset.imageViewer = "ready";
  function openImage(target) {
    const images = [...document.querySelectorAll(selector)].filter((img) => !img.closest("a[href]"));
    if (!images.includes(target)) return;
    if (!imageViewer) imageViewer = createImageViewer();
    imageViewer.open(images, images.indexOf(target));
  }
  document.addEventListener("click", (event) => {
    const image = event.target.closest?.(selector);
    if (
      !image ||
      image.closest("a[href]") ||
      event.button !== 0 ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    event.preventDefault();
    openImage(image);
  });
  document.addEventListener("keydown", (event) => {
    if (
      (event.key === "Enter" || event.key === " ") &&
      event.target.matches?.(selector) &&
      !event.target.closest("a[href]")
    ) {
      event.preventDefault();
      openImage(event.target);
    }
  });
}

function createImageViewer() {
  const dialog = document.createElement("dialog");
  dialog.className = "hoshiki-lightbox";
  dialog.setAttribute("aria-label", "圖片預覽");
  const close = button("關閉", () => dialog.close(), "lightbox-close");
  close.setAttribute("aria-label", "關閉圖片預覽");
  const figure = document.createElement("figure");
  const image = document.createElement("img");
  const caption = document.createElement("figcaption");
  figure.append(image, caption);
  let images = [];
  let index = 0;
  let previousFocus = null;
  const previous = button("上一張", () => show(index - 1), "lightbox-previous");
  const next = button("下一張", () => show(index + 1), "lightbox-next");
  const original = document.createElement("a");
  original.textContent = "開啟原圖";
  original.target = "_blank";
  original.rel = "noopener noreferrer";
  original.className = "lightbox-original";
  const controls = document.createElement("div");
  controls.className = "lightbox-controls";
  controls.append(previous, original, next);
  dialog.append(close, figure, controls);
  document.body.append(dialog);
  function show(number) {
    index = (number + images.length) % images.length;
    const source = images[index];
    let url = new URL(
      source.dataset.original || source.currentSrc || source.src,
      location.href,
    );
    if (!["http:", "https:"].includes(url.protocol))
      url = new URL(source.src, location.href);
    if (url.origin === location.origin && url.pathname.startsWith("/media/"))
      url.searchParams.delete("width");
    image.src = url.href;
    image.alt = source.alt || "";
    caption.textContent = source.alt || "";
    caption.hidden = !caption.textContent;
    original.href = url.href;
    applyExternalLinks(dialog);
    previous.hidden = next.hidden = images.length < 2;
  }
  dialog.addEventListener("keydown", (event) => {
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      show(index - 1);
    }
    if (event.key === "ArrowRight") {
      event.preventDefault();
      show(index + 1);
    }
  });
  dialog.addEventListener("click", (event) => {
    if (event.target === dialog) dialog.close();
  });
  dialog.addEventListener("close", () => {
    image.removeAttribute("src");
    previousFocus?.focus({ preventScroll: true });
  });
  return {
    open(items, selected) {
      images = items;
      previousFocus = document.activeElement;
      show(selected);
      dialog.showModal();
      close.focus();
    },
  };
}

function hasPermission(permission) {
  return Array.isArray(identity?.permissions) ? identity.permissions.includes(permission) : !!identity?.admin;
}

async function initializeCompose() {
  const form = $("#compose-entry");
  const status = $("#compose-status");
  const submit = form.querySelector('[type="submit"]');
  if (!identity.authenticated || !hasPermission("entries.create")) { form.hidden = true; text(status, "此帳號沒有發文權限。"); return; }
  const publish = form.elements.namedItem("publish");
  const recoveryKey = "hoshiki:" + location.origin + ":compose:" + identity.member_id;
  let pending = readDraft(recoveryKey);
  if (!pending?.entry?.id || !pending?.body) pending = null;
  const freeze = value => {
    for (const name of ["title", "slug", "body"]) form.elements.namedItem(name).disabled = value;
    publish.disabled = value || !hasPermission("entries.publish");
  };
  if (pending) {
    for (const name of ["title", "slug", "body"]) form.elements.namedItem(name).value = pending.body[name];
    publish.checked = pending.publish; freeze(!pending.refused);
    text(status, pending.refused ? "上次文章已存為草稿，但未能發佈。請修改後再保存。" : "上次文章已保存，按保存文章以完成尚未確認的發佈。");
  } else freeze(false);
  form.onsubmit = async event => {
    event.preventDefault(); submit.disabled = true;
    const values = new FormData(form);
    const body = { kind: "post", title: values.get("title"), slug: values.get("slug"), body: values.get("body"), format: "markdown", author_name: identity.display_name, visibility: "public", allow_comments: true, allow_feed: true, taxonomies: [], media_ids: [] };
    try {
      if (!pending || pending.refused) {
        const saved = pending?.entry;
        let entry;
        try {
          entry = await (saved
            ? mutate(`/api/v1/entries/${saved.id}`, { method: "PUT", body: { ...body, revision: saved.revision } })
            : mutate("/api/v1/entries", { method: "POST", body }));
        } catch (error) {
          // The draft was changed, deleted or closed to this account elsewhere:
          // the next attempt starts a new one.
          if (saved && [403, 404, 409].includes(error.status)) { pending = null; removeDraft(recoveryKey); }
          throw error;
        }
        pending = { entry, body, publish: publish.checked };
        writeDraft(recoveryKey, pending); freeze(true);
      }
      if (pending.publish) {
        try {
          await mutate(`/api/v1/entries/${pending.entry.id}/publish`, { method: "POST", body: { revision: pending.entry.revision } });
        } catch (error) {
          // Sending a refused publication again cannot succeed. Let the author
          // change the text, which the next attempt saves to the same draft.
          if (error.status >= 400 && error.status < 500 && ![401, 408, 429].includes(error.status)) {
            pending.refused = true; writeDraft(recoveryKey, pending); freeze(false);
          }
          throw error;
        }
      }
      text(status, pending.publish ? "文章已發佈。" : "草稿已保存。");
      pending = null; removeDraft(recoveryKey); form.reset(); freeze(false);
    } catch (error) { text(status, error.message); }
    finally { submit.disabled = false; }
  };
}

init().catch(() => {
  text($("#admin-gate"), "頁面尚未完成載入，請重新整理。");
});
