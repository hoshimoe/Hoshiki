package linkapply

import (
	"context"
	"encoding/json"

	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
)

// Operations defines the moduleapi surface for reading public non-sensitive
// application configuration and managing settings/records via moduledata.
// Actions that perform outbound HTTP verification or cross-module friend
// directory writes are exposed through dedicated HTTP routes outside SQLite
// write transactions.
func Operations() []moduleapi.Operation {
	linksAdmin := moduleapi.Access{Admin: true, Permission: "links.manage"}
	settingsAdmin := moduleapi.Access{Admin: true, Permission: "settings.manage"}
	return []moduleapi.Operation{
		{
			Descriptor: moduleapi.Descriptor{Name: "config.public", Title: "公開友鏈申請規則", Kind: moduleapi.Query, Access: moduleapi.Access{Public: true}},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				cfg, err := readConfigTx(c.Data)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(cfg.Public("", "", ""))
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "config.get", Title: "讀取友鏈申請與代理設定", Kind: moduleapi.Query, Access: settingsAdmin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				cfg, err := readConfigTx(c.Data)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(cfg)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "config.save", Title: "儲存友鏈申請與代理設定", Kind: moduleapi.Command, Access: settingsAdmin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in struct {
					ConfigInput
					Revision int64 `json:"revision"`
				}
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				cfg, err := saveConfigTx(c.Data, in.Revision, in.ConfigInput)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(cfg)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "applications.get", Title: "檢視單筆友鏈申請記錄", Kind: moduleapi.Query, Access: linksAdmin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in struct {
					ID string `json:"id"`
				}
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				if in.ID == "" {
					return nil, moduledata.ErrInvalid
				}
				rec, err := c.Data.Get(CollectionApplications, in.ID)
				if err != nil {
					return nil, err
				}
				app, err := decodeApplication(rec)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(app)
			},
		},
	}
}
