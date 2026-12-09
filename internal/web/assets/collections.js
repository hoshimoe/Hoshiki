(() => {
  const _i18n = (() => {
    try { return JSON.parse(document.documentElement.dataset.i18n || "{}"); } catch { return {}; }
  })();
  const tr = (key, fallback) => _i18n[key] || fallback;
  const trf = (key, fallback, ...args) => {
    let i = 0;
    return tr(key, fallback).replace(/%[ds]/g, () => String(args[i++] ?? ""));
  };
  const names = new Intl.Collator(document.documentElement.lang || undefined, { sensitivity: "base" });

  function shuffle(items) {
    const result = [...items];
    for (let index = result.length - 1; index > 0; index--) {
      const other = Math.floor(Math.random() * (index + 1));
      [result[index], result[other]] = [result[other], result[index]];
    }
    return result;
  }

  function friends(section) {
    const form = section.querySelector(".friends-filters");
    const grid = section.querySelector(".friends-grid");
    const previous = section.querySelector("[data-friends-previous]");
    const next = section.querySelector("[data-friends-next]");
    const pageLabel = section.querySelector("[data-friends-page]");
    const pagination = pageLabel.closest("nav");
    const empty = section.querySelector("[data-friends-empty]");
    const cards = [...grid.querySelectorAll("[data-friend-name]")];
    for (const card of cards) {
      const heading = card.querySelector(".friend-heading");
      const link = heading?.querySelector("h3 a");
      if (!heading || !link || heading.querySelector(".friend-host")) continue;
      try {
        const host = new URL(link.href).hostname.replace(/^www\./, "");
        if (host) {
          const badge = document.createElement("span");
          badge.className = "friend-host";
          badge.textContent = host;
          heading.append(badge);
        }
      } catch {}
    }
    const size = Math.max(1, Number(section.dataset.pageSize) || 24);
    let page = Math.max(1, Number(section.dataset.page) || 1);
    let ordered = cards;
    let random = null;
    if (section.dataset.sort === "random") {
      random = section.dataset.direction === "desc" ? [...cards].reverse() : cards;
    }

    function field(name, fallback) {
      return form.elements.namedItem(name)?.value ?? fallback;
    }

    function render() {
      const category = field("category", "");
      const matching = ordered.filter((card) => !category || card.dataset.category === category);
      const pages = Math.max(1, Math.ceil(matching.length / size));
      page = Math.min(Math.max(1, page), pages);
      const visible = new Set(matching.slice((page - 1) * size, page * size));
      for (const card of cards) card.hidden = !visible.has(card);
      empty.hidden = visible.size > 0;
      pageLabel.textContent = page;
      previous.hidden = page === 1;
      next.hidden = page === pages;
      pagination.hidden = pages === 1;
    }

    function sort() {
      const mode = field("sort", section.dataset.sort);
      const direction = field("direction", section.dataset.direction) === "desc" ? -1 : 1;
      if (mode === "random") {
        random ??= shuffle(cards);
        ordered = direction < 0 ? [...random].reverse() : random;
      } else {
        const compare = {
          order: (a, b) => Number(a.order) - Number(b.order) || Number(a.created) - Number(b.created),
          name: (a, b) => names.compare(a.friendName, b.friendName),
          created: (a, b) => Number(a.created) - Number(b.created) || Number(a.order) - Number(b.order),
          category: (a, b) => names.compare(a.category, b.category) ||
            Number(a.order) - Number(b.order) || names.compare(a.friendName, b.friendName),
        }[mode];
        ordered = [...cards].sort((a, b) => direction * compare(a.dataset, b.dataset));
      }
      grid.append(...ordered);
    }

    form.querySelector("[data-friends-submit]").hidden = true;
    form.addEventListener("change", (event) => {
      if (event.target.name === "sort") random = null;
      if (event.target.name !== "category") sort();
      page = 1;
      render();
    });
    form.addEventListener("submit", (event) => event.preventDefault());

    for (const [link, step] of [[previous, -1], [next, 1]]) {
      link.addEventListener("click", (event) => {
        event.preventDefault();
        page += step;
        render();
        if (link.hidden) (step > 0 ? previous : next).focus({ preventScroll: true });
      });
    }
  }

  function archive(form, list) {
    const entries = [...list.querySelectorAll("[data-published]")];
    const titles = new Map(entries.map((entry) => [entry, entry.querySelector(":is(h2, h3) a")?.textContent || ""]));
    const usesYearGroups = list.hasAttribute("data-archive-years");
    const pageNote = document.querySelector(".page-head .page-note");
    const initialParams = new URLSearchParams(location.search);
    const serverFiltered = !!(initialParams.get("author") || initialParams.get("pinned"));
    let emptyNode = list.querySelector("[data-archive-empty]");
    form.hidden = false;
    function comparePriority(a, b) {
      const aPinned = Number(a.dataset.pinned) || 0;
      const bPinned = Number(b.dataset.pinned) || 0;
      return (aPinned > 0 ? 1 : 0) - (bPinned > 0 ? 1 : 0) ||
        aPinned - bPinned ||
        (Number(a.dataset.priority) || 0) - (Number(b.dataset.priority) || 0) ||
        Number(a.dataset.published) - Number(b.dataset.published);
    }
    function apply() {
      const mode = form.elements.namedItem("sort")?.value || "date";
      const direction = form.elements.namedItem("direction")?.value === "asc" ? 1 : -1;
      const author = form.elements.namedItem("author")?.value || "";
      const pinned = form.elements.namedItem("pinned")?.value || "";
      const filtered = entries.filter((entry) => {
        if (author && (entry.dataset.authorKey || "") !== author) return false;
        const pinVal = Number(entry.dataset.pinned) || 0;
        if ((pinned === "pinned" || pinned === "1") && pinVal <= 0) return false;
        if ((pinned === "unpinned" || pinned === "0") && pinVal > 0) return false;
        return true;
      });
      if (pageNote) pageNote.textContent = trf("count_posts", "共 %d 篇", filtered.length);
      if (!filtered.length) {
        if (!emptyNode) {
          emptyNode = document.createElement("p");
          emptyNode.className = "empty";
          emptyNode.dataset.archiveEmpty = "";
          emptyNode.textContent = tr("archive_empty", "沒有符合條件的文章。");
        }
        list.replaceChildren(emptyNode);
        return;
      }
      const compare = mode === "title"
        ? (a, b) => names.compare(titles.get(a), titles.get(b))
        : mode === "priority"
          ? comparePriority
          : (a, b) => Number(a.dataset.published) - Number(b.dataset.published);
      const ordered = [...filtered].sort((a, b) => direction * compare(a, b));
      if (!usesYearGroups) {
        list.replaceChildren(...ordered);
        return;
      }
      const content = document.createDocumentFragment();
      let lastYear = "";
      for (const entry of ordered) {
        const date = entry.dataset.archiveDate || "";
        const year = mode === "date" && date.length === 10 ? date.slice(0, 4) : "";
        if (year && year !== lastYear) {
          const heading = document.createElement("h2");
          heading.className = "archive-year";
          heading.textContent = year;
          content.append(heading);
        }
        lastYear = year;
        entry.querySelector("time").textContent = year ? date.slice(5) : date;
        content.append(entry);
      }
      list.replaceChildren(content);
    }
    form.addEventListener("submit", (event) => {
      if (!serverFiltered) event.preventDefault();
    });
    form.addEventListener("change", (event) => {
      if (serverFiltered && (event.target.name === "author" || event.target.name === "pinned")) {
        const params = new URLSearchParams(new FormData(form));
        for (const [k, v] of [...params.entries()]) {
          if (!v) params.delete(k);
        }
        const target = form.getAttribute("action") || location.pathname;
        location.href = target + (params.size ? "?" + params : "");
        return;
      }
      if (!entries.length) return;
      apply();
    });
  }

  const friendSection = document.querySelector("#friends[data-page-size]");
  if (friendSection) friends(friendSection);
  const archiveForm = document.querySelector("[data-archive-sort]");
  const archiveEntries = document.querySelector("[data-archive-entries]");
  if (archiveForm && archiveEntries) archive(archiveForm, archiveEntries);
})();
