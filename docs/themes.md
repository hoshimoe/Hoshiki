# 主題

Hoshiki 的公開版面由主題提供。每個主題包含 metadata、Go HTML 模板與獨立資源目錄，可替換首頁、文章、頁面與歸檔的完整 HTML。內建 `celestia`、`lumen`、`paper` 與 `midnight` 可直接切換；四者共用 `internal/web/templates/page.gohtml` 與 `internal/web/assets/base.css`，只在配色與裝飾上不同，見[視覺說明](visual.md)。

管理介面的主題選單只列已成功載入的主題。套用前會以真實公開文章資料驗證首頁、歸檔與文章模板，切換寫入資料庫並保留管理記錄。新請求會使用選定主題，文章、修訂與媒體資料保持原有內容。

## 安裝自己的主題

配置 `themes_dir`，在其下建立以主題 ID 命名的目錄。

```text
/etc/hoshiki/themes/letter/
  theme.json
  page.gohtml
  header.gohtml
  assets/
    site.css
    logo.svg
```

```json
{
  "id": "letter",
  "name": "Letter",
  "version": "1.0.0",
  "description": "個人書信版面",
  "styles": ["site.css"],
  "color_modes": ["auto", "light", "dark"]
}
```

可將倉庫的 `internal/web/templates/page.gohtml` 複製為 `page.gohtml`，並把 `internal/web/assets/base.css` 與 `lumen.css` 複製到 `assets/`，將 `styles` 設為 `["base.css", "lumen.css"]` 作為起點。`base.css` 以 `/assets/...` 絕對路徑引用平台的字型、紙紋與星點。只想換色時，保留 `base.css` 並另寫一份色彩變數。平台提供 `comments`、`privacy`、`notification` 與 `article-translation` 共用模板。`*.gohtml` 會一同解析，可以用 `{{define "header"}}` 和 `{{template "header" .}}` 拆分模板。完成安裝後重啟 Hoshiki，主題便會出現在管理選單。

`theme.json` ID 需和資料夾名稱相同，以小寫英文字母開頭，之後可用小寫英數與連字號。主題最多 256 個檔案，單檔最多 4 MiB，總量最多 16 MiB。資源路徑須在 `assets` 下，安裝目錄應由部署帳戶管理。

## 模板資料

| 欄位 | 用途 |
|---|---|
| `.View` | `home`、`archive`、`entry`、`privacy`、`error` |
| `.Title`、`.Description`、`.Canonical` | 頁面 metadata |
| `.SiteTitle`、`.Author` | 站點名稱及作者 |
| `.Entries` | 當前頁的公開文章，每筆有 `Title`、`URL`、`Date`、`Excerpt`、`Taxonomies` |
| `.Entry` | 單篇內容，包含經清洗的 `.HTML` 及區分文章／頁面的 `.Kind`（`post`／`page`） |
| `.Entry.PageTemplate`、`.PageBody` | 頁面在該修訂中選定的樣板 ID，以及套用樣板後的 HTML |
| `.Comments` | 公開留言，含狀態、回覆關聯與舊留言 ID |
| `.Notices` | 當前有效公告，含 `Title` 與經清洗的 `HTML` |
| `.Previous`、`.Next` | 分頁網址 |
| `.PageNumber`、`.PageCount`、`.PageLinks` | 目前頁碼、總頁數與有界頁碼導覽 |
| `.ShowMasthead` | 首頁第一頁且沒有搜尋時顯示主視覺 |
| `.ThemeID`、`.ThemeAssetBase` | 當前主題及資源 URL 前綴 |
| `.ThemeStyles` | metadata 所列的完整樣式 URL |
| `.Entry.CoverURL`、`.Entry.ExplicitCover` | 封面 URL，以及作者是否明確選擇封面 |
| `.NotificationAction` | 通知信箱驗證或退訂確認動作 |

`{{date .CreatedAt}}` 輸出日期。模板預設啟用 HTML context escaping，文章 `.HTML` 由平台統一清洗。模板讀取的是頁面資料，資源由 `/themes/{id}/assets/...` 提供。公開頁的留言互動沿用 `/assets/site.js`；修改 DOM 時請保留預設模板中的留言 ID 與 `data-entry`、`data-id` 屬性。

安裝主題代表信任其 HTML、JavaScript 與外部資源引用。管理頁使用平台維護的管理模板。主題程式碼由檔案部署流程安裝，文章渲染期間只執行受限的 Go 模板函式。

## 頁面樣板

站主在後臺把內容類型設為「頁面」後，可以選擇主題預設、寬版、封面頁或目前主題提供的樣板。工作草稿、歷史修訂與公開版本各自保存選擇。所選樣板在目前主題不可用時，該頁會使用主題預設版面，並保留原有樣板 ID。

外部主題在 `theme.json` 的 `page_templates` 宣告自訂樣板。可使用空陣列以支援內建樣板。省略該欄位時沿用原有的頁面輸出介面。

```json
"page_templates": [{"id": "contact", "name": "聯絡頁"}]
```

在同一主題的 `contact.gohtml` 定義 `page-template.contact`。傳入資料是單篇 `.Entry`，正文由 `.HTML` 提供。

```gohtml
{{define "page-template.contact"}}
<article class="contact-page">
  <h1>{{.Title}}</h1>
  <div class="prose">{{.HTML}}</div>
</article>
{{end}}
```

主題的 `page.gohtml` 在單篇頁面的位置輸出 `.PageBody`。該值為空時使用原有的正文容器。導航、留言與友人帳仍由外層主題提供。

```gohtml
{{if .PageBody}}
  {{.PageBody}}
{{else if .Entry}}
  <article><h1>{{.Entry.Title}}</h1><div class="prose">{{.Entry.HTML}}</div></article>
{{end}}
```

樣板 ID 最多 48 字元，以小寫英文字母開頭，後續可用小寫英數或連字號。`default`、`wide` 與 `landing` 為內建保留值。主題啟動時會核對宣告、樣板定義與外層輸出。編輯預覽使用相同的樣板與正文渲染，引入的自訂主題整頁樣式在公開端套用。

## 日間、夜間及系統外觀

主題在 head 同步載入 `/assets/color-mode.js`，並載入 `/assets/appearance.css`。內建主題使用 `{{template "appearance" .}}` 顯示外觀選單。按外觀按鈕會展開「日間」「夜間」「跟隨系統」三個選項，讀者選定後才套用；開啟或關閉選單時，頁面配色保持原樣。

共用模板位於 `internal/web/templates/appearance.gohtml`。外部主題可將它複製到主題目錄一同解析，或使用 `button[data-color-mode]`，由腳本補上相容選單。選單容器為 `[data-appearance]`，選單面板為 `[data-appearance-menu]`，選項為 `button[data-color-option="light|dark|auto"]`。

鍵盤可用方向鍵、Home、End 移動，Enter／空格選定，Escape 關閉並返回按鈕。Tab 或點擊選單外亦會關閉。腳本在首次繪製前讀取讀者偏好，記錄於 `hoshiki.colorMode`，並跟隨其他分頁的選擇。當設定為跟隨系統時，系統外觀改變會同步套用。

套用配色時短暫使用 `html.appearance-updating` 抑制顏色過渡。共用樣式亦遵循減少動態效果偏好。

`html[data-color-mode]` 值為 `auto`、`light` 或 `dark`。解析後的實際配色放在 `html[data-color-scheme]`，值為 `light` 或 `dark`。主題以此切換自身色彩，亦應透過 `prefers-color-scheme` 為未啟用 JavaScript 的讀者提供外觀。

```css
:root { --paper: #f7f7f2; --ink: #242c29; }
html[data-color-scheme="dark"] { --paper: #171e1b; --ink: #e3e9df; }
body { background: var(--paper); color: var(--ink); }
```

外觀偏好保存在讀者自己的瀏覽器，站點的主題選擇由管理員決定。

## 固定頁首

`base.css` 讓 `body` 直屬的 `.site-header` 固定在視窗頂端，窄螢幕時維持單列，導覽過長時可左右捲動。`site.js` 量測頁首高度，寫入 `html` 的 `--site-header-height`。`scroll-padding-top` 與文章目錄據此避開頁首，章節連結、留言定位及表單欄位都會落在頁首下方。

頁面捲離頂端後，頁首加上 `.is-scrolled` 並顯示底色。首頁主視覺捲出畫面後，頁首加上 `.shows-brand` 顯示站名。`#page-top` 是頁首之前的獨立錨點，供「回到頁首」使用；頁面仍在頂端附近時，`.floating-controls` 帶有 `data-near-top`，並隱藏該按鈕。不需要固定頁首的主題，可把頁首放進其他容器，或覆寫 `position`。

## 正文章節連結

平台在渲染 `.Entry.HTML` 時，讓正文的一至六級標題文字連到該標題既有的 `id`；沒有 ID 時沿用原有的章節命名規則。這些原生連結不依賴 JavaScript，支援鍵盤、複製連結及直接開啟段落網址。文章外層由主題提供的頁面主標題保持原有語意。

標題的內嵌格式保留在 `a.heading-text-link` 內，末尾的 `span.heading-permalink[aria-hidden="true"]` 顯示 `#` 並共用同一個連結。若標題已含作者提供的連結，平台保留其目的地與結構，另外附上有可存取名稱的 `a.heading-permalink`；若整個標題已位於作者的連結內，則沿用作者連結，避免巢狀連結。外部主題可為這兩個類別設定外觀，並保留可見的鍵盤焦點。目錄和翻譯忽略裝飾用的 `#`，保留標題文字與原有定位 ID。

## 沉浸式翻譯

內建主題只在單篇文章載入 `/assets/translation.css` 與帶 `defer` 的 `/assets/translation.js`。外部主題可載入相同資源。把 `article-translation-controls` 放在文章標題區，並用 `article-translation-body` 輸出正文。兩個模板都傳入單篇 `.Entry`，且放在同一個 `<article>` 內。

```gohtml
<article>
  <header>
    {{template "article-translation-controls" .}}
    <h1 data-translation-title>{{.Title}}</h1>
  </header>
  {{template "article-translation-body" .}}
</article>
```

舊版的 `{{template "article-translation" .}}` 仍可把選單和正文組合在原處。正文保留經清洗的 `.HTML`。JavaScript 啟用選單後，按文章的 `lang` 或正文所用的文字推斷來源語言。中文簡繁用內建字典轉換。其餘語言組合須由支援翻譯的瀏覽器處理。

自訂控制版面時，每篇文章使用獨立的 `[data-article-translation]` 容器，其內包括：

- 初始帶 `hidden` 的 `form[data-translation-controls]` 和有可存取標籤的 `select[name="target"]`。語言值為 `zh-Hant`、`zh`、`en`、`ja`、`ko`，其中 `zh` 表示簡體中文。用 `[data-translation-menu]` 標記外層原生 `<details>` 時，程式會在可翻譯時開放選單。
- 提交按鈕 `[data-translation-start]` 與初始帶 `hidden` 的 `button[type="button"][data-translation-reset]`。
- 帶 `role="status"` 的 `[data-translation-status]`，以及僅包含該篇原文的 `.prose[data-translation-root]`。

翻譯腳本直接替換原有的文字節點，並更新正文和標題的 `lang`。連結、圖片、程式碼、標題錨點及排版沿用原有的 HTML。「顯示原文」會還原文字和語言屬性。每頁使用一個 `[data-article-translation]` 容器。

## 尚未配置登入時

可直接修改 `config.yaml` 中的 `theme` 選擇初始主題。管理介面已存過選擇時，資料庫的站點選擇優先。CLI 主題命令支援離線列出及切換，執行時先停止服務，完成後啟動。

```sh
hoshiki theme --mode list --config /etc/hoshiki/config.yaml
hoshiki theme --mode set --theme midnight --config /etc/hoshiki/config.yaml
```
