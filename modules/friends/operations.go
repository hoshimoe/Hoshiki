package friends

import (
	"context"
	"encoding/json"

	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
)

// Operations is the portable operation surface. Existing web routes and these
// handlers use the same transaction helpers and idempotency receipt identities.
func Operations() []moduleapi.Operation {
	admin := moduleapi.Access{Admin: true, Permission: "links.manage"}
	return []moduleapi.Operation{
		{Descriptor: moduleapi.Descriptor{Name: "summary", Title: "公開友鏈數量", Kind: moduleapi.Query, Access: moduleapi.Access{Public: true}}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var input struct{}
			if err := moduleapi.Decode(c.Input, &input); err != nil {
				return nil, err
			}
			page, err := c.Data.List(moduledata.Query{Collection: Collection, Filters: map[string]string{"visible": "1"}, Limit: 1})
			if err != nil {
				return nil, err
			}
			return moduleapi.Result(map[string]int{"total": page.Total})
		}},
		{Descriptor: moduleapi.Descriptor{Name: "get", Title: "讀取友鏈", Kind: moduleapi.Query, Access: admin}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := moduleapi.Decode(c.Input, &in); err != nil {
				return nil, err
			}
			record, err := c.Data.Get(Collection, in.ID)
			if err != nil {
				return nil, err
			}
			friend, err := Decode(record)
			if err != nil {
				return nil, err
			}
			return moduleapi.Result(friend)
		}},
		{Descriptor: moduleapi.Descriptor{Name: "list", Title: "友鏈列表", Kind: moduleapi.Query, Access: admin}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var in struct {
				Page  int `json:"page"`
				Limit int `json:"limit"`
			}
			if err := moduleapi.Decode(c.Input, &in); err != nil {
				return nil, err
			}
			page, limit := boundedPage(in.Page, in.Limit)
			offset := (page - 1) * limit
			queryOffset := offset
			if queryOffset > 1000000 {
				queryOffset = 0
			}
			rows, err := c.Data.List(moduledata.Query{Collection: Collection, OrderBy: "order", Offset: queryOffset, Limit: limit})
			if err != nil {
				return nil, err
			}
			items := []Friend{}
			if offset == queryOffset {
				for _, record := range rows.Items {
					friend, err := Decode(record)
					if err != nil {
						return nil, err
					}
					items = append(items, friend)
				}
			}
			return moduleapi.Result(map[string]any{"items": items, "total": rows.Total, "page": page, "page_size": limit})
		}},
		{Descriptor: moduleapi.Descriptor{Name: "create", Title: "新增友鏈", Kind: moduleapi.Command, Access: admin, Emits: []string{"friend.created"}}, Receipt: "create", Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
			var in Input
			if err := moduleapi.Decode(raw, &in); err != nil {
				return nil, err
			}
			if err := Validate(&in); err != nil {
				return nil, err
			}
			return moduleapi.Result(in)
		}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var in Input
			if err := moduleapi.Decode(c.Input, &in); err != nil {
				return nil, err
			}
			friend, err := createRecord(c.Data, in)
			if err != nil {
				return nil, err
			}
			return moduleapi.Result(friend)
		}},
		{Descriptor: moduleapi.Descriptor{Name: "update", Title: "更新友鏈", Kind: moduleapi.Command, Access: admin, Emits: []string{"friend.updated"}}, Receipt: "update", Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
			var in updateInput
			if err := moduleapi.Decode(raw, &in); err != nil {
				return nil, err
			}
			if err := Validate(&in.Input); err != nil {
				return nil, err
			}
			return moduleapi.Result(in)
		}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var in updateInput
			if err := moduleapi.Decode(c.Input, &in); err != nil {
				return nil, err
			}
			friend, err := updateRecord(c.Data, in.ID, in.Revision, in.Input)
			if err != nil {
				return nil, err
			}
			return moduleapi.Result(friend)
		}},
		{Descriptor: moduleapi.Descriptor{Name: "delete", Title: "刪除友鏈", Kind: moduleapi.Command, Access: admin, Emits: []string{"friend.deleted"}}, Receipt: "delete", Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
			var in deleteInput
			if err := moduleapi.Decode(raw, &in); err != nil {
				return nil, err
			}
			return moduleapi.Result(in)
		}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			var in deleteInput
			if err := moduleapi.Decode(c.Input, &in); err != nil {
				return nil, err
			}
			if err := deleteRecord(c.Data, in.ID, in.Revision); err != nil {
				return nil, err
			}
			return moduleapi.Result(true)
		}},
	}
}
