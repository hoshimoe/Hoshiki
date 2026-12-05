# 內容外掛

需要獨立資料與領域操作的可信任 Go 模組，使用 [模組註冊與通用資料介面](modules.md)。本頁的短碼 JSON 插件不執行程式，也不直接取得資料庫權限。

Hoshiki 的內容外掛介面 v1 支援成對短碼。外掛將短碼包裝成提示、警示或可展開的內容。正文繼續使用 Hoshiki 的 Markdown／HTML 渲染與清洗規則，同一份內容可在編輯預覽、公開頁面及 RSS 使用。

在部署設定中填寫 `plugins_dir`，並將每個外掛存為該目錄下的 JSON 檔。檔名需等於外掛 ID 加上 `.json`。例如 `guides.json`。

```json
{
  "id": "guides",
  "name": "文章提示",
  "version": "1.0",
  "api_version": 1,
  "shortcodes": [
    {"id": "x-tip", "label": "小提示", "style": "note"},
    {"id": "x-steps", "label": "展開操作步驟", "style": "fold"}
  ]
}
```

部署前執行 `hoshiki check-config`，重啟後可在編輯器的「外掛短碼」展開清單。選取文字後按短碼名稱會包住選取範圍。也可直接撰寫。

```markdown
[x-tip]
可以在編輯時開啟並排預覽。
[/x-tip]
```

`style` 支援 `note`、`warning`、`fold`。短碼 ID 以 `x-` 開頭，後接小寫英文字母及至多 39 個小寫英數或連字號，站內唯一。每個外掛最多宣告 16 個短碼，每站最多載入 32 個外掛。檔案限 64 KiB，採單一 JSON 物件，且只接受上例所列欄位。

外掛以部署管理的宣告檔安裝。介面提供固定的版型和文字標籤。移除宣告檔後，原有短碼與正文仍保存在原稿中。HTML 屬性及程式碼中的字面內容沿用既有短碼規則。
