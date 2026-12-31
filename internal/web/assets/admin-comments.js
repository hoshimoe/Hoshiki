// Hoshiki admin: comment moderation (留言列表) and comment settings (留言設定).
// The markup comes from the admin-view-comments and admin-view-comment-settings
// templates; this file registers both views with the runtime in admin.js.
(() => {
  "use strict";

  const Admin = window.HoshikiAdmin;
  if (!Admin) return;
  const { el, button, setStatus, toast, can, formatRelative, formatDateTime, renderPager, emptyState } = Admin;

  const STATUS_LABEL = { pending: "待審核", published: "公開", hidden: "隱藏", spam: "垃圾留言", deleted: "已刪除" };
  // label is the button text, word completes 「確定將 N 則留言設為…」.
  const CHANGES = [
    { state: "published", label: "公開", word: "公開" },
    { state: "hidden", label: "隱藏", word: "隱藏" },
    { state: "spam", label: "標為垃圾", word: "垃圾留言" },
    { state: "deleted", label: "刪除", word: "刪除", danger: true },
  ];
  const WORDS = Object.fromEntries(CHANGES.map((change) => [change.state, change.word]));
  const LONG_CHARS = 400;
  const LONG_LINES = 8;

  function errorText(error) {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    return (error && error.message) || "目前無法完成操作，請稍後重試。";
  }

  function isRecord(value) {
    return !!value && typeof value === "object" && !Array.isArray(value);
  }

  // Only same-site paths are linked; the server sends "/path" values.
  function publicPath(value) {
    return typeof value === "string" && /^\/(?!\/)/.test(value) && !value.includes("\\") ? value : "";
  }

  function imageURL(value) {
    if (typeof value !== "string" || !value.trim()) return "";
    try {
      const url = new URL(value, location.href);
      return url.protocol === "https:" || url.protocol === "http:" ? url.href : "";
    } catch {
      return "";
    }
  }

  function glyphOf(name) {
    const [glyph] = Array.from(String(name || "").trim());
    return glyph ? glyph.toUpperCase() : "?";
  }

  // 「已禁言」, or 「禁言至 …」 when the restriction ends by itself; the reason
  // the moderator gave is the tooltip.
  function restrictionBadge(standing) {
    const until = typeof standing.until === "string" ? formatDateTime(standing.until) : "";
    const badge = el("span", { class: "hk-badge hk-badge--danger", dataset: { restriction: "active" } }, until && until !== "—" ? "禁言至 " + until : "已禁言");
    if (typeof standing.reason === "string" && standing.reason) badge.title = standing.reason;
    return badge;
  }

  // Long comments show a shortened preview until expanded.
  function preview(body) {
    const lines = body.split("\n");
    let short = lines.length > LONG_LINES ? lines.slice(0, LONG_LINES).join("\n") : body;
    const glyphs = Array.from(short);
    if (glyphs.length > LONG_CHARS) short = glyphs.slice(0, LONG_CHARS).join("");
    return short === body ? body : short.trimEnd() + "…";
  }

  // ----- Security policy (shared by the list's summary strip and the settings card)

  const securityPolicy = {
    current: null,
    loading: null,
    version: 0,
    listeners: new Set(),
    async load(force = false) {
      if (this.current && !force) return this.current;
      if (this.loading) return this.loading;
      const version = this.version;
      this.loading = (async () => {
        try {
          const value = await api("/api/v1/admin/security-policy");
          if (!isRecord(value)) throw new Error("留言安全設定暫時無法讀取。");
          // A save that finished while this read was in flight is newer.
          if (version !== this.version && this.current) return this.current;
          this.set(value);
          return value;
        } finally {
          this.loading = null;
        }
      })();
      return this.loading;
    },
    async save(patch) {
      const value = await mutate("/api/v1/admin/security-policy", { method: "PUT", body: patch });
      this.version++;
      this.set(value);
      return value;
    },
    set(value) {
      this.current = value;
      for (const listener of this.listeners) {
        try { listener(value); } catch {}
      }
    },
    subscribe(listener) {
      this.listeners.add(listener);
      return () => this.listeners.delete(listener);
    },
  };

  function renderPolicyStrip(node, policy) {
    if (!node || !isRecord(policy)) return;
    const closed = policy.global_comments_enabled === false;
    const items = [
      ["留言區", closed ? "隱藏" : "顯示", closed],
      ["新增留言", policy.comments_paused ? "暫停" : "開放", !!policy.comments_paused],
      ["新留言", policy.moderation_required ? "先審核" : "直接公開", false],
      ["留言連結", policy.allow_comment_links ? "允許" : "不允許", false],
    ];
    const parts = [];
    items.forEach(([label, value, warn], index) => {
      // The dot is only a visual divider; narrow screens drop it and keep the gap.
      if (index) parts.push(el("span", { class: "hk-policy-strip__sep", "aria-hidden": "true" }, " · "));
      parts.push(el("span", { class: "hk-policy-strip__item" }, label + "：", el("strong", { dataset: warn ? { tone: "warn" } : undefined }, value)));
    });
    parts.push(" ", el("a", { class: "hk-policy-strip__link", href: "#/comments/settings" }, "調整留言設定"));
    node.replaceChildren(...parts);
    node.hidden = false;
  }

  // ----- Restriction dialog ---------------------------------------------------

  // Resolves true when the account was restricted.
  function restrictAccount(member, report) {
    return new Promise((resolve) => {
      const titleId = "restriction-" + crypto.randomUUID();
      const reason = el("textarea", { class: "hk-textarea", name: "reason", rows: "3", maxlength: "2000" });
      const duration = el("select", { class: "hk-select", name: "duration" },
        el("option", { value: "24" }, "24 小時"),
        el("option", { value: "168" }, "7 天"),
        el("option", { value: "permanent" }, "直到解除禁言"));
      const hide = el("input", { type: "checkbox", name: "hide_comments" });
      const status = el("p", { class: "hk-form-status", role: "status" });
      const submit = el("button", { type: "submit", class: "hk-btn hk-btn--danger" }, "禁言帳號");
      const cancel = button("取消", () => dialog.close());
      const close = button(el("span", { "aria-hidden": "true" }, "×"), () => dialog.close(), { variant: "ghost", size: "icon", ariaLabel: "關閉" });
      const form = el("form", { class: "hk-dialog__form" },
        el("header", { class: "hk-dialog__head" }, el("h2", { id: titleId }, "禁言 " + (member.author_name || "此帳號")), close),
        el("div", { class: "hk-dialog__body hk-stack" },
          el("label", { class: "hk-field" }, el("span", { class: "hk-field__label" }, "原因"), reason),
          el("label", { class: "hk-field" }, el("span", { class: "hk-field__label" }, "期間"), duration),
          el("label", { class: "hk-check" }, hide, el("span", {}, "同時隱藏此帳號的全部留言")),
          status),
        el("footer", { class: "hk-dialog__foot" }, cancel, submit));
      const dialog = el("dialog", { class: "hk-dialog hk-dialog--form", "aria-labelledby": titleId }, form);
      document.body.append(dialog);
      let completed = false;
      let pending = null;
      let saving = false;
      dialog.addEventListener("close", () => {
        dialog.remove();
        resolve(completed);
      }, { once: true });
      dialog.addEventListener("cancel", (event) => {
        if (saving) event.preventDefault();
      });
      form.addEventListener("submit", async (event) => {
        event.preventDefault();
        if (saving) return;
        // A retry after a network or server error resends exactly this request.
        pending ||= {
          reason: reason.value,
          hide_comments: hide.checked,
          ...(duration.value === "permanent" ? {} : { until: new Date(Date.now() + Number(duration.value) * 3600000).toISOString() }),
        };
        saving = true;
        reason.disabled = duration.disabled = hide.disabled = submit.disabled = cancel.disabled = close.disabled = true;
        setStatus(status, "正在套用禁言設定…", "saving");
        try {
          const result = await mutate("/api/v1/admin/members/" + encodeURIComponent(member.member_id) + "/restriction", { method: "PUT", body: pending });
          completed = true;
          report(pending.hide_comments ? "已禁言此帳號，並隱藏 " + (result?.hidden_comments ?? "相關") + " 則留言。" : "已禁言此帳號。", "success");
          dialog.close();
        } catch (error) {
          if (error.status >= 400 && error.status < 500 && error.status !== 429) pending = null;
          setStatus(status, errorText(error), "error");
        } finally {
          saving = false;
          submit.disabled = cancel.disabled = close.disabled = false;
          reason.disabled = duration.disabled = hide.disabled = pending !== null;
        }
      });
      dialog.showModal();
      reason.focus();
    });
  }

  // ----- Moderation list ------------------------------------------------------

  let moderationGeneration = 0;

  function createList(root) {
    const list = root.querySelector("#moderation");
    const form = root.querySelector("#admin-comment-filters");
    if (!list || !form) return null;
    const tabs = root.querySelector("[data-comment-status-tabs]");
    const chips = [...root.querySelectorAll("[data-comment-status-tabs] [data-status]")];
    const moreToggle = form.querySelector("[data-filters-toggle]");
    const submitButton = form.querySelector('[type="submit"]');
    const reloadButton = root.querySelector("#load-moderation");
    const bulk = root.querySelector("[data-comment-bulk]");
    const selectAll = root.querySelector("[data-comment-select-all]");
    const countNode = root.querySelector("[data-comment-selected-count]");
    const bulkButtons = [...root.querySelectorAll("[data-bulk-state]")];
    const empty = root.querySelector("[data-comment-empty]");
    const pager = root.querySelector("[data-comment-pager]");
    const status = root.querySelector("#admin-comments-status");
    const strip = root.querySelector("[data-comment-policy-strip]");
    const field = (name) => form.elements.namedItem(name);

    const selected = new Set();
    const entryInfo = new Map();
    // member_id -> { restricted, until?, reason? } for the authors on screen. It is
    // replaced with every page: a restriction changes while the list stays open.
    let memberInfo = new Map();
    let applied = readFilters();
    let items = [];
    let currentPage = 1;
    let loaded = false;
    let loading = false;
    let mutating = false;
    let routeKey = "";
    let chipRow = null;

    function readFilters() {
      return {
        q: (field("q")?.value || "").trim(),
        entry: (field("entry")?.value || "").trim(),
        status: field("status")?.value || "",
        limit: field("limit")?.value || "20",
      };
    }

    function setStatusFilter(value) {
      if (field("status")) field("status").value = value;
      for (const chip of chips) chip.setAttribute("aria-pressed", String((chip.dataset.status || "") === value));
      Admin.revealPressed?.(tabs);
    }

    // On narrow screens the entry ID and page size hide behind 「更多篩選」; wide
    // screens always show them (the toggle is hidden there).
    function setMoreFilters(open) {
      form.dataset.collapsed = String(!open);
      moreToggle?.setAttribute("aria-expanded", String(open));
    }

    function report(message, tone = "success") {
      setStatus(status, message, tone === "error" ? "error" : "saved");
      toast(message, tone);
    }

    function syncControls() {
      const idle = !loading && !mutating;
      const selectable = list.querySelectorAll(".hk-comment__select:not([disabled])").length;
      const count = selected.size;
      if (countNode) countNode.textContent = count ? "已選取 " + count + " 則" : "未選取留言";
      for (const node of bulkButtons) node.disabled = !idle || count === 0;
      if (selectAll) {
        selectAll.disabled = !idle || selectable === 0;
        selectAll.checked = selectable > 0 && count === selectable;
        selectAll.indeterminate = count > 0 && count < selectable;
      }
      if (reloadButton) reloadButton.disabled = !idle;
      for (const node of list.querySelectorAll(".hk-comment__actions button")) node.disabled = !idle;
      list.setAttribute("aria-busy", String(!idle));
    }

    function select(id, on) {
      if (on) selected.add(id);
      else selected.delete(id);
      syncControls();
    }

    function entryLine(item) {
      const info = entryInfo.get(item.entry_id);
      const line = el("p", { class: "hk-comment__entry" });
      if (info && info.title) {
        const href = publicPath(info.url);
        line.append(info.kind === "page" ? "頁面：" : "文章：",
          href ? el("a", { href: href + "#comment-" + item.id, target: "_blank", rel: "noopener noreferrer" }, info.title) : info.title);
      } else {
        line.append("文章 ID：", el("span", { class: "hk-mono" }, item.entry_id || "—"));
      }
      if (item.entry_id && applied.entry !== item.entry_id) {
        line.append(" ", button("只看這篇", () => filterByEntry(item.entry_id), { variant: "ghost", size: "sm" }));
      }
      return line;
    }

    function renderBodyParts(container, parts) {
      if (!Array.isArray(parts) || !parts.length) return false;
      for (const part of parts) {
        if (part.emote && part.emote.url && publicPath(part.emote.url)) {
          container.append(el("img", { src: part.emote.url, alt: part.emote.label || "", class: "hk-comment__emote", loading: "lazy" }));
        } else if (part.link && part.link.href && /^https?:\/\//i.test(part.link.href)) {
          container.append(el("a", { href: part.link.href, target: "_blank", rel: "noopener noreferrer nofollow" }, part.link.text || part.link.href));
        } else if (part.text) {
          container.append(document.createTextNode(part.text));
        }
      }
      return true;
    }

    function bodyBlock(item) {
      const full = typeof item.body === "string" ? item.body : "";
      if (item.status === "deleted" || (!full && (!Array.isArray(item.body_parts) || !item.body_parts.length))) {
        return [el("div", { class: "hk-comment__body hk-muted" }, item.status === "deleted" ? "（內容已刪除）" : "（沒有內容）")];
      }
      const body = el("div", { class: "hk-comment__body" });
      if (Array.isArray(item.body_parts) && item.body_parts.some((p) => p.emote || p.link)) {
        renderBodyParts(body, item.body_parts);
        return [body];
      }
      const short = preview(full);
      if (short === full) {
        body.textContent = full;
        return [body];
      }
      let expanded = false;
      body.textContent = short;
      const toggleLabel = el("span", {}, "展開");
      const toggle = button("", () => {
        expanded = !expanded;
        body.textContent = expanded ? full : short;
        toggleLabel.textContent = expanded ? "收合" : "展開";
        toggle.setAttribute("aria-expanded", String(expanded));
      }, { variant: "ghost", size: "sm" });
      toggle.replaceChildren(toggleLabel, Admin.icon("chevron-down", { size: "xs", className: "hk-toggle-caret" }));
      toggle.classList.add("hk-comment__toggle");
      toggle.setAttribute("aria-expanded", "false");
      return [body, toggle];
    }

    function renderItem(item, author) {
      const deleted = item.status === "deleted";
      const checkbox = el("input", { type: "checkbox", class: "hk-comment__select", "aria-label": "選取〈" + author + "〉的留言", disabled: deleted });
      checkbox.addEventListener("change", () => select(item.id, checkbox.checked));

      const glyph = glyphOf(item.author_name);
      const avatar = el("span", { class: "hk-comment__avatar", "aria-hidden": "true" });
      const picture = imageURL(item.avatar_url);
      if (picture) {
        const image = el("img", { src: picture, alt: "", loading: "lazy", decoding: "async", referrerpolicy: "no-referrer" });
        image.addEventListener("error", () => avatar.replaceChildren(glyph));
        avatar.append(image);
      } else {
        avatar.textContent = glyph;
      }

      // Without standing data (an older server, or an author the server did not
      // list) both restriction buttons are offered.
      const standing = item.member_id ? memberInfo.get(item.member_id) : undefined;
      const head = el("div", { class: "hk-comment__head" },
        el("strong", { class: "hk-comment__author" }, author),
        el("span", { class: "hk-badge", dataset: { status: item.status } }, STATUS_LABEL[item.status] || item.status || "—"),
        standing?.restricted ? restrictionBadge(standing) : null,
        el("time", { class: "hk-comment__meta", datetime: item.created_at || undefined, title: formatDateTime(item.created_at) }, formatRelative(item.created_at)));

      const actions = el("div", { class: "hk-comment__actions" });
      const addAction = (name, label, onClick, options) => {
        const node = button(label, onClick, options);
        node.dataset.commentAction = name;
        actions.append(node);
      };
      // A deleted comment has lost its text for good, so it cannot be restored.
      if (!deleted) {
        for (const change of CHANGES) {
          if (change.state === item.status) continue;
          addAction(change.state, change.label, (event) => changeState([item.id], change.state, event.currentTarget), { size: "sm", variant: change.danger ? "danger" : "", ariaLabel: change.label + "留言（" + author + "）" });
        }
      }
      const replyHolder = el("div", { class: "hk-comment__reply-box", hidden: true });
      if (!deleted && item.entry_id && can("comments.reply")) {
        addAction("reply", "回覆", () => {
          if (!replyHolder.hidden) {
            replyHolder.hidden = true;
            return;
          }
          if (!replyHolder.childNodes.length) {
            const textarea = el("textarea", { class: "hk-textarea", rows: 3, placeholder: "輸入回覆內容…" });
            const replyStatus = el("p", { class: "hk-form-status", role: "status" });
            const sendBtn = button("送出回覆", async () => {
              const text = textarea.value.trim();
              if (!text) {
                setStatus(replyStatus, "請輸入回覆內容。", "error");
                textarea.focus();
                return;
              }
              sendBtn.disabled = true;
              setStatus(replyStatus, "送出中…", "loading");
              try {
                await mutate("/api/v1/entries/" + encodeURIComponent(item.entry_id) + "/comments", {
                  method: "POST",
                  body: { parent_id: item.id, body: text },
                });
                textarea.value = "";
                replyHolder.hidden = true;
                toast("已送出回覆。", "success");
                load(page);
              } catch (error) {
                setStatus(replyStatus, errorText(error), "error");
              } finally {
                sendBtn.disabled = false;
              }
            }, { size: "sm", variant: "primary" });
            const cancelBtn = button("取消", () => { replyHolder.hidden = true; }, { size: "sm", variant: "ghost" });
            replyHolder.append(textarea, el("div", { class: "hk-row" }, sendBtn, cancelBtn, replyStatus));
          }
          replyHolder.hidden = false;
          replyHolder.querySelector("textarea")?.focus();
        }, { size: "sm", variant: "ghost", ariaLabel: "回覆留言（" + author + "）" });
      }
      if (item.member_id && can("members.restrict")) {
        if (!standing?.restricted) {
          addAction("restrict", "禁言帳號", (event) => restrict(item, event.currentTarget), { size: "sm", variant: "ghost", ariaLabel: "禁言帳號（" + author + "）" });
        }
        if (!standing || standing.restricted) {
          addAction("unrestrict", "解除禁言", (event) => unrestrict(item, event.currentTarget), { size: "sm", variant: "ghost", ariaLabel: "解除禁言（" + author + "）" });
        }
      }

      return el("li", { class: "hk-comment", dataset: { commentId: item.id, status: item.status } },
        checkbox,
        avatar,
        el("div", { class: "hk-comment__main" }, head, entryLine(item), ...bodyBlock(item), actions.children.length ? actions : null, replyHolder));
    }

    function renderList() {
      list.replaceChildren(...items.map((item) => renderItem(item, item.author_name || (item.status === "deleted" ? "已刪除的留言" : "匿名"))));
      const has = items.length > 0;
      list.hidden = !has;
      if (bulk) bulk.hidden = !has;
      if (empty) {
        if (has) empty.hidden = true;
        else showEmpty();
      }
      syncControls();
    }

    function showEmpty() {
      const filtered = !!(applied.q || applied.entry || applied.status);
      if (!empty.querySelector(".hk-empty__actions")) empty.append(el("div", { class: "hk-empty__actions" }));
      emptyState(empty, filtered ? "沒有符合條件的留言。" : "目前還沒有任何留言。", filtered ? [button("清除篩選", resetFilters, { size: "sm" })] : []);
    }

    // Drops the entry filter. Focus moves to a control that stays (the chip is
    // about to disappear) before the list is read again.
    function clearEntryFilter() {
      if (field("entry")) field("entry").value = "";
      applied = readFilters();
      submitButton?.focus();
      load(1);
    }

    // A removable chip under the filters names the entry the list is limited to
    // (「只看：〈標題〉 ×」), by its title; an entry the server could not name is
    // shown by its ID. The 文章 ID field keeps working for typing one by hand.
    function renderEntryChip() {
      if (!applied.entry) {
        chipRow?.remove();
        chipRow = null;
        return;
      }
      const info = entryInfo.get(applied.entry);
      const name = info && info.title ? "〈" + info.title + "〉" : "文章 ID " + applied.entry;
      if (!chipRow) {
        chipRow = el("div", { class: "hk-chips hk-filter-chips", dataset: { commentFilterChips: "" } });
        form.after(chipRow);
      }
      const remove = el("button", { type: "button", class: "hk-chip__remove", "aria-label": "移除篩選：只看" + name, dataset: { commentEntryClear: "" } }, el("span", { "aria-hidden": "true" }, "×"));
      remove.addEventListener("click", clearEntryFilter);
      chipRow.replaceChildren(el("span", { class: "hk-chip hk-chip--filter", dataset: { commentEntryChip: "" } },
        el("span", { class: "hk-chip__label", title: "只看：" + name }, "只看：" + name),
        remove));
    }

    function fail(error, quiet) {
      setStatus(status, errorText(error), "error");
      if (quiet) return;
      // The filters changed but their list could not be read: hide the old one.
      items = [];
      selected.clear();
      list.replaceChildren();
      list.hidden = true;
      if (bulk) bulk.hidden = true;
      if (empty) empty.hidden = true;
      if (pager) pager.hidden = true;
      renderEntryChip();
    }

    async function load(requested = currentPage, { quiet = false } = {}) {
      const generation = ++moderationGeneration;
      loading = true;
      syncControls();
      if (!quiet) setStatus(status, "正在載入留言…", "loading");
      try {
        const params = new URLSearchParams({ page: String(requested), limit: applied.limit });
        if (applied.q) params.set("q", applied.q);
        if (applied.status) params.set("status", applied.status);
        if (applied.entry) params.set("entry", applied.entry);
        const data = await api("/api/v1/admin/comments?" + params);
        if (generation !== moderationGeneration) return false;
        const rows = Array.isArray(data?.items) ? data.items : [];
        const total = Number(data?.total) || 0;
        const pageSize = Number(data?.page_size) || Number(applied.limit) || 20;
        const pages = Math.max(1, Math.ceil(total / pageSize));
        if (!rows.length && total > 0 && requested > pages) {
          // Moderation can empty the last page; step back to the last page that
          // exists. Asking only for a page beyond the end keeps a contradicting
          // answer (an empty page inside the total) from being requested forever.
          return load(pages, { quiet });
        }
        currentPage = Number(data?.page) || requested;
        items = rows;
        if (isRecord(data?.entries)) {
          for (const [id, info] of Object.entries(data.entries)) {
            if (isRecord(info)) entryInfo.set(id, info);
          }
        }
        memberInfo = new Map(isRecord(data?.members)
          ? Object.entries(data.members).filter(([, info]) => isRecord(info) && typeof info.restricted === "boolean")
          : []);
        selected.clear();
        list.dataset.page = String(currentPage);
        renderList();
        renderEntryChip();
        renderPager(pager, { page: currentPage, pageSize, total, unit: "則", onPage: (next) => load(next) });
        loaded = true;
        setStatus(status, "");
        return true;
      } catch (error) {
        if (generation === moderationGeneration) fail(error, quiet);
        return false;
      } finally {
        if (generation === moderationGeneration) {
          loading = false;
          syncControls();
        }
      }
    }

    // Moves focus to the row that took the place of a moderated one.
    function focusAround(index) {
      const row = list.children[Math.min(Math.max(index, 0), list.children.length - 1)];
      const target = row?.querySelector(".hk-comment__actions button, .hk-comment__select:not([disabled])") || (selectAll && !selectAll.disabled ? selectAll : reloadButton);
      target?.focus();
    }

    async function changeState(ids, state, trigger) {
      if (mutating || !ids.length) return;
      // Only a deletion (the text is gone for good) or a change to several comments
      // at once asks first. Publishing, hiding or flagging one comment is easy to
      // undo, and the toast reports what happened.
      if (
        (state === "deleted" || ids.length > 1) &&
        !(await Admin.confirm({
          title: state === "deleted" ? "永久刪除留言" : "批次更新留言",
          message: state === "deleted"
            ? "確定永久刪除 " + ids.length + " 則留言？刪除後無法復原，回覆會改掛到上一層。"
            : "確定將 " + ids.length + " 則留言設為" + WORDS[state] + "？",
          confirmLabel: state === "deleted" ? "永久刪除" : "確定套用",
          tone: state === "deleted" ? "danger" : "warning",
        }))
      ) return;
      const row = trigger?.closest?.(".hk-comment");
      const index = row ? [...list.children].indexOf(row) : -1;
      mutating = true;
      syncControls();
      try {
        const result = await mutate("/api/v1/admin/comments", { method: "POST", body: { ids, state }, key: crypto.randomUUID() });
        const failed = (Array.isArray(result?.results) ? result.results : []).filter((item) => !item.ok).length;
        // The controls stay disabled until the refreshed page is on screen.
        await load(currentPage, { quiet: true });
        mutating = false;
        syncControls();
        const doneMessage = state === "deleted"
          ? "已永久刪除 " + (ids.length - failed) + " 則留言。"
          : "留言已更新。";
        report(failed ? failed + " 則留言處理失敗，請重新核對。" : doneMessage, failed ? "error" : "success");
        focusAround(index);
      } catch (error) {
        report(errorText(error), "error");
      } finally {
        mutating = false;
        syncControls();
      }
    }

    async function restrict(item, trigger) {
      if (mutating) return;
      const index = [...list.children].indexOf(trigger.closest(".hk-comment"));
      let message = "";
      const done = await restrictAccount(item, (text, tone) => {
        message = text;
        report(text, tone);
      });
      if (done) {
        await load(currentPage, { quiet: true });
        // Reading the page again cleared the status line; the toast and this line
        // both keep what happened.
        if (message) setStatus(status, message, "saved");
      }
      focusRestriction(item.id, index, "restrict");
    }

    async function unrestrict(item, trigger) {
      if (
        mutating ||
        !(await Admin.confirm({
          title: "解除禁言",
          message: "確定解除此帳號的禁言？",
          confirmLabel: "解除禁言",
        }))
      ) return;
      const index = [...list.children].indexOf(trigger?.closest?.(".hk-comment"));
      mutating = true;
      syncControls();
      let lifted = false;
      try {
        await mutate("/api/v1/admin/members/" + encodeURIComponent(item.member_id) + "/restriction", { method: "DELETE" });
        lifted = true;
        // Read the page again so the restriction badge and the buttons follow.
        await load(currentPage, { quiet: true });
      } catch (error) {
        report(errorText(error), "error");
      } finally {
        mutating = false;
        syncControls();
      }
      if (lifted) {
        report("已解除禁言。", "success");
        focusRestriction(item.id, index, "unrestrict");
      } else if (trigger?.isConnected) {
        trigger.focus();
      }
    }

    // Keeps keyboard focus in the comment's row once its restriction changed: on
    // the same button when it is still offered, otherwise on the opposite one.
    function focusRestriction(commentId, index, preferred) {
      const row = [...list.children].find((node) => node.dataset.commentId === commentId);
      const again = row?.querySelector('[data-comment-action="' + preferred + '"]') || row?.querySelector('[data-comment-action="restrict"], [data-comment-action="unrestrict"]');
      if (again) again.focus();
      else focusAround(index);
    }

    async function filterByEntry(id) {
      if (field("entry")) field("entry").value = id;
      applied = readFilters();
      // The button that was pressed leaves with the old rows; focus follows the
      // result to its chip.
      if (await load(1)) chipRow?.querySelector("button")?.focus();
    }

    function resetFilters() {
      if (field("q")) field("q").value = "";
      if (field("entry")) field("entry").value = "";
      setStatusFilter("");
      applied = readFilters();
      load(1);
    }

    // #/comments/list?status=pending&entry=<id>&q=… opens the list pre-filtered.
    function applyRouteQuery(query) {
      if (!query) return false;
      const values = ["status", "entry", "q"].map((name) => query.get(name) || "");
      const key = values.join("\n");
      if (!values.some(Boolean) || key === routeKey) return false;
      routeKey = key;
      const [state, entry, q] = values;
      if (field("q")) field("q").value = q;
      if (field("entry")) field("entry").value = entry;
      setStatusFilter(STATUS_LABEL[state] ? state : "");
      applied = readFilters();
      return true;
    }

    for (const chip of chips) {
      chip.addEventListener("click", () => {
        setStatusFilter(chip.dataset.status || "");
        applied = readFilters();
        load(1);
      });
    }
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      applied = readFilters();
      load(1);
    });
    moreToggle?.addEventListener("click", () => setMoreFilters(form.dataset.collapsed !== "false"));
    field("limit")?.addEventListener("change", () => {
      applied = readFilters();
      load(1);
    });
    reloadButton?.addEventListener("click", () => load(currentPage));
    selectAll?.addEventListener("change", () => {
      selected.clear();
      for (const row of list.children) {
        const box = row.querySelector(".hk-comment__select");
        if (!box || box.disabled) continue;
        box.checked = selectAll.checked;
        if (selectAll.checked) selected.add(row.dataset.commentId);
      }
      syncControls();
    });
    for (const node of bulkButtons) node.addEventListener("click", () => changeState([...selected], node.dataset.bulkState));

    if (strip && can("settings.manage")) {
      securityPolicy.subscribe((value) => renderPolicyStrip(strip, value));
    }

    setStatusFilter(applied.status);
    syncControls();

    return {
      show(ctx) {
        const filtered = applyRouteQuery(ctx?.query);
        // The chips may have been measured while the view was hidden.
        Admin.revealPressed?.(tabs);
        // Not awaited: the router should not wait for the network.
        if (filtered || !loaded) load(1);
        else load(currentPage, { quiet: true });
        if (strip && can("settings.manage")) securityPolicy.load(true).catch(() => {});
      },
      hide() {
        routeKey = "";
      },
    };
  }

  // ----- Settings -------------------------------------------------------------

  // The form shows 「開放新增留言」 while the API stores comments_paused.
  const policyToForm = (value) => ({ ...value, new_comments_enabled: !value.comments_paused });
  const securitySource = {
    load: async (force) => policyToForm(await securityPolicy.load(force)),
    save: async (patch) => {
      const { new_comments_enabled: open, ...rest } = patch;
      return policyToForm(await securityPolicy.save({ ...rest, comments_paused: !open }));
    },
    subscribe: (listener) => securityPolicy.subscribe((value) => listener(policyToForm(value))),
  };

  function createSettings(root) {
    const security = root.querySelector("#admin-security-policy");
    const display = root.querySelector("#admin-comment-display");
    const cards = [];
    if (security) {
      cards.push({
        source: securitySource,
        form: Admin.settingsForm(security, {
          fields: [
            { name: "global_comments_enabled", type: "bool", defaultTrue: true },
            { name: "new_comments_enabled", type: "bool" },
            { name: "moderation_required", type: "bool" },
            { name: "allow_comment_links", type: "bool" },
            { name: "comment_min_interval_seconds", type: "int", min: 1, max: 3600, label: "兩則留言最短間隔（秒）" },
            { name: "comment_window_minutes", type: "int", min: 1, max: 1440, label: "短期統計範圍（分鐘）" },
            { name: "comment_window_limit", type: "int", min: 1, max: 1000, label: "範圍內最多留言數" },
            { name: "comment_daily_limit", type: "int", min: 1, max: 10000, label: "每日最多留言數" },
          ],
          source: securitySource,
          savedMessage: "留言安全設定已保存。",
          dirtyBadge: root.querySelector("#security-policy-dirty"),
          readError: "留言安全設定暫時無法讀取。",
        }),
      });
    }
    if (display) {
      const showTimeControl = display.elements.namedItem("show_comment_time");
      const exactTimeControl = display.elements.namedItem("show_exact_comment_time");
      const exactTimeRow = display.querySelector("[data-comment-time-exact]");
      const syncExactTime = () => {
        if (!showTimeControl || !exactTimeControl) return;
        const inactive = !showTimeControl.checked;
        exactTimeControl.disabled = inactive;
        exactTimeRow?.classList.toggle("hk-check--disabled", inactive);
      };
      showTimeControl?.addEventListener("change", syncExactTime);
      cards.push({
        source: Admin.readingPolicy,
        form: Admin.settingsForm(display, {
          fields: [
            { name: "comment_page_size", type: "int", min: 1, max: 100, label: "每頁留言串數" },
            { name: "comment_order", type: "select" },
            { name: "allowed_comment_orders", type: "list" },
            { name: "show_comment_time", type: "bool" },
            { name: "show_exact_comment_time", type: "bool", defaultTrue: true },
            { name: "comment_external_link_hint", type: "bool", defaultTrue: true },
            { name: "show_profile_comments", type: "bool" },
          ],
          source: Admin.readingPolicy,
          savedMessage: "留言顯示設定已保存。",
          dirtyBadge: root.querySelector("#comment-display-dirty"),
          readError: "留言顯示設定暫時無法讀取。",
          onSync: syncExactTime,
          validate(patch, card) {
            const orders = patch.allowed_comment_orders || [];
            if (!orders.length) {
              card.querySelector('[name="allowed_comment_orders"]')?.focus();
              return "請至少勾選一種訪客可選排序。";
            }
            if (!orders.includes(patch.comment_order)) {
              const select = card.elements.namedItem("comment_order");
              select?.focus();
              const label = select?.selectedOptions?.[0]?.textContent || patch.comment_order;
              return "預設排序「" + label + "」也必須勾選為訪客可選排序。";
            }
            return "";
          },
        }),
      });
    }
    let visited = false;
    return {
      show() {
        const revisit = visited;
        visited = true;
        for (const card of cards) {
          Promise.resolve(card.form.ensureLoaded()).then((ok) => {
            // Later visits re-read the settings; a card with unsaved edits keeps them.
            if (ok && revisit) card.source.load(true).catch(() => {});
          });
        }
      },
    };
  }

  // ----- Registration ---------------------------------------------------------

  let list = null;
  let settings = null;
  Admin.registerView("comments/list", {
    init(ctx) {
      list = createList(ctx.root);
      return list ? undefined : false;
    },
    show(ctx) {
      list?.show(ctx);
    },
    hide() {
      list?.hide();
    },
  });
  Admin.registerView("comments/settings", {
    init(ctx) {
      settings = createSettings(ctx.root);
    },
    show() {
      settings?.show();
    },
  });
})();
