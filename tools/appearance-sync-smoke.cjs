const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const { JSDOM, CookieJar } = require("jsdom");

const repository = path.join(__dirname, "..");
const baseline = process.argv.includes("--baseline");
const baselineRevision = "1b0811f8de293fffd110b09feab877a3e4ee3af5";
const modeKey = "hoshiki.colorMode";
const bloomKey = "hoshiki.bloom";

function source(relative) {
  return baseline
    ? execFileSync("git", ["show", `${baselineRevision}:${relative}`], {
        cwd: repository,
        encoding: "utf8",
      })
    : fs.readFileSync(path.join(repository, relative), "utf8");
}

const consentSource = source("internal/web/assets/consent.js");
const colorSource = source("internal/web/assets/color-mode.js");
const siteSource = source("internal/web/assets/site.js");
const appearance = source("internal/web/templates/appearance.gohtml")
  .replace('{{define "appearance"}}', "")
  .replace(/{{end}}\s*$/, "");

const settle = async () => {
  // Storage events are separate asynchronous tasks in other documents.
  for (let n = 0; n < 4; n++) await new Promise(resolve => setTimeout(resolve, 0));
};

class Browser {
  constructor({ preferences = false, mode = null, bloom = null } = {}) {
    this.cookies = new CookieJar();
    this.values = new Map();
    this.tabs = new Set();
    this.suspended = new Set();
    this.writes = [];
    this.systemDark = true;
    this.mediaListeners = new Map();
    this.setConsentCookie(preferences);
    if (mode !== null) this.values.set(modeKey, mode);
    if (bloom !== null) this.values.set(bloomKey, bloom);
  }

  setConsentCookie(preferences) {
    this.cookies.setCookieSync(
      "hoshiki.consent=" +
        encodeURIComponent(JSON.stringify({ preferences, third_party_avatars: false })) +
        "; Path=/; Secure; SameSite=Lax",
      "https://blog.example/",
    );
  }

  notify(sender, key, oldValue, newValue) {
    for (const recipient of this.tabs) {
      if (recipient === sender) continue;
      setTimeout(() => {
        if (!this.tabs.has(recipient) || this.suspended.has(recipient)) return;
        const event = new recipient.StorageEvent("storage", {
          key,
          oldValue,
          newValue,
          url: sender.location.href,
        });
        Object.defineProperty(event, "storageArea", { value: recipient.localStorage });
        recipient.dispatchEvent(event);
      }, 0);
    }
  }

  open(url = "/") {
    const w = new JSDOM(
      `<!doctype html><html><head></head><body data-theme="paper">${appearance}</body></html>`,
      { url: "https://blog.example" + url, runScripts: "outside-only", cookieJar: this.cookies },
    ).window;
    const browser = this;
    const storage = {
      get length() { return browser.values.size; },
      key(index) { return [...browser.values.keys()][index] ?? null; },
      getItem(key) { return browser.values.has(String(key)) ? browser.values.get(String(key)) : null; },
      setItem(key, value) {
        key = String(key);
        value = String(value);
        const oldValue = this.getItem(key);
        browser.writes.push({ tab: w, key, operation: "set", value });
        browser.values.set(key, value);
        if (value !== oldValue) browser.notify(w, key, oldValue, value);
      },
      removeItem(key) {
        key = String(key);
        const oldValue = this.getItem(key);
        browser.writes.push({ tab: w, key, operation: "remove" });
        browser.values.delete(key);
        if (oldValue !== null) browser.notify(w, key, oldValue, null);
      },
      clear() {
        const hadValues = browser.values.size > 0;
        browser.writes.push({ tab: w, key: null, operation: "clear" });
        browser.values.clear();
        if (hadValues) browser.notify(w, null, null, null);
      },
    };
    Object.defineProperty(w, "localStorage", { value: storage });
    this.mediaListeners.set(w, []);
    w.matchMedia = () => ({
      get matches() { return browser.systemDark; },
      addEventListener(type, listener) {
        if (type === "change") browser.mediaListeners.get(w).push(listener);
      },
      removeEventListener(type, listener) {
        if (type === "change") {
          browser.mediaListeners.set(w, browser.mediaListeners.get(w).filter(value => value !== listener));
        }
      },
    });
    this.tabs.add(w);
    w.eval(consentSource);
    w.eval(colorSource);
    return w;
  }

  close(w) {
    this.tabs.delete(w);
    this.suspended.delete(w);
    this.mediaListeners.delete(w);
    w.close();
  }

  closeAll() { for (const w of [...this.tabs]) this.close(w); }

  setSystemDark(value) {
    this.systemDark = value;
    for (const callbacks of this.mediaListeners.values()) {
      for (const callback of callbacks) callback({ matches: value });
    }
  }
}

function choose(w, value) {
  w.document.querySelector("button[data-color-mode]").click();
  w.document.querySelector(`[data-color-option="${value}"]`).click();
}

function scheme(w, expected, message) {
  assert.equal(w.document.documentElement.dataset.colorScheme, expected, message);
}

function pageShow(w) {
  const event = new w.Event("pageshow");
  Object.defineProperty(event, "persisted", { value: true });
  w.dispatchEvent(event);
}

function noModeWrites(browser, w, message) {
  assert.equal(browser.writes.filter(write => write.tab === w && write.key === modeKey && write.operation === "set").length, 0, message);
}

async function savedLightSurvivesNewAdminAndReload() {
  const browser = new Browser({ preferences: true, mode: "dark" });
  try {
    const front = browser.open("/");
    choose(front, "light");
    assert.equal(browser.values.get(modeKey), "light");
    let admin = browser.open("/admin#admin-entries");
    scheme(admin, "light", "new admin must use the stored explicit day choice on a dark system");
    browser.close(admin);
    admin = browser.open("/admin#admin-entries");
    scheme(admin, "light", "admin reload must retain the explicit day choice");
    browser.setSystemDark(false);
    browser.setSystemDark(true);
    scheme(front, "light", "system change must not override explicit day");
    scheme(admin, "light", "system change must not override explicit admin day");
    noModeWrites(browser, admin, "loading/reloading admin must not overwrite stored appearance");
  } finally { browser.closeAll(); }
}

async function noConsentKeepsAppearanceInThisDocumentOnly() {
  const browser = new Browser();
  try {
    const front = browser.open("/");
    choose(front, "light");
    scheme(front, "light");
    assert.equal(browser.values.has(modeKey), false, "no optional persistence before consent");
    const admin = browser.open("/admin#admin-entries");
    scheme(admin, "dark", "a fresh unconsented document continues to follow the system");
    front.HoshikiConsent.update({ preferences: true });
    assert.equal(browser.values.get(modeKey), "light", "local grant must remember this document's current choice");
    front.HoshikiConsent.update({ preferences: false });
    scheme(front, "light", "local withdrawal must preserve current in-memory appearance");
    assert.equal(browser.values.has(modeKey), false);
    await settle();
  } finally { browser.closeAll(); }
}

async function remoteGrantNeverWritesTheOldAdminMode() {
  const browser = new Browser();
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    choose(front, "light");
    front.HoshikiConsent.update({ preferences: true });
    await settle();
    admin.dispatchEvent(new admin.Event("focus"));
    await settle();
    assert.equal(browser.values.get(modeKey), "light", "focusing a stale-consent admin must not replace light with its old auto mode");
    scheme(front, "light");
    scheme(admin, "light", "remote grant must read the latest stored appearance");
    noModeWrites(browser, admin, "remote grant/focus is a read, not a new appearance choice");
  } finally { browser.closeAll(); }
}

async function remoteRevocationDoesNotTurnTheOtherDocumentDark() {
  const browser = new Browser({ preferences: true, mode: "light" });
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    front.HoshikiConsent.update({ preferences: false });
    await settle();
    scheme(front, "light");
    scheme(admin, "light", "consent-driven key removal must not be interpreted as selecting auto");
    admin.dispatchEvent(new admin.Event("focus"));
    pageShow(admin);
    await settle();
    scheme(admin, "light", "refreshing withdrawn consent must preserve the current document's mode");
    assert.equal(admin.HoshikiConsent.state().preferences, false);
    assert.equal(browser.values.has(modeKey), false);
    choose(admin, "dark");
    assert.equal(browser.values.has(modeKey), false, "a revoked stale admin must not resume writing optional preferences");
  } finally { browser.closeAll(); }
}

async function focusAndHistoryRestoreRecoverMissedStorageEvents() {
  const browser = new Browser({ preferences: true, mode: "dark" });
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    browser.suspended.add(admin);
    choose(front, "light");
    await settle();
    scheme(admin, "dark", "the fixture deliberately withholds storage delivery");
    browser.suspended.delete(admin);
    admin.dispatchEvent(new admin.Event("focus"));
    await settle();
    scheme(admin, "light", "focus must refresh stored mode even when consent itself did not change");
    browser.suspended.add(admin);
    choose(front, "dark");
    await settle();
    browser.suspended.delete(admin);
    pageShow(admin);
    await settle();
    scheme(admin, "dark", "history restoration must refresh a suspended document's stored mode");
    noModeWrites(browser, admin, "restoring an existing document must not persist its stale mode");
  } finally { browser.closeAll(); }
}

async function manualStorageClearStillResetsAutoWhenConsentRemains() {
  const browser = new Browser({ preferences: true, mode: "light", bloom: "rose" });
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    front.localStorage.clear();
    await settle();
    assert.equal(admin.HoshikiConsent.state().preferences, true);
    assert.equal(admin.document.documentElement.dataset.colorMode, "auto");
    scheme(admin, "dark", "manual storage.clear with consent retained still means auto");
    assert.equal(admin.document.documentElement.dataset.bloom, undefined);
    assert.equal(browser.values.size, 0, "receiving clear must not recreate removed keys");
  } finally { browser.closeAll(); }
}

async function remoteGrantWithNoStoredChoiceWaitsWithoutWriting() {
  const browser = new Browser();
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    // Another document can persist the cookie just before writing its mode.
    browser.setConsentCookie(true);
    admin.dispatchEvent(new admin.Event("focus"));
    await settle();
    assert.equal(admin.HoshikiConsent.state().preferences, true);
    assert.equal(browser.values.has(modeKey), false, "a remote grant must not invent a stored auto choice");
    noModeWrites(browser, admin, "remote grant without a value must remain read-only");
    front.localStorage.setItem(modeKey, "light");
    await settle();
    scheme(admin, "light", "the later authoritative storage write must still be consumed");
  } finally { browser.closeAll(); }
}

async function staleQueuedStorageEventCannotUndoTheCurrentChoice() {
  const browser = new Browser({ preferences: true, mode: "dark" });
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    const delayed = new admin.StorageEvent("storage", {
      key: modeKey,
      oldValue: "light",
      newValue: "dark",
      url: front.location.href,
    });
    Object.defineProperty(delayed, "storageArea", { value: admin.localStorage });
    choose(front, "light");
    await settle();
    scheme(admin, "light");
    // A historical event may be delivered after this document was suspended.
    // The actual shared value is now light, regardless of that event's payload.
    admin.dispatchEvent(delayed);
    scheme(admin, "light", "a delayed event must not replay an obsolete dark value");
    assert.equal(browser.values.get(modeKey), "light");
    noModeWrites(browser, admin, "consuming delayed events must remain read-only");
  } finally { browser.closeAll(); }
}

async function remoteConsentGrantDoesNotOverwriteReadingPreferences() {
  const browser = new Browser();
  const readingKey = "hoshiki.readingPreferences";
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    const calls = [];
    for (const w of [front, admin]) {
      w.fetch = async url => {
        calls.push(url);
        assert.equal(url, "/api/v1/reading-settings", "this minimal page needs no unrelated API");
        // Consent initialization is synchronous. An unavailable policy avoids
        // unrelated reading-policy normalization and any identity/admin work.
        return { ok: false, status: 503, json: async () => ({ error: { message: "fixture policy unavailable" } }) };
      };
      w.eval(siteSource);
    }
    await settle();
    front.eval('saveReadingPreferences({comment_order:"oldest",links_sort:"name"})');
    admin.eval('saveReadingPreferences({comment_order:"newest",links_sort:"random"})');
    assert.equal(browser.values.has(readingKey), false, "temporary reading choices stay unpersisted without consent");
    front.HoshikiConsent.update({ preferences: true });
    const expected = { comment_order: "oldest", links_sort: "name" };
    assert.deepEqual(JSON.parse(browser.values.get(readingKey)), expected, "local consent saves the current document's reading choices");
    await settle();
    admin.dispatchEvent(new admin.Event("focus"));
    pageShow(admin);
    await settle();
    assert.deepEqual(JSON.parse(browser.values.get(readingKey)), expected, "remote consent must not save the admin's older temporary reading choices");
    const cookie = admin.document.cookie.split(";").map(value => value.trim()).find(value => value.startsWith("hoshiki.preferences="));
    assert.ok(cookie, "the originating document's reading cookie must remain present");
    assert.deepEqual(JSON.parse(decodeURIComponent(cookie.slice("hoshiki.preferences=".length))), expected);
    assert.equal(browser.writes.filter(write => write.tab === admin && write.key === readingKey && write.operation === "set").length, 0, "remote grant must not write reading preferences");
    assert.ok(calls.length >= 2, "both real site bootstraps initialized their consent UI");
    assert.deepEqual([...new Set(calls)], ["/api/v1/reading-settings"], "the fixture must not trigger unrelated account/admin requests");
  } finally { browser.closeAll(); }
}

async function revokedCookieBlocksAppearanceWritesBeforeStorageDelivery() {
  for (const choice of ["mode", "bloom"]) {
    const browser = new Browser({ preferences: true, mode: "light", bloom: "rose" });
    try {
      const front = browser.open("/");
      const admin = browser.open("/admin#admin-entries");
      admin.document.querySelector("button[data-color-mode]").click();
      const checkpoint = browser.writes.length;
      front.HoshikiConsent.update({ preferences: false });
      // The cookie is shared synchronously, but the key-removal storage events
      // are still queued. An already-open menu can receive a choice meanwhile.
      if (choice === "mode") {
        admin.document.querySelector('[data-color-option="dark"]').click();
        scheme(admin, "dark", "the new explicit choice still applies in this document");
      } else {
        admin.document.querySelector('[data-bloom-option="sky"]').click();
        assert.equal(admin.document.documentElement.dataset.bloom, "sky", "a revoked-consent bloom choice still applies in memory");
      }
      assert.equal(browser.writes.slice(checkpoint).filter(write => write.tab === admin && write.operation === "set" && [modeKey, bloomKey].includes(write.key)).length, 0,
        `${choice} selection must recheck the revoked cookie before optional storage writes`);
      assert.equal(browser.values.has(modeKey), false);
      assert.equal(browser.values.has(bloomKey), false);
      await settle();
    } finally { browser.closeAll(); }
  }
}

async function revokedCookieBlocksReadingWritesBeforeStorageDelivery() {
  const browser = new Browser({ preferences: true, mode: "light" });
  const readingKey = "hoshiki.readingPreferences";
  try {
    const front = browser.open("/");
    const admin = browser.open("/admin#admin-entries");
    for (const w of [front, admin]) {
      w.fetch = async url => {
        assert.equal(url, "/api/v1/reading-settings");
        return { ok: false, status: 503, json: async () => ({ error: { message: "fixture policy unavailable" } }) };
      };
      w.eval(siteSource);
    }
    await settle();
    front.eval('saveReadingPreferences({comment_order:"oldest"})');
    await settle();
    const checkpoint = browser.writes.length;
    front.HoshikiConsent.update({ preferences: false });
    const persisted = admin.eval('saveReadingPreferences({comment_order:"newest"})');
    assert.equal(persisted, false, "reading save must recheck the revoked cookie before storage events are delivered");
    assert.equal(browser.values.has(readingKey), false);
    assert.equal(admin.document.cookie.includes("hoshiki.preferences="), false, "a revoked stale page must not recreate the reading preference cookie");
    assert.equal(browser.writes.slice(checkpoint).filter(write => write.tab === admin && write.key === readingKey && write.operation === "set").length, 0);
    assert.deepEqual(JSON.parse(admin.eval('JSON.stringify(savedReadingPreferences())')), { comment_order: "newest" }, "the new reading choice remains available in memory");
    await settle();
  } finally { browser.closeAll(); }
}

async function randomBloomCookiePersistsAcrossVisitsAndClearsOnChoiceOrRevoke() {
  const blooms = ["astral", "lilac", "rose", "sky", "peach", "mint"];
  const browser = new Browser({ preferences: true, mode: "light" });
  try {
    // Fresh visit with no fixed bloom defaults random ON and writes =1 cookie.
    const front = browser.open("/");
    const toggle = front.document.querySelector("[data-bloom-random]");
    assert.ok(toggle, "random bloom switch must exist");
    assert.equal(toggle.getAttribute("aria-checked"), "true", "fresh visit must default random ON");
    assert.ok(front.document.cookie.includes("hoshiki.bloom_random=1"), "default-ON cookie must be written");
    assert.ok(blooms.includes(front.document.documentElement.dataset.bloom), "random bloom must pick a valid palette");
    assert.equal(browser.values.has(bloomKey), false, "random mode must not overwrite fixed bloom in localStorage");

    const next = browser.open("/");
    assert.equal(next.document.querySelector("[data-bloom-random]").getAttribute("aria-checked"), "true");
    assert.ok(blooms.includes(next.document.documentElement.dataset.bloom));
    assert.equal(browser.values.has(bloomKey), false);

    // Toggling OFF writes =0 and persists the active bloom across visits.
    next.document.querySelector("[data-bloom-random]").click();
    assert.equal(next.document.querySelector("[data-bloom-random]").getAttribute("aria-checked"), "false");
    assert.ok(next.document.cookie.includes("hoshiki.bloom_random=0"), "turning OFF must write =0 cookie");
    const fixedAfterOff = next.document.documentElement.dataset.bloom;
    assert.equal(browser.values.get(bloomKey), fixedAfterOff);
    const stayedOff = browser.open("/");
    assert.equal(stayedOff.document.querySelector("[data-bloom-random]").getAttribute("aria-checked"), "false");
    assert.equal(stayedOff.document.documentElement.dataset.bloom, fixedAfterOff);

    // Turning back ON then picking a swatch writes =0 and saves the chosen swatch.
    stayedOff.document.querySelector("[data-bloom-random]").click();
    assert.equal(stayedOff.document.querySelector("[data-bloom-random]").getAttribute("aria-checked"), "true");
    assert.ok(stayedOff.document.cookie.includes("hoshiki.bloom_random=1"));
    stayedOff.document.querySelector('[data-bloom-option="sky"]').click();
    assert.equal(stayedOff.document.querySelector("[data-bloom-random]").getAttribute("aria-checked"), "false");
    assert.ok(stayedOff.document.cookie.includes("hoshiki.bloom_random=0"), "manual swatch must write =0 cookie");
    assert.equal(browser.values.get(bloomKey), "sky");

    // Revoking preferences consent removes the cookie entirely.
    stayedOff.document.querySelector("[data-bloom-random]").click();
    assert.ok(stayedOff.document.cookie.includes("hoshiki.bloom_random=1"));
    stayedOff.HoshikiConsent.update({ preferences: false });
    assert.equal(stayedOff.document.cookie.includes("hoshiki.bloom_random="), false, "revoking consent must remove random cookie");
    await settle();
  } finally { browser.closeAll(); }
}

(async () => {
  console.log("Appearance sources: " + (baseline ? `git:${baselineRevision}` : "working tree"));
  const tests = [
    savedLightSurvivesNewAdminAndReload,
    noConsentKeepsAppearanceInThisDocumentOnly,
    remoteGrantNeverWritesTheOldAdminMode,
    remoteRevocationDoesNotTurnTheOtherDocumentDark,
    focusAndHistoryRestoreRecoverMissedStorageEvents,
    manualStorageClearStillResetsAutoWhenConsentRemains,
    remoteGrantWithNoStoredChoiceWaitsWithoutWriting,
    staleQueuedStorageEventCannotUndoTheCurrentChoice,
    remoteConsentGrantDoesNotOverwriteReadingPreferences,
    revokedCookieBlocksAppearanceWritesBeforeStorageDelivery,
    revokedCookieBlocksReadingWritesBeforeStorageDelivery,
    randomBloomCookiePersistsAcrossVisitsAndClearsOnChoiceOrRevoke,
  ];
  let failures = 0;
  for (const test of tests) {
    try {
      await test();
      console.log("PASS " + test.name);
    } catch (error) {
      failures++;
      console.error("FAIL " + test.name + ": " + error.message);
    }
  }
  if (failures) process.exitCode = 1;
})().catch(error => { console.error(error); process.exitCode = 1; });
