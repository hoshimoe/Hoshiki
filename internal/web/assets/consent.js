(() => {
  if (window.HoshikiConsent) return;
  const cookieName = "hoshiki.consent";
  const preferenceKeys = [
    "hoshiki.colorMode",
    "hoshiki.bloom",
    "hoshiki.readingPreferences",
    "hoshiki.translationLanguage",
    "hoshiki.notices.ack",
  ];
  const sharedConfig = (() => {
    try {
      const raw = document.documentElement?.dataset?.sharedPrefs;
      if (!raw) return null;
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === "object" && !Array.isArray(parsed)
        ? parsed
        : null;
    } catch {
      return null;
    }
  })();

  function matchesDomain(domain) {
    if (!domain) return false;
    const host = (location.hostname || "").toLowerCase().replace(/\.$/, "");
    const target = String(domain).toLowerCase().replace(/^\./, "").replace(/\.$/, "");
    return Boolean(target && (host === target || host.endsWith("." + target)));
  }

  function sharedCookieDomain() {
    if (sharedConfig?.cookie_domain && matchesDomain(sharedConfig.cookie_domain)) {
      return String(sharedConfig.cookie_domain).toLowerCase().replace(/^\./, "").replace(/\.$/, "");
    }
    return "";
  }

  function readSharedCookie(name) {
    if (!name) return "";
    const prefix = name + "=";
    for (const part of document.cookie.split(";")) {
      const trimmed = part.trim();
      if (!trimmed.startsWith(prefix)) continue;
      try {
        return decodeURIComponent(trimmed.slice(prefix.length));
      } catch {
        return trimmed.slice(prefix.length);
      }
    }
    return "";
  }

  function writeSharedCookie(name, value, maxAge = 31536000) {
    if (!name) return false;
    const secure = location.protocol === "https:" ? "; Secure" : "";
    const domain = sharedCookieDomain();
    try {
      if (domain) {
        // Expire any legacy host-only copy before setting the shared domain cookie.
        document.cookie = `${name}=; Path=/; SameSite=Lax; Max-Age=0${secure}`;
      }
      document.cookie =
        `${name}=${encodeURIComponent(value)}; Path=/; SameSite=Lax; Max-Age=${maxAge}` +
        (domain ? `; Domain=${domain}` : "") +
        secure;
      return true;
    } catch {
      return false;
    }
  }

  function removeSharedCookie(name) {
    if (!name) return;
    const secure = location.protocol === "https:" ? "; Secure" : "";
    const domain = sharedCookieDomain();
    try {
      document.cookie = `${name}=; Path=/; SameSite=Lax; Max-Age=0${secure}`;
      if (domain) {
        document.cookie = `${name}=; Path=/; SameSite=Lax; Max-Age=0; Domain=${domain}${secure}`;
      }
    } catch {}
  }

  function hasSharedConsent() {
    if (!sharedConfig?.consent_cookie) return true;
    return readSharedCookie(sharedConfig.consent_cookie) === sharedConfig.consent_allowed;
  }

  function ensureSharedConsent() {
    if (!current.preferences) return false;
    if (sharedConfig?.consent_cookie && !hasSharedConsent()) {
      current = { ...current, decided: true };
      writeSharedCookie(sharedConfig.consent_cookie, sharedConfig.consent_allowed);
    }
    return true;
  }

  function readLocalConsent() {
    const raw = readSharedCookie(cookieName);
    if (!raw) return null;
    try {
      const value = JSON.parse(raw);
      if (
        typeof value.preferences === "boolean" &&
        typeof value.third_party_avatars === "boolean"
      ) {
        return { ...value, decided: true };
      }
    } catch {}
    return null;
  }

  let current = readCookie();

  function readCookie() {
    const local = readLocalConsent();
    if (sharedConfig?.consent_cookie) {
      const token = readSharedCookie(sharedConfig.consent_cookie);
      if (token === sharedConfig.consent_essential) {
        return { preferences: false, third_party_avatars: false, decided: true };
      }
      if (token === sharedConfig.consent_allowed) {
        return {
          preferences: true,
          third_party_avatars: local ? local.third_party_avatars : true,
          decided: true,
        };
      }
      if (local) return local;
      return { preferences: true, third_party_avatars: true, decided: false };
    }
    if (local) return local;
    return { preferences: true, third_party_avatars: true, decided: false };
  }

  function clearRandomBloomCookie() {
    const secure = location.protocol === "https:" ? "; Secure" : "";
    document.cookie = "hoshiki.bloom_random=; Path=/; SameSite=Lax; Max-Age=0" + secure;
    const domain = sharedCookieDomain();
    if (domain) {
      document.cookie = "hoshiki.bloom_random=; Path=/; SameSite=Lax; Max-Age=0; Domain=" + domain + secure;
    }
  }

  function clearPreferences() {
    for (const key of preferenceKeys) {
      try {
        localStorage.removeItem(key);
      } catch {}
    }
    document.cookie =
      "hoshiki.preferences=; Path=/; SameSite=Lax; Max-Age=0" +
      (location.protocol === "https:" ? "; Secure" : "");
    document.cookie =
      "hoshiki.translation=; Path=/; SameSite=Lax; Max-Age=0" +
      (location.protocol === "https:" ? "; Secure" : "");
    if (sharedConfig?.language_cookie) removeSharedCookie(sharedConfig.language_cookie);
    if (sharedConfig?.theme_cookie) removeSharedCookie(sharedConfig.theme_cookie);
    clearRandomBloomCookie();
  }

  function persist() {
    const value = JSON.stringify({
      preferences: current.preferences,
      third_party_avatars: current.third_party_avatars,
    });
    document.cookie =
      cookieName +
      "=" +
      encodeURIComponent(value) +
      "; Path=/; SameSite=Lax; Max-Age=31536000" +
      (location.protocol === "https:" ? "; Secure" : "");
    if (sharedConfig?.consent_cookie) {
      writeSharedCookie(
        sharedConfig.consent_cookie,
        current.preferences ? sharedConfig.consent_allowed : sharedConfig.consent_essential,
      );
    }
  }

  function state() {
    return {
      preferences: current.preferences,
      third_party_avatars: current.third_party_avatars,
      decided: current.decided,
    };
  }
  function notify(source) {
    window.dispatchEvent(
      new CustomEvent("hoshiki:consent", { detail: { ...state(), source } }),
    );
  }
  function update(value) {
    current = {
      preferences:
        typeof value.preferences === "boolean"
          ? value.preferences
          : current.preferences,
      third_party_avatars:
        typeof value.third_party_avatars === "boolean"
          ? value.third_party_avatars
          : current.third_party_avatars,
      decided: true,
    };
    persist();
    // Publish the cookie before key removals can notify another tab.
    if (!current.preferences) clearPreferences();
    notify("local");
    return state();
  }

  if (!current.decided) {
    let existingChoice = false;
    try {
      existingChoice = ["auto", "light", "dark"].includes(
        localStorage.getItem("hoshiki.colorMode"),
      );
      let reading = JSON.parse(
        localStorage.getItem("hoshiki.readingPreferences"),
      );
      if (!reading) {
        const previous = readSharedCookie("hoshiki.preferences");
        if (previous) reading = JSON.parse(previous);
      }
      if (reading && typeof reading === "object") {
        existingChoice ||=
          typeof reading.open_external_new_tab === "boolean" ||
          ["oldest", "newest"].includes(reading.comment_order) ||
          ["name", "created", "category", "random"].includes(
            reading.links_sort,
          ) ||
          ["asc", "desc"].includes(reading.links_direction) ||
          (typeof reading.links_category === "string" &&
            reading.links_category.length > 0);
      }
      if (readSharedCookie("hoshiki.translation")) {
        existingChoice = true;
      }
    } catch {}
    if (existingChoice) {
      current = {
        preferences: true,
        third_party_avatars: true,
        decided: true,
      };
      persist();
    }
  } else if (!current.preferences) clearPreferences();

  window.HoshikiConsent = Object.freeze({
    state,
    update,
    refresh,
    sharedPrefs: () => (sharedConfig ? { ...sharedConfig } : null),
    hasSharedConsent,
    ensureSharedConsent,
    readSharedCookie,
    writeSharedCookie,
    removeSharedCookie,
  });
  function refresh() {
    const latest = readCookie();
    if (JSON.stringify(latest) === JSON.stringify(current)) return;
    current = latest;
    if (!current.preferences) clearPreferences();
    notify("refresh");
  }
  window.addEventListener("focus", refresh);
  window.addEventListener("pageshow", refresh);
  window.addEventListener("storage", (event) => {
    if (event.key === null || preferenceKeys.includes(event.key)) refresh();
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refresh();
  });
})();
