(() => {
  const _i18n = (() => {
    try { return JSON.parse(document.documentElement.dataset.i18n || "{}"); } catch { return {}; }
  })();
  const tr = (key, fallback) => _i18n[key] || fallback;
  const trf = (key, fallback, ...args) => {
    let i = 0;
    return tr(key, fallback).replace(/%[ds]/g, () => String(args[i++] ?? ""));
  };
  for (const outline of document.querySelectorAll("[data-reader-outline]")) {
    const article = outline.closest("[data-article-translation]") || outline.closest("article");
    const body = article?.querySelector("[data-translation-root], .prose");
    const list = outline.querySelector("[data-reader-outline-list]");
    if (!body || !list || outline.dataset.readerOutlineReady) continue;
    outline.dataset.readerOutlineReady = "true";
    let slot = outline.closest("[data-reader-outline-slot]");
    if (!slot) {
      slot = document.createElement("div");
      slot.className = "reader-outline-slot";
      slot.dataset.readerOutlineSlot = "";
      outline.before(slot);
      slot.append(outline);
    }
    const boundary = article.closest("article") || article;
    let signature = "";
    let tracked = [];
    let scheduled = false;
    let layoutScheduled = false;
    let inlineOpen = outline.open;
    const floating = document.querySelector(".floating-controls");
    let jumpButton = null;
    let sheet = null;
    let sheetList = null;
    let navigatingFromSheet = false;

    function ensureJumpSheet() {
      if (!floating || jumpButton) return;
      sheet = document.createElement("dialog");
      sheet.className = "reader-outline-sheet";
      sheet.dataset.readerOutlineSheet = "";
      sheet.setAttribute("aria-label", tr("toc_title", "文章目錄"));
      const head = document.createElement("header");
      head.className = "reader-outline-sheet-head";
      const title = document.createElement("strong");
      title.textContent = tr("toc_title", "文章目錄");
      const close = document.createElement("button");
      close.type = "button";
      close.className = "reader-outline-sheet-close";
      close.setAttribute("aria-label", tr("toc_close_aria", "關閉文章目錄"));
      close.textContent = "×";
      head.append(title, close);
      const nav = document.createElement("nav");
      nav.setAttribute("aria-label", tr("toc_nav_aria", "文章章節"));
      sheetList = document.createElement("ol");
      nav.append(sheetList);
      sheet.append(head, nav);
      document.body.append(sheet);

      jumpButton = document.createElement("button");
      jumpButton.type = "button";
      jumpButton.className = "floating-control";
      jumpButton.dataset.readerOutlineJump = "";
      jumpButton.hidden = true;
      jumpButton.setAttribute("aria-label", tr("toc_open_aria", "開啟文章目錄"));
      jumpButton.setAttribute("aria-haspopup", "dialog");
      const svgNS = "http://www.w3.org/2000/svg";
      const icon = document.createElementNS(svgNS, "svg");
      icon.setAttribute("viewBox", "0 0 24 24");
      icon.setAttribute("aria-hidden", "true");
      icon.setAttribute("focusable", "false");
      const path = document.createElementNS(svgNS, "path");
      path.setAttribute("d", "M4 6h16M4 12h12M4 18h16");
      icon.append(path);
      const label = document.createElement("span");
      label.textContent = tr("toc_button", "目錄");
      jumpButton.append(icon, label);
      floating.prepend(jumpButton);

      jumpButton.addEventListener("click", () => {
        if (!sheet || typeof sheet.showModal !== "function" || sheet.open) return;
        sheetList.replaceChildren(...[...list.children].map((node) => node.cloneNode(true)));
        sheet.showModal();
        const active = sheetList.querySelector('a[data-active="true"]') || sheetList.querySelector("a");
        (active || close).focus({ preventScroll: true });
      });
      close.addEventListener("click", () => sheet.close());
      sheet.addEventListener("click", (event) => {
        if (event.target === sheet) {
          sheet.close();
          return;
        }
        const link = event.target.closest?.("a[data-reader-target]");
        if (!link || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
        const heading = document.getElementById(link.dataset.readerTarget);
        if (!heading || !body.contains(heading)) return;
        navigatingFromSheet = true;
        sheet.close();
        for (let parent = heading.parentElement; parent && parent !== body; parent = parent.parentElement)
          if (parent.tagName === "DETAILS") parent.open = true;
        heading.tabIndex = -1;
        requestAnimationFrame(() => heading.focus({ preventScroll: true }));
      });
      sheet.addEventListener("close", () => {
        const skipFocus = navigatingFromSheet;
        navigatingFromSheet = false;
        if (!skipFocus) jumpButton?.focus({ preventScroll: true });
      });
    }
    ensureJumpSheet();

    // A sticky site header publishes its height; the outline and the active
    // section are measured from below it.
    function headerInset() {
      const value = parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--site-header-height"));
      return Number.isFinite(value) && value > 0 ? value : 0;
    }

    function updateActiveHeading() {
      if (outline.hidden || !tracked.length) return;
      let activeId = "";
      const line = Math.max(120, headerInset() + 96);
      for (const heading of tracked) {
        if (typeof heading.getBoundingClientRect !== "function") continue;
        if (heading.getBoundingClientRect().top <= line) {
          activeId = heading.id;
        } else {
          break;
        }
      }
      if (!activeId) activeId = tracked[0].id;
      for (const link of list.querySelectorAll("a[data-reader-target]")) {
        if (link.dataset.readerTarget === activeId) {
          link.dataset.active = "true";
        } else {
          delete link.dataset.active;
        }
      }
      if (sheetList && sheet?.open) {
        for (const link of sheetList.querySelectorAll("a[data-reader-target]")) {
          if (link.dataset.readerTarget === activeId) link.dataset.active = "true";
          else delete link.dataset.active;
        }
      }
    }

    function inlineLayout() {
      if (outline.dataset.readerPlacement === "gutter") {
        delete outline.dataset.readerPlacement;
        outline.open = inlineOpen;
      }
      for (const name of ["left", "top", "width", "max-height"])
        outline.style.removeProperty("--reader-outline-" + name);
    }

    function layout() {
      layoutScheduled = false;
      updateActiveHeading();
      const bounds = boundary.getBoundingClientRect();
      const gutterWidth = Math.min(232, Math.floor(bounds.left - 24 - 20));
      let constrained = false;
      for (let parent = outline.parentElement; parent; parent = parent.parentElement) {
        const style = getComputedStyle(parent);
        if ([style.transform, style.perspective, style.filter].some((value) => value && value !== "none") ||
          /(?:paint|layout|strict|content)/.test(style.contain) || /(?:transform|perspective|filter)/.test(style.willChange)) {
          constrained = true;
          break;
        }
      }
      if (outline.hidden || window.innerWidth < 1280 || gutterWidth < 190 || constrained) {
        inlineLayout();
        if (outline.hidden && sheet?.open) {
          navigatingFromSheet = true;
          sheet.close();
        }
        if (jumpButton) {
          jumpButton.hidden = outline.hidden || slot.getBoundingClientRect().bottom >= headerInset() + 8;
        }
        return;
      }
      if (jumpButton) jumpButton.hidden = true;
      if (sheet?.open) {
        navigatingFromSheet = true;
        sheet.close();
      }
      if (outline.dataset.readerPlacement !== "gutter") {
        inlineOpen = outline.open;
        outline.dataset.readerPlacement = "gutter";
        outline.open = true;
      }
      outline.style.setProperty("--reader-outline-width", gutterWidth + "px");
      outline.style.setProperty("--reader-outline-left", Math.floor(bounds.left - 20 - gutterWidth) + "px");
      const start = Math.max(headerInset() + 24, slot.getBoundingClientRect().top);
      const room = Math.max(120, window.innerHeight - start - 24);
      outline.style.setProperty("--reader-outline-max-height", room + "px");
      const height = outline.getBoundingClientRect().height;
      const top = Math.min(start, bounds.bottom - height - 24);
      outline.style.setProperty("--reader-outline-top", Math.floor(top) + "px");
    }

    function scheduleLayout() {
      if (layoutScheduled) return;
      layoutScheduled = true;
      requestAnimationFrame(layout);
    }

    function headingText(heading) {
      const copy = heading.cloneNode(true);
      for (const node of copy.querySelectorAll(".heading-permalink,button,script,style,[aria-hidden='true']"))
        node.remove();
      return copy.textContent.replace(/\s+/g, " ").trim();
    }

    function update() {
      scheduled = false;
      const headings = [...body.querySelectorAll("h2[id],h3[id]")]
        .filter((heading) => !heading.closest("[hidden],[aria-hidden='true']"))
        .map((heading) => ({ heading, text: headingText(heading) }))
        .filter(({ text }) => text);
      const next = JSON.stringify(headings.map(({ heading, text }) => [heading.id, heading.tagName, text]));
      if (next === signature) {
        scheduleLayout();
        return;
      }
      signature = next;
      tracked = headings.map(({ heading }) => heading);
      outline.hidden = headings.length < 2;
      list.replaceChildren();
      const count = outline.querySelector("[data-reader-outline-count]");
      if (count) count.textContent = trf("toc_count", "%d 節", headings.length);
      if (outline.hidden) {
        scheduleLayout();
        return;
      }
      let section = null;
      let children = null;
      for (const { heading, text } of headings) {
        const item = document.createElement("li");
        const link = document.createElement("a");
        link.href = "#" + encodeURIComponent(heading.id);
        link.dataset.readerTarget = heading.id;
        link.textContent = text;
        item.append(link);
        if (heading.tagName === "H3" && section) {
          if (!children) {
            children = document.createElement("ol");
            section.append(children);
          }
          children.append(item);
        } else {
          list.append(item);
          if (heading.tagName === "H2") {
            section = item;
            children = null;
          }
        }
      }
      scheduleLayout();
    }

    function scheduleUpdate() {
      if (scheduled) return;
      scheduled = true;
      requestAnimationFrame(update);
    }

    list.addEventListener("click", (event) => {
      const link = event.target.closest("a[data-reader-target]");
      if (!link || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      const heading = document.getElementById(link.dataset.readerTarget);
      if (!heading || !body.contains(heading)) return;
      for (let parent = heading.parentElement; parent && parent !== body; parent = parent.parentElement)
        if (parent.tagName === "DETAILS") parent.open = true;
      heading.tabIndex = -1;
      requestAnimationFrame(() => heading.focus({ preventScroll: true }));
    });

    update();
    outline.addEventListener("toggle", () => {
      if (outline.dataset.readerPlacement !== "gutter") inlineOpen = outline.open;
      scheduleLayout();
    });
    window.addEventListener("resize", scheduleLayout);
    window.addEventListener("scroll", scheduleLayout, { passive: true });
    if (typeof ResizeObserver === "function") {
      const resize = new ResizeObserver(scheduleLayout);
      for (const target of [boundary, body, outline]) resize.observe(target);
    }
    new MutationObserver(scheduleUpdate).observe(body, {
      subtree: true,
      childList: true,
      characterData: true,
      attributes: true,
      attributeFilter: ["id", "hidden", "aria-hidden"],
    });
  }
})();
