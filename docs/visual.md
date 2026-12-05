# 視覺說明

Hoshiki 與個人主頁（`hoshimoe/homepage`）共用同一套語彙：紙色與墨色、朱紅印章、兩團低對比柔光與極淡紙紋，夜間再加一層星點與星軌羅盤幾何紋。內建四個主題的版面與元件相同，只在配色與裝飾上不同。

## 結構

| 檔案 | 內容 |
|---|---|
| `internal/web/templates/page.gohtml` | 四個內建主題共用的頁面模板 |
| `internal/web/assets/base.css` | 色彩變數、字體、版面與全部元件 |
| `internal/web/assets/celestia.css` | Celestia 星穹：星軌羅盤、靛藍暮光與星金流光，夜間繁星 |
| `internal/web/assets/lumen.css` | Lumen 流光：淡紫暮光，夜間星點 |
| `internal/web/assets/site.css` | Paper 紙頁：藍黑墨色；不顯示柔光、縮圖與友鏈色帶，最新一篇與其他文章同列 |
| `internal/web/assets/midnight.css` | Midnight 夜讀：沿用 Paper 版面，換成深藍夜空與更密的星點 |

主題只設定三組 RGB 三元組，並開關裝飾：`--b1`／`--b2` 是日間柔光，`--d1`／`--d2` 是夜間光暈，`--a-l`／`--a-d` 是兩種模式的強調色。元件一律寫在 `base.css`，配色樣式不重複定義元件。

## 字體

- 字標、日期與英文標籤：Cormorant Garamond Italic 的拉丁子集，`assets/fonts/cormorant-garamond-italic-latin.woff2`。日期使用 lining figures。
- 印章：Noto Serif TC Medium 只取「星」「記」兩字，`assets/fonts/noto-serif-tc-seal.woff2`，字族名 `Hoshi Seal`。主頁的同名子集另含「曇花一現」。
- 內文：系統無襯線字體（PingFang TC、Noto Sans TC、微軟正黑體）。文章與頁面標題用 500：Noto Sans CJK 沒有 600，會落到粗體。
- 兩套字型皆以 SIL Open Font License 授權，授權全文放在同一目錄。

## 資源與 CSP

公開頁的 CSP 不允許 inline style 與 `data:` 圖片，因此紙紋（`grain.svg`）、星點（`stars.svg`）、下拉箭頭（`chevron.svg`）與 favicon 都是 `/assets` 下的檔案。`base.css` 以絕對路徑引用它們，外部主題複製 `base.css` 後仍可使用。

## 與主頁同步

主頁的色彩變數、字體與元件尺寸（標籤、chip、卡片）和 `base.css` 相同；修改紙色、墨色或印章色時兩邊一起改。主頁另有六組花色（astral、rose、sky、lilac、peach、mint），其中 astral 與 Celestia 相同，lilac 與 Lumen 相同。
