# 模組操作、事件與生命週期

`modules.Registration` 在資料宣告之外，提供 `Operations`、`Events` 與 `Start`。核心負責註冊驗證、身分與權限檢查、HTTP 傳輸、交易和停止順序；模組處理自己的資料規則。介面由公開的 `moduleapi`、`moduledata`、`modules` 套件組成。

## 查詢與命令

操作的 `Kind` 為 `moduleapi.Query` 或 `moduleapi.Command`。查詢在一致的唯讀交易執行，`Put`、`Delete` 與發出事件都會被拒絕。命令由同一個 `Namespace.Update` 包含資料、事件及冪等結果，任何一部分失敗都會回滾。

```go
registration.Operations = []moduleapi.Operation{{
    Descriptor: moduleapi.Descriptor{
        Name: "save", Title: "保存筆記", Kind: moduleapi.Command,
        Access: moduleapi.Access{Admin: true, Permission: "settings.manage"},
        Emits: []string{"note.saved"},
    },
    Handle: func(ctx context.Context, call moduleapi.Call) (json.RawMessage, error) {
        var input struct {
            ID string `json:"id"`
            Revision int64 `json:"revision"`
            Text string `json:"text"`
        }
        if err := moduleapi.Decode(call.Input, &input); err != nil { return nil, err }
        document, err := moduleapi.Result(input)
        if err != nil { return nil, err }
        record, err := call.Data.Put("items", moduledata.Record{
            ID: input.ID, Data: document,
        }, input.Revision)
        if err != nil { return nil, err }
        if err := call.Emit("note.saved", map[string]any{
            "id": record.ID, "revision": record.Revision,
        }); err != nil { return nil, err }
        return moduleapi.Result(record)
    },
}}
```

資料集與索引需先在 `registration.Manifest.Data` 宣告。範例的 `items` 沒有索引；有索引的資料集仍須為每個索引提供值。`moduleapi.Decode` 拒絕未知欄位及多餘 JSON，`moduleapi.Result` 檢查可編碼性與大小。一般資料規則仍由模組驗證。

`Access.Public` 只可用於查詢。一般操作要求登入；`Admin` 額外要求 `admin.access`，`Permission` 要求指定的站內權限。內建友鏈沿用 `links.manage`。角色管理沿用現有權限目錄；組裝者也可讓自己的身分／角色供應者提供自訂權限。設定檔認定的站主保有恢復權。公開查詢收到的 Principal 為空，避免依 cookie 意外回傳私人結果。

HTTP 層從已驗證且已套用站內角色的身分建立 Principal，請求不能指定 actor、permissions 或 Owner。宿主直接呼叫 `app.Runtime.CallModule` 或 `modules.Runtime.Call` 時，須自行提供可信任的 Principal。

`Prepare` 可驗證並正規化輸入，再用正規化後的 JSON 計算冪等識別。它必須是純轉換，不寫資料或發出外部請求。預設 receipt 名稱為 `operation.<name>`；`Receipt` 可保留舊介面的識別，註冊時拒絕重複 receipt。內建友鏈的新舊 API 共用輸入正規化、交易邏輯及 receipt，因此同一個重試鍵跨入口仍只寫一次。

每模組最多 64 項操作，輸入與結果各限 1 MiB。命令的冪等鍵限 8–160 bytes。handler 只在交易 callback 內使用 `call.Data`；相同 context 內再次呼叫操作或事件來源會明確拒絕，避免重入資料交易。網路請求、寄信或其他外部副作用應交給事件消費者，避免資料庫重試造成重複效果。handler panic 或無效結果會回滾並回傳服務端錯誤，不傳出 panic 內容。

## HTTP API v1

| 路徑 | 方法 | 用途 |
| --- | --- | --- |
| `/api/v1/modules/{id}` | GET | 只列出目前身分可用的操作／事件權限，不傳回資料集內容 |
| `/api/v1/modules/{id}/operations/{name}` | GET | 執行已宣告查詢；`input` query parameter 為 JSON，最多 8 KiB |
| 同上 | POST | 執行命令；body 為 `{"input": ...}`，須有 `Idempotency-Key`、有效 Origin 與 CSRF |
| `/api/v1/modules/{id}/events?after=0&limit=50` | GET | 依模組宣告的私人事件權限讀取事件頁 |

成功回應包含 `api_version: 1`。操作結果位於 `result`，事件頁為 `items` 與 `next`。查詢不能以 POST 執行，命令不能以 GET 執行；重複／未知 query parameter、未知 JSON 欄位與超限輸入會拒絕。模組回應不使用公開快取。未登入為 401，權限或 CSRF 不符為 403，修訂／冪等衝突為 409，輸入不合法為 422，停止中、未初始化或缺少能力為 503。

內建友鏈提供 `summary`、`get`、`list`、`create`、`update`、`delete`。`summary` 為公開可見數量，其餘沿用後臺與友鏈管理權限。新增範例：

```json
{"input":{"name":"範例站點","url":"https://example.org/","visible":true}}
```

更新輸入為 `{"input":{"id":"...","revision":1,"input":{...友鏈欄位...}}}`；刪除輸入為 `{"input":{"id":"...","revision":2}}`。現有 `/api/v1/admin/links` 入口保持相容。

唯讀發布 runtime 只允許已宣告為公開的查詢；它不執行模組啟動 hooks，也拒絕命令與私人事件 API。

## 持久事件

`moduledata.EventWriter` 與 `EventReader` 是新增的選用能力，不改變既有 `Tx`／`Namespace` 介面。SQL 供應者把事件、文件修改、事件序號及冪等結果放在同一交易。回滾不消耗序號，成功命令的重播不再產生事件。`Emits` 是操作允許發出的 topic 清單；未宣告 topic 會拒絕。沒有事件能力的舊供應者可維持既有 CRUD；需要事件的操作會明確回傳能力不可用。

事件按命名空間隔離，含 `sequence`、`topic`、`data`、`actor`、`operation`、`created_at`。序號是提交順序，不依時鐘排序。topic 限小寫識別、點與連字號，最多 96 bytes；每筆 payload 最多 64 KiB，每個命令最多 64 筆事件。事件 payload 由模組控制，應保存完成後的事實與必要 ID；內建事件為 `friend.created`、`friend.updated`、`friend.deleted`，只含 ID、修訂及可見性。

升級時先明確執行 `hoshiki init` 建立事件表，再啟動服務；正常啟動不執行 DDL。事件從支援此能力的新操作開始記錄，不補造歷史事件。單份可攜快照的通用文件與事件各有合計 100,000 筆的匯出／匯入上限；超出會失敗，不截斷日誌。完整原生資料庫備份不受此投影上限影響。

消費者使用 `Events(ctx, after, limit)`，在整頁處理成功後才保存 `next`。重試可能再次讀到同一事件，消費者應以模組 ID＋sequence 去重。這是可恢復的游標讀取介面，沒有隱式執行遠端 webhook。私人可攜匯出保存完整日誌與序號，還原不發出新事件；拒絕缺號、倒序、重複、游標倒退或覆寫既有事件。友鏈資料仍由既有 `Friends[]` 投影還原，事件使用獨立的 event-only 模組項目；公開匯出不含事件。

## 啟動、相依能力與停止

`Start(ctx, services)` 依依賴順序執行，返回 `Stop`。啟動 ctx 只約束初始化；背景工作使用 `services.Context`，它在 runtime 關閉時取消。任一 hook 失敗會取消 lifetime，並按反向順序清理已啟動的 hooks。`Stop` 應取消並等待自己的工作結束，遵守清理期限。

`services.Data` 只屬於本模組。`services.Actions` 只能呼叫本模組或 `Manifest.Requires` 直接宣告的依賴，且仍須提供通過權限檢查的 Principal。`services.EventSource(id)` 只開放相同範圍的唯讀事件來源；它不暴露依賴模組的可寫 Namespace。事件來源可在初始化時讀取；操作需等所有 hooks 成功啟動後才開放。

關閉時拒絕新操作，取消進行中的操作並等其交易結束，再反向停止 hooks。宿主只在關閉成功後釋放資料供應者。這些都是可信任的編譯期 Go 擴充；宣告式短碼插件的使用方式仍見 [plugins.md](plugins.md)。
