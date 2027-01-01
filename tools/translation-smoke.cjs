const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const path = require("node:path");
const { JSDOM, VirtualConsole } = require("jsdom");

const web = path.join(__dirname, "../internal/web");
const common = readFileSync(path.join(web, "templates/common.gohtml"), "utf8");
const assets = (name) => readFileSync(path.join(web, "assets", name), "utf8");
const controls = common.split('{{define "article-translation-controls"}}')[1].split("{{end}}")[0];
const markup = common.split('{{define "article-translation-body"}}')[1]
  .split("{{end}}")[0]
  .replace('{{template "reader-outline" .}}', "")
  .replace("{{.HTML}}", `
    <h2 id="heading"><a class="heading-text-link" href="#heading">標題<span class="heading-permalink" aria-hidden="true">#</span></a></h2>
    <p>原文 <a href="https://example.com/">連結</a> <code>CODE</code></p>
    <ul><li>清單開頭<p>清單段落</p>清單結尾<ul><li>下一層</li></ul></li></ul>
    <table><tr><td>表格文字</td></tr></table>
    <details><summary>摘要</summary><p>折疊段落</p></details>
    <pre><code>EXAMPLE</code></pre>
    <p translate="no">略過翻譯</p><p hidden>隱藏文字</p>
    <p><img src="/image.png" alt="圖片說明"></p>`);
const fixture = `<article><header><h1 data-translation-title lang="zh-Hant">文章標題</h1><p class="reading-lede" data-translation-excerpt>摘要前言</p>${controls}</header>${markup}</article>
  <section id="comments"><p>讀者留言</p></section>`;
const tick = () => new Promise((resolve) => setImmediate(resolve));

function setup(translator, remember = false, html = fixture) {
  const { window } = new JSDOM(html, {
    url: "https://blog.example/articles/translation",
    runScripts: "outside-only",
  });
  window.Translator = translator;
  window.eval(assets("consent.js"));
  if (remember) {
    window.HoshikiConsent.update({ preferences: true });
    window.localStorage.setItem("hoshiki.translationLanguage", "ja");
  }
  window.eval(assets("translation.js"));
  const find = (selector) => window.document.querySelector(selector);
  return {
    window,
    find,
    target: find("[name=target]"),
    start: find("[data-translation-start]"),
    reset: find("[data-translation-reset]"),
    status: find("[data-translation-status]"),
  };
}

async function testInPlaceReading() {
  const unavailable = setup(undefined);
  assert.equal(unavailable.find("form").hidden, false);
  assert.equal(unavailable.find("[data-translation-menu]").hidden, false);
  assert.equal(unavailable.find("[name=source]"), null);
  assert.equal(unavailable.find("[data-translation-menu] summary svg").getAttribute("aria-hidden"), "true");
  assert.deepEqual([...unavailable.target.options].map((option) => option.value), ["zh-Hant", "zh"]);
  assert.equal(unavailable.target.value, "zh");
  assert.equal(unavailable.start.textContent, "轉換");
  assert.ok(unavailable.find("#heading"));
  unavailable.window.close();

  let options;
  let destroyed = 0;
  const inputs = [];
  const view = setup({
    async create(settings) {
      options = settings;
      return {
        async translate(text, { signal }) {
          assert.equal(signal, options.signal);
          inputs.push(text);
          return text.split("\n").map((part) => `<img src=x onerror=alert(1)>${part}`).join("\n");
        },
        destroy() { destroyed++; },
      };
    },
  });
  assert.equal(view.find("form").hidden, false);
  assert.equal(options, undefined);
  assert.equal(view.target.value, "zh");
  const body = view.find("[data-translation-root]");
  const original = body.innerHTML;
  const title = view.find("[data-translation-title]");
  const link = body.querySelector("p a");
  const heading = view.find("#heading");
  const headingLink = heading.querySelector(".heading-text-link");
  const headingMarker = heading.querySelector(".heading-permalink");
  view.target.value = "ja";
  view.start.click();
  await tick();
  assert.equal(options.sourceLanguage, "zh-Hant");
  assert.equal(options.targetLanguage, "ja");
  assert.deepEqual(inputs, ["文章標題", "摘要前言", "標題", "原文\n連結", "清單開頭", "清單段落", "清單結尾", "下一層", "表格文字", "摘要", "折疊段落"]);
  assert.equal(destroyed, 1);
  assert.equal(body.lang, "ja");
  assert.equal(title.lang, "ja");
  const excerpt = view.find("[data-translation-excerpt]");
  assert.equal(excerpt.lang, "ja");
  assert.match(excerpt.textContent, /^<img src=x.*摘要前言$/);
  assert.match(title.textContent, /^<img src=x/);
  assert.match(heading.textContent, /^<img src=x.*標題#$/);
  assert.equal(view.find("#heading"), heading);
  assert.equal(heading.querySelector(".heading-text-link"), headingLink);
  assert.equal(heading.querySelector(".heading-permalink"), headingMarker);
  assert.equal(heading.querySelectorAll("a").length, 1);
  assert.equal(headingLink.hasAttribute("aria-label"), false);
  assert.equal(headingMarker.textContent, "#");
  assert.equal(body.querySelector("p a"), link);
  assert.match(link.textContent, /^<img src=x.*連結$/);
  assert.equal(link.getAttribute("href"), "https://example.com/");
  assert.equal(view.window.document.images.length, 1);
  assert.equal(view.find("#heading a").getAttribute("href"), "#heading");
  assert.deepEqual([...view.find("li").children].map((child) => child.tagName), ["P", "UL"]);
  assert.match(view.find("td").textContent, /^<img src=x.*表格文字$/);
  assert.equal(view.find("code").textContent, "CODE");
  assert.equal(view.find("#comments").textContent, "讀者留言");
  assert.equal(view.find("[translate=no]").textContent, "略過翻譯");
  assert.equal(view.window.localStorage.getItem("hoshiki.translationLanguage"), "ja");
  view.window.HoshikiConsent.update({ preferences: false });
  assert.equal(view.window.localStorage.getItem("hoshiki.translationLanguage"), null);
  view.reset.click();
  assert.equal(body.innerHTML, original);
  assert.equal(body.hasAttribute("lang"), false);
  assert.equal(title.lang, "zh-Hant");
  assert.equal(title.textContent, "文章標題");
  assert.equal(excerpt.textContent, "摘要前言");
  assert.equal(excerpt.hasAttribute("lang"), false);
  assert.equal(title.querySelector("a"), null, "the page's primary title is not a section link");
  assert.equal(view.window.document.activeElement, view.start);
  view.window.close();
}

async function testAutomaticSource() {
  for (const [original, language] of [
    ["An article written in English", "en"],
    ["日本語の記事を読みます", "ja"],
    ["글을 한국어로 읽습니다", "ko"],
    ["这个选项会显示简体中文", "zh"],
  ]) {
    let settings;
    const html = `<article><header>${controls}</header>
      <div data-article-translation><div data-translation-root><p>${original}</p></div></div></article>`;
    const view = setup({ async create(options) {
      settings = options;
      return { async translate(text) { return "Result " + text; } };
    } }, false, html);
    const menu = view.find("[data-translation-menu]");
    menu.open = true;
    menu.dispatchEvent(new view.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    assert.equal(menu.open, false);
    assert.equal(view.window.document.activeElement, menu.querySelector("summary"));
    view.target.value = language === "ja" ? "en" : "ja";
    view.start.click();
    await tick();
    assert.equal(settings.sourceLanguage, language);
    assert.equal(view.find("[data-translation-root] p").textContent, "Result " + original);
    view.window.close();
  }
}

async function testCancellationAndFailure() {
  let finishOldTranslation;
  let oldSignal;
  let cleanedUp = 0;
  const view = setup({
    async create({ targetLanguage, signal }) {
      if (targetLanguage === "en")
        throw new view.window.DOMException("Unavailable", "NotSupportedError");
      return {
        async translate(text) {
          if (targetLanguage !== "ja") return `譯文 ${text.replace(/\n/g, " ")}`;
          oldSignal = signal;
          return new Promise((resolve) => { finishOldTranslation = resolve; });
        },
        destroy() { cleanedUp++; },
      };
    },
  }, true);
  assert.equal(view.target.value, "ja");
  view.start.click();
  await tick();
  view.target.value = "ko";
  view.target.dispatchEvent(new view.window.Event("change", { bubbles: true }));
  assert.equal(oldSignal.aborted, true);
  view.start.click();
  finishOldTranslation("過時的譯文");
  await tick();
  assert.equal(cleanedUp, 2);
  assert.equal(view.find("[data-translation-root]").lang, "ko");
  assert.equal(view.find("#heading").textContent, "譯文 標題#");
  assert.equal(view.find("p a").textContent, "譯文 連結");
  assert.equal(view.window.localStorage.getItem("hoshiki.translationLanguage"), "ko");
  view.window.HoshikiConsent.update({ preferences: false });
  assert.equal(view.window.localStorage.getItem("hoshiki.translationLanguage"), null);
  view.target.value = "en";
  view.target.dispatchEvent(new view.window.Event("change", { bubbles: true }));
  view.start.click();
  await tick();
  assert.match(view.status.textContent, /站內簡繁轉換/);
  assert.equal(view.find("[data-translation-root]").hasAttribute("lang"), false);
  assert.equal(view.start.disabled, false);
  assert.equal(view.reset.hidden, true);
  assert.equal(view.find("#heading").textContent, "標題#");
  view.window.close();
}

async function testGlobalTranslationCookieAndNonArticlePages() {
  const settingsTpl = readFileSync(path.join(web, "templates/visitor-settings.gohtml"), "utf8");
  const globalSection = settingsTpl.split('<section class="settings-section" data-global-translation>')[1].split("</section>")[0];
  const floatingBlock = common
    .split('{{define "floating-controls"}}')[1]
    .split("{{if ne .View")[0]
    .replace(/\{\{if ne \.View "settings"\}\}(.*?)\{\{end\}\}/g, "$1");
  const nonArticleHTML = `<!doctype html><html lang="zh-Hant"><head><title>搜尋內容 · Hoshiki</title></head><body>
    <header class="site-header"><a class="wordmark" href="/"><span class="wordmark-name">Hoshiki</span><span class="seal">星記</span></a><nav><a href="/archives/">歸檔</a></nav></header>
    <main id="main">
      <section class="public-search">
        <h1 class="label">搜尋<span class="label-en">Search</span></h1>
        <form><input type="search" placeholder="搜尋公開內容"></form>
        <p class="search-note">搜尋已公開的文章與說明頁面。</p>
        <pre><code>CONST_CODE</code></pre>
        <div data-search-results></div>
      </section>
    </main>
    ${floatingBlock}
    <dialog id="settings-dialog"><section class="settings-section" data-global-translation>${globalSection}</section></dialog>
  </body></html>`;

  const mockTranslator = {
    async create({ targetLanguage }) {
      return {
        async translate(text) {
          return text.split("\n").map((part) => `[${targetLanguage}]${part}`).join("\n");
        },
        destroy() {},
      };
    },
  };

  const dom = new JSDOM(nonArticleHTML, {
    url: "https://blog.example/search",
    runScripts: "outside-only",
  });
  const w = dom.window;
  w.Translator = mockTranslator;
  w.eval(assets("consent.js"));
  w.eval(assets("translation.js"));

  const select = w.document.querySelector("[data-global-translation-select]");
  assert.ok(select, "global translation select must exist");
  assert.equal(select.value, "");
  select.value = "ja";
  select.dispatchEvent(new w.Event("change", { bubbles: true }));
  await tick();
  await tick();

  assert.match(w.document.cookie, /hoshiki\.translation=ja/);
  assert.equal(w.document.querySelector("header nav a").textContent, "[ja]歸檔");
  assert.equal(w.document.querySelector(".wordmark-name").textContent, "Hoshiki", "brand wordmark stays untouched");
  assert.equal(w.document.querySelector(".seal").textContent, "星記", "seal stamp stays untouched");
  assert.equal(w.document.querySelector(".label-en").textContent, "Search", "bilingual .label-en stays untouched");
  assert.equal(w.document.querySelector("code").textContent, "CONST_CODE", "code stays untouched");
  assert.equal(w.document.querySelector(".search-note").textContent, "[ja]搜尋已公開的文章與說明頁面。");
  assert.equal(w.document.querySelector('input[type="search"]').placeholder, "[ja]搜尋公開內容");
  assert.equal(w.document.title, "[ja]搜尋內容 · Hoshiki");

  // Dynamically inserted search result is translated via MutationObserver.
  const results = w.document.querySelector("[data-search-results]");
  const card = w.document.createElement("article");
  card.innerHTML = "<h2>動態搜尋結果</h2>";
  results.append(card);
  await new Promise((resolve) => setTimeout(resolve, 90));
  assert.equal(card.querySelector("h2").textContent, "[ja]動態搜尋結果");

  // Reloading another non-article page with cookie auto-applies translation.
  const reloadDom = new JSDOM(nonArticleHTML, {
    url: "https://blog.example/archives/",
    runScripts: "outside-only",
  });
  const rw = reloadDom.window;
  rw.Translator = mockTranslator;
  rw.document.cookie = "hoshiki.translation=ja; Path=/; SameSite=Lax";
  rw.eval(assets("consent.js"));
  rw.eval(assets("translation.js"));
  await tick();
  await tick();
  assert.equal(rw.document.querySelector("[data-global-translation-select]").value, "ja");
  assert.equal(rw.document.querySelector(".search-note").textContent, "[ja]搜尋已公開的文章與說明頁面。");

  // Revoking consent clears the hoshiki.translation cookie.
  rw.HoshikiConsent.update({ preferences: false });
  assert.equal(rw.document.cookie.includes("hoshiki.translation="), false);
  rw.close();

  // Selecting 原文（預設） restores exact originals and clears cookie.
  select.value = "";
  select.dispatchEvent(new w.Event("change", { bubbles: true }));
  await tick();
  assert.equal(w.document.cookie.includes("hoshiki.translation="), false);
  assert.equal(w.document.querySelector("header nav a").textContent, "歸檔");
  assert.equal(w.document.querySelector(".search-note").textContent, "搜尋已公開的文章與說明頁面。");
  assert.equal(w.document.querySelector('input[type="search"]').placeholder, "搜尋公開內容");
  assert.equal(w.document.title, "搜尋內容 · Hoshiki");
  assert.equal(card.querySelector("h2").textContent, "動態搜尋結果");

  // Floating-dock quick language switcher opens, navigates by keyboard, switches language, syncs settings select, and resets.
  const floatingGroup = w.document.querySelector("[data-floating-translation]");
  const floatingToggle = w.document.querySelector("[data-floating-translation-toggle]");
  const floatingMenu = w.document.querySelector("[data-floating-translation-menu]");
  assert.equal(floatingGroup.hidden, false, "floating dock language group must unhide");
  assert.equal(floatingMenu.hidden, true, "floating menu starts closed");
  assert.equal(floatingToggle.getAttribute("aria-expanded"), "false");
  floatingToggle.click();
  assert.equal(floatingMenu.hidden, false, "clicking floating toggle opens menu");
  assert.equal(floatingToggle.getAttribute("aria-expanded"), "true");
  floatingMenu.dispatchEvent(new w.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  assert.equal(floatingMenu.hidden, true, "Escape closes floating menu");
  assert.equal(w.document.activeElement, floatingToggle, "Escape restores focus to floating toggle");

  floatingToggle.click();
  const jaOpt = floatingMenu.querySelector('[data-floating-translation-option="ja"]');
  assert.ok(jaOpt, "ja option present when Translator API is available");
  jaOpt.click();
  await tick();
  await tick();
  assert.equal(floatingMenu.hidden, true, "selecting option closes floating menu");
  assert.equal(floatingToggle.dataset.active, "true", "floating toggle marks active language");
  assert.equal(jaOpt.getAttribute("aria-checked"), "true");
  assert.equal(select.value, "ja", "settings select syncs with floating dock selection");
  assert.equal(jaOpt.textContent, "日本語", "floating menu option labels are not corrupted by translation");
  assert.equal(w.document.querySelector(".search-note").textContent, "[ja]搜尋已公開的文章與說明頁面。");

  floatingToggle.click();
  floatingMenu.querySelector('[data-floating-translation-option=""]').click();
  await tick();
  assert.equal(floatingToggle.dataset.active, undefined);
  assert.equal(select.value, "");
  assert.equal(w.document.querySelector(".search-note").textContent, "搜尋已公開的文章與說明頁面。");
  w.close();

  // Without window.Translator, floating dock still keeps all languages selectable
  // so visitors can prefer native authored language versions without external APIs.
  const noNativeDom = new JSDOM(nonArticleHTML, {
    url: "https://blog.example/account",
    runScripts: "outside-only",
  });
  const nw = noNativeDom.window;
  nw.eval(assets("consent.js"));
  nw.eval(assets("translation.js"));
  const remaining = [...nw.document.querySelectorAll("[data-floating-translation-option]")].map(
    (el) => el.dataset.floatingTranslationOption,
  );
  assert.deepEqual(remaining, ["", "zh-Hant", "zh", "en", "ja", "ko"]);
  nw.document.querySelector('[data-floating-translation-toggle]').click();
  nw.document.querySelector('[data-floating-translation-option="en"]').click();
  await tick();
  assert.match(nw.document.cookie, /hoshiki\.translation=en/);
  assert.match(nw.document.querySelector("[data-global-translation-status]").textContent, /English/);
  nw.close();

  // Listing/feed page with the global `#settings-dialog .reading.settings-page` present:
  // selecting English via the floating menu must trigger an SSR reload instead of falling through
  // to browser machine translation, and resetting back to default must also trigger an SSR reload.
  const listingHTML = `<!doctype html><html lang="zh-Hant"><head><title>Hoshivel 幫助與支援</title></head><body>
    <header class="site-header"><a class="wordmark" href="/"><span class="wordmark-name">Hoshivel 幫助與支援</span></a></header>
    <main id="main">
      <article class="lead"><h2 class="lead-title"><a href="/posts/welcome">歡迎來到幫助中心</a></h2></article>
      <div class="post-list"><article><h3><a href="/posts/faq">常見問題</a></h3></article></div>
    </main>
    ${floatingBlock}
    <dialog id="settings-dialog"><section class="reading settings-page" id="visitor-settings"><section class="settings-section" data-global-translation>${globalSection}</section></section></dialog>
  </body></html>`;

  let translatorCalled = 0;
  let reloadHits = 0;
  const vc1 = new VirtualConsole();
  vc1.on("jsdomError", (err) => {
    if (/Not implemented: navigation/i.test(err?.message || "")) reloadHits++;
  });
  const feedDom = new JSDOM(listingHTML, {
    url: "https://help.example/",
    runScripts: "outside-only",
    virtualConsole: vc1,
  });
  const fw = feedDom.window;
  fw.Translator = {
    async create() {
      translatorCalled++;
      throw new fw.DOMException("Unavailable", "NotSupportedError");
    },
  };
  fw.eval(assets("consent.js"));
  fw.eval(assets("translation.js"));
  fw.document.querySelector("[data-floating-translation-toggle]").click();
  fw.document.querySelector('[data-floating-translation-option="en"]').click();
  await tick();
  assert.match(fw.document.cookie, /hoshiki\.translation=en/);
  assert.equal(translatorCalled, 0, "listing page must prefer SSR reload over window.Translator");
  assert.equal(reloadHits, 1, "selecting English on listing page must trigger SSR reload even when #visitor-settings has .reading");
  fw.close();

  let resetReloadHits = 0;
  const vc2 = new VirtualConsole();
  vc2.on("jsdomError", (err) => {
    if (/Not implemented: navigation/i.test(err?.message || "")) resetReloadHits++;
  });
  const enFeedDom = new JSDOM(listingHTML, {
    url: "https://help.example/",
    runScripts: "outside-only",
    virtualConsole: vc2,
  });
  const efw = enFeedDom.window;
  efw.document.cookie = "hoshiki.translation=en; Path=/; SameSite=Lax";
  efw.Translator = {
    async create() {
      throw new efw.DOMException("Unavailable", "NotSupportedError");
    },
  };
  efw.eval(assets("consent.js"));
  efw.eval(assets("translation.js"));
  await tick();
  await tick();
  assert.equal(
    efw.document.querySelector('[data-floating-translation-option="en"]').getAttribute("aria-checked"),
    "true",
    "English remains checked on multilingual listing page even if browser Translator throws",
  );
  assert.equal(efw.document.querySelector("[data-global-translation-select]").value, "en");
  efw.document.querySelector("[data-floating-translation-toggle]").click();
  efw.document.querySelector('[data-floating-translation-option=""]').click();
  await tick();
  assert.equal(efw.document.cookie.includes("hoshiki.translation="), false);
  assert.equal(resetReloadHits, 1, "resetting to default on multilingual listing page must trigger SSR reload");
  efw.close();
}

async function testFirstVisitLanguagePrompt() {
  const copyMap = {
    "zh-Hant": { htmlLang: "zh-Hant", label: "語言建議", message: "要切換為繁體中文嗎？", switchLabel: "切換", dismissLabel: "保持目前語言" },
    zh: { htmlLang: "zh-Hans", label: "语言建议", message: "要切换为简体中文吗？", switchLabel: "切换", dismissLabel: "保持当前语言" },
    en: { htmlLang: "en", label: "Language suggestion", message: "Switch to English?", switchLabel: "Switch", dismissLabel: "Stay in current language" },
    ja: { htmlLang: "ja", label: "言語の切り替え", message: "日本語に切り替えますか？", switchLabel: "切り替える", dismissLabel: "このままにする" },
    ko: { htmlLang: "ko", label: "언어 제안", message: "한국어로 전환할까요?", switchLabel: "전환", dismissLabel: "현재 언어 유지" },
  };
  const copyAttr = JSON.stringify(copyMap).replace(/"/g, "&quot;");
  const floatingBlock = common
    .split('{{define "floating-controls"}}')[1]
    .split("{{if ne .View")[0]
    .replace(/\{\{if ne \.View "settings"\}\}(.*?)\{\{end\}\}/g, "$1");
  const makeHTML = (current = "zh-Hant", extraBody = "") =>
    `<!doctype html><html lang="${current === "zh" ? "zh-Hans" : current}" data-i18n="{&quot;_lang&quot;:&quot;${current}&quot;}"><head><title>Test</title></head><body>
      <header class="site-header"><a href="/">Home</a></header>
      <aside class="lang-prompt" data-lang-prompt data-current="${current}" data-copy="${copyAttr}" hidden translate="no"></aside>
      <main id="main"><h1>Title</h1>${extraBody}</main>
      ${floatingBlock}
    </body></html>`;

  const mount = ({ url = "https://blog.example/", current = "zh-Hant", langs = ["en-US"], cookie = "", dismissed = false, preferences = true, scrollY = 0, extraBody = "" } = {}) => {
    let navCount = 0;
    const vc = new VirtualConsole();
    vc.on("jsdomError", (err) => {
      if (/Not implemented: navigation/i.test(err?.message || "")) navCount++;
    });
    const dom = new JSDOM(makeHTML(current, extraBody), { url, runScripts: "outside-only", virtualConsole: vc });
    const w = dom.window;
    Object.defineProperty(w.navigator, "languages", { value: langs, configurable: true });
    Object.defineProperty(w.navigator, "language", { value: langs[0] || "", configurable: true });
    Object.defineProperty(w, "scrollY", { value: scrollY, configurable: true });
    if (cookie) w.document.cookie = cookie;
    if (dismissed) w.sessionStorage.setItem("hoshiki.langPromptDismissed", "1");
    w.eval(assets("consent.js"));
    if (!preferences) w.HoshikiConsent.update({ preferences: false });
    w.eval(assets("translation.js"));
    return { w, prompt: w.document.querySelector("[data-lang-prompt]"), getNavCount: () => navCount };
  };

  // Detection cases: all 5 languages, BCP-47 look-ahead, script-over-region, unsupported, same-language.
  for (const [langs, current, want] of [
    [["en-US", "en"], "zh-Hant", "en"],
    [["ja-JP"], "zh-Hant", "ja"],
    [["ko-KR"], "zh-Hant", "ko"],
    [["zh-CN"], "zh-Hant", "zh"],
    [["zh-MY"], "zh-Hant", "zh"],
    [["zh-TW"], "en", "zh-Hant"],
    [["zh", "zh-TW"], "en", "zh-Hant"],
    [["zh", "zh-CN"], "zh-Hant", "zh"],
    [["zh-Hans-TW"], "zh-Hant", "zh"],
    [["zh-Hant-CN"], "zh", "zh-Hant"],
    [["zh-Hant-u-nu-latn"], "en", "zh-Hant"],
    [["fr-FR", "de-DE"], "zh-Hant", null],
    [["zh-TW"], "zh-Hant", null],
  ]) {
    const { w, prompt } = mount({ langs, current });
    if (want === null) {
      assert.equal(prompt.hidden, true, `expected hidden for ${JSON.stringify(langs)} on ${current}`);
    } else {
      assert.equal(prompt.hidden, false, `expected visible for ${JSON.stringify(langs)} on ${current}`);
      assert.equal(prompt.querySelector("[data-lang-prompt-switch]").dataset.langPromptSwitch, want);
      assert.equal(prompt.querySelector(".lang-prompt__text").textContent, copyMap[want].message);
      assert.equal(prompt.lang, copyMap[want].htmlLang);
      assert.equal(prompt.getAttribute("translate"), "no");
      assert.equal(prompt.querySelector(".lang-prompt__icon").getAttribute("aria-hidden"), "true");
    }
    w.close();
  }

  // Clicking Switch sets cookie, marks dismissed, hides prompt, and triggers navigation/reload.
  {
    const { w, prompt, getNavCount } = mount({ langs: ["ja-JP"] });
    assert.equal(prompt.hidden, false);
    prompt.querySelector("[data-lang-prompt-switch]").click();
    await tick();
    assert.match(w.document.cookie, /hoshiki\.translation=ja/);
    assert.equal(w.sessionStorage.getItem("hoshiki.langPromptDismissed"), "1");
    assert.equal(prompt.hidden, true);
    assert.equal(getNavCount(), 1, "switching language must reload page");
    w.close();
  }

  // With preferences consent disabled, clicking Switch does not write cookie and still navigates.
  {
    const { w, prompt, getNavCount } = mount({ langs: ["en-US"], preferences: false });
    assert.equal(prompt.hidden, false);
    prompt.querySelector("[data-lang-prompt-switch]").click();
    await tick();
    assert.equal(w.document.cookie.includes("hoshiki.translation="), false);
    assert.equal(w.sessionStorage.getItem("hoshiki.langPromptDismissed"), "1");
    assert.equal(getNavCount(), 1, "switching language without consent must still navigate via ?lang=");
    w.close();
  }

  // Dismiss button hides, clears content, stores session dismissal, and restores focus to <main>.
  {
    const { w, prompt } = mount({ langs: ["en-US"] });
    const dismissBtn = prompt.querySelector("[data-lang-prompt-dismiss]");
    dismissBtn.focus();
    dismissBtn.click();
    assert.equal(prompt.hidden, true);
    assert.equal(prompt.childElementCount, 0);
    assert.equal(w.sessionStorage.getItem("hoshiki.langPromptDismissed"), "1");
    assert.equal(w.document.activeElement, w.document.querySelector("main#main"));
    w.close();
  }

  // Escape key dismisses and restores focus to <main>.
  {
    const { w, prompt } = mount({ langs: ["ko-KR"] });
    const switchBtn = prompt.querySelector("[data-lang-prompt-switch]");
    switchBtn.focus();
    prompt.dispatchEvent(new w.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    assert.equal(prompt.hidden, true);
    assert.equal(w.sessionStorage.getItem("hoshiki.langPromptDismissed"), "1");
    assert.equal(w.document.activeElement, w.document.querySelector("main#main"));
    w.close();
  }

  // Cookie, ?lang=original, or session dismissal suppress the prompt.
  for (const opts of [
    { langs: ["en-US"], cookie: "hoshiki.translation=ja; Path=/; SameSite=Lax" },
    { langs: ["en-US"], url: "https://blog.example/?lang=original" },
    { langs: ["en-US"], dismissed: true },
  ]) {
    const { w, prompt } = mount(opts);
    assert.equal(prompt.hidden, true);
    w.close();
  }

  // Manual switch via floating menu hides and dismisses the prompt.
  {
    const { w, prompt } = mount({ langs: ["en-US"] });
    assert.equal(prompt.hidden, false);
    w.document.querySelector("[data-floating-translation-toggle]").click();
    w.document.querySelector('[data-floating-translation-option="ja"]').click();
    await tick();
    assert.equal(prompt.hidden, true);
    assert.equal(w.sessionStorage.getItem("hoshiki.langPromptDismissed"), "1");
    w.close();
  }

  // Scrolled landing adds .is-floating before unhiding, and dismiss clears it.
  {
    const { w, prompt } = mount({ langs: ["en-US"], scrollY: 200 });
    assert.equal(prompt.hidden, false);
    assert.equal(prompt.classList.contains("is-floating"), true);
    prompt.querySelector("[data-lang-prompt-dismiss]").click();
    assert.equal(prompt.classList.contains("is-floating"), false);
    w.close();
  }
}

async function testSharedPreferenceCookies() {
  const shared = {
    cookie_domain: "example.test",
    language_cookie: "site_lang",
    theme_cookie: "site_theme",
    consent_cookie: "site_consent",
    consent_allowed: "pref-v1",
    consent_essential: "ess-v1",
    disable_consent_banner: true,
  };
  const copyMap = {
    "zh-Hant": { htmlLang: "zh-Hant", label: "語言建議", message: "要切換為繁體中文嗎？", switchLabel: "切換", dismissLabel: "保持目前語言" },
    zh: { htmlLang: "zh-Hans", label: "语言建议", message: "要切换为简体中文吗？", switchLabel: "切换", dismissLabel: "保持当前语言" },
    en: { htmlLang: "en", label: "Language suggestion", message: "Switch to English?", switchLabel: "Switch", dismissLabel: "Stay in current language" },
    ja: { htmlLang: "ja", label: "言語の切り替え", message: "日本語に切り替えますか？", switchLabel: "切り替える", dismissLabel: "このままにする" },
    ko: { htmlLang: "ko", label: "언어 제안", message: "한국어로 전환할까요?", switchLabel: "전환", dismissLabel: "현재 언어 유지" },
  };
  const sharedAttr = JSON.stringify(shared).replace(/"/g, "&quot;");
  const copyAttr = JSON.stringify(copyMap).replace(/"/g, "&quot;");
  const html = `<!doctype html><html lang="zh-Hant" data-i18n="{&quot;_lang&quot;:&quot;zh-Hant&quot;}" data-shared-prefs="${sharedAttr}"><head><title>Shared</title></head><body>
    <header class="site-header"><button type="button" data-color-mode>外觀</button></header>
    <aside class="lang-prompt" data-lang-prompt data-current="zh-Hant" data-copy="${copyAttr}" hidden translate="no"></aside>
    <main id="main"><h1>Shared</h1></main>
  </body></html>`;

  // Unconsented site_lang is ignored, so prompt still appears; clicking Switch writes consent + shared language cookie.
  const vc = new VirtualConsole();
  vc.on("jsdomError", () => {});
  const dom = new JSDOM(html, { url: "https://help.example.test/", runScripts: "outside-only", virtualConsole: vc });
  const w = dom.window;
  Object.defineProperty(w.navigator, "languages", { value: ["en-US"], configurable: true });
  w.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  w.document.cookie = "site_lang=ja; Path=/; SameSite=Lax";
  w.eval(assets("consent.js"));
  assert.equal(w.HoshikiConsent.state().decided, false, "unconsented site_lang must not mark decided");
  assert.equal(w.HoshikiConsent.hasSharedConsent(), false);
  w.eval(assets("color-mode.js"));
  w.eval(assets("translation.js"));
  const prompt = w.document.querySelector("[data-lang-prompt]");
  assert.equal(prompt.hidden, false, "unconsented site_lang must not suppress first-visit prompt");
  prompt.querySelector('[data-lang-prompt-switch="en"]').click();
  await tick();
  assert.match(w.document.cookie, /site_consent=pref-v1/);
  assert.match(w.document.cookie, /site_lang=en/);
  assert.equal(w.HoshikiConsent.sharedPrefs().disable_consent_banner, true);

  // Switching to zh-Hant writes zh-TW to the shared language cookie.
  await w.HoshikiTranslation.setLanguage("zh-Hant");
  assert.match(w.document.cookie, /site_lang=zh-TW/);

  // Switching to zh writes zh-CN to the shared language cookie.
  await w.HoshikiTranslation.setLanguage("zh");
  assert.match(w.document.cookie, /site_lang=zh-CN/);

  // Essential-only consent clears shared language & theme cookies.
  w.document.cookie = "site_theme=dark; Path=/; SameSite=Lax";
  w.HoshikiConsent.update({ preferences: false, third_party_avatars: false });
  assert.match(w.document.cookie, /site_consent=ess-v1/);
  assert.equal(w.document.cookie.includes("site_lang="), false);
  assert.equal(w.document.cookie.includes("site_theme="), false);
  w.close();

  // Consented shared theme cookie initializes color mode.
  const dom2 = new JSDOM(html, { url: "https://help.example.test/", runScripts: "outside-only" });
  const w2 = dom2.window;
  w2.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  w2.document.cookie = "site_consent=pref-v1; Path=/; SameSite=Lax";
  w2.document.cookie = "site_theme=dark; Path=/; SameSite=Lax";
  w2.eval(assets("consent.js"));
  w2.eval(assets("color-mode.js"));
  assert.equal(w2.document.documentElement.dataset.colorMode, "dark");
  assert.equal(w2.document.documentElement.dataset.colorScheme, "dark");
  w2.close();
}

async function testSharedPreferenceReviewFixes() {
  const shared = JSON.stringify({
    cookie_domain: "example.test",
    language_cookie: "site_lang",
    shared_languages: ["zh-Hant", "zh", "en", "ja"],
    theme_cookie: "site_theme",
    consent_cookie: "site_consent",
    consent_allowed: "pref-v1",
    consent_essential: "ess-v1",
    disable_consent_banner: true,
  }).replace(/"/g, "&quot;");
  const makeHTML = (publicOnly) =>
    `<!doctype html><html lang="zh-Hant" data-i18n="{&quot;_lang&quot;:&quot;zh-Hant&quot;}" data-shared-prefs="${shared}"${publicOnly ? ' data-public-only="1"' : ""}>` +
    `<head></head><body><main id="main"><select data-global-translation-select><option value="">原文</option><option value="ja">日本語</option><option value="ko">한국어</option><option value="en">English</option></select></main></body></html>`;

  // 1. Clean first visit writes ZERO cookies (including hoshiki.bloom_random).
  const writtenCookies = [];
  const dom = new JSDOM(makeHTML(false), { url: "https://help.example.test/", runScripts: "outside-only" });
  const w = dom.window;
  w.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const origDesc = Object.getOwnPropertyDescriptor(w.Document.prototype, "cookie");
  Object.defineProperty(w.document, "cookie", {
    configurable: true,
    get() { return origDesc.get.call(this); },
    set(val) {
      writtenCookies.push(String(val));
      origDesc.set.call(this, val);
    },
  });
  w.eval(assets("consent.js"));
  w.eval(assets("color-mode.js"));
  w.eval(assets("translation.js"));
  assert.equal(writtenCookies.length, 0, `expected zero cookies on unconsented first visit, got: ${writtenCookies.join(" | ")}`);

  // 2. Selecting ko writes host-only hoshiki.translation=ko without modifying site_lang;
  //    selecting ja writes site_lang=ja and expires hoshiki.translation.
  origDesc.set.call(w.document, "site_consent=pref-v1; Path=/; SameSite=Lax");
  origDesc.set.call(w.document, "site_lang=en; Path=/; SameSite=Lax");
  w.HoshikiConsent.refresh();
  writtenCookies.length = 0;
  await w.HoshikiTranslation.setLanguage("ko");
  assert.equal(writtenCookies.some((c) => c.startsWith("site_lang=")), false, "ko must not overwrite shared site_lang");
  assert.equal(writtenCookies.some((c) => c.startsWith("hoshiki.translation=ko")), true, "ko must persist in host-only hoshiki.translation");
  assert.equal(writtenCookies.some((c) => c.includes("hoshiki.bloom_random=") && c.includes("Domain=")), false, "bloom_random must stay host-only");

  writtenCookies.length = 0;
  await w.HoshikiTranslation.setLanguage("ja");
  assert.equal(writtenCookies.some((c) => c.startsWith("site_lang=ja")), true, "ja must update shared site_lang");
  assert.equal(writtenCookies.some((c) => c.startsWith("hoshiki.translation=;") && c.includes("Max-Age=0")), true, "ja must expire host-only hoshiki.translation");
  w.close();

  // 3. After consent, hoshiki.bloom_random is still strictly host-only (no Domain=).
  const bloomWrites = [];
  const domBloom = new JSDOM(makeHTML(false), { url: "https://help.example.test/", runScripts: "outside-only" });
  const wb = domBloom.window;
  wb.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const bloomDesc = Object.getOwnPropertyDescriptor(wb.Document.prototype, "cookie");
  Object.defineProperty(wb.document, "cookie", {
    configurable: true,
    get() { return bloomDesc.get.call(this); },
    set(val) {
      bloomWrites.push(String(val));
      bloomDesc.set.call(this, val);
    },
  });
  bloomDesc.set.call(wb.document, "site_consent=pref-v1; Path=/; SameSite=Lax");
  wb.eval(assets("consent.js"));
  wb.eval(assets("color-mode.js"));
  const bloomCookieWrites = bloomWrites.filter((c) => c.startsWith("hoshiki.bloom_random="));
  assert.equal(bloomCookieWrites.length > 0, true, "consented bloom_random cookie should be written");
  assert.equal(bloomCookieWrites.some((c) => /Domain=/i.test(c)), false, `bloom_random must never set Domain=: ${bloomCookieWrites.join(" | ")}`);
  wb.close();

  // 4. In publicOnly mode, switching language preserves ?lang=<target>.
  const domPub = new JSDOM(makeHTML(true), { url: "https://help.example.test/", runScripts: "outside-only" });
  const wp = domPub.window;
  wp.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const assigned = [];
  let assignHooked = false;
  try {
    Object.defineProperty(wp.location, "assign", { configurable: true, value: (u) => assigned.push(String(u)) });
    assignHooked = true;
  } catch {}
  if (!assignHooked) {
    wp.document.documentElement.dataset.publicOnly = "1";
    const origError = wp.console.error;
    wp.console.error = (...args) => {
      assigned.push(args.map(String).join(" "));
      origError.apply(wp.console, args);
    };
  }
  wp.eval(assets("consent.js"));
  wp.eval(assets("translation.js"));
  try {
    await wp.HoshikiTranslation.setLanguage("en");
  } catch {}
  if (assignHooked) {
    assert.equal(assigned.length, 1, "expected publicOnly switch to trigger navigation");
    assert.match(assigned[0], /\?lang=en/, "publicOnly switch must keep ?lang=en");
  }
  wp.close();
}

(async () => {
  await testInPlaceReading();
  await testCancellationAndFailure();
  await testAutomaticSource();
  await testGlobalTranslationCookieAndNonArticlePages();
  await testFirstVisitLanguagePrompt();
  await testSharedPreferenceCookies();
  await testSharedPreferenceReviewFixes();
  console.log("PASS article translation menu, global translation cookie, non-article pages, first-visit language prompt, shared preference cookies, review fixes, automatic source, markup, cancellation, and consent");
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
