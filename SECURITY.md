# 安全性政策 Security Policy

## 回報漏洞

請勿在公開 issue、討論區或 pull request 揭露尚未修正的漏洞。請使用 GitHub 的私密回報：在本倉庫的 **Security** 分頁選擇 **Report a vulnerability**。回報時請附上：

- 受影響的版本或 commit；
- 重現步驟與必要的設定（請移除真實秘密與個人資料）；
- 可能的影響範圍，以及你已知的緩解方式。

維護者會盡力確認回報、評估影響並在修正後公開說明。若問題涉及第三方相依套件，也會協助轉報上游。

Please do not disclose unfixed vulnerabilities in public issues or pull requests. Use GitHub private vulnerability reporting (**Security → Report a vulnerability**) with the affected version, reproduction steps and expected impact.

## 支援範圍

安全修正以 `main` 分支的最新版本為準，不另行維護舊版本。

範圍包含本倉庫的 Go 核心、內建模組、內嵌的前端資源與部署範本。站主自行安裝的外部主題、內容外掛與反向代理設定由部署者負責；若核心介面使它們無法安全使用，仍屬於本專案的範圍。

## 既有的防護設計

回報前可參考核心已有的防護，以便判斷問題是否繞過了它們：

- 文章、公告與預覽經 bluemonday 清洗，留言以純文字輸出；所有回應帶有不允許 inline script 的 Content-Security-Policy。
- 資料庫查詢全部參數化，排序與識別字只來自固定白名單。
- 登入僅透過 OIDC（authorization code + S256 PKCE、nonce、RS256），session 以雜湊保存；寫入請求同時驗證 `Origin` 與 session 綁定的 CSRF token。
- 上傳檔案以實際內容判斷型別，圖片重新編碼，其他檔案一律以附件與 sandbox CSP 下載。
