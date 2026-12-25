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
  let current = readCookie();

  function readCookie() {
    const entry = document.cookie
      .split(";")
      .map((value) => value.trim())
      .find((value) => value.startsWith(cookieName + "="));
    if (entry) {
      try {
        const value = JSON.parse(
          decodeURIComponent(entry.slice(cookieName.length + 1)),
        );
        if (
          typeof value.preferences === "boolean" &&
          typeof value.third_party_avatars === "boolean"
        )
          return { ...value, decided: true };
      } catch {}
    }
    return { preferences: true, third_party_avatars: true, decided: false };
  }

  function sharedCookieDomain() {
    const host = location.hostname || "";
    if (host === "hoshiki.moe" || host.endsWith(".hoshiki.moe")) return ".hoshiki.moe";
    if (host === "hoshivel.com" || host.endsWith(".hoshivel.com")) return ".hoshivel.com";
    return "";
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
        const previous = document.cookie
          .split(";")
          .map((value) => value.trim())
          .find((value) => value.startsWith("hoshiki.preferences="));
        if (previous)
          reading = JSON.parse(
            decodeURIComponent(previous.slice("hoshiki.preferences=".length)),
          );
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
      const savedTranslation = document.cookie
        .split(";")
        .map((value) => value.trim())
        .find((value) => value.startsWith("hoshiki.translation="));
      if (savedTranslation && savedTranslation.slice("hoshiki.translation=".length)) {
        existingChoice = true;
      }
      if (document.cookie.split(";").some((entry) => entry.trim() === "hoshiki.bloom_random=1")) {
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

  window.HoshikiConsent = Object.freeze({ state, update, refresh });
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
