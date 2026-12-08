const initialized = new WeakSet();
let sequence = 0;

function i18nFor(doc) {
  try {
    return JSON.parse(doc?.documentElement?.dataset?.i18n || "{}");
  } catch {
    return {};
  }
}

function trDoc(doc, key, fallback) {
  return i18nFor(doc)[key] || fallback;
}

const languageNames = {
  cpp: "C++",
  "c++": "C++",
  cxx: "C++",
  c: "C",
  cs: "C#",
  csharp: "C#",
  go: "Go",
  golang: "Go",
  js: "JavaScript",
  javascript: "JavaScript",
  ts: "TypeScript",
  typescript: "TypeScript",
  py: "Python",
  python: "Python",
  rs: "Rust",
  rust: "Rust",
  java: "Java",
  kt: "Kotlin",
  kotlin: "Kotlin",
  swift: "Swift",
  php: "PHP",
  rb: "Ruby",
  ruby: "Ruby",
  lua: "Lua",
  nix: "Nix",
  cmd: "CMD",
  bat: "CMD",
  batch: "CMD",
  dos: "CMD",
  doscon: "CMD",
  pwsh: "PowerShell",
  powershell: "PowerShell",
  ps1: "PowerShell",
  bash: "Bash",
  zsh: "Zsh",
  sh: "Shell",
  shell: "Shell",
  fish: "Fish",
  dockerfile: "Dockerfile",
  docker: "Docker",
  yaml: "YAML",
  yml: "YAML",
  toml: "TOML",
  ini: "INI",
  json: "JSON",
  html: "HTML",
  xml: "XML",
  css: "CSS",
  scss: "CSS",
  sql: "SQL",
  nginx: "Nginx",
  http: "HTTP",
  diff: "Diff",
  md: "Markdown",
  markdown: "Markdown",
  gohtml: "Template",
  text: "TEXT",
  plain: "TEXT",
  plaintext: "TEXT",
};

const plainLanguages = new Set(["text", "plain", "plaintext", "nohighlight", "normal"]);

function extractLanguageMeta(pre) {
  const customTab = (pre.dataset?.codeTab || "").trim();
  const targets = [pre.querySelector("code"), pre].filter(Boolean);
  let raw = "";
  for (const node of targets) {
    for (const cls of node.classList || []) {
      const match = cls.match(/^(?:language-|lang-)([a-z0-9_+#.-]+)$/i);
      if (match) {
        raw = match[1].toLowerCase();
        break;
      }
    }
    if (raw) break;
  }
  const label = customTab || (raw ? languageNames[raw] || raw.toUpperCase() : "TEXT");
  const explicit = Boolean(customTab || (raw && !plainLanguages.has(raw)));
  const tabKey = (customTab ? customTab : languageNames[raw] || raw || label).toLowerCase();
  return { raw, label, explicit, tabKey };
}

function selectCode(pre) {
  if (!pre.isConnected || pre.closest("[hidden]")) return false;
  try {
    const document = pre.ownerDocument;
    const window = document.defaultView;
    const selection = window.getSelection();
    if (!selection) return false;
    const range = document.createRange();
    range.selectNodeContents(pre);
    if (!pre.hasAttribute("tabindex")) pre.tabIndex = -1;
    pre.focus({ preventScroll: true });
    selection.removeAllRanges();
    selection.addRange(range);
    return selection.rangeCount > 0;
  } catch {
    return false;
  }
}

function attachCopyHandler(block, button, status, getActivePre) {
  const document = block.ownerDocument;
  const window = document.defaultView;
  const navigator = window.navigator;
  let busy = false;
  let resetTimer;

  function resetState() {
    window.clearTimeout(resetTimer);
    resetTimer = undefined;
    if (busy) return;
    block.dataset.codeCopyState = "ready";
    button.textContent = trDoc(document, "code_copy", "複製");
    status.textContent = "";
  }

  button.addEventListener("click", async () => {
    if (busy) return;
    const pre = getActivePre();
    if (!pre) return;
    busy = true;
    window.clearTimeout(resetTimer);
    status.textContent = "";
    block.dataset.codeCopyState = "copying";
    button.setAttribute("aria-busy", "true");
    button.textContent = trDoc(document, "code_copy", "複製") + "…";
    // Read only the original pre, never the toolbar or visual line layout.
    const value = pre.textContent;
    try {
      if (typeof navigator.clipboard?.writeText !== "function") throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(value);
      block.dataset.codeCopyState = "copied";
      button.textContent = trDoc(document, "code_copied", "已複製");
      status.textContent = trDoc(document, "code_copied", "已複製程式碼。");
      resetTimer = window.setTimeout(() => {
        if (!block.isConnected) return;
        block.dataset.codeCopyState = "ready";
        button.textContent = trDoc(document, "code_copy", "複製");
        status.textContent = "";
      }, 3000);
    } catch {
      const selected = selectCode(pre);
      block.dataset.codeCopyState = selected ? "manual" : "error";
      button.textContent = trDoc(document, "code_copy_fail", "手動複製");
      status.textContent = selected
        ? "未能自動複製，已選取程式碼。請按 Ctrl+C／⌘C，或使用系統的複製選單。"
        : "未能自動複製，請選取程式碼，再使用系統的複製選單。";
      if (selected) {
        const descriptions = new Set((pre.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean));
        descriptions.add(status.id);
        pre.setAttribute("aria-describedby", [...descriptions].join(" "));
      }
    } finally {
      busy = false;
      button.removeAttribute("aria-busy");
    }
  });

  return { resetState };
}

function createCardChrome(document) {
  const block = document.createElement("div");
  block.className = "code-copy-block";
  block.setAttribute("translate", "no");
  block.dataset.codeCopyState = "ready";

  const bar = document.createElement("div");
  bar.className = "code-copy-bar";
  const meta = document.createElement("span");
  meta.className = "code-copy-meta";
  const dots = document.createElement("span");
  dots.className = "code-copy-dots";
  dots.setAttribute("aria-hidden", "true");
  for (let i = 0; i < 3; i++) dots.append(document.createElement("i"));
  meta.append(dots);

  const button = document.createElement("button");
  button.type = "button";
  button.className = "code-copy-button";
  button.dataset.codeCopyButton = "";
  button.textContent = trDoc(document, "code_copy", "複製");
  button.setAttribute("aria-label", trDoc(document, "code_copy", "複製程式碼"));
  bar.append(meta, button);

  const status = document.createElement("p");
  status.className = "code-copy-status";
  status.dataset.codeCopyStatus = "";
  do {
    status.id = `hoshiki-code-copy-status-${++sequence}`;
  } while (document.getElementById(status.id));
  status.setAttribute("role", "status");
  status.setAttribute("aria-live", "polite");
  status.setAttribute("aria-atomic", "true");
  button.setAttribute("aria-describedby", status.id);

  return { block, bar, meta, button, status };
}

function enhanceSingle(pre) {
  if (initialized.has(pre) || !pre.closest(".prose") || !pre.textContent.length) return;
  initialized.add(pre);
  const document = pre.ownerDocument;
  const { block, bar, meta, button, status } = createCardChrome(document);
  meta.setAttribute("aria-hidden", "true");
  const lang = document.createElement("span");
  lang.className = "code-copy-lang";
  lang.textContent = extractLanguageMeta(pre).label;
  meta.append(lang);

  pre.dataset.codeCopySource = "";
  pre.parentNode.insertBefore(block, pre);
  block.append(bar, pre, status);
  attachCopyHandler(block, button, status, () => pre);
}

function syncSiblingCards(originCard, tabKey) {
  if (!tabKey) return;
  const doc = originCard.ownerDocument;
  const win = doc.defaultView;
  const beforeTop = originCard.getBoundingClientRect ? originCard.getBoundingClientRect().top : null;
  for (const card of doc.querySelectorAll(".code-copy-block--tabbed")) {
    if (card === originCard) continue;
    const match = [...card.querySelectorAll("[data-code-tab-button]")].find(
      (btn) => btn.dataset.codeTabKey === tabKey,
    );
    if (match && match.getAttribute("aria-selected") !== "true") {
      card._hoshikiSelectTab?.(match, false);
    }
  }
  if (beforeTop !== null && win && typeof win.scrollBy === "function") {
    const afterTop = originCard.getBoundingClientRect().top;
    const delta = afterTop - beforeTop;
    if (Math.abs(delta) > 1) win.scrollBy(0, delta);
  }
}

function enhanceGroup(pres, containerToReplace = null) {
  const valid = pres.filter((pre) => !initialized.has(pre) && pre.closest(".prose") && pre.textContent.length);
  if (valid.length < 2) {
    for (const pre of valid) enhanceSingle(pre);
    return;
  }
  for (const pre of valid) initialized.add(pre);
  const first = valid[0];
  const document = first.ownerDocument;
  const { block, bar, meta, button, status } = createCardChrome(document);
  block.classList.add("code-copy-block--tabbed");
  block.dataset.codeTabs = "";

  const tablist = document.createElement("div");
  tablist.className = "code-tabs-list";
  tablist.setAttribute("role", "tablist");
  tablist.setAttribute("aria-label", "切換程式碼語言");
  meta.append(tablist);

  const items = valid.map((pre, index) => {
    const info = extractLanguageMeta(pre);
    let tabId;
    let panelId;
    do {
      const id = ++sequence;
      tabId = `hoshiki-code-tab-${id}`;
      panelId = `hoshiki-code-panel-${id}`;
    } while (document.getElementById(tabId) || document.getElementById(panelId));

    const tab = document.createElement("button");
    tab.type = "button";
    tab.className = "code-tab";
    tab.setAttribute("role", "tab");
    tab.id = tabId;
    tab.setAttribute("aria-controls", panelId);
    tab.setAttribute("aria-selected", index === 0 ? "true" : "false");
    tab.tabIndex = index === 0 ? 0 : -1;
    tab.dataset.codeTabButton = "";
    tab.dataset.codeTabKey = info.tabKey;
    tab.textContent = info.label;

    pre.id = panelId;
    pre.setAttribute("role", "tabpanel");
    pre.setAttribute("aria-labelledby", tabId);
    pre.dataset.codeCopySource = "";
    pre.dataset.codeTabLabel = info.label;
    pre.hidden = index !== 0;

    tablist.append(tab);
    return { pre, tab, info };
  });

  if (containerToReplace && containerToReplace.parentNode) {
    containerToReplace.parentNode.insertBefore(block, containerToReplace);
    block.append(bar, ...valid, status);
    containerToReplace.remove();
  } else {
    first.parentNode.insertBefore(block, first);
    block.append(bar, ...valid, status);
  }

  let activeIndex = 0;
  const { resetState } = attachCopyHandler(block, button, status, () => items[activeIndex].pre);

  function activate(index, shouldSync = false) {
    if (index < 0 || index >= items.length || index === activeIndex) return;
    activeIndex = index;
    for (const [i, item] of items.entries()) {
      const selected = i === activeIndex;
      item.tab.setAttribute("aria-selected", selected ? "true" : "false");
      item.tab.tabIndex = selected ? 0 : -1;
      item.pre.hidden = !selected;
    }
    resetState();
    if (shouldSync) syncSiblingCards(block, items[activeIndex].info.tabKey);
  }

  block._hoshikiSelectTab = (tabButton, shouldSync = false) => {
    const idx = items.findIndex((item) => item.tab === tabButton);
    if (idx >= 0) activate(idx, shouldSync);
  };

  for (const [index, item] of items.entries()) {
    item.tab.addEventListener("click", () => activate(index, true));
    item.tab.addEventListener("keydown", (event) => {
      let next = -1;
      if (event.key === "ArrowRight") next = (index + 1) % items.length;
      else if (event.key === "ArrowLeft") next = (index - 1 + items.length) % items.length;
      else if (event.key === "Home") next = 0;
      else if (event.key === "End") next = items.length - 1;
      if (next >= 0) {
        event.preventDefault();
        activate(next, true);
        items[next].tab.focus();
      }
    });
  }
}

function nextElementSkippingWhitespace(node) {
  let cursor = node.nextSibling;
  while (cursor) {
    if (cursor.nodeType === 3 && !cursor.data.trim()) {
      cursor = cursor.nextSibling;
      continue;
    }
    return cursor.nodeType === 1 ? cursor : null;
  }
  return null;
}

function collectAutoGroup(startPre) {
  if (initialized.has(startPre) || !startPre.closest(".prose") || !startPre.textContent.length) return [startPre];
  if (startPre.dataset?.codeStandalone === "true") return [startPre];
  const firstMeta = extractLanguageMeta(startPre);
  if (!firstMeta.explicit) return [startPre];

  const run = [startPre];
  const seenLabels = new Set([firstMeta.label.toLowerCase()]);
  let cursor = startPre;
  while (true) {
    const next = nextElementSkippingWhitespace(cursor);
    if (!next || next.tagName !== "PRE") break;
    if (initialized.has(next) || !next.textContent.length || next.dataset?.codeStandalone === "true") break;
    const meta = extractLanguageMeta(next);
    const labelKey = meta.label.toLowerCase();
    if (!meta.explicit || seenLabels.has(labelKey)) break;
    seenLabels.add(labelKey);
    run.push(next);
    cursor = next;
  }
  return run;
}

export function initialize(root = document) {
  if (root.matches?.("pre")) {
    enhanceSingle(root);
    return;
  }
  // First enhance explicit [code-tabs] containers.
  for (const container of [...root.querySelectorAll(".prose .code-tabs")]) {
    const directPres = [...container.children].filter(
      (child) => child.tagName === "PRE" && !initialized.has(child) && child.textContent.length,
    );
    if (directPres.length >= 2) {
      enhanceGroup(directPres, container);
    }
  }
  // Then enhance consecutive distinct-language code blocks or single blocks.
  for (const pre of [...root.querySelectorAll("pre")]) {
    if (initialized.has(pre) || !pre.closest(".prose") || !pre.textContent.length) continue;
    const group = collectAutoGroup(pre);
    if (group.length >= 2) enhanceGroup(group);
    else enhanceSingle(pre);
  }
}
