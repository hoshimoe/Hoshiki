# 匯出、備份與還原

## 可攜式匯出

所有命令以明確的設定檔執行。CLI 使用資料庫排他鎖，先停止同一資料庫的 Hoshiki 服務。輸出目錄必須尚未存在。

```sh
hoshiki export --config /etc/hoshiki/site.yaml --secrets /etc/hoshiki/secrets.yaml --scope public --output /srv/export/public-2026-11-17
hoshiki export --config /etc/hoshiki/site.yaml --secrets /etc/hoshiki/secrets.yaml --scope private --output /srv/backup/private-2026-11-17
```

輸出由 `manifest.json`、`content.json` 及 `media/` 組成。格式版本為 1。manifest 記錄檔案大小與 SHA-256。私人範圍含草稿、工作版本、留言審核狀態、來源 metadata 及必要的作者身分關聯，需要限制檔案權限。公開範圍只包含公開版本、可公開留言及相應媒體。

內容匯出透過 SQLite 一致快照讀取，再核對不可變媒體鍵及檔案 checksum。目的目錄在全部寫入成功後才原子改名就緒。可攜式內容不包含登入 session、provider token 或 client secret。

私有匯出會在 `settings.access_policy` 中保存成員禁言的理由、操作者與原截止時間。永久禁言沒有截止時間。已到期的紀錄也會保留，匯入時不會重新計時。公開匯出不含這些資料。

請用支援禁言還原的版本匯入含禁言的私有檔，目的地應為尚未建立成員與權限設定的資料庫。較舊的角色匯入器會拒絕新的 `restrictions` 欄位。沒有此欄位的舊檔仍可匯入，但無法從檔案還原當時的禁言，搬站前應先從原站重新匯出。

若禁言對象已從站點移除，私有匯出會回報禁言紀錄無效，不會建立無法匯入的檔案。先保留完整 SQLite 備份，在隔離目錄還原並核對原紀錄。確認對象及處理方式後再修正來源或解除殘留禁言，重新匯出。完整備份與還原直接保留資料庫裡的原始紀錄。

## 完整備份

```sh
hoshiki backup --config /etc/hoshiki/site.yaml --secrets /etc/hoshiki/secrets.yaml --output /srv/backup/hoshiki-2026-11-17
```

若設定檔啟用獨立 secrets 檔（如 OIDC 或 SMTP），需一併傳入 `--secrets /etc/hoshiki/secrets.yaml`。備份包含 `hoshiki.db` 一致快照、全部媒體、非秘密的站點設定及 manifest。使用 SQLite `VACUUM INTO`，沒有直接複製運行中主 DB 而遺漏 WAL。登入 session、未完成 OAuth flow 等資料會從備份快照清除。

正式設定檔、管理員 issuer/subject 及獨立 secrets 檔仍應以各自適當權限備份。一般公開設定摘要不包含這些秘密。異地備份與每日排程不在核心內，需由部署者另行設定並驗證。

## 空目錄還原

```sh
hoshiki restore --config /etc/hoshiki/site.yaml --source /srv/backup/hoshiki-2026-11-17 --output /srv/restore/hoshiki-check
```

還原只建立新的隔離目錄，拒絕覆蓋既有目的地。依 manifest 驗證每個檔案，再核對資料庫 schema 與資料庫引用的全部媒體。還原再次清除登入 session 及未完成 OAuth flow。完成後，先準備指向還原 DB 與 media 的檢查設定檔，在 loopback 維護環境驗證。

```sh
hoshiki migrate-typecho --config /etc/hoshiki/restore-check.yaml --mode verify --source /srv/private/typecho.json
```

部署前另外核對最新撤下文章、刪除、禁言與管理員設定，避免較舊備份恢復過時狀態。網站正式改用還原目錄前保留現行 DB 及新增資料。

模組資料集（`moduledata`）與持久事件同樣納入私人匯出及備份還原；身分與模組邊界見 [身分介面](identity.md) 與 [模組介面](modules.md)。
