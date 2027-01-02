# 儲存與應用組裝

功能模組的命名空間、交易、資料版本及備份契約見 [模組註冊與獨立資料](modules.md)。`moduledata.Provider` 是選用的通用資料能力；核心 `Repository` 不再要求友鏈專用 CRUD，友鏈可由 `FriendRepository` 相容供應者或內建模組提供。

獨立版預設 SQLite，可選 PostgreSQL 或 MySQL。核心使用自己的文章、留言、登入狀態及通知介面，不依賴部署平臺的 SDK。

## 資料庫

`database_driver` 接受 `sqlite`、`postgres`、`mysql`。省略時沿用 SQLite，資料檔由 `database_path` 指定，且要求 `single_node: true`。PostgreSQL 與 MySQL 的完整連線字串放在秘密檔的 `database_dsn`，不放一般設定、命令列或日誌。

```yaml
# config.yaml
database_driver: postgres
single_node: true
media_dir: /var/lib/site/media
```

```yaml
# secrets.yaml (0600)
database_dsn: "postgres://site:password@localhost/site?sslmode=verify-full"
```

MySQL 使用驅動程式的 DSN 格式，例如 `site:password@tcp(localhost:3306)/site`；正式跨主機連線需配置可信 TLS。資料庫需預先建立，初始化帳戶須有建立與更新該站 schema 的權限。不同站點使用不同資料庫，不能共用同一組表。

`init` 明確執行遷移；服務啟動不自動更動 schema。新欄位由舊修訂 JSON 回填，已發布版本與工作草稿維持分離。SQL 後端以資料庫鎖列保護寫交易，不以單一行程的連線數代替跨行程一致性。

原生 `backup`／`restore` 保留 SQLite 檔案格式。PostgreSQL、MySQL 及外部後端使用各自的原生一致備份與還原工具；`export` 提供跨後端的公開／私人內容匯出，並非完整資料庫備份，不包含登入或通知偏好。媒體仍位於 `media_dir`，須與資料庫一併納入備份。使用遠端資料庫不代表本機媒體已成為可跨節點共用的儲存。

## 自訂組裝

公開的 `app` 套件提供 `Run`、`New`、`Serve`，`storage.Repository` 定義儲存操作，`authstate.Store` 定義加密登入狀態的持久化，`notification.Sender` 定義寄送行為。

獨立組裝模組依賴公開核心，透過 `app.Factory` 提供 `app.Components`。外部儲存設定為 `database_driver: external`，外部寄信設定為 `notify.transport: external`。缺少供應者時明確拒絕啟動，不會退回 SQLite 或 SMTP。

組裝可透過 `app.CommandOptions.LoadConfig` 從同一對受管設定／秘密檔讀取核心與供應者設定，避免額外設定未納入部署驗證。載入器接收 CLI 實際選定的兩個路徑，須自行執行檔案大小、格式、未知欄位、秘密檔權限及預設值處理，只做本機讀取。回傳的核心設定仍會經 `Config.Validate` 與組裝的 `Validate`，之後才建立 provider；`check-config` 不建立 provider。省略載入器時沿用獨立版的既有行為。

儲存實作須保持每項操作的完整交易、修訂條件更新及冪等語意。`ExportSnapshot` 必須讀取一致快照；登入流程的消耗與權杖替換須跨行程原子執行。`PublishEntry` 須在同一交易內確認原文與譯文呈現的站內圖片與連結仍有媒體記錄（程式碼範例中的網址不算），缺少時回傳 `storage.MediaMissingError` 且不改變文章；存稿後才恢復的媒體須補進該版本的引用，否則讀者讀不到。儲存層不知道本站網址，以完整網址引用的檔案與實體檔是否完整由網站程序檢查。`storage.BindSQL` 只在外層交易內建立 savepoint，不替組裝者提交；寫入的外層交易使用 READ COMMITTED，或由組裝者處理更高隔離層級的序列化重試。

供應者的通訊格式、憑證、測試資料及發行檔由各組裝模組管理，不進核心。公開發行版應能在沒有任何私有依賴的環境獨立建置。

`python tools/check-public-boundary.py` 核對獨立版依賴是否都在已審查的公開模組清單；建置後可加 `--binary <檔案>`。供應者專用的協議／歷史掃描規則留在其非公開模組，避免檢查器本身帶回私有協議資訊。原始規劃資料含部署平臺內部引用，已移出發行來源保留；未來公開 Git 倉庫前仍須處理歷史，不以目前工作樹檢查取代歷史審查。

## 角色與管理查詢能力

基礎 `Repository` 與 `ListOptions` 保持原有協議形狀。新增能力透過獨立介面宣告：

- `AccessRepository`：角色定義、預設組及成員的多組指派。變更需在同一站點寫鎖內檢查授權、版本、冪等鍵與最後管理者；角色資料只納入私人備份。
- `AuthorEntryRepository`：在資料庫先按作者過濾，再計算總數及分頁。缺少此能力的模組不能為僅有自身文章權限的帳號列出草稿。
- `AdminQueryRepository`：留言狀態／文章及媒體類型的篩選、排序、計數和分頁。模組未實作時，篩選請求回傳不可用，不會先切頁再過濾。
- `RevisionRepository`：`ListRevisions` 只回傳修訂摘要與總數，先依文章限制再分頁，按建立時間及 ID 由新到舊排序；`Revision` 以文章 ID 和修訂 ID 一起讀取完整修訂，不可只按修訂 ID 查詢。摘要不載入正文；頁碼限制為 1–1,000,000、每頁最多 100 筆，超出最後一頁回傳空陣列並保留總數。找不到文章或該文章的修訂時回 `storage.ErrNotFound`。

SQL 實作支援 SQLite、PostgreSQL 及 MySQL。舊外部模組仍可供原本的站主操作與公開閱讀；動態角色與作者列表須明確實作對應能力後才開放，不能把舊版忽略的欄位當成有效權限限制。

## 修訂歷史

`GET /api/v1/entries/{id}/revisions?page=1&limit=20` 回傳 `items`、`total`、`page`、`page_size` 和 `complete`；`GET /api/v1/entries/{id}/revisions/{revision}` 讀取單筆完整修訂。管理端的 `/api/v1/admin/entries/...` 提供相同入口。兩者沿用文章所有權與編輯權限，回應不可公開快取。

編輯器以 `GET /api/v1/admin/entries/{id}?revision_history=paged` 一次取得工作稿、第一頁摘要及 `revision_history` 分頁資訊。省略參數時保留原有完整修訂陣列回應，`Repository.Revisions` 的最近 200 筆行為也保持相容。未實作新能力的供應者會在原有可用歷史內分頁，並回傳 `complete: false`，介面會說明只提供部分歷史。

還原任一修訂會建立新的工作修訂，不直接修改公開版本；仍須傳入目前版本號與冪等鍵，並檢查網址是否被其他文章或轉址占用。垃圾桶還原的媒體授權會直接讀取實際公開修訂，支援超過 200 筆後仍保留的公開版本。
