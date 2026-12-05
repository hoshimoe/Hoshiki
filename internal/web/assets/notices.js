(() => {
  "use strict";

  const STORAGE_KEY = "hoshiki.notices.ack";
  const MAX_STORED = 100;

  function canPersist() {
    try {
      const consent = window.HoshikiConsent && typeof window.HoshikiConsent.state === "function"
        ? window.HoshikiConsent.state()
        : null;
      return !consent || consent.preferences !== false;
    } catch {
      return true;
    }
  }

  function readStore(storage) {
    try {
      const raw = storage.getItem(STORAGE_KEY);
      if (!raw) return {};
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : {};
    } catch {
      return {};
    }
  }

  function loadAcks() {
    const merged = {};
    try {
      Object.assign(merged, readStore(window.sessionStorage));
    } catch {}
    if (canPersist()) {
      try {
        Object.assign(merged, readStore(window.localStorage));
      } catch {}
    }
    return merged;
  }

  function saveAck(id, ackVersion) {
    if (!id || !ackVersion) return;
    const write = (storage) => {
      try {
        const current = readStore(storage);
        current[id] = Math.max(Number(current[id]) || 0, ackVersion);
        const keys = Object.keys(current);
        if (keys.length > MAX_STORED) {
          for (const old of keys.slice(0, keys.length - MAX_STORED)) {
            delete current[old];
          }
        }
        storage.setItem(STORAGE_KEY, JSON.stringify(current));
      } catch {}
    };
    write(window.sessionStorage);
    if (canPersist()) write(window.localStorage);
  }

  function isAcknowledged(acks, el) {
    const id = el.dataset.noticeId || "";
    const ack = Number(el.dataset.noticeAck || "1") || 1;
    return (Number(acks[id]) || 0) >= ack;
  }

  function syncRegions() {
    for (const region of document.querySelectorAll("[data-notices-region]")) {
      const visible = [...region.querySelectorAll("[data-site-notice]")].some((n) => !n.hidden);
      region.hidden = !visible;
    }
  }

  function init() {
    const acks = loadAcks();

    // Banner and hero notices: hide already-dismissed items and wire dismiss buttons.
    for (const node of document.querySelectorAll('[data-site-notice][data-notice-kind="banner"], [data-site-notice][data-notice-kind="hero"]')) {
      if (isAcknowledged(acks, node)) {
        node.hidden = true;
        continue;
      }
      const dismissBtn = node.querySelector("[data-notice-dismiss]");
      if (dismissBtn) {
        dismissBtn.addEventListener("click", () => {
          const id = node.dataset.noticeId || "";
          const ack = Number(node.dataset.noticeAck || "1") || 1;
          saveAck(id, ack);
          node.hidden = true;
          syncRegions();
        });
      }
    }
    syncRegions();

    // Fullscreen confirmation modals: show unacknowledged ones sequentially.
    const queue = [...document.querySelectorAll('dialog.site-notice-modal[data-notice-kind="fullscreen"]')].filter(
      (dlg) => !isAcknowledged(acks, dlg),
    );
    if (!queue.length) return;

    let activeIndex = -1;
    function showNext() {
      activeIndex++;
      if (activeIndex >= queue.length) return;
      const dialog = queue[activeIndex];
      const dismissible = dialog.dataset.noticeDismissible === "true";
      const id = dialog.dataset.noticeId || "";
      const ack = Number(dialog.dataset.noticeAck || "1") || 1;
      let finished = false;

      const openDialog = () => {
        if (typeof dialog.showModal === "function") {
          if (!dialog.open) dialog.showModal();
        } else {
          dialog.setAttribute("open", "");
        }
      };

      const onKeydown = (event) => {
        if (!dismissible && !finished && event.key === "Escape") {
          event.preventDefault();
          event.stopPropagation();
        }
      };

      const onCancel = (event) => {
        if (!dismissible) {
          event.preventDefault();
          return;
        }
        event.preventDefault();
        finish(true);
      };

      const onClose = () => {
        if (finished) return;
        if (!dismissible) {
          openDialog();
          return;
        }
        finish(true);
      };

      const onBackdropClick = (event) => {
        if (dismissible && event.target === dialog) {
          finish(true);
        }
      };

      const finish = (persist) => {
        if (finished) return;
        finished = true;
        dialog.removeEventListener("keydown", onKeydown, true);
        window.removeEventListener("keydown", onKeydown, true);
        dialog.removeEventListener("cancel", onCancel);
        dialog.removeEventListener("close", onClose);
        dialog.removeEventListener("click", onBackdropClick);
        if (persist) saveAck(id, ack);
        if (dialog.open) {
          if (typeof dialog.close === "function") dialog.close();
          else dialog.removeAttribute("open");
        }
        showNext();
      };

      dialog.addEventListener("keydown", onKeydown, true);
      window.addEventListener("keydown", onKeydown, true);
      dialog.addEventListener("cancel", onCancel);
      dialog.addEventListener("close", onClose);
      dialog.addEventListener("click", onBackdropClick);

      const confirmBtn = dialog.querySelector("[data-notice-confirm]");
      if (confirmBtn) {
        confirmBtn.addEventListener("click", () => finish(true), { once: true });
      }
      const dismissBtn = dialog.querySelector("[data-notice-dismiss]");
      if (dismissBtn) {
        dismissBtn.addEventListener("click", () => finish(true), { once: true });
      }

      openDialog();
    }

    showNext();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init, { once: true });
  } else {
    init();
  }
})();
