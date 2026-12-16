// Current responsive and CSP contract, using the Go-rendered admin fixtures.
// Shell owns runtime focus/keyboard; editor/list/settings behavior lives in
// admin-editor, admin-entries and admin-workflows (npm invokes each once).
const assert = require("node:assert/strict");
const { JSDOM } = require("jsdom");
const { fixture, asset, boot, run } = require("./admin-harness.cjs");

// The text of the @media block that starts with `header`, braces balanced.
function mediaBlock(css, header) {
  const start = css.indexOf(header);
  assert.ok(start >= 0, "missing " + header);
  let depth = 0;
  for (let i = css.indexOf("{", start); i < css.length; i++) {
    if (css[i] === "{") depth++;
    else if (css[i] === "}" && --depth === 0) return { start, end: i + 1, text: css.slice(start, i + 1) };
  }
  throw new Error("unbalanced " + header);
}

// Mobile list headers: status chips scroll in one row, the comment filters fold,
// and nothing of that reaches wide screens.
function narrowListHeaders() {
  const css = asset("admin.css");
  const narrow = mediaBlock(css, "@media (max-width: 719px)");
  const wide = css.slice(0, narrow.start) + css.slice(narrow.end);
  assert.match(narrow.text, /\.hk-toolbar > \.hk-tabs\s*\{[^}]*flex-wrap:\s*nowrap[^}]*overflow-x:\s*auto/s, "status chips are one scrolling row");
  assert.doesNotMatch(narrow.text, /\.hk-tabs\s*\{[^}]*flex-wrap:\s*wrap/s);
  assert.match(narrow.text, /\.hk-tabs > \.hk-tab:focus-visible\s*\{[^}]*outline-offset:\s*0/s, "the focus ring fits inside the scroller");
  assert.match(narrow.text, /\.hk-filters\[data-collapsed="true"\] > \[data-filter-extra\]\s*\{[^}]*display:\s*none/s, "folded filters are hidden on narrow screens");
  assert.match(narrow.text, /\.hk-filters > \.hk-filters__toggle\s*\{[^}]*display:\s*inline-flex/s);
  assert.doesNotMatch(wide, /\[data-filter-extra\]|\[data-collapsed/, "wide screens never fold a filter");
  assert.match(wide, /\.hk-filters > \.hk-filters__toggle\s*\{[^}]*display:\s*none/s, "the toggle exists only on narrow screens");
  assert.doesNotMatch(wide, /\.hk-tabs\s*\{[^}]*overflow-x/s, "wide screens keep the wrapping tab row");
  for (const identity of ["owner", "moderator"]) {
    const dom = new JSDOM(fixture(identity)); const d = dom.window.document;
    for (const group of d.querySelectorAll("[data-entry-status-tabs], [data-comment-status-tabs]")) assert.ok(group.matches(".hk-toolbar > .hk-tabs"), identity + " status chips sit in a toolbar");
    dom.window.close();
  }
}

// The role matrix scrolls sideways inside its own frame while its first column
// stays put; sticky cells are opaque (a translucent one would show the columns
// scrolling underneath).
function roleMatrixStyles() {
  const css = asset("admin.css");
  const narrow = mediaBlock(css, "@media (max-width: 719px)");
  const wide = css.slice(0, narrow.start) + css.slice(narrow.end);
  assert.match(wide, /\.hk-matrix-wrap\s*\{[^}]*overflow-x:\s*auto/s, "the matrix scrolls sideways in its own frame");
  assert.match(wide, /\.hk-matrix\s*\{[^}]*border-collapse:\s*separate/s, "separate borders keep a sticky cell's rules with it");
  const sticky = /\.hk-matrix__corner,\s*\.hk-matrix tbody th\s*\{([^}]*)\}/s.exec(wide);
  assert.ok(sticky, "the first column's rule exists");
  assert.match(sticky[1], /position:\s*sticky/); assert.match(sticky[1], /left:\s*0/);
  const base = /\.hk-matrix th,\s*\.hk-matrix td\s*\{([^}]*)\}/s.exec(wide);
  assert.match(base[1], /background:\s*var\(--surface-solid\)/, "cells are painted opaque");
  assert.doesNotMatch(wide, /\.hk-matrix[^{]*\{[^}]*(var\(--code-bg\)|var\(--tint\))/s, "no translucent tint on matrix cells");
  assert.match(narrow.text, /\.hk-matrix__corner,\s*\.hk-matrix tbody th\s*\{[^}]*width:\s*124px/s, "the permission column is narrower on phones");
  assert.doesNotMatch(css, /hk-role-card|hk-perm-group|hk-perm-grid/, "the old tall cards are gone");
}

// The full-bleed strips behind the sub navigation and the editor bar must not be
// boxes as wide as the screen: 100vw counts the scrollbar, so such a box widens
// the page sideways (8px at 1440px). They are shadows (paint only) instead.
function fullBleedBandsNeverWidenThePage() {
  const css = asset("admin.css");
  assert.doesNotMatch(css, /width:\s*100vw\b/, "no box is sized to the viewport width");
  const band = /\.hk-subnav::before,\s*\.hk-editor__bar::before\s*\{([^}]*)\}/s.exec(css);
  assert.ok(band, "the paper strip rule exists");
  assert.match(band[1], /box-shadow:\s*0 0 0 100vmax var\(--paper\)/);
  assert.match(band[1], /clip-path:\s*inset\(0 -100vmax\)/);
  assert.doesNotMatch(band[1], /\bwidth:|translateX/, "the strip is the bar's own size, widened by paint only");
  const rule = /\.hk-subnav::after,\s*\.hk-editor__bar::after\s*\{([^}]*)\}/s.exec(css);
  assert.ok(rule, "the rule under the bar exists");
  assert.match(rule[1], /height:\s*1px/);
  assert.match(rule[1], /box-shadow:\s*0 0 0 100vmax var\(--line\)/);
  // The compact bar paints its own strip and rule, so the shadows are off there.
  const compact = mediaBlock(css, "@media (max-width: 959px)").text;
  assert.match(compact, /\.hk-subnav::before,\s*\.hk-subnav::after\s*\{[^}]*display:\s*none/s);
}

// iOS Safari zooms into a field set below 16px, so touch screens get 16px field
// text; pointer devices keep the compact 14px (the desktop look is unchanged).
function touchScreensGetSixteenPixelFields() {
  const css = asset("admin.css");
  const coarse = mediaBlock(css, "@media (pointer: coarse)");
  const outside = css.slice(0, coarse.start) + css.slice(coarse.end);
  assert.match(coarse.text, /\.hk-input,\s*\.hk-select\s*\{[^}]*font-size:\s*16px/s);
  assert.match(coarse.text, /\.hk-textarea,\s*\.hk-editor__body > textarea[^{]*\{[^}]*font-size:\s*16px/s);
  assert.doesNotMatch(coarse.text, /font-family|font:\s/, "the editor body keeps its monospace face");
  assert.doesNotMatch(coarse.text, /hk-editor__title-input/, "the title field is larger than 16px already");
  assert.match(outside, /\.hk-input,\s*\.hk-select,\s*\.hk-textarea\s*\{[^}]*font:\s*400 14px\/1\.5/s, "desktop fields stay at 14px");
  assert.match(outside, /\.hk-editor__body > textarea\s*\{[^}]*font:\s*400 14px\/1\.75 var\(--mono\)/s);
  // Every field the admin builds goes through these classes (or the editor's own two).
  for (const identity of ["owner", "author", "moderator"]) {
    const dom = new JSDOM(fixture(identity)); const d = dom.window.document;
    const loose = [...d.querySelectorAll('#admin-app input:not([type="checkbox"]):not([type="radio"]):not([type="file"]):not([type="hidden"]), #admin-app select, #admin-app textarea')]
      .filter(node => !node.matches(".hk-input, .hk-select, .hk-textarea, .hk-editor__title-input") && !node.closest(".hk-editor__body"));
    assert.deepEqual(loose.map(node => node.outerHTML.slice(0, 80)), [], identity + " has fields the touch rule would miss");
    dom.window.close();
  }
}

function currentMarkupAndResponsiveStyles() {
  const css = asset("admin.css");
  assert.match(css, /\.hk-admin\s*\{[^}]*overflow-x:\s*clip;/s);
  assert.match(css, /@media\s*\(max-width:\s*959px\)/);
  assert.match(css, /\.hk-nav\s*\{[^}]*overflow-x:\s*auto/s);
  assert.match(css, /\.hk-subnav\s*\{[^}]*overflow-x:\s*auto/s);
  assert.match(css, /@media\s*\(max-width:\s*719px\)/);
  assert.match(css, /\.hk-table-wrap\s*\{[^}]*overflow:\s*visible/s);
  assert.match(css, /@media\s*\(prefers-reduced-motion:\s*reduce\)/);
  for (const identity of ["owner", "author", "moderator"]) {
    const dom = new JSDOM(fixture(identity)); const d = dom.window.document;
    assert.equal(d.querySelectorAll("[style], [onclick], [onchange], [onsubmit]").length, 0, identity + " keeps handlers/styles external");
    assert.ok(d.querySelector('meta[name="darkreader-lock"]'));
    assert.ok(d.querySelector('meta[name="viewport"][content*="device-width"]'));
    assert.ok(d.querySelector("#hk-main[tabindex='-1']"), "skip target accepts focus");
    for (const nav of d.querySelectorAll(".hk-nav, .hk-subnav")) {
      assert.equal(nav.getAttribute("role"), null, "normal links retain native keyboard behavior");
      for (const link of nav.querySelectorAll("a")) assert.equal(link.tabIndex, 0);
    }
    assert.ok(d.querySelector('link[href^="/assets/admin.css"]'));
    dom.window.close();
  }
}

async function narrowNavigationFocusAndAppearance() {
  const h = await boot({ identity: "moderator", width: 390, classic: true, routes(api) {
    api.on("GET", "/api/v1/admin/comments", () => ({ items: [], total: 0, page: 1, page_size: 20 }));
  } });
  try {
    h.click(".hk-skip"); await h.settle();
    assert.equal(h.document.activeElement, h.$("#hk-main")); assert.equal(h.w.location.hash, "#/comments/list");
    h.click("button[data-color-mode]");
    h.click('[data-color-option="light"]');
    assert.equal(h.document.documentElement.dataset.colorMode, "light");
    h.click("button[data-color-mode]");
    h.click('[data-color-option="dark"]');
    assert.equal(h.document.documentElement.dataset.colorMode, "dark");
    h.assertNoErrors(); h.api.assertNoUnexpected();
  } finally { h.close(); }
}

function compactContentChromeAndEditorStudio() {
  const css = asset("admin.css");
  const desktop = mediaBlock(css, "@media (min-width: 1000px)").text;
  assert.match(desktop, /\.hk-view:not\(\[hidden\]\) > \.hk-page > :not\(\.hk-split\)\s*\{[^}]*flex:\s*none/s, "scrollable page children never shrink tables into peepholes");
  assert.match(desktop, /\.hk-view:not\(\[hidden\]\) > \.hk-page > \.hk-page__head\s*\{[^}]*position:\s*static/s, "page header scrolls away with content on desktop");
  assert.match(desktop, /\.hk-bulkbar\s*\{[^}]*top:\s*8px/s, "comment bulk bar sticks cleanly inside the scrolling page");
  assert.match(css, /\.hk-subnav:has\(> \.hk-subnav__link:only-child\)\s*\{[^}]*display:\s*none/s, "single-view sections omit the redundant subnav strip");
  assert.match(desktop, /body\[data-editor-focus="true"\] \.hk-topbar,\s*body\[data-editor-focus="true"\] \.hk-editor__side\s*\{[^}]*display:\s*none/s, "focus mode hides topbar and sidebar");
  assert.match(desktop, /\.hk-editor\[data-side-collapsed="true"\] \.hk-editor__side\s*\{[^}]*display:\s*none/s, "sidebar collapse hides the side panel");
}

run({ currentMarkupAndResponsiveStyles, narrowListHeaders, roleMatrixStyles, fullBleedBandsNeverWidenThePage, touchScreensGetSixteenPixelFields, compactContentChromeAndEditorStudio, narrowNavigationFocusAndAppearance });
