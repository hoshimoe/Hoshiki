const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { JSDOM } = require("jsdom");
const source = fs.readFileSync(process.env.HOSHIKI_TEST_SITE_JS || path.join(__dirname, "../internal/web/assets/site.js"), "utf8");
const settle = () => new Promise((resolve) => setTimeout(resolve, 35));
const policy = {
  home_page_size: 7, open_external_new_tab: false, allow_external_target_override: true,
  comment_order: "newest", allowed_comment_orders: ["oldest", "newest"], comment_page_size: 1,
  links_sort: "name", links_direction: "asc", allowed_links_sorts: ["name"],
  allow_links_direction_override: true, allow_links_category_filter: true, gravatar_enabled: false,
};
const row = (id, parent, minute) => ({ id, parent_id: parent, author_name: id, body: id,
  status: "published", created_at: new Date(Date.UTC(2026, 10, 18, 0, minute)).toISOString(), legacy_id: id === "root" ? "77" : "" });

async function setup(pagesByOrder, url = "https://blog.example/posts/entry?order=newest", independentPage = /\/links\/?$/.test(new URL(url).pathname)) {
  const w = new JSDOM('<main><section class="comments" data-entry="entry" data-comment-independent-page="' + independentPage + '"><h2>留言</h2><div id="comment-list"></div><form id="comment-form"><textarea name="body"></textarea><input name="parent_id"><p id="reply-status"></p><button type="submit">送出</button><p class="form-status"></p></form></section></main>',
    { url, runScripts: "outside-only" }).window;
  const requests = [];
  const scrolls = [];
  w.HTMLElement.prototype.scrollIntoView = function () { scrolls.push(this.id); };
  w.fetch = async (url) => {
    requests.push(url);
    let data;
    if (url === "/api/v1/me") data = { authenticated: true, member_id: "reader", csrf_token: "csrf", can_comment: true };
    else if (url === "/api/v1/reading-settings") data = policy;
    else if (url === "/api/v1/notifications/preferences") data = { available: false };
    else if (url.includes("/comments?")) {
      const query = new URL(url, "https://blog.example").searchParams;
      const pages = pagesByOrder[query.get("order")] || pagesByOrder.newest;
      if (query.get("snapshot") === "1") {
        data = { items: pages.flat(), total: pages.flat().length };
      } else {
        let page = Math.max(1, Math.min(pages.length, Number(query.get("page")) || 1));
        const anchor = query.get("anchor");
        const candidates = anchor?.startsWith("comment-") ? [anchor, anchor.slice(8)] : anchor ? [anchor] : [];
        let target = -1;
        for (const candidate of candidates) {
          target = pages.findIndex((items) => items.some((item) => item.id === candidate));
          if (target !== -1) break;
        }
        if (target === -1) target = pages.findIndex((items) => items.some((item) => item.legacy_id && candidates.includes(item.legacy_id)));
        if (target !== -1) page = target + 1;
        data = { items: pages[page - 1], total: pages.length, page, page_size: 1, pages: pages.length };
      }
    } else throw new Error("Unexpected request " + url);
    return { ok: true, status: 200, json: async () => data };
  };
  w.eval(source);
  await settle();
  return { w, requests, scrolls };
}

const ids = (w) => [...w.document.querySelectorAll("#comment-list > article")].map((node) => node.dataset.id);
const next = (w) => w.document.querySelector('[data-comment-page="next"]');
const previous = (w) => w.document.querySelector('[data-comment-page="previous"]');

(async () => {
  const thread = [row("a-child", "a", 3), row("b", "root", 2), row("root", "", 0), row("a", "root", 1)];
  const newestRoot = [row("new-root", "", 10)];
  const { w, requests } = await setup({ newest: [newestRoot, thread], oldest: [thread, newestRoot] },
    "https://blog.example/posts/entry?order=newest&comment_page=2");
  assert.deepEqual(ids(w), ["root", "a", "b", "a-child"]);
  assert.equal(w.document.querySelector("#comment-77").dataset.depth, "0");
  assert.equal(w.document.querySelector("#comment-a").dataset.depth, "1");
  assert.equal(w.document.querySelector("#comment-a-child").dataset.depth, "2");
  assert.equal(w.document.querySelector("#comment-a-child .comment-parent").getAttribute("href"), "#comment-a");
  const form = w.document.querySelector("#comment-form");
  const body = form.elements.namedItem("body");
  body.value = "Keep this reply";
  body.dispatchEvent(new w.Event("input", { bubbles: true }));
  w.document.querySelector("#comment-a .reply").click();
  const select = w.document.querySelector(".comment-order select");
  select.value = "oldest";
  select.dispatchEvent(new w.Event("change"));
  await settle();
  assert.deepEqual(ids(w), ["root", "a", "b", "a-child"]);
  assert.equal(new URL(w.location.href).searchParams.get("comment_page"), "1");
  assert.equal(new URL(w.location.href).searchParams.get("order"), "oldest");
  assert.equal(form.isConnected, true);
  assert.equal(w.document.querySelectorAll("#comment-form").length, 1);
  assert.equal(body.value, "Keep this reply");
  assert.equal(form.closest("[data-comment-composer]").previousElementSibling.id, "comment-a");
  assert.equal(form.closest("[data-comment-composer]").dataset.depth, "2");
  next(w).click();
  await settle();
  assert.deepEqual(ids(w), ["new-root"], "second page contains only its complete thread");
  assert.equal(body.value, "Keep this reply");
  assert.equal(form.elements.namedItem("parent_id").value, "a", "cross-page reply target stays in the draft");
  previous(w).click();
  await settle();
  assert.deepEqual(ids(w), ["root", "a", "b", "a-child"]);
  assert.equal(form.closest("[data-comment-composer]").previousElementSibling.id, "comment-a");
  assert.equal(w.document.querySelectorAll("#comment-77").length, 1);
  [...w.document.querySelectorAll("button")].find((button) => button.textContent === "取消回覆").click();
  assert.equal(form.closest("[data-comment-composer]").dataset.depth, undefined);
  assert.ok(requests.filter((url) => url.includes("/comments?")).every((url) => !url.includes("snapshot=")));
  w.close();

  const largeThread = [row("root", "", 0), ...Array.from({ length: 104 }, (_, index) => row("child-" + index, "root", index + 1))];
  const dataset = { newest: [newestRoot, largeThread], oldest: [largeThread, newestRoot] };
  const long = await setup(dataset);
  assert.deepEqual(ids(long.w), ["new-root"]);
  next(long.w).click();
  await settle();
  assert.equal(ids(long.w).length, 105, "a thread with more than the page size is never split");
  assert.equal(ids(long.w)[0], "root");
  assert.equal(next(long.w).disabled, true);
  assert.equal([...long.w.document.querySelectorAll("button")].some((button) => button.textContent === "載入更多留言"), false);
  const longForm = long.w.document.querySelector("#comment-form");
  const longBody = longForm.elements.namedItem("body");
  const longOrder = long.w.document.querySelector(".comment-order select");
  const historyLength = long.w.history.length;
  long.w.document.querySelector("#comment-child-0 .reply").click();
  longBody.value = "Draft across sort and history";
  longBody.dispatchEvent(new long.w.Event("input", { bubbles: true }));
  longOrder.value = "oldest";
  longOrder.dispatchEvent(new long.w.Event("change"));
  await settle();
  const sortedURL = new URL(long.w.location.href);
  assert.equal(sortedURL.searchParams.get("order"), "oldest");
  assert.equal(sortedURL.searchParams.get("comment_page"), "1");
  assert.equal(long.w.history.length, historyLength, "sorting replaces the current history entry");
  long.w.history.back();
  await settle(); await settle();
  assert.deepEqual(ids(long.w), ["new-root"], "browser back restores the actual comment page");
  const restoredURL = new URL(long.w.location.href);
  assert.equal(restoredURL.searchParams.get("order"), "newest");
  assert.equal(restoredURL.searchParams.get("comment_page"), "1");
  assert.equal(longBody.value, "Draft across sort and history");
  assert.equal(longForm.elements.namedItem("parent_id").value, "child-0");
  assert.equal(longOrder.value, "newest", "the order picker reflects the restored page and URL");
  long.w.close();

  const anchored = await setup(dataset, "https://blog.example/posts/entry?order=newest#comment-child-103");
  assert.ok(anchored.w.document.getElementById("comment-child-103"));
  assert.equal(ids(anchored.w).length, 105);
  assert.equal(new URL(anchored.w.location.href).searchParams.get("comment_page"), "2");
  assert.equal(anchored.requests.filter((url) => url.includes("/comments?")).length, 1, "permalink resolves its page in one bounded request");
  anchored.w.close();

  const single = await setup({ newest: [thread], oldest: [thread] });
  const singleOrder = single.w.document.querySelector(".comment-order select");
  singleOrder.value = "oldest";
  singleOrder.dispatchEvent(new single.w.Event("change"));
  await settle();
  assert.equal(new URL(single.w.location.href).searchParams.get("order"), "oldest", "local sorting updates the permalink order");
  single.w.location.hash = "comment-77";
  await settle(); await settle();
  assert.equal(singleOrder.value, "oldest", "following a permalink preserves the chosen order");
  assert.equal(single.requests.filter((url) => url.includes("/comments?")).length, 1, "a complete single page reorders and follows anchors locally");
  single.w.close();

  const queryAnchor = await setup(dataset, "https://blog.example/posts/entry?comment_page=1&anchor=child-103&keep=marker");
  assert.equal(ids(queryAnchor.w).length, 105, "a query anchor selects its complete thread instead of the requested page");
  assert.equal(new URL(queryAnchor.w.location.href).searchParams.get("comment_page"), "2");
  assert.equal(queryAnchor.w.location.hash, "#comment-child-103");
  assert.equal(new URL(queryAnchor.w.location.href).searchParams.has("anchor"), false, "consumed server anchor cannot override later page navigation");
  previous(queryAnchor.w).click();
  await settle();
  assert.equal(new URL(queryAnchor.w.location.href).searchParams.get("keep"), "marker");
  assert.deepEqual(ids(queryAnchor.w), ["new-root"]);
  queryAnchor.w.close();

  const queryLegacy = await setup(dataset, "https://blog.example/posts/entry?page=1&anchor=comment-77");
  assert.ok(queryLegacy.w.document.getElementById("comment-77"));
  assert.equal(queryLegacy.w.location.hash, "#comment-77");
  assert.equal(new URL(queryLegacy.w.location.href).searchParams.get("comment_page"), "2");
  assert.equal(queryLegacy.requests.filter((url) => url.includes("/comments?")).length, 1);
  queryLegacy.w.close();

  const queryLegacyID = await setup(dataset, "https://blog.example/posts/entry?comment_page=1&anchor=root");
  assert.equal(queryLegacyID.w.location.hash, "#comment-77", "an internal ID for an imported comment resolves to its visible legacy anchor");
  assert.equal(new URL(queryLegacyID.w.location.href).searchParams.get("comment_page"), "2");
  queryLegacyID.w.close();

  const fragmentPriority = await setup(dataset, "https://blog.example/posts/entry?anchor=new-root#comment-child-103");
  assert.ok(fragmentPriority.w.document.getElementById("comment-child-103"), "explicit fragment wins over a different query anchor");
  assert.equal(new URL(fragmentPriority.w.location.href).searchParams.get("comment_page"), "2");
  fragmentPriority.w.close();

  const prefixedLegacy = { ...row("imported-root", "", 0), legacy_id: "comment-old%20import" };
  const importedReply = row("imported-reply", "imported-root", 1);
  const rawQueryAnchor = await setup({ newest: [newestRoot, [prefixedLegacy, importedReply]] },
    "https://blog.example/posts/entry?comment_page=1&anchor=comment-old%2520import");
  const rawRequest = rawQueryAnchor.requests.find((url) => url.includes("/comments?"));
  assert.equal(new URL(rawRequest, rawQueryAnchor.w.location.origin).searchParams.get("anchor"), "comment-old%20import");
  const rawComment = rawQueryAnchor.w.document.getElementById("comment-comment-old%20import");
  assert.ok(rawComment);
  assert.equal(rawQueryAnchor.w.location.hash, "#comment-comment-old%2520import");
  assert.equal(rawQueryAnchor.scrolls.at(-1), rawComment.id);
  assert.equal(rawComment.querySelector(".comment-permalink").getAttribute("href"), rawQueryAnchor.w.location.hash);
  assert.equal(rawQueryAnchor.w.document.querySelector("#comment-imported-reply .comment-parent").getAttribute("href"), rawQueryAnchor.w.location.hash);
  assert.equal(new URL(rawQueryAnchor.w.location.href).searchParams.get("comment_page"), "2");
  rawQueryAnchor.w.close();

  const encodedHeading = await setup(dataset, "https://blog.example/posts/entry#heading%2520value");
  assert.equal(encodedHeading.w.location.hash, "#heading%2520value", "loading comments must preserve a heading's encoded fragment");
  encodedHeading.w.close();

  const overflow = await setup(dataset, "https://blog.example/posts/entry?comment_page=999999999999999999999999999999999999999");
  assert.equal(new URL(overflow.w.location.href).searchParams.get("comment_page"), "2", "server clamps an overflowing positive page to the last page");
  assert.equal(ids(overflow.w).length, 105);
  overflow.w.close();

  const links = await setup(dataset, "https://blog.example/links?page=4&sort=name&comment_page=2");
  assert.equal(ids(links.w).length, 105);
  previous(links.w).click();
  await settle();
  const linkURL = new URL(links.w.location.href);
  assert.equal(linkURL.searchParams.get("page"), "4");
  assert.equal(linkURL.searchParams.get("sort"), "name");
  assert.equal(linkURL.searchParams.get("comment_page"), "1");
  links.w.location.hash = "comment-77";
  await settle(); await settle();
  assert.equal(new URL(links.w.location.href).searchParams.get("comment_page"), "2");
  assert.ok(links.w.document.getElementById("comment-77"));
  assert.equal(links.scrolls.at(-1), "comment-77", "an anchor on a different page scrolls to its rendered comment");
  links.w.close();
  for (const alias of ["/index.php/links", "/archives/89/"]) {
    const legacy = await setup(dataset, "https://blog.example" + alias + "?page=4&sort=name", true);
    assert.deepEqual(ids(legacy.w), ["new-root"], "friend-page aliases do not reuse the friends page number");
    assert.equal(new URL(legacy.w.location.href).searchParams.get("page"), "4");
    next(legacy.w).click();
    await settle();
    assert.equal(new URL(legacy.w.location.href).searchParams.get("page"), "4");
    assert.equal(new URL(legacy.w.location.href).searchParams.get("comment_page"), "2");
    legacy.w.close();
  }
  const profiledComment = {
    ...row("profile-root", "", 0),
    author_name: "Mika",
    author_key: "mikapublickey1234",
    display_time: "3 天前",
    display_datetime: "2026-11-18",
    body_parts: [
      { text: "See " },
      { link: { url: "https://example.org/docs", text: "https://example.org/docs", external: true, host: "example.org", hint: "外部連結 · example.org（請留意連結安全）" } },
      { text: " and " },
      { link: { url: "https://blog.example/about", text: "https://blog.example/about", external: false, host: "blog.example" } },
      { text: " and bad " },
      { link: { url: "javascript:alert(1)", text: "javascript:alert(1)", external: true } },
    ],
  };
  const profiled = await setup({ newest: [[profiledComment]] }, "https://blog.example/posts/entry");
  const card = profiled.w.document.getElementById("comment-profile-root");
  assert.equal(card.querySelector(".comment-avatar-link").getAttribute("href"), "/people/mikapublickey1234");
  assert.equal(card.querySelector(".comment-author-link").getAttribute("href"), "/people/mikapublickey1234");
  assert.equal(card.querySelector(".comment-permalink").getAttribute("href"), "#comment-profile-root");
  assert.equal(card.querySelector("time").getAttribute("datetime"), "2026-11-18");
  assert.equal(card.querySelector("time").textContent, "3 天前");
  const linksInCard = [...card.querySelectorAll(".comment-body a.comment-link")];
  assert.equal(linksInCard.length, 2, "only safe http(s) links are rendered as anchors");
  assert.equal(linksInCard[0].getAttribute("href"), "https://example.org/docs");
  assert.equal(linksInCard[0].classList.contains("comment-link--external"), true);
  assert.equal(linksInCard[0].dataset.externalHint, "外部連結 · example.org（請留意連結安全）");
  assert.match(linksInCard[0].getAttribute("rel"), /noopener/);
  assert.match(linksInCard[0].getAttribute("rel"), /ugc/);
  assert.equal(linksInCard[1].getAttribute("href"), "https://blog.example/about");
  assert.equal(linksInCard[1].classList.contains("comment-link--external"), false);
  assert.equal(linksInCard[1].dataset.externalHint, undefined);
  assert.equal(card.querySelector(".comment-body").textContent.includes("javascript:alert(1)"), true);
  profiled.w.close();
  console.log("PASS complete-thread pages, bounded requests, reply draft/history/anchor, profile links, relative dates, auto-links and independent links pagination");
})().catch((error) => { console.error(error); process.exitCode = 1; });
