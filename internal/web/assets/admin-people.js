// Hoshiki admin: roles and members (sections "roles/groups" and "roles/members").
// Both views share one cached copy of the access policy (GET /api/v1/admin/roles).
// The group editor keeps the policy revision it rendered from, so a save made
// after another administrator changed the policy is rejected by the server
// instead of silently overwriting it.
(() => {
  "use strict";

  const admin = window.HoshikiAdmin;
  const { el, button, setStatus, toast, setDirty, renderPager } = admin;

  const permissionLabels = {
    "admin.access": "進入後臺",
    "entries.create": "建立文章",
    "entries.edit_own": "編輯自己的文章",
    "entries.edit_all": "編輯所有文章",
    "entries.publish": "發佈、撤下與刪除文章",
    "comments.create": "新增留言",
    "comments.reply": "回覆留言",
    "comments.moderate": "審核留言",
    "members.restrict": "封禁與解除封禁",
    "media.manage": "管理媒體",
    "emotes.manage": "管理貼圖",
    "links.manage": "管理友鏈",
    "settings.manage": "管理網站設定",
    "roles.manage": "管理角色與成員",
    "data.export": "匯出私有資料",
  };

  const permissionGroups = [
    { title: "內容", permissions: ["entries.create", "entries.edit_own", "entries.edit_all", "entries.publish"] },
    { title: "留言與成員", permissions: ["comments.create", "comments.reply", "comments.moderate", "members.restrict"] },
    { title: "媒體", permissions: ["media.manage", "emotes.manage"] },
    { title: "網站", permissions: ["links.manage", "settings.manage"] },
    { title: "後臺與系統", permissions: ["admin.access", "roles.manage", "data.export"] },
  ];

  const conflictHint = " 若有其他管理者修改，請重新整理再編輯。";

  // The list marks members the deployment binds as site owner. Their role groups
  // are still editable (they apply again if the binding is removed), but they do
  // not limit what the owner may do, which "一般成員" alone would suggest.
  const ownerNote = "由部署設定綁定，擁有全部權限；角色組不影響站主權限。";

  // The session banner already explains an expired login, so panels stay short.
  function errorText(error, fallback = "目前無法完成操作，請稍後重試。") {
    if (error && error.status === 401) return "登入狀態已過期，請重新登入。";
    return (error && error.message) || fallback;
  }

  function fillSelect(select, options, value) {
    select.replaceChildren(...options.map(([key, label]) => el("option", { value: key }, label)));
    select.value = value;
    if (select.selectedIndex < 0) select.value = "";
  }

  // A retry button that sits next to a status line and stays hidden until a
  // first load fails.
  function retryButton(statusNode, onRetry) {
    const node = button("重新載入", onRetry, { size: "sm" });
    node.hidden = true;
    node.dataset.peopleRetry = "";
    statusNode.after(node);
    return node;
  }

  // ----- Shared policy cache ----------------------------------------------------

  const policyStore = {
    policy: null,
    permissions: [],
    loading: null,
    listeners: new Set(),
  };

  function validPolicy(value) {
    return !!value && typeof value === "object" && Number.isInteger(value.revision) && Array.isArray(value.roles)
      && value.roles.every((role) => role && typeof role.id === "string" && typeof role.name === "string");
  }

  function applyPolicy(value, permissions, definitions) {
    policyStore.policy = {
      revision: value.revision,
      roles: value.roles.map((role) => ({ id: role.id, name: role.name, permissions: Array.isArray(role.permissions) ? role.permissions.slice() : [] })),
      default_role_ids: Array.isArray(value.default_role_ids) ? value.default_role_ids.slice() : [],
    };
    if (Array.isArray(permissions)) policyStore.permissions = permissions.slice();
    if (Array.isArray(definitions)) for (const definition of definitions) {
      if (definition && typeof definition.id === "string" && typeof definition.title === "string" && definition.title) permissionLabels[definition.id] = definition.title;
    }
    for (const listener of policyStore.listeners) {
      try { listener(policyStore.policy); } catch {}
    }
  }

  function loadPolicy(force = false) {
    if (policyStore.policy && !force) return Promise.resolve(policyStore.policy);
    if (policyStore.loading) return policyStore.loading;
    policyStore.loading = (async () => {
      try {
        const data = await api("/api/v1/admin/roles");
        if (!validPolicy(data && data.policy) || !Array.isArray(data.permissions)) throw new Error("角色設定暫時無法讀取。");
        applyPolicy(data.policy, data.permissions, data.permission_definitions);
        return policyStore.policy;
      } finally {
        policyStore.loading = null;
      }
    })();
    return policyStore.loading;
  }

  // ----- Groups -------------------------------------------------------------------

  // The group editor is a permission matrix: one column per role group, one row per
  // permission, rows grouped by category. The first column (the permission names)
  // stays in view while the role columns scroll sideways, so a dozen role groups
  // can still be compared at a glance.
  function initGroups(ctx) {
    const root = ctx.root;
    const form = root.querySelector("#role-form");
    const manager = root.querySelector("#role-manager");
    const addButton = root.querySelector("#role-add");
    const addSecondary = root.querySelector("[data-role-add-secondary]");
    const saveButton = root.querySelector("#role-save");
    const saveSecondary = root.querySelector("[data-role-save-secondary]");
    const dirtyHint = root.querySelector("#role-dirty-hint");
    const status = root.querySelector("#role-status");
    if (!form || !manager || !status) return { show: () => {} };

    const retry = retryButton(status, () => ensureLoaded());
    let loaded = false;
    let loading = null;
    let busy = false;
    let dirty = false;
    let formRevision = 0;
    let serial = 0;
    // The role groups on screen, left to right, and the matrix they are drawn in.
    // Roles are looked up through these objects, never through their IDs: an ID may
    // be any text, quotes and spaces included.
    let columns = [];
    let matrix = null;

    const labelOf = (permission) => Object.hasOwn(permissionLabels, permission) ? permissionLabels[permission] : permission;
    const titleOf = (name) => name.trim() || "新角色組";

    function markDirty() {
      if (!loaded || busy) return;
      dirty = true;
      setDirty(form, true);
      setStatus(status, "角色組有尚未保存的變更。", "dirty");
      if (dirtyHint) dirtyHint.textContent = "有尚未保存的變更";
    }

    function markClean() {
      dirty = false;
      setDirty(form, false);
      if (dirtyHint) dirtyHint.textContent = "所有變更已保存。";
    }

    function setBusy(value) {
      busy = value;
      for (const node of form.querySelectorAll("input, button")) node.disabled = value || node.hasAttribute("data-inactive-permission");
      if (addButton) addButton.disabled = value;
      if (addSecondary) addSecondary.disabled = value;
      if (saveButton) saveButton.disabled = value;
      if (saveSecondary) saveSecondary.disabled = value;
    }

    // The permissions the server knows, in their categories; unknown ones are
    // listed under 「其他」 so a newer server's permissions can still be granted.
    function permissionRows() {
      const known = new Set(permissionGroups.flatMap((group) => group.permissions));
      const server = policyStore.permissions.length ? policyStore.permissions : permissionGroups.flatMap((group) => group.permissions);
      const groups = permissionGroups.map((group) => ({ title: group.title, items: group.permissions.filter((permission) => server.includes(permission)) }));
      const others = server.filter((permission) => !known.has(permission));
      if (others.length) groups.push({ title: "其他", items: others });
      const inactive = [...new Set(policyStore.policy.roles.flatMap(role => role.permissions))].filter(permission => !server.includes(permission));
      if (inactive.length) groups.push({ title: "未啟用模組（保留原授權）", items: inactive });
      return groups.filter((group) => group.items.length);
    }

    // The table without role columns: a header row for the roles and one row per
    // permission, one tbody per category.
    function buildMatrix() {
      const headRow = el("tr", {}, el("th", { class: "hk-matrix__corner", scope: "col" }, el("span", { class: "hk-sr" }, "權限")));
      const table = el("table", { class: "hk-matrix", dataset: { roleMatrix: "" } },
        el("caption", { class: "hk-sr" }, "角色組與權限對照表：每一欄是一個角色組，每一列是一項權限。"),
        el("thead", {}, headRow));
      const rows = [];
      const fills = [];
      for (const group of permissionRows()) {
        // The category row labels its rows; its other cells only carry the colour.
        const fill = el("td", { class: "hk-matrix__fill", colSpan: 1 });
        fills.push(fill);
        const body = el("tbody", {}, el("tr", { class: "hk-matrix__group" }, el("th", { scope: "rowgroup" }, group.title), fill));
        for (const permission of group.items) {
          const row = el("tr", { dataset: { permission } }, el("th", { scope: "row", title: permission }, labelOf(permission)));
          rows.push({ permission, row });
          body.append(row);
        }
        table.append(body);
      }
      const wrap = el("div", { class: "hk-matrix-wrap", role: "region", "aria-label": "角色組與權限對照表" }, table);
      return { wrap, headRow, rows, fills };
    }

    // Names every control of a column after its role, for assistive technology
    // (the checkboxes have no visible text of their own).
    function relabel(column) {
      const title = titleOf(column.name.value);
      column.head.setAttribute("aria-label", "角色組：" + title);
      column.remove.setAttribute("aria-label", "移除角色組：" + title);
      for (const [permission, box] of column.boxes) box.setAttribute("aria-label", title + "：" + labelOf(permission));
    }

    // Appends one role group as the last column. A saved role keeps its ID (it is
    // what members are assigned to); only a new one can be named freely.
    function addColumn(role, isDefault, isNew) {
      const id = ++serial;
      const nameInput = el("input", { class: "hk-input", name: "name", required: true, maxlength: 100, autocomplete: "off", value: role.name });
      const idInput = el("input", { class: "hk-input hk-mono", name: "id", required: true, maxlength: 64, autocomplete: "off", spellcheck: "false", value: role.id, readOnly: !isNew, title: isNew ? undefined : "角色 ID 建立後作為識別，不能修改。" });
      const defaultBox = el("input", { type: "checkbox", name: "default", checked: isDefault });
      const column = { serial: id, name: nameInput, id: idInput, def: defaultBox, boxes: new Map(), cells: [] };
      column.remove = button("移除此角色組", () => removeColumn(column), { variant: "danger", size: "sm" });
      column.remove.dataset.roleRemove = "";
      column.head = el("th", { class: "hk-matrix__role", scope: "col", dataset: { roleCard: "", roleColumn: String(id) } },
        el("div", { class: "hk-matrix__head" },
          el("label", { class: "hk-field" }, el("span", { class: "hk-field__label" }, "顯示名稱"), nameInput),
          el("label", { class: "hk-field" }, el("span", { class: "hk-field__label" }, "角色 ID"), idInput),
          el("label", { class: "hk-check" }, defaultBox, el("span", {}, "新成員預設加入")),
          column.remove));
      matrix.headRow.append(column.head);
      for (const { permission, row } of matrix.rows) {
        const box = el("input", { type: "checkbox", name: "permission", value: permission, checked: role.permissions.includes(permission), disabled: policyStore.permissions.length > 0 && !policyStore.permissions.includes(permission), "data-inactive-permission": policyStore.permissions.length > 0 && !policyStore.permissions.includes(permission) ? "" : undefined, dataset: { roleColumn: String(id) } });
        const cell = el("td", { class: "hk-matrix__cell" }, el("label", { class: "hk-matrix__check" }, box));
        row.append(cell);
        column.boxes.set(permission, box);
        column.cells.push(cell);
      }
      columns.push(column);
      relabel(column);
      return column;
    }

    // Keeps the category rows as wide as the table and swaps the matrix for a
    // hint while there is no role group at all.
    function syncMatrix() {
      for (const fill of matrix.fills) fill.colSpan = Math.max(1, columns.length);
      matrix.wrap.hidden = columns.length === 0;
      const note = manager.querySelector("[data-role-empty]");
      if (columns.length && note) note.remove();
      if (!columns.length && !note) manager.append(el("p", { class: "hk-muted", dataset: { roleEmpty: "" } }, "目前沒有角色組，請先新增一個。"));
    }

    function render() {
      const focusInside = manager.contains(document.activeElement);
      const policy = policyStore.policy;
      formRevision = policy.revision;
      columns = [];
      matrix = buildMatrix();
      manager.replaceChildren(matrix.wrap);
      for (const role of policy.roles) addColumn(role, policy.default_role_ids.includes(role.id), false);
      syncMatrix();
      markClean();
      if (focusInside) (saveButton || form).focus?.();
    }

    async function removeColumn(column) {
      if (
        busy ||
        !(await admin.confirm({
          title: "移除角色組",
          message: "移除角色？仍被成員使用的角色無法移除。",
          confirmLabel: "確定移除",
          tone: "danger",
        }))
      ) return;
      const index = columns.indexOf(column);
      if (index < 0) return;
      columns.splice(index, 1);
      column.head.remove();
      for (const cell of column.cells) cell.remove();
      syncMatrix();
      markDirty();
      const neighbour = columns[index] || columns[index - 1];
      (neighbour ? neighbour.name : addButton)?.focus();
    }

    function collect() {
      const roles = [];
      const defaults = [];
      for (const column of columns) {
        const id = column.id.value.trim();
        const name = column.name.value.trim();
        roles.push({ id, name, permissions: [...column.boxes.values()].filter((box) => box.checked).map((box) => box.value) });
        if (column.def.checked) defaults.push(id);
      }
      return { columns: columns.slice(), roles, default_role_ids: defaults };
    }

    // Mirrors what the server rejects anyway, with an explanation the member can act on.
    function problem(draft) {
      if (!draft.roles.length) return { message: "至少需要保留一個角色組。", field: addButton };
      const seen = new Set();
      for (let index = 0; index < draft.roles.length; index++) {
        const role = draft.roles[index];
        const column = draft.columns[index];
        if (!role.id) return { message: "角色 ID 不能留空。", field: column.id };
        if (!role.name) return { message: "顯示名稱不能留空。", field: column.name };
        if (seen.has(role.id)) return { message: `角色 ID「${role.id}」重複，請改用不同的 ID。`, field: column.id };
        seen.add(role.id);
      }
      const granted = new Set(draft.roles.flatMap((role) => role.permissions));
      if (!granted.has("admin.access") || !granted.has("roles.manage")) {
        return { message: "至少要有角色組擁有「進入後臺」與「管理角色與成員」權限，否則沒有人能管理後臺。", field: null };
      }
      return null;
    }

    async function ensureLoaded() {
      if (loaded) return true;
      if (loading) return loading;
      loading = (async () => {
        retry.hidden = true;
        setStatus(status, "正在讀取角色組…", "loading");
        try {
          await loadPolicy();
          render();
          loaded = true;
          setStatus(status, "");
          return true;
        } catch (error) {
          setStatus(status, errorText(error, "角色設定暫時無法讀取。"), "error");
          retry.hidden = false;
          return false;
        } finally {
          loading = null;
        }
      })();
      return loading;
    }

    form.addEventListener("input", (event) => {
      const target = event.target;
      if (target && target.matches && target.matches('[name="name"]')) {
        const column = columns.find((item) => item.name === target);
        if (column) relabel(column);
      }
      markDirty();
    });
    form.addEventListener("change", markDirty);

    const triggerAddRole = () => {
      if (!loaded || busy) return;
      const column = addColumn({ id: "", name: "", permissions: [] }, false, true);
      syncMatrix();
      markDirty();
      // Focusing scrolls the new column into view.
      column.name.focus();
    };
    addButton?.addEventListener("click", triggerAddRole);
    addSecondary?.addEventListener("click", triggerAddRole);

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (busy || !loaded) return;
      const draft = collect();
      const issue = problem(draft);
      if (issue) {
        setStatus(status, issue.message, "error");
        issue.field?.focus();
        return;
      }
      setBusy(true);
      setStatus(status, "正在保存角色與權限…", "saving");
      try {
        const result = await mutate("/api/v1/admin/roles", { method: "PUT", body: { revision: formRevision, roles: draft.roles, default_role_ids: draft.default_role_ids } });
        const saved = result && result.policy ? result.policy : result;
        if (validPolicy(saved)) applyPolicy(saved);
        else await loadPolicy(true);
        setBusy(false);
        render();
        setStatus(status, "角色權限已保存，下次請求即套用。", "saved");
        toast("角色權限已保存，下次請求即套用。", "success");
      } catch (error) {
        setStatus(status, errorText(error) + (error && error.status === 401 ? "" : conflictHint), "error");
      } finally {
        if (busy) setBusy(false);
      }
    });

    // Another view refreshed the policy: follow it unless there are edits to keep.
    policyStore.listeners.add(() => {
      if (loaded && !dirty && !busy) render();
    });

    return {
      show: () => ensureLoaded(),
    };
  }

  // ----- Members ------------------------------------------------------------------

  function initMembers(ctx) {
    const root = ctx.root;
    const filters = root.querySelector("#member-filters");
    const list = root.querySelector("#member-list");
    const status = root.querySelector("#member-status");
    if (!filters || !list || !status) return { show: () => {} };
    const roleSelect = filters.elements.namedItem("role");
    const queryInput = filters.elements.namedItem("q");
    const wrap = root.querySelector(".hk-table-wrap");
    const empty = root.querySelector("[data-member-empty]");
    const pager = root.querySelector(".hk-pager");
    const info = root.querySelector("#member-page");
    const previous = root.querySelector("#member-prev");
    const next = root.querySelector("#member-next");
    const deleteDialog = root.querySelector("#member-delete-dialog");
    const deleteForm = root.querySelector("#member-delete-form");
    const deleteSummary = root.querySelector("#member-delete-summary");
    const deleteTransferWrap = root.querySelector("#member-delete-transfer-wrap");
    const deleteTransferSelect = root.querySelector("#member-delete-transfer");
    const deleteStatus = root.querySelector("#member-delete-status");
    const deleteConfirmBtn = root.querySelector("#member-delete-confirm");

    const retry = retryButton(status, () => reload());
    let page = 1;
    let generation = 0;
    let everLoaded = false;
    let savingRow = false;
    let loadingPage = null;
    let failedPage = null; // a retry needs the requested page and filters, not the last successful ones
    let deletingMember = false;
    let deleteTarget = null;
    let currentItems = [];
    let searchTimer = 0;
    let applied = { q: "", role: "" };

    function shortIssuer(issuer) {
      if (!issuer) return "";
      if (issuer.startsWith("urn:hoshiki:local-admin")) return "本地舊管理員";
      try { return new URL(issuer).host; } catch { return issuer; }
    }

    function shortSubject(subject) {
      if (!subject) return "";
      return subject.length > 22 ? subject.slice(0, 12) + "…" + subject.slice(-6) : subject;
    }

    const restrictedNote = "這位成員正在禁言中。刪除後重新登入會變成沒有限制的新成員，要刪除請先解除禁言。";

    function memberErrorText(error) {
      const code = (error && error.code) || "";
      if (code === "hoshiki.last_role_manager" || code === "last_role_manager") {
        return "必須至少保留一位擁有「進入後臺」與「管理角色與成員」權限的成員，無法移除或刪除最後一位管理員。";
      }
      if (code === "hoshiki.cannot_delete_self" || code === "cannot_delete_self") {
        return "無法刪除目前登入中的自己。";
      }
      if (code === "hoshiki.owner_protected" || code === "owner_protected") {
        return "部署設定綁定的站主受到保護，無法刪除。";
      }
      if (code === "hoshiki.member_restricted" || code === "member_restricted") {
        return restrictedNote;
      }
      if (error && error.status === 409) {
        return errorText(error) + " 請重新載入成員清單後再試。";
      }
      return errorText(error);
    }

    function closeDeleteDialog() {
      if (deletingMember) return;
      deleteTarget = null;
      setStatus(deleteStatus, "");
      if (deleteDialog && deleteDialog.open) deleteDialog.close();
    }

    for (const btn of root.querySelectorAll("[data-member-delete-close]")) {
      btn.addEventListener("click", closeDeleteDialog);
    }
    deleteDialog?.addEventListener("cancel", (event) => {
      if (deletingMember) event.preventDefault();
    });

    function openDeleteDialog(item) {
      if (!deleteDialog || savingRow || deletingMember) return;
      deleteTarget = item;
      const member = item.member || {};
      const display = member.display_name || "未命名成員";
      const parts = [`確定要刪除成員「${display}」？`];
      if (item.email) parts.push(`信箱：${item.email}`);
      if (item.subject) parts.push(`來源：${shortIssuer(item.issuer) || "帳號"} · ${item.subject}`);
      const postCount = Number(item.post_count || 0);
      const commentCount = Number(item.comment_count || 0);
      if (postCount || commentCount) {
        parts.push(`關聯內容：${postCount} 篇文章／頁面、${commentCount} 則留言。`);
      }
      if (deleteSummary) deleteSummary.textContent = parts.join(" ");
      const hasContent = postCount > 0 || commentCount > 0;
      if (deleteTransferWrap && deleteTransferSelect) {
        deleteTransferWrap.hidden = !hasContent;
        const candidates = currentItems.filter((candidate) => candidate.member && candidate.member.id !== member.id);
        const options = [["", "保留既有署名，僅解除帳號關聯"]];
        for (const candidate of candidates) {
          const label = candidate.member.display_name + (candidate.email ? `（${candidate.email}）` : `（${candidate.member.id.slice(0, 8)}）`);
          options.push([candidate.member.id, "轉移給：" + label]);
        }
        fillSelect(deleteTransferSelect, options, "");
      }
      setStatus(deleteStatus, "");
      if (typeof deleteDialog.showModal === "function") deleteDialog.showModal();
      else deleteDialog.setAttribute("open", "");
    }

    deleteForm?.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!deleteTarget || deletingMember) return;
      const targetID = deleteTarget.member && deleteTarget.member.id;
      const display = (deleteTarget.member && deleteTarget.member.display_name) || targetID;
      const transferTo = deleteTransferSelect && !deleteTransferWrap.hidden ? deleteTransferSelect.value : "";
      deletingMember = true;
      if (deleteConfirmBtn) deleteConfirmBtn.disabled = true;
      setStatus(deleteStatus, "正在刪除成員…", "saving");
      try {
        await mutate(`/api/v1/admin/members/${encodeURIComponent(targetID)}`, {
          method: "DELETE",
          body: transferTo ? { transfer_to: transferTo } : {},
        });
        deletingMember = false;
        if (deleteConfirmBtn) deleteConfirmBtn.disabled = false;
        closeDeleteDialog();
        toast(`已刪除成員「${display}」。`, "success");
        await loadMembers(page, { announce: false });
      } catch (error) {
        deletingMember = false;
        if (deleteConfirmBtn) deleteConfirmBtn.disabled = false;
        setStatus(deleteStatus, memberErrorText(error), "error");
      }
    });

    const dirtyRows = () => [...list.querySelectorAll('tr[data-dirty="true"]')];
    const confirmDiscard = async () =>
      !dirtyRows().length ||
      admin.confirm({
        title: "放棄未保存變更",
        message: "還有未保存的成員角色變更，仍要繼續嗎？",
        confirmLabel: "仍要繼續",
        tone: "warning",
      });

    function populateRoleFilter() {
      if (!policyStore.policy || !roleSelect) return;
      fillSelect(roleSelect, [["", "全部角色"], ...policyStore.policy.roles.map((role) => [role.id, role.name])], roleSelect.value || applied.role);
    }

    const liftRestriction = new WeakMap(); // row -> show it without the restriction
    const saveButtons = new WeakMap();

    function invalidateRead() {
      // A list can replace only the edits the user agreed to discard.
      // Keep the page and filters that still describe the visible rows.
      ++generation;
      const pending = loadingPage || failedPage;
      if (!pending) return;
      const { query } = pending;
      loadingPage = failedPage = null;
      retry.hidden = true;
      if (queryInput.value.trim() === query.q && roleSelect.value === query.role) {
        queryInput.value = applied.q;
        roleSelect.value = applied.role;
      }
      if (!savingRow) setStatus(status, "");
    }

    function setSaving(value) {
      savingRow = value;
      // Rows can become dirty after the save started, even if it fails.
      for (const row of dirtyRows()) saveButtons.get(row).disabled = value;
    }

    function memberRow(item) {
      const roles = policyStore.policy.roles;
      const original = new Set(item.role_ids || []);
      const member = item.member || {};
      const memberID = member.id || "";
      const display = member.display_name || "未命名成員";
      const publicKey = member.public_key || "";
      const inputs = roles.map((role) => el("input", { type: "checkbox", name: "role", value: role.id, checked: original.has(role.id), "aria-label": `${display}：${role.name}` }));
      const boxes = inputs.map((input, index) => el("label", { class: "hk-check" }, input, el("span", {}, roles[index].name)));
      const save = button("保存", null, { size: "sm", ariaLabel: `保存 ${display} 的角色` });
      save.disabled = true;
      const del = button("刪除", () => openDeleteDialog(item), { variant: "danger", size: "sm", ariaLabel: `刪除成員 ${display}` });
      if (item.owner) {
        del.disabled = true;
        del.title = "部署設定綁定的站主無法刪除。";
      } else if (item.current) {
        del.disabled = true;
        del.title = "無法刪除目前登入中的自己。";
      } else if (item.restricted) {
        del.disabled = true;
        del.title = restrictedNote;
      }
      const titleNode = publicKey
        ? el("a", { class: "hk-cell-title hk-link", href: `/people/${encodeURIComponent(publicKey)}`, target: "_blank", rel: "noopener" }, display)
        : el("div", { class: "hk-cell-title" }, display);
      const headerChildren = [titleNode];
      if (item.owner) headerChildren.push(el("span", { class: "hk-badge hk-badge--accent", dataset: { memberOwner: "" } }, "站主"));
      if (item.current) headerChildren.push(el("span", { class: "hk-badge hk-badge--success", dataset: { memberCurrent: "" } }, "你"));
      const restrictedBadge = item.restricted ? el("span", { class: "hk-badge hk-badge--danger" }, "禁言中") : null;
      if (restrictedBadge) headerChildren.push(restrictedBadge);
      const identityParts = [];
      if (item.email) identityParts.push(item.email);
      const issuerLabel = shortIssuer(item.issuer);
      const subjectLabel = shortSubject(item.subject);
      if (issuerLabel || subjectLabel) identityParts.push([issuerLabel, subjectLabel].filter(Boolean).join(" · "));
      const statParts = [];
      if (item.post_count) statParts.push(`${item.post_count} 篇內容`);
      if (item.comment_count) statParts.push(`${item.comment_count} 則留言`);
      if (item.created_at) statParts.push(`加入於 ${admin.formatDate(item.created_at)}`);
      // The comment list only offers this beside a comment, and this member may
      // have none left. The row is changed in place to keep its unsaved roles.
      const unrestrict = item.restricted && admin.can("members.restrict")
        ? button("解除禁言", async () => {
          if (savingRow || deletingMember || !(await admin.confirm({ title: "解除禁言", message: `確定解除「${display}」的禁言？`, confirmLabel: "解除禁言" }))) return;
          unrestrict.disabled = true;
          try {
            await mutate(`/api/v1/admin/members/${encodeURIComponent(memberID)}/restriction`, { method: "DELETE" });
          } catch (error) {
            unrestrict.disabled = false;
            setStatus(status, memberErrorText(error), "error");
            return;
          }
          // Saving roles or reloading may have drawn this member again meanwhile.
          const shown = list.querySelector(`tr[data-member-id="${CSS.escape(memberID)}"]`);
          liftRestriction.get(shown)?.();
          // A list on its way may have been read before the restriction was lifted.
          if (loadingPage && await loadMembers(loadingPage.target, { announce: false, query: loadingPage.query }) === false) return;
          setStatus(status, "已解除禁言。", "saved");
        }, { size: "sm", ariaLabel: `解除 ${display} 的禁言` })
        : null;
      const actionBox = el("div", { class: "hk-row-actions" }, save, unrestrict, del);
      const row = el("tr", { dataset: { memberId: memberID } },
        el("td", { dataset: { label: "成員與帳號來源" } },
          el("div", { class: "hk-row" }, headerChildren),
          identityParts.length ? el("div", { class: "hk-cell-sub", title: item.subject || undefined }, identityParts.join(" · ")) : el("div", { class: "hk-cell-sub hk-muted" }, "未同步信箱（舊登入或尚未授權 email）"),
          statParts.length ? el("div", { class: "hk-cell-sub" }, statParts.join(" · ")) : null,
          el("div", { class: "hk-cell-sub hk-mono hk-muted" }, "ID: " + memberID),
          item.owner ? el("div", { class: "hk-cell-sub", dataset: { memberOwnerNote: "" } }, ownerNote) : null),
        el("td", { dataset: { label: "角色組" } }, el("div", { class: "hk-member-roles" }, boxes)),
        el("td", { class: "hk-col-actions", dataset: { label: "操作" } }, actionBox));
      if (unrestrict) {
        liftRestriction.set(row, () => {
          item.restricted = false;
          restrictedBadge.remove();
          if (!item.owner && !item.current) {
            del.disabled = false;
            del.removeAttribute("title");
          }
          // The button takes the focus with it, unless it has moved on by now.
          const focused = document.activeElement;
          unrestrict.remove();
          if (!focused || focused === document.body || focused === unrestrict) {
            status.tabIndex = -1;
            status.focus({ preventScroll: true });
          }
        });
      }
      const changed = () => {
        const checked = inputs.filter((input) => input.checked).map((input) => input.value);
        return checked.length !== original.size || checked.some((id) => !original.has(id));
      };
      const sync = () => {
        const value = changed();
        save.disabled = !value || savingRow;
        setDirty(row, value);
      };
      for (const input of inputs) input.addEventListener("change", () => {
        invalidateRead();
        sync();
      });
      saveButtons.set(row, save);
      save.addEventListener("click", () => saveRow(row, item, inputs, sync));
      return row;
    }

    async function loadMembers(target = page, { announce = true, query = applied } = {}) {
      const request = ++generation;
      loadingPage = { target, query };
      failedPage = null;
      if (announce) setStatus(status, "正在載入成員…", "loading");
      retry.hidden = true;
      try {
        if (!policyStore.policy) {
          await loadPolicy();
          populateRoleFilter();
        }
        const params = new URLSearchParams();
        if (query.q) params.set("q", query.q);
        if (query.role) params.set("role", query.role);
        params.set("page", String(target));
        const result = await api("/api/v1/admin/members?" + params);
        if (request !== generation) return null;
        if (!result || !Array.isArray(result.items)) throw new Error("成員清單暫時無法讀取。");
        // Role boxes follow the policy the server used; fetch it again if it moved on.
        const policyRevision = result.items.map((item) => item.policy_revision).find((value) => Number.isInteger(value));
        if (policyRevision && policyRevision !== policyStore.policy.revision) {
          await loadPolicy(true);
          if (request !== generation) return null;
        }
        const pageSize = result.page_size || 20;
        const total = result.total || 0;
        const pages = Math.max(1, Math.ceil(total / pageSize));
        if (!result.items.length && target > pages) return loadMembers(pages, { announce: false, query });
        applied = query;
        page = result.page || target;
        currentItems = result.items;
        const focused = list.contains(document.activeElement) ? document.activeElement.closest("tr")?.dataset.memberId : "";
        list.replaceChildren(...result.items.map(memberRow));
        admin.refreshUnsaved();
        if (focused) list.querySelector(`tr[data-member-id="${CSS.escape(focused)}"] input`)?.focus();
        if (wrap) wrap.hidden = !result.items.length;
        if (empty) empty.hidden = !!result.items.length;
        renderPager(pager, { page, pageSize, total, unit: "位", info, prev: previous, next, onPage: goTo });
        setStatus(status, "");
        everLoaded = true;
        return true;
      } catch (error) {
        if (request !== generation) return null;
        failedPage = loadingPage;
        setStatus(status, errorText(error, "成員清單暫時無法讀取。"), "error");
        retry.hidden = false;
        return false;
      } finally {
        if (request === generation) loadingPage = null;
      }
    }

    async function goTo(target) {
      if (savingRow || target < 1 || !(await confirmDiscard())) return;
      loadMembers(target);
    }

    async function saveRow(row, item, inputs, sync) {
      if (savingRow) return;
      const roleIDs = inputs.filter((input) => input.checked).map((input) => input.value);
      if (item.current && !item.owner) {
        const policyRoles = (policyStore.policy && policyStore.policy.roles) || [];
        const hasPerm = (perm) => roleIDs.some((id) => {
          const found = policyRoles.find((r) => r.id === id);
          return found && Array.isArray(found.permissions) && found.permissions.includes(perm);
        });
        if (!hasPerm("admin.access") || !hasPerm("roles.manage")) {
          const confirmed = await admin.confirm({
            title: "移除自身後臺權限",
            message: "這項變更會移除你自己目前的後臺存取或角色管理權限，儲存後可能無法再回到此頁面。確定繼續？",
            confirmLabel: "仍要移除並保存",
            tone: "danger",
          });
          if (!confirmed) return;
        }
      }
      if (savingRow || !list.contains(row)) return;
      invalidateRead();
      setSaving(true);
      for (const input of inputs) input.disabled = true;
      setStatus(status, "正在保存成員角色…", "saving");
      try {
        const saved = await mutate(`/api/v1/admin/members/${encodeURIComponent(item.member.id)}/roles`, { method: "PUT", body: { revision: item.revision, role_ids: roleIDs } });
        setDirty(row, false);
        // The committed revision must survive a skipped or failed refresh.
        // The save answer does not repeat the list's owner or restriction state.
        const fresh = saved && saved.member ? { ...item, ...saved, owner: item.owner, current: item.current, restricted: item.restricted } : { ...item, revision: item.revision + 1, role_ids: roleIDs };
        row.replaceWith(memberRow(fresh));
        const refreshed = dirtyRows().length ? true : await loadMembers(page, { announce: false });
        if (refreshed === false) setStatus(status, "成員角色已保存，但成員清單暫時無法更新，請重新載入。", "error");
        else setStatus(status, "成員角色已保存。", "saved");
        toast("成員角色已保存。", "success");
      } catch (error) {
        for (const input of inputs) input.disabled = false;
        sync();
        setStatus(status, memberErrorText(error), "error");
      } finally {
        setSaving(false);
      }
    }

    async function apply() {
      const query = queryInput.value.trim();
      const role = roleSelect.value;
      if (savingRow || !(await confirmDiscard())) {
        queryInput.value = applied.q;
        roleSelect.value = applied.role;
        return;
      }
      loadMembers(1, { query: { q: query, role } });
    }

    async function reload() {
      if (savingRow) return;
      if (failedPage) {
        // Changing any role invalidates this request, including an earlier
        // confirmation to discard the edits that existed when it began.
        const { target, query } = failedPage;
        queryInput.value = query.q;
        roleSelect.value = query.role;
        return loadMembers(target, { query });
      }
      if (dirtyRows().length) return;
      const request = generation;
      retry.hidden = true;
      if (!everLoaded) setStatus(status, "正在讀取成員…", "loading");
      try {
        await loadPolicy();
      } catch (error) {
        if (request !== generation) return;
        setStatus(status, errorText(error, "角色設定暫時無法讀取。"), "error");
        retry.hidden = false;
        return;
      }
      if (request !== generation) return;
      populateRoleFilter();
      await loadMembers(page, { announce: !everLoaded });
    }

    filters.addEventListener("submit", (event) => {
      event.preventDefault();
      clearTimeout(searchTimer);
      apply();
    });
    queryInput?.addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => {
        if (dirtyRows().length) return;
        apply();
      }, 300);
    });
    roleSelect?.addEventListener("change", apply);
    policyStore.listeners.add(populateRoleFilter);

    return {
      show: async () => {
        // Rows with unsaved role changes stay as they are until saved or discarded.
        if (dirtyRows().length || savingRow) return;
        await reload();
      },
    };
  }

  const controllers = new WeakMap();
  function controller(ctx, create) {
    let entry = controllers.get(ctx.root);
    if (!entry) {
      entry = create(ctx);
      controllers.set(ctx.root, entry);
    }
    return entry;
  }

  admin.registerView("roles/groups", {
    init: (ctx) => { controller(ctx, initGroups); },
    show: (ctx) => controller(ctx, initGroups).show(),
  });
  admin.registerView("roles/members", {
    init: (ctx) => { controller(ctx, initMembers); },
    show: (ctx) => controller(ctx, initMembers).show(),
  });
})();
