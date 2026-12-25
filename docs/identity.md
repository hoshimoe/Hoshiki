# 身分介面

HTTP 與內容模組依賴公開的 `github.com/hoshimoe/hoshiki/identity.Service`，可替換登入實作。內建 OIDC adapter 可接符合所需能力的身分供應者。`app.Identity` 與 `app.IdentityService` 保留為相同型別的別名，既有組裝程式無需變更。

介面提供 `Login`、`Callback`、`Logout`、`Current`、`CheckCSRF` 與 `Enabled`。`Current` 回傳穩定的 provider namespace、subject、站內 member ID、顯示名稱及會話 CSRF 資料。要求 fresh 時，實作需重新確認供應者的授權有效性；暫時故障與已撤銷身分分別回傳對應錯誤。

外部模組只需匯入公開的 `identity`、`app` 與 `storage` 套件，透過 `app.Components.Identity` 注入實作，不依賴 `internal/auth` 或任何私有模組。身分供應者以穩定的 namespace／subject 呼叫儲存的 `ResolveMember`，取得對應的站內 member ID；不要以顯示名稱或 Email 代替。實作須支援並行請求，並遵守請求 context 的取消與期限。

`Current` 與 `CheckCSRF` 的錯誤契約使用公開 sentinel，可用 `%w` 包裝，呼叫端以 `errors.Is` 分類：

| 錯誤 | 使用時機 | HTTP 行為 |
| --- | --- | --- |
| `identity.ErrUnauthenticated` | 沒有會話、會話失效或已撤銷 | 管理頁導向登入；管理 API 回 401；`/api/v1/me` 回匿名狀態 |
| `identity.ErrUnavailable` | 無法確認上游登入狀態、供應者暫時故障 | 回 503，保留故障與未登入的區別 |
| `identity.ErrCSRF` | `CheckCSRF` 的來源或會話綁定驗證失敗 | 寫入回 403 |

不要重新建立只有相同文字的 `errors.New`，否則無法辨認為同一 sentinel。除 `ErrUnauthenticated` 外的 `Current` 錯誤一律作暫時不可用處理，錯誤細節不回傳瀏覽器。`CheckCSRF` 必須檢查請求來源與目前會話的防偽資料；`Login`、`Callback` 與 `Logout` 自行完成其 HTTP 回應、驗證站內返回目的地及保護供應者秘密。

平台由設定中的 provider namespace／subject 綁定判斷管理員權限。替代 adapter 回傳的角色旗標無法自行授予管理權限。識別與權限分開，顯示名稱和 Email 不作身分主鍵。

登入頁位於 `/login`，以原生導覽連結進入既有 OIDC 流程，不需要 JavaScript。設定 `oidc.display_name`（例如 `Hoshi ID`）時按鈕顯示「前往 Hoshi ID 登入」，並於按鈕下方說明「本站使用 Hoshi ID 提供身分認證服務，您即將前往 Hoshi ID 登入與註冊。」；未設定時改用 `oidc.issuer` 主機名稱，若皆未設定則使用通用文案「前往登入」。一般登入預設完成後前往 `/settings`；`/login?return=...` 可帶回站內原頁與段落。外部網址、協定相對網址及無效路徑不會成為登入目的地，登入頁與驗證端點也不會成為循環返回目標。Hoshiki 不收取或保存登入密碼。


取消或未完成 OIDC 驗證時返回 `/login`，只保留安全的站內目的地與通用重試訊息，不呈現供應者的錯誤描述或帳號細節。登入頁使用 `noindex`、`private, no-store` 和 `no-referrer`，不載入第三方統計。未設定 OIDC 時登入頁顯示暫未開放，仍不揭露管理入口。

## 登入狀態的長度

`session_idle_minutes` 是閒置上限：超過這段時間沒有任何請求就需要重新登入；`session_absolute_hours` 是自登入起的絕對上限，兩者先到者為準。預設為閒置 7 天（10080 分鐘）與 30 天（720 小時），可設定的最大值為閒置 30 天（43200 分鐘）與 90 天（2160 小時）。登入 cookie 的保存期限等於絕對上限。

本站 session 變長不會略過供應者的撤銷：每個管理請求仍會在存取權杖過期時以 refresh token 換新，並向供應者 introspect；供應者撤銷授權或 refresh token 過期時，本站 session 立即失效，需重新登入。因此實際可維持的長度同時受供應者的 refresh token 期限約束。修改設定後重新檢查並重啟服務，既有 session 的絕對期限仍沿用建立時的值。

登出由防 CSRF 的 `POST /auth/logout` 執行：先刪除本站 session，再以 RFC 7009 向供應者撤銷該 session 的 refresh token 與 access token。供應者在 discovery 宣告 `end_session_endpoint` 時，回應帶 `end_session_url`，瀏覽器接著前往供應者結束它自己的登入狀態（OpenID Connect RP-Initiated Logout），再由 `/auth/logged-out` 轉回登出前的頁面；登入流程與管理頁不會成為返回目標，改回首頁。只清本站 cookie 時供應者的登入狀態還在，同一瀏覽器的下一個人點登入就會直接以前一人身分進入，所以登出包含這一步。

供應者沒有宣告這兩個端點、或端點不在 issuer 的主機上時，登出只結束本站。撤銷失敗或供應者無法連線不會保留本站 session。這仍不是全平台登出：其他產品各自建立的 session 不受影響。向供應者登記 client 時，回呼為 `<public_url>/auth/callback`，登出回跳為 `<public_url>/auth/logged-out`。

OIDC adapter 的 issuer、client ID、scopes、顯示名稱與秘密均由設定提供；核心程式不預設任何特定供應者的名稱，Hoshi ID 可作為其中一個供應者。

未登入時 `/admin` 導向 `/login?return=/admin`，管理 API 回傳 401；已登入但缺少所需權限回傳 403。身分服務暫時不可用時回傳 503。角色來自站內儲存，OIDC 提供者送來的角色旗標不授予站內權限。

角色 ID、名稱和權限可自訂，帳號可加入多組。管理入口權限 `admin.access` 獨立於內容及網站管理權限，僅有入口權限不能呼叫其他管理 API。預設管理員擁有所有權限；版主可審核、封禁及進入後臺；一般成員可留言與回覆；無權限組不可發文或回覆。`entries.edit_own` 限於自己的內容與修訂，`entries.edit_all` 才能檢視其他草稿，`entries.publish` 控制公開狀態。

角色與成員指派使用版本號與冪等鍵，衝突須重載再保存。動態角色不允許刪除最後一位有效的角色管理者；設定檔的 issuer/subject 站主綁定及已驗證的 setup 站主是獨立恢復途徑。私人備份保留角色與指派，公開備份省略。自訂儲存模組需實作 `storage.AccessRepository` 才能管理角色；舊模組不會自動取得新權限。
