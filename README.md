# Hoshiki 星記

Hoshiki 是 Hoshi 的個人部落格，使用 Go、SQLite 與伺服器端 HTML。正式服務只需要一個執行檔，CSS 與原生 JavaScript 隨執行檔內嵌。Windows 開發與 Debian 13 amd64 部署使用相同的 pure-Go SQLite driver。

單一行程持有資料庫旁的排他鎖。已發佈版本與工作草稿各自保存，SQLite 使用 WAL、FULL 同步、外鍵與 revision 條件更新。部署維護允許短暫停服。

公開版面使用可切換主題，內建 Celestia、Lumen、Paper 與 Midnight，支援日間、夜間與跟隨系統，亦可安裝自己的模板和資源。目錄格式與切換方式見 [主題說明](docs/themes.md)，共用的視覺語言見 [視覺說明](docs/visual.md)。

後臺可搜尋標題或內文，依文章／獨立頁面、分類及發佈狀態篩選，並在編輯器開啟內容預覽。新增獨立頁面和新增文章並列，沿用草稿、修訂、發佈與還原流程。內建首頁、歸檔、友鏈、關於、分類／板塊、寬版與封面頁模板，也可使用主題提供的自訂模板，選擇隨修訂保存。可透過部署管理的 [內容外掛](docs/plugins.md) 提供可在編輯器插入的短碼。

修訂歷史每頁顯示 20 筆摘要，可翻閱及還原早期版本，獨立版不受舊介面最近 200 筆的限制。還原建立新的工作稿，發佈後才更新公開內容；完整修訂可透過具文章權限驗證的 API 單筆讀取，詳見[修訂介面](docs/storage-modules.md#修訂歷史)。

公開內容預設使用[前端搜尋](docs/search.md)：開始搜尋時才下載公開版本的壓縮索引，由瀏覽器執行中文、短字及字面子字串查詢與命中標示。索引涵蓋已發佈的公開文章與獨立公開內容頁（排除首頁／歸檔／板塊等集合殼層頁），發佈與撤文同步更新索引，公開查詢不執行正文 SQL；後臺搜尋維持原有授權與查詢流程。

功能模組透過[公開註冊與資料介面](docs/modules.md)宣告依賴、資料集與版本，使用獨立命名空間、交易、修訂條件更新及冪等重試。友鏈已移到 `modules/friends`，由通用 `moduledata` 存取資料；模組資料納入私人匯出，停用時保留。

模組也可註冊[查詢、命令、持久事件與啟停 hooks](docs/module-runtime.md)。核心提供權限、CSRF、傳輸、交易與重試邊界；事件和資料一起提交，支援游標讀取及私人備份還原。

模組可用[公開後臺擴充介面](docs/admin-extensions.md)加入自己的導覽、管理畫面、模板及資產，並沿用核心的身分、權限與瀏覽器操作介面。

首頁預設每頁 7 篇，可在管理介面調整為 1–30 篇，或用 `home_page_size` 設定部署預設值。頁碼導覽保留搜尋條件，後續頁面省略首頁主視覺。歸檔、分類與日期頁一次列出全部對應的公開文章，站主可選擇依日期或標題排序。

## 建置與驗證

推薦使用公開的 [hoshi-build](https://github.com/Hoshivel/hoshi-build)，依 `.hoshi-build.yaml` 執行 `hoshi build` 與 `hoshi test`。亦可使用下列 Go 指令。獨立版不依賴私有模組；應用組裝與資料庫設定見 [儲存與模組](docs/storage-modules.md)。

```powershell
go test ./...
go vet ./...
go build -o hoshiki.exe ./cmd/hoshiki
npm ci
npm test
```

Go 版本與相依版本見 `go.mod`、`go.sum`。前端測試使用 `package-lock.json`，正式服務無需 Node。Linux 的額外檢查為 `go test -race ./...`。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-X main.version=$(git rev-parse HEAD)" -o hoshiki ./cmd/hoshiki
```

## 初次設定

將 `config.example.yaml` 與 `secrets.example.yaml` 複製到倉庫外，修改站點網址及資料路徑。正式秘密檔應為 0600，服務帳戶須能讀取。執行範例中的設定路徑均可改為實際位置。

```sh
hoshiki check-config --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki init --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki serve --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

站主可在站點設定的 `setup.admin_email` 指定站主信箱；啟用此設定時必須同時設定 OIDC，並包含 `email` scope。登入使用設定的身分供應者，本站不接受或保存登入密碼。身分與管理權限的驗證方式見[身分介面](docs/identity.md)。

讀者登入可另外透過 [auth.Service 介面](docs/identity.md) 接入供應者。讀者登入關閉時，公開文章及舊留言仍可閱讀。管理 API 依每項操作的角色權限授權，並驗證登入狀態與 CSRF。

啟用 OIDC 登入時，在供應者註冊精確回呼 `https://你的站點/auth/callback`，設定可信 issuer、client ID 與 client secret。Provider 必須支援 authorization code、S256 PKCE、RS256 JWKS、userinfo、introspection 與設定的 refresh 語義。分別產生兩把 32-byte base64 隨機金鑰給 `token_key` 與 `ip_hash_key`。管理員以已確認的 provider namespace/subject 加入 `admins`。站內權限取自目前設定。

Token 僅在後端加密保存。換 key 時更新版本並暫存舊 key 於 `previous_token_keys`，完成現存 session 換 key或失效後再移除。修改設定後重新檢查並重啟服務。

登入入口為 `/login`。站主可從 `/login?return=/admin` 登入後進入後臺。直接開啟 `/admin` 會在未登入時導向登入頁。後臺使用獨立版面，分為文章、留言、媒體、友鏈與貼圖、設定、工具及角色與成員。切換頁面時保留目前的文章草稿，可以用瀏覽器上一頁或下一頁返回各區。

## 留言、通知與圖片

留言支援分頁、回覆定位、撤回、審核及瀏覽器草稿恢復。最新／最早排序只調整各留言串的首評。同一串先顯示首評，再按發表時間由早到晚顯示所有回覆，包含跨分支的回覆。回覆輸入框會移到所選留言下方，切換排序或取消回覆仍保留草稿。讀者可選擇接收回覆通知，詳見 [Email 通知](docs/notifications.md)。

公開留言預設隱藏發表時間。站主可在後臺「設定」頁的「閱讀與帳號設定」開啟顯示，時間按站點時區呈現。點擊留言作者可前往該則留言。縮排逐層增加，四層後以文字標示實際層數，並依欄位寬度收窄縮排。

編輯器支援媒體庫、文章封面、圖片替代文字與上傳。公開圖片提供 320、640、960、1600 像素縮圖，保留原圖，依目前文章可見性授權。GIF 縮圖採第一幀，原 GIF 保留動畫。讀者可點擊正文圖片開啟燈箱，使用左右鍵切換及 Esc 關閉。

JPEG 上傳與既有 JPEG 縮圖會依 EXIF 方向資訊轉正。新上傳圖片重新編碼後移除原 metadata，舊媒體原檔保持完整。Typecho G 的相簿、提示、收合與文章短碼經安全轉換後呈現，程式碼區塊中的字面內容保持原樣。

右下角「設定」可在目前頁面開啟閱讀設定面板，管理 Cookie、外觀、外部連結、留言順序、友鏈排序及帳號偏好。也可直接開啟 `/settings`。站主可設定預設值與允許選項。全站關閉留言會隱藏留言區及既有留言，停收新留言時既有留言仍可閱讀。封禁帳號時可選擇一併隱藏其留言。

站主可設定單篇封面及全站預設分享圖，管理友鏈分類、圖示與預覽。友人帳的排序、順序與分類在選擇後立即套用。已驗證信箱的帳號預設使用 Gravatar，保留個別及全站停用選項。頭像由 Hoshiki 向固定來源取得、縮放並限量快取，瀏覽器只請求本站 `/avatars/`，不直接連線 Gravatar。

表情選單預設顯示全部，另有系統預設、顏文字、程式自帶的 Hoshiki 預設，以及主題提供的表情。站主可在後臺的「網站貼圖」命名、上傳和刪除網站貼圖。具備貼圖管理權限並可進入後臺的成員可在後臺管理自己的貼圖組。公開選單以貼圖組名稱列出已有圖片的組別。

PDF、UTF-8 文字及 ZIP 檢查格式後供下載。文章和預覽使用同一套清洗規則，標題附可分享的 `#` 定位連結。

編輯器可選擇 Markdown 或 HTML 作為正文格式。預覽與公開版本使用該修訂保存的格式。Markdown 支援粗體、連結、清單、表格與圍欄程式碼，也可寫入 HTML 標記。HTML 模式支援常用的正文標記，圖片庫會插入對應的 HTML。

程式碼高亮由 Chroma 在伺服器渲染，提供日間與夜間配色。Markdown 圍欄可指定語言，例如 `cpp`、`markdown` 或 `html`。HTML 正文則可用 `<pre><code class="language-cpp">…</code></pre>`，程式碼中的 HTML 標記以文字實體書寫。未標註語言、未知語言或過大的程式碼仍以純文字呈現。

公開文章支援沉浸式翻譯，譯文直接替換標題與正文的文字，並保留原本的排版、連結、圖片和程式碼。按下「顯示原文」即可還原。簡繁轉換使用 Hoshiki 內建的字典，在讀者裝置上執行。其他語言由支援 Translator API 的瀏覽器處理，首次使用語言組合可能需要下載模型。接受偏好儲存時，站點會記住上次選擇的譯文語言。

文章與標準獨立公開頁面有兩個以上的二、三級標題時，會提供可收合的「文章目錄」（桌面寬螢幕於左側留白呈現，窄螢幕可由右下浮動按鈕開啟目錄面板），依章節層級列出定位連結，並支援標題 `#` 章節連結點擊複製。支援鍵盤操作，跳至收合內容時會先展開該段；文章切換譯文或原文時，目錄名稱同步更新，定位網址維持不變。此功能只讀取頁面既有內容，不發出額外請求或保存閱讀紀錄。

## Typecho 遷移

來源匯出工具是 `tools/export-typecho.py`，使用 Python 3.11 以上與 PyMySQL，讀取 Typecho 1.3.0 schema。以可讀取本機 MariaDB socket 與附件的受控帳戶執行。來源站點的位置、資料庫與網址必須明確指定。

| 參數 | 說明 |
|---|---|
| `--root` | 必填，Typecho 安裝目錄 |
| `--database` | 必填，MariaDB 資料庫名稱 |
| `--prefix` | 資料表前綴，預設 `typecho_` |
| `--socket` | MariaDB Unix socket，預設 `/run/mysqld/mysqld.sock` |
| `--source-url` | 必填，來源站點的穩定公開網址 |

```sh
umask 077
mkdir -p /private/source/usr
python3 tools/export-typecho.py \
  --root /var/www/blog.example.com \
  --database typecho \
  --prefix typecho_ \
  --socket /run/mysqld/mysqld.sock \
  --source-url https://blog.example.com > /private/typecho.json
cp -a /var/www/blog.example.com/usr/uploads /private/source/usr/
```

換來源時同步修改 `--root`、資料庫參數、`--source-url` 與附件複製路徑。`--source-url` 是匯入的穩定來源識別，同一來源的重跑沿用原值。資料表前綴允許英文字母、數字、底線及空字串。輸出與附件均放受限目錄。工具保存來源 ID、時間、內容、分類、留言狀態、友鏈、公告與附件雜湊，排除密碼、Email、IP 和登入憑證。資料庫匯出期間短暫取得讀鎖；最終切換時應先凍結來源寫入，再匯出資料與附件。

```sh
hoshiki migrate-typecho --mode inspect --source /private/typecho.json
hoshiki migrate-typecho --mode plan --source /private/typecho.json
hoshiki migrate-typecho --mode apply --source /private/typecho.json --config /etc/hoshiki/config.yaml
hoshiki migrate-typecho --mode verify --source /private/typecho.json --config /etc/hoshiki/config.yaml
```

匯入與其他離線維護須先停止 Hoshiki。相同來源可重跑，來源變更與目的端編輯產生衝突時停止並要求檢查。正式來源放在 JSON 相鄰的 `source/usr/uploads`。舊文章、頁面、附件網址與留言錨點由相容映射處理，草稿與待審留言保持其可見性。

### G 主題留言貼圖

從 Typecho 的站點備份產生四組原始貼圖的 PNG 與對應清單。工具自動找出備份內唯一的 `usr/themes/G/` 目錄；備份含多個 G 主題時以 `--theme-root` 指定。在停止站點並備份後，先執行 `inspect` 核對貼圖和可轉換留言數，再執行 `apply`。

```sh
python3 tools/export-typecho-g-emotes.py --archive /private/typecho-final.tar.gz --output /private/g-emotes
hoshiki migrate-typecho-emotes --mode inspect --source /private/g-emotes/manifest.json --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki migrate-typecho-emotes --mode apply --source /private/g-emotes/manifest.json --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

`apply` 先保存媒體並匯入貼圖包，再一次提交舊留言中的代碼替換。留言時間、回覆關係、作者與狀態沿用原資料。無對應圖的代碼列入未匹配數。重跑相同清單沿用同一組貼圖 ID。

## 匯出與備份

```sh
hoshiki export --scope public --output /private/public-export --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki export --scope private --output /private/private-export --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki backup --output /private/backup-2026-11-17 --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki restore --source /private/backup-2026-11-17 --output /private/restored-site
```

輸出目的目錄必須尚不存在。可攜式匯出含 `content.json`、媒體及逐檔 SHA-256 manifest，私人 scope 包括工作稿、修訂與身份關聯。管理介面可下載需重新驗證身份的匯出壓縮檔。

備份使用 SQLite 一致快照及對應不可變媒體。還原在新目錄校驗，清除舊登入狀態後完成。正式設定與秘密各自受控備份。切換到還原站點前，核對備份之後的撤文、刪除、禁言與新增資料，將配置路徑指向新目錄。

## 部署

`deploy/hoshiki.service` 使用專用 `hoshiki` 帳戶、loopback listener、唯讀程式目錄與持久資料目錄。`deploy/nginx.conf.example` 提供 TLS 反代範本。`healthz` 檢查行程，`readyz` 檢查資料與 schema。網站的 HTML、API 與媒體回應要求重新驗證快取，Cloudflare 應尊重原站 cache policy。

所有回應帶有不允許 inline script 的 Content-Security-Policy。反向代理若在公開頁面注入第三方腳本（例如 Cloudflare Web Analytics），須以 `public_csp.script_src` 與 `public_csp.connect_src` 明確列出其 https 來源；登入、帳號、後臺、通知與 API 回應一律不放行第三方來源。安全性問題的回報方式見 [SECURITY.md](SECURITY.md)。

角色組可在後臺「角色與成員」新增、命名及選擇權限；預設提供管理員、版主、一般成員與無權限組。每個帳號可屬於多個組，權限取聯集，並可設定新成員的預設組。`admin.access` 與發文、回覆、審核、封禁、媒體、貼圖、設定和角色管理權限分開；不具後臺權限的作者可使用 `/write` 發文。設定檔綁定的站主仍保留恢復管理權限。詳見 [身分與角色](docs/identity.md)。

文章、媒體及留言管理均提供伺服器端分類篩選與分頁，先篩選再計算總數；媒體分頁不會持續累積已離開頁面的項目。

後臺「設定」中的「導覽、頁尾與首頁設定」可管理站前 headbar／頁尾的顯示、品牌文字、頁尾文字、分組連結與順序，以及首頁使用的獨立頁面。選擇站內頁面作為連結時會跟隨其公開網址；草稿、私人或已撤下頁面不會出現在公開導覽中。首頁目標尚未公開時維持預設文章列表。後臺自身仍使用獨立管理版面。

首頁、歸檔與板塊模板可用單一分類篩選已公開文章，板塊發佈前必須指定分類。友鏈及歸檔模板可用在任何獨立頁面網址，分頁與搜尋留在該頁；`/archives` 尚未建立獨立頁面時保留既有歸檔入口，發佈同網址的頁面後由該頁接管。預覽中的搜尋／篩選控制為唯讀，避免觸發編輯器儲存。

## 版本發佈

在 GitHub 發佈 release 才會觸發 `Release` 工作流程，單獨推送 tag 不會建置。release 的 tag 必須是語意化版本，例如 `v1.2.3` 或 `v1.2.3-rc.1`，同時也是 Go 模組可用的版本號。流程先對該 commit 跑完整的 `Check`，再以 `CGO_ENABLED=0` 為每個平臺靜態編譯；全部成功後，才把壓縮檔與 `SHA256SUMS` 附加到 release，並以 GitHub artifact attestation 記錄建置來源。

目前涵蓋 Linux（amd64、386、arm64、ARMv6、ARMv7、loong64、ppc64le、riscv64、s390x）、Windows（amd64、386、arm64）、macOS（amd64、arm64）、FreeBSD（amd64、386、arm64、arm）、NetBSD（amd64）、OpenBSD（amd64、arm64）與 illumos（amd64），完整清單見 `python3 tools/release.py targets`。其餘平臺受純 Go SQLite 驅動或 cgo 需求限制。macOS 執行檔未經 Apple 簽署，首次執行前可用 `xattr -d com.apple.quarantine hoshiki` 解除隔離。

每個壓縮檔（Windows 為 `.zip`，其他平臺為 `.tar.gz`）都包含執行檔、`LICENSE`、列出執行檔內全部第三方程式與內嵌資源授權的 `THIRD_PARTY_NOTICES.txt`、範例設定，以及 `deploy/` 範本。同一 commit 會產生內容完全相同的壓縮檔。下載後可以驗證：

```sh
sha256sum -c --ignore-missing SHA256SUMS
gh attestation verify hoshiki_1.2.3_linux_amd64.tar.gz -R hoshimoe/Hoshiki
```

發佈前可在本機用同一腳本試建：

```sh
python3 tools/release.py build --version v0.0.0-local --target linux/amd64
```

## 授權

Hoshiki 以 [MIT 授權](LICENSE)釋出。隨附的第三方資源保留各自的授權：字型為 SIL Open Font License 1.1，授權全文在 `internal/web/assets/fonts/`；OpenCC.js 的程式碼為 MIT、內含的 OpenCC 詞典衍生資料為 Apache License 2.0，授權檔在 `internal/web/assets/vendor/opencc/1.4.2/`。
