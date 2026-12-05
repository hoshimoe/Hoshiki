# 模組註冊與獨立資料

Hoshiki 把功能模組與資料庫供應者分開。`modules` 管理可信任模組的註冊與依賴；`moduledata` 提供與 SQL 無關的通用資料介面；`modules/friends` 擁有友鏈模型、驗證、排序及 CRUD。新增資料模組不需要向核心 `storage.Repository` 添加一組專用方法，也不需要取得資料庫連線。

模組也可登記帶權限的查詢／命令、持久事件與啟停 hooks，見 [模組執行期介面](module-runtime.md)。

管理介面可透過公開 `adminui` 宣告導覽、畫面、模板及靜態資產，見 [後臺擴充](admin-extensions.md)。

模組也可宣告自己的[權限 ID 與標題](module-permissions.md)，由內建角色系統指派。停用後保留角色中的原授權，但不再生效。

內容短碼的 JSON 插件仍是宣告式插件，見 [plugins.md](plugins.md)。它不執行任意程式，也不因宣告插件就取得資料權限。具有程式邏輯的資料模組由部署者在 Go 組裝中註冊。

## 註冊與生命週期

`app.Components.Modules` 接受 `modules.Registration`。每項包含 ID、名稱、程式版本、依賴 ID、資料版本和資料集定義。ID 必須唯一，資料命名空間 ID 必須與模組 ID 相同；重複 ID、缺失依賴及循環依賴會在接觸資料前拒絕。核心依依賴順序初始化。

```go
registration := modules.Registration{
    Manifest: modules.Manifest{
        ID: "notes", Name: "筆記", Version: "1.0.0",
        Data: moduledata.Definition{
            ID: "notes", Version: 1,
            Collections: []moduledata.Collection{
                {Name: "items", Indexes: []string{"owner", "category"}},
            },
        },
    },
    Migrate: func(tx moduledata.Tx, oldVersion int) error {
        // 初次初始化為 0。升版時在此轉換既有文件與索引。
        return nil
    },
}
components.Modules = append(components.Modules, registration)
```

`hoshiki init` 及組裝 API `app.Initialize` 明確執行遷移。正常服務啟動只以 `OpenModule` 核對資料版本，未初始化或不相容時拒絕啟動，不在請求中執行 DDL 或默默升級。程式版本與資料版本獨立；資料定義變更須增加資料版本，不接受降版。同一版本的相同定義重跑不執行遷移 callback。

每個模組遷移各自具有交易，失敗會回滾該命名空間。若前面的依賴已成功遷移，結果保留，修正後重跑會跳過已完成版本。新增索引須在 callback 回填每份文件；移除仍有資料的資料集會拒絕，應先在前一版本搬移或清空。callback 只能使用收到的交易介面，不重入同一儲存庫。

內建友鏈預設啟用。`app.Components.DisabledModules` 可明確停用已註冊的模組；必須使用已知 ID，停用依賴後不能留下仍依賴它的模組。停用只移除執行期可用性，不刪資料；友鏈停用時也不掛載其 API 與管理分頁。再次啟用相同版本會讀回原有資料。

管理後臺「設定與工具 → 模組」顯示已啟用模組、版本及資料集；需要 `settings.manage`。安裝、遷移與停用仍由部署組裝決定，瀏覽器不能任意註冊程式。`GET /api/v1/admin/modules` 只回傳宣告資訊，不回傳文件或交易內容。

## 通用儲存契約

`moduledata.Provider.OpenModule` 回傳綁定單一模組定義的 `Namespace`。呼叫端只能選擇該定義宣告的 collection／index，無法透過介面指定其他模組名稱或 SQL。

- `Get`、`List` 讀取文件。`View` 在同一一致快照內組合多次讀取；其交易拒絕寫入。
- `Update` 在同一交易內組合讀寫與 JSON 結果；任何錯誤，包括結果不是有效 JSON，都回滾。
- `Put` 的 expected=0 僅可新增；正數必須等於目前資料修訂。`Delete` 必須傳目前修訂。刪除保留版本墓碑，同 ID 再建立不會使過時版本重新有效。
- 冪等識別為命名空間、actor、operation、key；相同識別與逐 byte 相同 JSON payload 回傳原結果而不重跑 callback。不同 payload 衝突。未成功交易不占用重試鍵。
- `List` 的 filters 為已宣告索引的精確匹配，先篩選、計算 total，再分頁；索引與 ID 使用區分大小寫的位元組順序。`OrderBy` 可為索引名稱，預設按 ID；同值以 ID 升序打破平手。
- 每筆文件必須提供所有宣告索引的值，可為空字串。JSON 文件、payload 與結果各限 1 MiB；每模組最多 32 個資料集、每集 16 個索引；索引值最多 512 bytes。List 每頁 1–100 筆、offset 0–1,000,000。
- 交易介面只在 callback 期間有效，限單一 goroutine 使用。SQL 的 `BindSQL` 仍由外層呼叫端提交，內部寫入使用 savepoint。

授權與公開欄位投影由模組的領域 API 決定；持有 Namespace 的可信任程式可讀寫該模組資料，因此不可把它直接當匿名瀏覽器 CRUD API。SQLite、PostgreSQL、MySQL 使用相同契約與測試；各模組共用資料庫的交易設施，但資料以命名空間隔離，不必各開一份資料庫。

## 友鏈遷移與相容

友鏈使用 `friends` 命名空間、`links` 資料集。舊 `friends` SQL 表只保留為遷移來源，新 CRUD 只寫通用模組表。首次遷移在單一交易內保留 ID、領域修訂、原建立／更新時間、隱藏狀態、RSS、卡片與私人 legacy metadata，同時移轉舊操作的冪等結果。重跑 `init` 不用舊表覆蓋新修改，也不使刪除項目復活。

原 `storage.Friend` 等型別及 SQL 友鏈方法保持相容；友鏈能力已從必要 `Repository` 移到選用的 `FriendRepository`，外部核心供應者不需為未啟用友鏈實作空方法。友鏈管理仍沿用 `links.manage`，友人帳設定沿用閱讀偏好權限。

## 備份、匯出與復原

原生資料庫備份保留所有模組資料、索引、墓碑與冪等結果。私人可攜內容匯出新增 `modules`，包含資料定義、文件、修訂與墓碑；不重播歷史操作結果。未啟用模組的資料也會保存。公開內容匯出不含通用模組資料。

友鏈沿用既有 `friends` 可攜投影及隱私過濾，避免同一份資料出現在兩個來源。匯入通用模組資料不執行插件程式；定義須相容，已存在而不同的記錄會報衝突，整筆匯入回滾，不覆蓋較新資料。恢復後要先安裝相容模組再啟用。
