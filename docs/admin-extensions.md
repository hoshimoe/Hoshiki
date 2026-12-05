# 模組的後臺擴充介面

`adminui` 是公開的 Go 套件。模組可在 `modules.Registration.Admin` 宣告管理導覽、畫面、模板、JavaScript、CSS 和其他靜態資產，透過 `app.Components.Modules` 接入現有後臺，不需要匯入 `internal/web`。內建友鏈也使用同一介面，原始資產位於 `modules/friends/admin`。

## 宣告畫面

```go
registration.Admin = &adminui.Contribution{
    Templates: `{{define "module.notes.list"}}<h1>筆記</h1><div id="notes-items"></div>{{end}}`,
    Assets: []adminui.Asset{
        {Name: "admin.js", Data: notesScript},
        {Name: "admin.css", Data: notesStyles},
    },
    Sections: []adminui.Section{{
        ID: "notes", Label: "筆記", Order: 70,
        Permissions: []string{"notes.read"},
        Scripts: []string{"admin.js"}, Styles: []string{"admin.css"},
        Views: []adminui.View{{
            ID: "list", Label: "筆記列表", Template: "module.notes.list",
        }},
    }},
}
```

`notesScript`／`notesStyles` 可由模組自己的 `go:embed` 取得。這是可信任的編譯期擴充；模組 JavaScript 與同站後臺具有相同權限，不能安裝不受信任的程式。

Section ID 在整個後臺唯一，核心既有區域保留；畫面 ID 在區域內唯一。上述網址為 `/admin#/notes/list`。同一區域按 `Order` 排序，同值按 ID 排序。`Hidden` 畫面可由路由開啟但不列入子導覽。

區域與畫面的 `Permissions` 為「任一權限符合」。畫面沒有填寫時繼承區域權限；兩者都沒有權限會拒絕註冊。進入後臺仍須有 `admin.access`。模組自己的權限須一起在 manifest 宣告，詳見[模組權限](module-permissions.md)。伺服器先依身分裁切畫面，瀏覽器的顯示控制不代替操作 API 的授權。

## 模板與資產邊界

每個模組的模板分開解析，名稱必須以 `module.<模組 ID>.` 開頭；不能覆蓋核心或其他模組模板，也不能呼叫未提供的模板片段。模板收到 `adminui.Context`：`SiteTitle`、`DisplayName`、`MemberID`、`ModuleID`、`Permissions`。查詢資料由受權限保護的操作 API 取得，模板不會收到資料庫、秘密或登入 token。

註冊時複製宣告與資產 bytes，之後改動原 slice 不會影響執行中的模組。每模組最多 16 區域、每區域 32 畫面、64 份資產；模板 256 KiB、單資產 2 MiB、資產合計 8 MiB。資產名稱須是乾淨相對路徑，不能含 `..`、查詢字串或外部 URL；支援 JS、CSS、JSON、常見圖片和 WOFF2。引用的 JS／CSS 必須存在且格式相符。

核心從 `/assets/modules/<ID>/<檔名>` 提供資產，使用正確 MIME 與 `nosniff`，沒有目錄列表。只有可進入該模組管理畫面的登入者能讀取，回應使用 `private, no-store`。停用模組後移除畫面、資產及操作入口，資料與角色中的既有授權保留。舊 `/assets/admin-links.js` 相容網址仍提供內建友鏈腳本。

CSS 建議限制在 `[data-admin-module="notes"]` 內，DOM ID 使用模組前綴，避免其他畫面樣式與元素名稱互相影響。可沿用 `hk-card`、`hk-btn`、`hk-field` 等管理介面樣式。

## 瀏覽器介面 v1

模組腳本執行前，核心載入 `window.HoshikiModules`，其 `version` 為 1。`forModule(ID)` 返回固定模組範圍的客戶端：

```js
const notes = HoshikiModules.forModule("notes");
const { el, setStatus } = HoshikiModules.ui;
notes.registerView("notes/list", {
  async init({ root }) {
    const result = await notes.query("list", { page: 1 });
    root.querySelector("#notes-items").replaceChildren(
      ...result.items.map(item => el("p", {}, item.title))
    );
  },
});
```

`registerView(route, handlers)` 只能註冊伺服器已授予該模組的畫面；未授權而不存在的畫面回傳 `false`，嘗試接管其他模組畫面會拒絕。沿用現有路由的 `init`、`show`、`hide`、`canLeave` 生命週期與 `{root, ...}` context。

| 方法 | 行為 |
| --- | --- |
| `catalog({signal})` | 讀取目前身分可用的模組操作 |
| `query(name, input, {signal})` | GET 查詢，返回 `result`，JSON 輸入最多 8 KiB |
| `command(name, input, {key, signal})` | POST 命令，返回 `result`，要求明確且穩定的重試鍵 |
| `events(after, limit, {signal})` | 讀取私人事件頁，返回 `{api_version, items, next, ...}` |

命令沿用核心的 CSRF、Cookie 與登入過期處理。相同操作因網路失敗重試時，保留原 `key` 和輸入；新操作使用新鍵。客戶端不會隱式重送命令，也不替消費者保存事件游標。錯誤保留 HTTP `status` 與對使用者顯示的訊息。

`HoshikiModules.ui` 提供 `el`、`button`、`setStatus`、`toast`、`can`、`canAny`、`setDirty`、`hasUnsaved`、`renderPager`、`emptyState`、`formatDate`、`formatDateTime`。用 `setDirty(form, true/false)` 接入離開確認與未保存提示。API 回傳文字應使用 `el`／`textContent` 呈現，不插入未清洗 HTML。
