// Hoshiki public self-service friend-link application card & fullscreen modal.
(() => {
  "use strict";

  function newKey() {
    if (window.crypto && typeof window.crypto.randomUUID === "function") {
      return "la-" + window.crypto.randomUUID();
    }
    return "la-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 12);
  }

  // Modal open/close on /links
  const dialog = document.querySelector("[data-link-apply-dialog]");
  const openers = [...document.querySelectorAll("[data-link-apply-open]")];
  let lastTrigger = null;

  if (dialog && typeof dialog.showModal === "function") {
    for (const opener of openers) {
      opener.addEventListener("click", (event) => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
        event.preventDefault();
        lastTrigger = opener;
        if (!dialog.open) {
          dialog.showModal();
          const firstInput = dialog.querySelector('input[name="name"]');
          if (firstInput) firstInput.focus();
        }
      });
    }
    for (const closer of dialog.querySelectorAll("[data-link-apply-close]")) {
      closer.addEventListener("click", () => {
        if (dialog.open) dialog.close();
      });
    }
    dialog.addEventListener("click", (event) => {
      if (event.target === dialog) dialog.close();
    });
    dialog.addEventListener("close", () => {
      if (lastTrigger && typeof lastTrigger.focus === "function") {
        lastTrigger.focus();
      }
    });
  }

  // Copy buttons and form handling per application card root
  for (const root of document.querySelectorAll("[data-link-apply-root]")) {
    const labelCopy = root.dataset.labelCopy || "複製";
    const labelCopied = root.dataset.labelCopied || "已複製";
    const labelSubmitting = root.dataset.labelSubmitting || "正在抓取驗證頁並檢測回鏈…";
    const labelViewFriends = root.dataset.labelViewFriends || "查看友人帳";

    for (const btn of root.querySelectorAll("[data-copy-value]")) {
      const originalText = btn.textContent || labelCopy;
      btn.addEventListener("click", async () => {
        const value = btn.dataset.copyValue || "";
        if (!value) return;
        try {
          if (navigator.clipboard && navigator.clipboard.writeText) {
            await navigator.clipboard.writeText(value);
          } else {
            const ta = document.createElement("textarea");
            ta.value = value;
            ta.className = "link-apply-hp";
            ta.setAttribute("readonly", "");
            document.body.appendChild(ta);
            ta.select();
            document.execCommand("copy");
            ta.remove();
          }
          btn.textContent = labelCopied;
          window.setTimeout(() => {
            btn.textContent = originalText;
          }, 1600);
        } catch {
          // Ignore clipboard refusal cleanly.
        }
      });
    }

    const form = root.querySelector("[data-link-apply-form]");
    const submitBtn = root.querySelector("[data-link-apply-submit]");
    const resultBox = root.querySelector("[data-link-apply-result]");
    if (!form || !submitBtn || !resultBox) continue;

    const field = (name) => form.elements.namedItem(name);
    const submitOriginal = submitBtn.textContent;

    function showResult(kind, title, details = [], showFriendsCTA = false) {
      resultBox.hidden = false;
      resultBox.className = "link-apply-result link-apply-result--" + kind;
      resultBox.textContent = "";

      const titleEl = document.createElement("p");
      titleEl.className = "link-apply-result__title";
      titleEl.textContent = title;
      resultBox.appendChild(titleEl);

      for (const line of details) {
        if (!line) continue;
        const p = document.createElement("p");
        p.className = "link-apply-result__meta";
        p.textContent = line;
        resultBox.appendChild(p);
      }

      if (showFriendsCTA) {
        const actions = document.createElement("div");
        actions.className = "link-apply-result__actions";
        const link = document.createElement("a");
        link.className = "button secondary";
        link.href = "/links#friends";
        link.textContent = labelViewFriends;
        if (dialog && dialog.contains(root)) {
          link.addEventListener("click", (ev) => {
            ev.preventDefault();
            window.location.reload();
          });
        }
        actions.appendChild(link);
        resultBox.appendChild(actions);
      }
    }

    function parseHTTPURL(raw) {
      try {
        const u = new URL(String(raw || "").trim());
        return u.protocol === "http:" || u.protocol === "https:" ? u : null;
      } catch {
        return null;
      }
    }

    form.addEventListener("submit", async (event) => {
      event.preventDefault();

      const payload = {
        name: field("name").value.trim(),
        url: field("url").value.trim(),
        verify_url: field("verify_url").value.trim(),
        description: field("description").value.trim(),
        avatar_url: field("avatar_url").value.trim(),
        rss_url: field("rss_url").value.trim(),
        contact_email: field("contact_email").value.trim(),
        note: field("note").value.trim(),
        website: field("website").value.trim(),
      };

      if (!payload.name) {
        showResult("error", "請填寫網站名稱。");
        field("name").focus();
        return;
      }
      if (!parseHTTPURL(payload.url)) {
        showResult("error", "請填寫完整的網站網址（需以 https:// 或 http:// 開頭）。");
        field("url").focus();
        return;
      }
      if (!parseHTTPURL(payload.verify_url)) {
        showResult("error", "請填寫完整的驗證頁網址（需以 https:// 或 http:// 開頭）。");
        field("verify_url").focus();
        return;
      }
      if (payload.avatar_url && !parseHTTPURL(payload.avatar_url)) {
        showResult("error", "頭像網址格式不正確。");
        field("avatar_url").focus();
        return;
      }
      if (payload.rss_url && !parseHTTPURL(payload.rss_url)) {
        showResult("error", "RSS 網址格式不正確。");
        field("rss_url").focus();
        return;
      }

      submitBtn.disabled = true;
      submitBtn.textContent = labelSubmitting;
      showResult("busy", labelSubmitting);

      try {
        const resp = await fetch("/api/v1/link-apply", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Accept": "application/json",
            "Idempotency-Key": newKey(),
          },
          body: JSON.stringify(payload),
        });
        let data = null;
        try {
          data = await resp.json();
        } catch {
          data = null;
        }

        if (resp.ok && data && data.ok) {
          const details = [];
          if (data.check && data.check.matched_url) {
            details.push(`已於驗證頁找到回鏈：${data.check.matched_url}`);
          }
          if (data.check && data.check.latency_ms) {
            details.push(`驗證耗時 ${data.check.latency_ms} ms`);
          }
          showResult("ok", data.message || "申請已通過！", details, Boolean(data.auto_approved));
          form.reset();
          return;
        }

        const errMsg = (data && (data.message || (data.error && data.error.message))) || `申請未通過（HTTP ${resp.status}）。`;
        const details = [];
        if (data && data.check) {
          if (data.check.http_status) details.push(`目標頁回應狀態：HTTP ${data.check.http_status}`);
          if (typeof data.check.checked_links === "number" && data.check.http_status >= 200 && data.check.http_status < 300) {
            details.push(`頁面掃描連結數：${data.check.checked_links}`);
          }
        }
        showResult("error", errMsg, details, false);
      } catch {
        showResult("error", "連線失敗，請稍後再試。");
      } finally {
        submitBtn.disabled = false;
        submitBtn.textContent = submitOriginal;
      }
    });
  }
})();
