// Public friend circle / news aggregator progressive enhancements.
// Strictly server-rendered content: zero third-party network requests from the browser.
(() => {
  "use strict";

  const root = document.querySelector("[data-circle-root]");
  if (!root) return;

  const filterForm = root.querySelector("[data-circle-filter-form]");
  const friendSelect = root.querySelector("[data-circle-friend-select]");
  if (filterForm && friendSelect) {
    friendSelect.addEventListener("change", () => {
      if (typeof filterForm.requestSubmit === "function") {
        filterForm.requestSubmit();
      } else {
        filterForm.submit();
      }
    });
  }

  // Auto-open the Hoshiki Bot specification when navigated via #hoshiki-bot.
  const botSpec = document.getElementById("hoshiki-bot");
  if (botSpec && botSpec.tagName === "DETAILS" && window.location.hash === "#hoshiki-bot") {
    botSpec.open = true;
  }
  window.addEventListener("hashchange", () => {
    if (botSpec && botSpec.tagName === "DETAILS" && window.location.hash === "#hoshiki-bot") {
      botSpec.open = true;
    }
  });

  const labelCopy = root.dataset.labelCopy || "複製";
  const labelCopied = root.dataset.labelCopied || "已複製";

  async function copyText(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      await navigator.clipboard.writeText(text);
      return true;
    }
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.className = "visually-hidden";
    document.body.appendChild(area);
    area.select();
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {
      ok = false;
    }
    area.remove();
    return ok;
  }

  for (const btn of root.querySelectorAll("[data-circle-copy]")) {
    btn.addEventListener("click", async () => {
      const value = btn.dataset.circleCopy || "";
      if (!value) return;
      try {
        await copyText(value);
        btn.textContent = labelCopied;
        setTimeout(() => {
          btn.textContent = labelCopy;
        }, 1600);
      } catch {
        // Keep button label intact if clipboard access is blocked.
      }
    });
  }
})();
