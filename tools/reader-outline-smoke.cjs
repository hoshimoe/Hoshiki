const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const path = require("node:path");
const { JSDOM } = require("jsdom");

const asset = (name) => readFileSync(path.join(__dirname, "../internal/web/assets", name), "utf8");
const common = readFileSync(path.join(__dirname, "../internal/web/templates/common.gohtml"), "utf8");
const outline = common.split('{{define "reader-outline"}}')[1].split("{{end}}")[0];
const controls = common.split('{{define "article-translation-controls"}}')[1].split("{{end}}")[0];
const translation = common.split('{{define "article-translation-body"}}')[1].split("{{end}}")[0]
  .replace('{{template "reader-outline" .}}', outline);
const tick = () => new Promise((resolve) => setTimeout(resolve, 30));

function setup(content, extra = "") {
  const dom = new JSDOM(`<article><header><h1 data-translation-title>文章</h1>${controls}</header>${translation.replace("{{.HTML}}", content)}</article>${extra}`, {
    url: "https://blog.example/posts/outline", runScripts: "outside-only", pretendToBeVisual: true,
  });
  let fetches = 0;
  dom.window.fetch = () => { fetches++; throw new Error("Outline must not fetch"); };
  dom.window.eval(asset("reader-outline.js"));
  return { window: dom.window, fetches: () => fetches };
}

(async () => {
  const short = setup('<h2 id="only">單一小節</h2>');
  assert.equal(short.window.document.querySelector("[data-reader-outline]").hidden, true);
  short.window.close();

  const view = setup('<h2 id="開始"><a class="heading-text-link" href="#%E9%96%8B%E5%A7%8B">開始 <em>閱讀</em><span class="heading-permalink" aria-hidden="true">#</span></a></h2>' +
    '<p>原本正文</p><h3 id="detail"><a href="https://example.com/guide">細節</a><a class="heading-permalink" href="#detail" aria-label="此段連結">#</a></h3><h2 id="safe">&lt;img src=x&gt;</h2>' +
    '<details><summary>補充</summary><h3 id="inside">收合內容</h3></details>' +
    '<h2 id="hidden" hidden>不可見</h2>');
  const w = view.window;
  const panel = w.document.querySelector("[data-reader-outline]");
  const body = w.document.querySelector("[data-translation-root]");
  const original = body.innerHTML;
  const links = () => [...panel.querySelectorAll("a")];
  assert.equal(panel.hidden, false);
  assert.deepEqual(links().map((a) => a.textContent), ["開始 閱讀", "細節", "<img src=x>", "收合內容"]);
  assert.equal(links()[0].getAttribute("href"), "#%E9%96%8B%E5%A7%8B");
  assert.equal(panel.querySelectorAll("nav > ol > li").length, 2);
  assert.equal(panel.querySelectorAll("nav ol ol li").length, 2);
  assert.equal(panel.querySelectorAll("img").length, 0);
  assert.equal(body.innerHTML, original, "building an outline must preserve the article");
  const headingLink = body.querySelector(".heading-text-link");
  const authorLink = body.querySelector("#detail a");
  headingLink.focus();
  assert.equal(w.document.activeElement, headingLink, "SSR heading link is keyboard-focusable without enhancement");
  assert.equal(headingLink.querySelectorAll("a").length, 0);
  headingLink.querySelector(".heading-permalink").click();
  await tick();
  assert.equal(decodeURIComponent(w.location.hash), "#開始", "the original # marker still follows the heading link");
  w.eval(asset("reader-outline.js"));
  assert.equal(links().length, 4, "initialization is idempotent");
  panel.open = true;
  links()[3].click();
  await tick();
  assert.equal(w.document.querySelector("#inside").closest("details").open, true);
  assert.equal(w.document.activeElement.id, "inside");

  // Use the actual in-place translation code, with a local deterministic model.
  w.Translator = { async create() { return { async translate(text) { return `Translated ${text}`; }, destroy() {} }; } };
  w.eval(asset("translation.js"));
  const start = w.document.querySelector("[data-translation-start]");
  const reset = w.document.querySelector("[data-translation-reset]");
  w.document.querySelector("[name=target]").value = "en";
  const heading = w.document.querySelector("#開始");
  const permalink = heading.querySelector(".heading-permalink");
  const beforeTranslation = body.innerHTML;
  start.click();
  await tick();
  assert.equal(links()[0].textContent, "Translated 開始 閱讀");
  assert.equal(links()[0].getAttribute("href"), "#%E9%96%8B%E5%A7%8B");
  assert.equal(w.document.querySelector("#開始"), heading);
  assert.equal(heading.querySelector(".heading-permalink"), permalink);
  assert.equal(heading.querySelector(".heading-text-link"), headingLink);
  assert.equal(authorLink.getAttribute("href"), "https://example.com/guide");
  assert.equal(body.querySelector("#detail a"), authorLink);
  assert.equal(body.querySelector("#detail .heading-permalink").textContent, "#");
  assert.equal(panel.open, true, "translation should preserve the reader's outline state");
  reset.click();
  await tick();
  assert.equal(links()[0].textContent, "開始 閱讀");
  assert.equal(body.innerHTML, beforeTranslation, "translation/reset preserves section links, inline formatting, author links, and expanded details");
  assert.equal(view.fetches(), 0);
  w.close();

  const wide = setup('<h2 id="wide-one">第一節</h2><p>正文</p><h2 id="wide-two">第二節</h2>');
  const ww = wide.window;
  const widePanel = ww.document.querySelector("[data-reader-outline]");
  const wideBody = ww.document.querySelector("[data-translation-root]");
  const boundary = ww.document.querySelector("article");
  const slot = ww.document.querySelector("[data-reader-outline-slot]");
  const geometry = { left: 298, top: 100, bottom: 2200, slotTop: 420 };
  boundary.getBoundingClientRect = () => geometry;
  slot.getBoundingClientRect = () => ({ top: geometry.slotTop });
  widePanel.getBoundingClientRect = () => ({ height: 240 });
  const originalWideBody = wideBody.innerHTML;
  Object.defineProperty(ww, "innerWidth", { value: 1536, configurable: true });
  ww.dispatchEvent(new ww.Event("resize"));
  await tick();
  assert.equal(widePanel.dataset.readerPlacement, "gutter");
  assert.equal(widePanel.open, true);
  assert.equal(widePanel.style.getPropertyValue("--reader-outline-left"), "46px");
  assert.equal(widePanel.style.getPropertyValue("--reader-outline-width"), "232px");
  assert.equal(widePanel.style.getPropertyValue("--reader-outline-top"), "420px");
  assert.equal(wideBody.innerHTML, originalWideBody);
  assert.equal(widePanel.parentElement, slot, "responsive placement keeps the existing outline node");
  geometry.bottom = 160;
  geometry.slotTop = -1000;
  ww.dispatchEvent(new ww.Event("scroll"));
  await tick();
  assert.equal(widePanel.style.getPropertyValue("--reader-outline-top"), "-104px", "outline stops before the article end");
  Object.defineProperty(ww, "innerWidth", { value: 900, configurable: true });
  ww.dispatchEvent(new ww.Event("resize"));
  await tick();
  assert.equal(widePanel.dataset.readerPlacement, undefined);
  assert.equal(widePanel.open, false, "narrow layout restores its collapsible state");
  widePanel.open = true;
  widePanel.dispatchEvent(new ww.Event("toggle"));
  await tick();
  Object.defineProperty(ww, "innerWidth", { value: 1536, configurable: true });
  geometry.left = 160;
  ww.dispatchEvent(new ww.Event("resize"));
  await tick();
  assert.equal(widePanel.dataset.readerPlacement, undefined, "a full-width external layout must not be overlapped");
  assert.equal(widePanel.open, true);
  assert.equal(wide.fetches(), 0);
  ww.close();

  const mobile = setup('<h2 id="m-one">第一步</h2><p>正文</p><h2 id="m-two">第二步</h2>', '<div class="floating-controls"></div>');
  const mw = mobile.window;
  mw.HTMLDialogElement.prototype.showModal = function () { this.open = true; };
  mw.HTMLDialogElement.prototype.close = function () {
    this.open = false;
    this.dispatchEvent(new mw.Event("close"));
  };
  Object.defineProperty(mw, "innerWidth", { value: 390, configurable: true });
  mw.dispatchEvent(new mw.Event("resize"));
  await tick();
  const mBody = mw.document.querySelector("[data-translation-root]");
  const originalMobileBody = mBody.innerHTML;
  const jump = mw.document.querySelector("[data-reader-outline-jump]");
  const sheet = mw.document.querySelector("[data-reader-outline-sheet]");
  assert.ok(jump && sheet, "floating outline jump button and sheet dialog are wired");
  jump.click();
  assert.equal(sheet.open, true);
  const targetLink = sheet.querySelector('a[data-reader-target="m-two"]');
  assert.ok(targetLink);
  targetLink.click();
  await tick();
  assert.equal(sheet.open, false);
  assert.equal(mw.document.activeElement.id, "m-two");
  assert.equal(mBody.querySelector("#m-two").tabIndex, -1);
  assert.equal(mBody.textContent, "第一步正文第二步");
  assert.equal(mobile.fetches(), 0);
  jump.click();
  assert.equal(sheet.open, true);
  const mArticle = mw.document.querySelector("article");
  const mSlot = mw.document.querySelector("[data-reader-outline-slot]");
  const mPanel = mw.document.querySelector("[data-reader-outline]");
  mArticle.getBoundingClientRect = () => ({ left: 320, top: 80, bottom: 2000 });
  mSlot.getBoundingClientRect = () => ({ top: 200, bottom: 260 });
  mPanel.getBoundingClientRect = () => ({ height: 180 });
  Object.defineProperty(mw, "innerWidth", { value: 1600, configurable: true });
  mw.dispatchEvent(new mw.Event("resize"));
  await tick();
  assert.equal(sheet.open, false, "resizing to desktop gutter closes mobile sheet");
  assert.equal(jump.hidden, true);
  await tick();
  mw.close();

  const pageDom = new JSDOM(`<article class="reading is-page"><header class="reading-head"><h1 class="reading-title">FAQ</h1></header>${outline}<div class="prose"><h2 id="p-one">帳號問題</h2><p>說明</p><h2 id="p-two">帳單問題</h2></div></article><div class="floating-controls"></div>`, {
    url: "https://blog.example/faq", runScripts: "outside-only", pretendToBeVisual: true,
  });
  const pw = pageDom.window;
  let pageFetches = 0;
  pw.fetch = () => { pageFetches++; throw new Error("Page outline must not fetch"); };
  pw.HTMLDialogElement.prototype.showModal = function () { this.open = true; };
  pw.HTMLDialogElement.prototype.close = function () {
    this.open = false;
    this.dispatchEvent(new pw.Event("close"));
  };
  pw.eval(asset("reader-outline.js"));
  const pPanel = pw.document.querySelector("[data-reader-outline]");
  assert.equal(pPanel.hidden, false, "standalone page prose enables reader outline without translation root");
  assert.deepEqual([...pPanel.querySelectorAll("a")].map((a) => a.textContent), ["帳號問題", "帳單問題"]);
  const pJump = pw.document.querySelector("[data-reader-outline-jump]");
  const pSheet = pw.document.querySelector("[data-reader-outline-sheet]");
  Object.defineProperty(pw, "innerWidth", { value: 390, configurable: true });
  pw.dispatchEvent(new pw.Event("resize"));
  await tick();
  pJump.click();
  assert.equal(pSheet.open, true);
  pw.document.querySelector("article").getBoundingClientRect = () => ({ left: 320, top: 80, bottom: 2000 });
  pw.document.querySelector("[data-reader-outline-slot]").getBoundingClientRect = () => ({ top: 200, bottom: 260 });
  pPanel.getBoundingClientRect = () => ({ height: 180 });
  Object.defineProperty(pw, "innerWidth", { value: 1600, configurable: true });
  pw.dispatchEvent(new pw.Event("resize"));
  await tick();
  assert.equal(pSheet.open, false);
  assert.equal(pPanel.dataset.readerPlacement, "gutter");
  assert.equal(pageFetches, 0);
  await tick();
  pw.close();
  console.log("PASS reader outline hierarchy, safe labels, native keyboard targets, translation/reset coexistence and zero requests");
  console.log("PASS measured desktop gutter, article-end boundary, narrow state restoration, mobile sheet dialog and full-width fallback");
})().catch((error) => { console.error(error); process.exitCode = 1; });
