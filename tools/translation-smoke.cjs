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

(async () => {
  await testInPlaceReading();
  await testCancellationAndFailure();
  await testAutomaticSource();
  await testGlobalTranslationCookieAndNonArticlePages();
  console.log("PASS article translation menu, global translation cookie, non-article pages, automatic source, markup, cancellation, and consent");
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
