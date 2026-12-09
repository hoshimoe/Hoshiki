package circle

import (
	"context"
	"encoding/json"

	"github.com/hoshimoe/hoshiki/moduleapi"
)

// Operations defines the moduleapi surface for reading public non-sensitive
// configuration and managing circle configuration via moduledata.
func Operations() []moduleapi.Operation {
	settingsAdmin := moduleapi.Access{Admin: true, Permission: "settings.manage"}
	return []moduleapi.Operation{
		{
			Descriptor: moduleapi.Descriptor{Name: "config.public", Title: "公開朋友圈與 Bot 協議設定", Kind: moduleapi.Query, Access: moduleapi.Access{Public: true}},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				cfg, err := readConfigTx(c.Data)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(cfg.Public(""))
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "config.get", Title: "讀取朋友圈抓取與代理設定", Kind: moduleapi.Query, Access: settingsAdmin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				cfg, err := readConfigTx(c.Data)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(cfg)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "config.save", Title: "儲存朋友圈抓取與代理設定", Kind: moduleapi.Command, Access: settingsAdmin},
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
	}
}
