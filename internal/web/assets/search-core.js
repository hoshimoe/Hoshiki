/* Literal substring search: all work and text remain on the reader's device. */
(() => {
  const normalize = value => String(value || "").normalize("NFKC").toLowerCase();
  const segmenter = typeof Intl?.Segmenter === "function" ? new Intl.Segmenter(undefined, { granularity: "grapheme" }) : null;
  function segments(text) {
    return segmenter ? segmenter.segment(text) : Array.from(text.matchAll(/\P{M}\p{M}*|\p{M}+/gu), match => ({ segment: match[0], index: match.index }));
  }
  // Translate normalized offsets back to the original display text. Full-width
  // letters, ligatures and combining marks need not occupy the same positions.
  function sourceRange(text, from, to) {
    let offset = 0, start = text.length, end = text.length;
    for (const part of segments(text)) {
      const next = offset + normalize(part.segment).length;
      if (start === text.length && next > from) start = part.index;
      if (next >= to) { end = part.index + part.segment.length; break; }
      offset = next;
    }
    return [start, end];
  }
  function matchRanges(text, query) {
    text = String(text || "");
    const needle = normalize(query).trim(), normalized = normalize(text), ranges = [];
    if (!needle) return ranges;
    for (let offset = 0; offset < normalized.length;) {
      const found = normalized.indexOf(needle, offset);
      if (found < 0) break;
      const range = sourceRange(text, found, found + needle.length), previous = ranges.at(-1);
      if (previous && range[0] <= previous[1]) previous[1] = Math.max(previous[1], range[1]);
      else ranges.push(range);
      offset = found + needle.length;
    }
    return ranges;
  }
  function grams(value) {
    const chars = Array.from(value);
    const result = new Set();
    for (let i = 0; i + 2 < chars.length; i++) result.add(chars.slice(i, i + 3).join(""));
    return result;
  }
  function createIndex(items) {
    const documents = items.map(item => {
      const timestamp = Date.parse(item.published_at);
      return { item, title: normalize(item.title), excerpt: normalize(item.excerpt), body: normalize(item.text), timestamp: Number.isFinite(timestamp) ? timestamp : Date.parse(item.date) || 0 };
    });
    const postings = new Map();
    for (let id = 0; id < documents.length; id++) {
      const doc = documents[id];
      doc.corpus = doc.title + "\n" + doc.excerpt + "\n" + doc.body;
      for (const gram of grams(doc.corpus)) {
        let list = postings.get(gram);
        if (!list) postings.set(gram, list = []);
        list.push(id);
      }
    }
    return { documents, postings };
  }
  function snippet(item, query) {
    const needle = normalize(query).trim();
    if (!needle) return String(item.excerpt || item.text || "").slice(0, 200);
    let body = String(item.text || item.excerpt || "");
    let found = normalize(body).indexOf(needle);
    if (found < 0 && normalize(item.excerpt).includes(needle)) {
      body = String(item.excerpt);
      found = normalize(body).indexOf(needle);
    }
    const offset = Math.max(0, found - 60);
    const [start, end] = sourceRange(body, offset, offset + 200);
    const fragment = body.slice(start, end).trim();
    return (start ? "…" : "") + fragment + (end < body.length ? "…" : "");
  }
  function search(index, { query = "", page = 1, limit = 20, taxonomy = "", taxonomyKind = "", year = 0, month = 0, author = "", pinned = "", sort = "relevance" }) {
    const needle = normalize(query).trim();
    const authorFilter = String(author || "").trim();
    const pinnedOnly = pinned === "pinned" || pinned === "1";
    if (!needle && !authorFilter && !pinnedOnly) return { items: [], total: 0, page: 1, page_size: limit };
    let candidates = null;
    if (needle) {
      for (const gram of grams(needle)) {
        const list = index.postings.get(gram);
        if (!list) return { items: [], total: 0, page: 1, page_size: limit };
        if (!candidates || list.length < candidates.length) candidates = list;
      }
    }
    candidates ||= index.documents.map((_, id) => id);
    const matches = [];
    for (const id of candidates) {
      const doc = index.documents[id];
      const item = doc.item;
      if (taxonomy && !(item.taxonomies || []).some(term => (!taxonomyKind || term.kind === taxonomyKind) && (term.id === taxonomy || term.slug === taxonomy))) continue;
      if (authorFilter && (item.author_key || "") !== authorFilter) continue;
      const itemPinned = Number(item.pinned) || 0;
      if (pinnedOnly && itemPinned <= 0) continue;
      const date = String(item.date || item.published_at || "").replaceAll(".", "-");
      if (year && Number(date.slice(0, 4)) !== Number(year) || month && Number(date.slice(5, 7)) !== Number(month)) continue;
      let rank = 1;
      if (needle) {
        if (!doc.title.includes(needle) && !doc.excerpt.includes(needle) && !doc.body.includes(needle)) continue;
        rank = doc.title === needle ? 100 : doc.title.includes(needle) ? 50 : doc.excerpt.includes(needle) ? 20 : 1;
      }
      matches.push({ item, rank, pinned: itemPinned, priority: Number(item.priority) || 0, timestamp: doc.timestamp });
    }
    const comparePriority = (a, b) =>
      (b.pinned > 0 ? 1 : 0) - (a.pinned > 0 ? 1 : 0) ||
      b.pinned - a.pinned ||
      b.priority - a.priority ||
      b.timestamp - a.timestamp ||
      String(a.item.id).localeCompare(String(b.item.id));
    if (sort === "priority") {
      matches.sort(comparePriority);
    } else if (sort === "newest") {
      matches.sort((a, b) => b.timestamp - a.timestamp || b.rank - a.rank || String(a.item.id).localeCompare(String(b.item.id)));
    } else if (sort === "oldest") {
      matches.sort((a, b) => a.timestamp - b.timestamp || b.rank - a.rank || String(a.item.id).localeCompare(String(b.item.id)));
    } else {
      matches.sort((a, b) => b.rank - a.rank || comparePriority(a, b));
    }
    limit = Math.max(1, Math.min(100, Math.floor(Number(limit) || 20)));
    page = Math.max(1, Math.min(Math.ceil(matches.length / limit) || 1, Math.floor(Number(page) || 1)));
    return { total: matches.length, page, page_size: limit, items: matches.slice((page - 1) * limit, page * limit).map(({ item }) => ({
      id: item.id, kind: item.kind || "post", title: item.title, url: item.url, date: item.date, published_at: item.published_at,
      author_name: item.author_name || "", author_key: item.author_key || "", pinned: Number(item.pinned) || 0, priority: Number(item.priority) || 0,
      excerpt: snippet(item, query), taxonomies: item.taxonomies || [],
    })) };
  }
  globalThis.HoshikiSearchCore = { createIndex, search, matchRanges };
})();
