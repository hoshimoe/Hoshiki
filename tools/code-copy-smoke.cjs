const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const path = require("node:path");
const { JSDOM } = require("jsdom");

const source = readFileSync(path.join(__dirname, "../internal/web/assets/code-copy.js"), "utf8");
const tick = () => new Promise((resolve) => setTimeout(resolve, 0));
const button = (window) => window.document.querySelector("[data-code-copy-button]");
const state = (window) => window.document.querySelector(".code-copy-block").dataset.codeCopyState;
const status = (window) => window.document.querySelector("[data-code-copy-status]").textContent;

function page(markup, clipboard) {
  const dom = new JSDOM(markup, { url: "https://blog.example/post", pretendToBeVisual: true });
  Object.defineProperty(dom.window.navigator, "clipboard", { configurable: true, value: clipboard });
  return dom;
}

(async () => {
  // Import the actual browser module without introducing a DOM global in Node.
  const { initialize } = await import(`data:text/javascript;base64,${Buffer.from(source).toString("base64")}`);
  const copied = [];
  const dom = page('<p id="selection">保留目前選取</p><div class="prose"><pre id="source">\n\t<code><span class="syntax-keyword">const</span> answer = 42;  \n\n</code>  </pre></div><pre id="outside">outside</pre>', {
    async writeText(value) { copied.push(value); },
  });
  const w = dom.window;
  const pre = w.document.querySelector("#source");
  const original = pre.textContent;
  const originalHTML = pre.innerHTML;
  const highlighted = pre.querySelector("span");
  initialize(w.document);
  assert.equal(copied.length, 0, "initialization never accesses the clipboard");
  assert.equal(w.document.querySelectorAll("[data-code-copy-button]").length, 1);
  assert.equal(pre.querySelector("button"), null, "controls cannot enter code text");
  assert.equal(pre.parentElement.getAttribute("translate"), "no");
  assert.equal(pre.innerHTML, originalHTML);
  assert.equal(pre.querySelector("span"), highlighted, "highlight tokens retain their DOM nodes");
  const selected = w.document.createRange();
  selected.selectNodeContents(w.document.querySelector("#selection"));
  button(w).focus();
  w.getSelection().removeAllRanges();
  w.getSelection().addRange(selected);
  assert.equal(w.getSelection().toString(), "保留目前選取");
  button(w).click();
  await tick();
  assert.deepEqual(copied, [original], "leading/trailing whitespace, tabs, and blank lines must be exact");
  assert.equal(state(w), "copied");
  assert.equal(status(w), "已複製程式碼。");
  assert.equal(w.document.activeElement, button(w), "native copy preserves button focus");
  assert.equal(w.getSelection().toString(), "保留目前選取", "native copy preserves the existing selection");
  assert.equal(pre.textContent, original);
  assert.equal(pre.innerHTML, originalHTML);
  initialize(w.document);
  initialize(pre);
  assert.equal(w.document.querySelectorAll("[data-code-copy-button]").length, 1, "initialization is idempotent");
  w.close();

  for (const clipboard of [undefined, { writeText() { return Promise.reject(new Error("denied")); } }]) {
    const fallback = page('<div class="prose"><pre tabindex="0" aria-describedby="original-help"> \t<code><span>line one</span>\nline two\n</code> </pre></div>', clipboard);
    const fw = fallback.window;
    const code = fw.document.querySelector("pre");
    const expected = code.textContent;
    initialize(fw.document);
    button(fw).click();
    await tick();
    assert.equal(state(fw), "manual");
    assert.match(status(fw), /未能自動複製，已選取程式碼/);
    assert.doesNotMatch(status(fw), /已複製程式碼/);
    assert.equal(fw.getSelection().toString(), expected);
    assert.equal(fw.document.activeElement, code, "manual fallback focuses selected code for keyboard copying");
    assert.equal(code.tabIndex, 0, "preserve an existing focus policy");
    assert.match(code.getAttribute("aria-describedby"), /^original-help hoshiki-code-copy-status-/);
    assert.equal(code.textContent, expected);
    fw.close();
  }

  const unavailable = page('<div class="prose"><pre>source</pre></div>');
  unavailable.window.getSelection = () => null;
  initialize(unavailable.window.document);
  button(unavailable.window).focus();
  button(unavailable.window).click();
  await tick();
  assert.equal(state(unavailable.window), "error");
  assert.match(status(unavailable.window), /請選取程式碼/);
  assert.doesNotMatch(status(unavailable.window), /已選取|已複製/);
  assert.equal(unavailable.window.document.activeElement, button(unavailable.window));
  unavailable.window.close();

  let resolveCopy;
  let writes = 0;
  const pending = page('<div class="prose"><pre>pending\n</pre></div>', {
    writeText() { writes++; return new Promise((resolve) => { resolveCopy = resolve; }); },
  });
  initialize(pending.window.document);
  button(pending.window).click();
  button(pending.window).click();
  assert.equal(writes, 1, "rapid repeated clicks cannot start overlapping writes");
  assert.equal(state(pending.window), "copying");
  assert.equal(button(pending.window).getAttribute("aria-busy"), "true");
  resolveCopy();
  await tick();
  assert.equal(state(pending.window), "copied");
  assert.equal(button(pending.window).hasAttribute("aria-busy"), false);
  pending.window.close();

  const preview = page('<div id="preview-content" class="prose"><pre><code>first\n</code></pre><pre></pre><pre>  \n</pre></div>', { async writeText(value) { copied.push(value); } });
  const container = preview.window.document.querySelector("#preview-content");
  initialize(container);
  assert.equal(container.querySelectorAll("[data-code-copy-button]").length, 2, "copy whitespace-only blocks, omit empty blocks");
  container.innerHTML = '<pre> \tnew HTML preview\n\n </pre>';
  initialize(container);
  assert.equal(container.querySelectorAll("[data-code-copy-button]").length, 1);
  button(preview.window).click();
  await tick();
  assert.equal(copied.at(-1), " \tnew HTML preview\n\n ", "replacement previews are initialized with fresh exact text");
  preview.window.close();

  // Multi-language tabbed code cards: auto-grouped consecutive blocks, explicit [code-tabs], opt-out, keyboard & sync.
  const tabCopied = [];
  const tabbed = page(
    `<div class="prose">
      <pre><code class="language-cmd">echo cmd-one\n</code></pre>
      <pre><code class="language-pwsh">Write-Host "pwsh-one"\n</code></pre>
      <pre><code class="language-bash">echo "bash-one"\n</code></pre>
      <p>Second step:</p>
      <pre><code class="language-cmd">echo cmd-two\n</code></pre>
      <pre><code class="language-bash">echo "bash-two"\n</code></pre>
      <div class="code-tabs">
        <pre data-code-tab="Ubuntu"><code class="language-bash">apt install curl\n</code></pre>
        <pre data-code-tab="macOS"><code class="language-bash">brew install curl\n</code></pre>
      </div>
      <pre data-code-standalone="true"><code class="language-cmd">standalone-cmd\n</code></pre>
      <pre><code class="language-pwsh">separate-pwsh\n</code></pre>
      <p>Duplicate language blocks:</p>
      <pre><code class="language-bash">dup-one\n</code></pre>
      <pre><code class="language-bash">dup-two\n</code></pre>
    </div>`,
    { async writeText(value) { tabCopied.push(value); } },
  );
  const tw = tabbed.window;
  initialize(tw.document);
  initialize(tw.document); // idempotent
  const cards = [...tw.document.querySelectorAll(".code-copy-block")];
  assert.equal(cards.length, 7, "expected 3 tabbed cards + 4 standalone cards");

  const firstCard = cards[0];
  const firstTabs = [...firstCard.querySelectorAll("[data-code-tab-button]")];
  assert.deepEqual(firstTabs.map((t) => t.textContent), ["CMD", "PowerShell", "Bash"]);
  const firstPanels = [...firstCard.querySelectorAll("pre[role=tabpanel]")];
  assert.deepEqual(firstPanels.map((p) => p.hidden), [false, true, true]);

  // Copy active tab (CMD), then switch to Bash (syncing second card too) and copy Bash.
  firstCard.querySelector("[data-code-copy-button]").click();
  await tick();
  assert.equal(tabCopied.at(-1), "echo cmd-one\n");
  assert.equal(firstCard.dataset.codeCopyState, "copied");

  firstTabs[2].click();
  assert.equal(firstCard.dataset.codeCopyState, "ready", "switching tab resets copied badge");
  assert.deepEqual(firstPanels.map((p) => p.hidden), [true, true, false]);
  const secondCard = cards[1];
  const secondTabs = [...secondCard.querySelectorAll("[data-code-tab-button]")];
  assert.equal(secondTabs[1].getAttribute("aria-selected"), "true", "matching tab syncs across sibling cards");
  firstCard.querySelector("[data-code-copy-button]").click();
  await tick();
  assert.equal(tabCopied.at(-1), 'echo "bash-one"\n');

  // Keyboard navigation (Home / ArrowRight / End / ArrowLeft).
  firstTabs[2].dispatchEvent(new tw.KeyboardEvent("keydown", { key: "Home", bubbles: true }));
  assert.equal(firstTabs[0].getAttribute("aria-selected"), "true");
  firstTabs[0].dispatchEvent(new tw.KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  assert.equal(firstTabs[1].getAttribute("aria-selected"), "true");
  assert.equal(firstPanels[1].hidden, false);

  // Explicit .code-tabs with custom same-language labels.
  const explicitCard = cards[2];
  assert.deepEqual(
    [...explicitCard.querySelectorAll("[data-code-tab-button]")].map((t) => t.textContent),
    ["Ubuntu", "macOS"],
  );
  // Standalone opt-out and duplicate same-language consecutive blocks stay separate non-tabbed cards.
  for (const standaloneCard of cards.slice(3)) {
    assert.equal(standaloneCard.classList.contains("code-copy-block--tabbed"), false);
  }
  tw.close();

  console.log("Code copy smoke checks passed: exact text, native focus, truthful manual fallback, idempotence, preview refresh, and multi-language tabbed cards.");
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
