# 模組自訂權限

模組在 `Manifest.Permissions` 宣告可指派的權限。ID 必須位於自己的 `<module ID>.` 前綴內，避免占用核心或其他模組的識別；標題用於後臺角色編輯器。

```go
Manifest: modules.Manifest{
    ID: "notes", Name: "筆記", Version: "1.0.0",
    Permissions: []permissions.Definition{
        {ID: "notes.read", Title: "閱讀筆記"},
        {ID: "notes.write", Title: "編輯筆記"},
    },
    Data: moduledata.Definition{/* 模組資料定義 */},
}
```

操作的 `moduleapi.Access.Permission` 及後臺畫面的 `Permissions` 使用同一個 ID。操作要求後臺存取時也設定 `Access.Admin`；畫面始終要求 `admin.access`。註冊權限不會自動授予既有角色。站主在「角色與成員」編輯角色，明確選擇新的權限再指派成員；既有非站主管理者不能授予自己沒有的權限。

預設 SQL 儲存支援公開的 `permissions.Provider`。`app.Initialize` 與 `app.NewContext` 在遷移／開放請求前，使用目前啟用模組的宣告配置目錄，再核對操作和 UI 是否引用已註冊的權限。未知權限、衝突 ID 或缺少 provider 會停止初始化。

```go
type Provider interface {
    ConfigurePermissions([]permissions.Definition) error
    PermissionCatalog() []permissions.Definition
}
```

配置傳入模組的自訂項；內建項由 provider 合併。目錄屬於單一 store instance，不使用全域可變狀態。第一次配置後不可改成另一個集合；同集合重複配置可重入，返回值為獨立副本。更換啟用的模組組合時建立新的 store instance，再重啟應用。

停用模組會停止提供其權限。既有角色中的 grant 保留，但 `MemberAccess` 只回傳目前啟用的權限；再次啟用即可恢復。角色編輯器把停用 grant 顯示為不可新指派的保留項，修改其他欄位不會將它刪除。非站主不能利用停用期間的角色指派，繞過再次啟用後的授權限制。

私人匯出／匯入保留格式合法的未知權限，方便還原尚未安裝模組的資料；未知權限不因匯入而生效。公開匯出不包含角色政策。命令重播的成員結果仍會以目前啟用目錄過濾。

`GET /api/v1/admin/roles` 保留既有 `permissions` 字串陣列，新增 `permission_definitions`（ID／標題）與 `inactive_permissions`。權限檢查仍以伺服器的站內角色為準，不採信瀏覽器或 OIDC 送來的權限旗標。

外部 SQL 交易可使用已配置 store 的 `WithTx` 保留目錄。使用既有 `storage.BindSQL` 建立獨立 wrapper 時，要在 wrapper 明確配置相同定義；原始 `sql.Tx` 不帶應用的模組目錄，核心不以全域映射猜測它屬於哪個應用。
