<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img alt="Hoshiki 星記 — 單一執行檔 Go + SQLite 個人部落格與出版系統" src="docs/assets/banner-light.svg" width="100%">
  </picture>

  <p>
    <a href="README.md">English</a> ·
    <strong>繁體中文</strong> ·
    <a href="README.zh-CN.md">简体中文</a> ·
    <a href="README.ja.md">日本語</a>
  </p>

  <p>
    <a href="https://github.com/hoshimoe/Hoshiki/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/hoshimoe/Hoshiki/check.yml?branch=main&label=CI&style=flat-square&color=4c5cb2" alt="CI 狀態"></a>
    <img src="https://img.shields.io/badge/Go-Pure--Go%20SQLite-b03f34?style=flat-square" alt="Go 與純 Go SQLite">
    <img src="https://img.shields.io/badge/部署-單一靜態執行檔-a87a34?style=flat-square" alt="單一靜態執行檔">
    <img src="https://img.shields.io/badge/主題-4%20套內建%20%2B%20自訂模板-3b4996?style=flat-square" alt="四套內建主題">
    <a href="LICENSE"><img src="https://img.shields.io/badge/授權-MIT-525766?style=flat-square" alt="MIT 授權"></a>
  </p>

  <p>
    <strong>Hoshiki 星記是一款以 Go、純 Go SQLite 與伺服器端 HTML 打造的單一執行檔個人部落格與出版系統。</strong><br>
    正式服務只需一個靜態執行檔，CSS、字型子集與原生 JavaScript 隨程式內嵌，免 Node.js 執行期。
  </p>
</div>

---

## 實拍介面預覽

以下皆為 Hoshiki 真實伺服器渲染畫面（內建主題、文章目錄、Chroma 語法高亮與獨立後臺）：

<table>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-day.png" alt="Hoshiki Celestia 星穹日間首頁">
      <p align="center"><sub><strong>Celestia 星穹・日間</strong> — 紙色墨色、星軌羅盤、朱紅印章與公告橫幅</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-night.png" alt="Hoshiki Celestia 星穹夜間首頁">
      <p align="center"><sub><strong>Celestia 星穹・夜間</strong> — 深藍觀星夜空、微光星點與香檳金點綴</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/article-reader.png" alt="Hoshiki 文章閱讀頁、文章目錄與 Chroma 程式碼高亮">
      <p align="center"><sub><strong>文章閱讀頁</strong> — 左側浮動文章目錄、Chroma 伺服器程式碼高亮與沉浸式翻譯</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/admin-console.png" alt="Hoshiki 獨立後臺管理介面">
      <p align="center"><sub><strong>獨立後臺</strong> — 文章／頁面草稿、修訂歷史、留言、媒體、模組與角色權限管理</sub></p>
    </td>
  </tr>
</table>

---

## 核心特色

- **單一靜態執行檔與純 Go SQLite**：Windows 開發與 Debian 13 amd64 部署使用相同的 pure-Go SQLite driver；單一行程持有資料庫旁的排他鎖，啟用 WAL、`FULL` 同步、外鍵與 revision 條件更新。已發佈版本與工作草稿各自保存，支援分頁修訂歷史（每頁 20 筆）與隨時還原。
- **四套內建主題與可擴充模板**：內建 **Celestia 星穹**、**Lumen 流光**、**Paper 紙頁** 與 **Midnight 夜讀**，支援日間、夜間與跟隨系統外觀，亦可安裝自訂 Go HTML 主題與頁面樣板（首頁、歸檔、友鏈、關於、分類板塊、寬版、封面頁）。詳見 [主題說明](docs/themes.md) 與 [視覺說明](docs/visual.md)。
- **瀏覽器端壓縮全文搜尋**：公開搜尋預設於[前端執行](docs/search.md)——開始搜尋時才下載壓縮索引，在瀏覽器 Web Worker 進行中文、短字及字面子字串查詢與命中標示，發佈與撤文同步更新索引，公開查詢不執行正文 SQL。
- **沉浸式閱讀體驗**：支援 Markdown / HTML 正文、**Chroma** 伺服器端日夜間程式碼高亮、自動可收合**文章目錄**、標題 `#` 定位連結、**沉浸式翻譯**（內建 OpenCC 簡繁轉換 + 瀏覽器 Translator API）與圖片燈箱。
- **模組化架構與後臺擴充**：內建 `modules/friends` 與 `modules/notices`，並透過[公開模組介面](docs/modules.md)、[查詢／命令／持久事件](docs/module-runtime.md)與[後臺擴充介面](docs/admin-extensions.md)支援自訂功能與短碼外掛（[docs/plugins.md](docs/plugins.md)）。
- **無密碼 OIDC 與細粒度權限**：本站不保存登入密碼，透過 OIDC（Authorization Code + S256 PKCE + RS256 JWKS + introspection）與 [auth.Service 介面](docs/identity.md) 驗證身分；Token 僅在後端加密保存並支援金鑰輪替，搭配角色聯集權限與 CSRF 防護。

---

## 建置與驗證

推薦使用公開的 [hoshi-build](https://github.com/Hoshivel/hoshi-build)，依 `.hoshi-build.yaml` 執行 `hoshi test` 與 `hoshi build`。亦可使用標準 Go 與 npm 指令：

```powershell
go test ./...
go vet ./...
go build -o hoshiki.exe ./cmd/hoshiki
npm ci
npm test
```

前端測試使用 `package-lock.json`，**正式服務無需 Node.js**。Linux 額外建議執行 `go test -race ./...`；跨平臺靜態建置範例：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-X main.version=$(git rev-parse HEAD)" \
  -o hoshiki ./cmd/hoshiki
```

---

## 初次設定與啟動

將 `config.example.yaml` 與 `secrets.example.yaml` 複製到倉庫外，修改站點網址及資料路徑（正式秘密檔應為 `0600`）：

```sh
hoshiki check-config --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki init         --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki serve        --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

- **登入與後臺**：入口為 `/login`，站主可從 `/login?return=/admin` 登入。啟用 OIDC 時註冊精確回呼 `https://你的站點/auth/callback`，並分別產生 32-byte base64 隨機金鑰給 `token_key` 與 `ip_hash_key`（換 key 可透過 `previous_token_keys` 平滑過渡）。
- **離線切換主題**：尚未設定登入時可直接透過 CLI 檢視與切換：

```sh
hoshiki theme --mode list --config /etc/hoshiki/config.yaml
hoshiki theme --mode set --theme celestia --config /etc/hoshiki/config.yaml
```

---

## 留言、通知、媒體與閱讀偏好

- **多層留言串**：支援分頁、回覆定位、撤回、審核、瀏覽器草稿恢復與選擇性 [Email 回覆通知](docs/notifications.md)。縮排逐層遞增，四層後以文字標示實際層數。頭像由 Hoshiki 後端向固定來源快取縮放，瀏覽器僅請求本站 `/avatars/`，不直接連線 Gravatar。
- **圖片與附件**：公開圖片自動產生 `320`、`640`、`960`、`1600` 像素縮圖並依 EXIF 轉正、去除新上傳圖片 metadata；GIF 縮圖取第一幀、原圖保留動畫。支援 PDF、UTF-8 文字與 ZIP 驗證下載，以及系統／顏文字／網站與成員貼圖組。
- **閱讀設定面板**：可透過右下角「設定」或 `/settings` 管理 Cookie、外觀、外連行為、留言順序與友鏈排序。

---

## Typecho 遷移

使用 `tools/export-typecho.py`（Python 3.11+ 與 PyMySQL）自 Typecho 1.3.0 離線匯出，保留來源 ID、文章、分類、留言層級、友鏈、公告與附件雜湊，**自動排除密碼、Email、IP 與登入憑證**：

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

hoshiki migrate-typecho --mode inspect --source /private/typecho.json
hoshiki migrate-typecho --mode plan    --source /private/typecho.json
hoshiki migrate-typecho --mode apply   --source /private/typecho.json --config /etc/hoshiki/config.yaml
hoshiki migrate-typecho --mode verify  --source /private/typecho.json --config /etc/hoshiki/config.yaml
```

Typecho **G 主題留言貼圖**可另以 `tools/export-typecho-g-emotes.py` 匯出並以 `hoshiki migrate-typecho-emotes`（`inspect` → `apply`）轉換。

---

## 匯出、備份、部署與版本發佈

```sh
hoshiki export  --scope public  --output /private/public-export  --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki export  --scope private --output /private/private-export --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki backup  --output /private/backup-2026-12-01 --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki restore --source /private/backup-2026-12-01 --output /private/restored-site
```

- **服務範本與健康檢查**：`deploy/hoshiki.service` 與 `deploy/nginx.conf.example` 提供專用帳戶與 TLS 反代範本；`/healthz` 檢查行程、`/readyz` 檢查資料與 schema。
- **嚴格 CSP**：全站禁止 inline script；反向代理若於公開頁面注入第三方腳本，可透過 `public_csp.script_src` 與 `public_csp.connect_src` 明確放行 https 來源（登入、帳號、後臺與 API 一律不放行）。安全性回報見 [SECURITY.md](SECURITY.md)。
- **可重現多平臺發佈**：GitHub Release 通過完整 `Check` 後，以 `CGO_ENABLED=0` 建置 **25 個平臺**靜態壓縮檔，附帶 `SHA256SUMS`、`THIRD_PARTY_NOTICES.txt` 與 GitHub artifact attestation（可用 `python3 tools/release.py targets` 查看清單）：

```sh
sha256sum -c --ignore-missing SHA256SUMS
gh attestation verify hoshiki_1.2.3_linux_amd64.tar.gz -R hoshimoe/Hoshiki
```

---

## 延伸閱讀

- [主題與樣板說明](docs/themes.md) · [視覺設計語彙](docs/visual.md) · [前端搜尋索引](docs/search.md)
- [身分與角色權限](docs/identity.md) · [儲存與修訂歷史](docs/storage-modules.md) · [備份與還原](docs/backup-restore.md)
- [模組註冊與資料](docs/modules.md) · [模組執行期與事件](docs/module-runtime.md) · [後臺擴充介面](docs/admin-extensions.md) · [內容外掛](docs/plugins.md) · [Email 通知](docs/notifications.md)

## 授權

Hoshiki 以 [MIT 授權](LICENSE)釋出。隨附第三方資源保留各自授權：字型為 SIL Open Font License 1.1（`internal/web/assets/fonts/`）；OpenCC.js 1.4.2 程式碼為 MIT、詞典衍生資料為 Apache License 2.0（`internal/web/assets/lib/opencc/1.4.2/`）。
