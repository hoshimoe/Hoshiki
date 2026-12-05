package notices

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
)

type RenderedNotice struct {
	ID           string `json:"id"`
	AckVersion   int64  `json:"ack_version"`
	Kind         string `json:"kind"`
	Tone         string `json:"tone"`
	Scope        string `json:"scope"`
	Title        string `json:"title"`
	HTML         string `json:"html"`
	ActionLabel  string `json:"action_label,omitempty"`
	ActionURL    string `json:"action_url,omitempty"`
	ConfirmLabel string `json:"confirm_label,omitempty"`
	Dismissible  bool   `json:"dismissible"`
	SortOrder    int    `json:"sort_order"`
}

// RenderActive filters already-active notices by optional kind and path and
// renders their bodies into sanitized notice HTML for the public API.
func RenderActive(source []Notice, path string, isHome bool, kind string) ([]RenderedNotice, error) {
	if kind != "" && !ValidKind(kind) {
		return nil, moduledata.ErrInvalid
	}
	items := make([]RenderedNotice, 0, len(source))
	for _, item := range source {
		if kind != "" && item.Kind != kind {
			continue
		}
		if path != "" && !item.MatchesPath(path, isHome) {
			continue
		}
		items = append(items, RenderedNotice{
			ID:           item.ID,
			AckVersion:   item.AckVersion,
			Kind:         item.Kind,
			Tone:         item.Tone,
			Scope:        item.Scope,
			Title:        item.Title,
			HTML:         string(render.NoticeHTML(item.Body)),
			ActionLabel:  item.ActionLabel,
			ActionURL:    item.ActionURL,
			ConfirmLabel: item.ConfirmLabel,
			Dismissible:  item.Dismissible,
			SortOrder:    item.SortOrder,
		})
	}
	return items, nil
}

// Preview renders an unsaved notice draft into the admin preview payload.
func Preview(raw json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Title        string `json:"title"`
		Body         string `json:"body"`
		Kind         string `json:"kind"`
		Tone         string `json:"tone"`
		ActionLabel  string `json:"action_label"`
		ActionURL    string `json:"action_url"`
		ConfirmLabel string `json:"confirm_label"`
		Dismissible  bool   `json:"dismissible"`
	}
	if err := moduleapi.Decode(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Title) > 200 || len(in.Body) > 16000 || len(in.ActionLabel) > 80 || len(in.ActionURL) > 4096 || len(in.ConfirmLabel) > 80 {
		return nil, moduledata.ErrInvalid
	}
	kind := strings.TrimSpace(in.Kind)
	if !ValidKind(kind) {
		kind = KindBanner
	}
	tone := strings.TrimSpace(in.Tone)
	if !slices.Contains([]string{ToneInfo, ToneAccent, ToneWarning, ToneDanger}, tone) {
		tone = ToneInfo
	}
	actionLabel := strings.TrimSpace(in.ActionLabel)
	actionURL := strings.TrimSpace(in.ActionURL)
	if !validActionURL(actionURL) {
		actionURL = ""
	}
	confirmLabel := strings.TrimSpace(in.ConfirmLabel)
	if kind == KindFullscreen && confirmLabel == "" {
		confirmLabel = DefaultConfirmLabel
	}
	return moduleapi.Result(map[string]any{
		"title":         strings.TrimSpace(in.Title),
		"html":          string(render.NoticeHTML(in.Body)),
		"kind":          kind,
		"tone":          tone,
		"action_label":  actionLabel,
		"action_url":    actionURL,
		"confirm_label": confirmLabel,
		"dismissible":   in.Dismissible,
	})
}

// Operations defines the moduleapi surface for public active-notice queries and
// authenticated management under settings.manage.
func Operations() []moduleapi.Operation {
	admin := moduleapi.Access{Admin: true, Permission: "settings.manage"}
	return []moduleapi.Operation{
		{
			Descriptor: moduleapi.Descriptor{Name: "active", Title: "目前生效的通知與公告", Kind: moduleapi.Query, Access: moduleapi.Access{Public: true}},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in struct {
					Path   string `json:"path"`
					IsHome bool   `json:"is_home"`
					Kind   string `json:"kind"`
				}
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				if in.Kind != "" && !ValidKind(in.Kind) {
					return nil, moduledata.ErrInvalid
				}
				filters := map[string]string{"enabled": "1"}
				if in.Kind != "" {
					filters["kind"] = in.Kind
				}
				now := time.Now().UTC()
				active := []Notice{}
				for offset := 0; ; offset += maxActiveFetch {
					rows, err := c.Data.List(moduledata.Query{Collection: Collection, Filters: filters, OrderBy: "order", Offset: offset, Limit: maxActiveFetch})
					if err != nil {
						return nil, err
					}
					for _, record := range rows.Items {
						item, err := Decode(record)
						if err != nil {
							return nil, err
						}
						if item.ActiveAt(now) {
							active = append(active, item)
						}
					}
					if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
						break
					}
				}
				items, err := RenderActive(active, in.Path, in.IsHome, in.Kind)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(map[string]any{"items": items})
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "get", Title: "讀取通知", Kind: moduleapi.Query, Access: admin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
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
				item, err := Decode(record)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(item)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "list", Title: "通知列表", Kind: moduleapi.Query, Access: admin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in struct {
					Page  int    `json:"page"`
					Limit int    `json:"limit"`
					Kind  string `json:"kind"`
				}
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				page, limit := boundedPage(in.Page, in.Limit)
				filters := map[string]string{}
				if in.Kind != "" {
					if !slices.Contains([]string{KindBanner, KindHero, KindFullscreen}, in.Kind) {
						return nil, moduledata.ErrInvalid
					}
					filters["kind"] = in.Kind
				}
				offset := (page - 1) * limit
				queryOffset := offset
				if queryOffset > 1000000 {
					queryOffset = 0
				}
				rows, err := c.Data.List(moduledata.Query{Collection: Collection, Filters: filters, OrderBy: "order", Offset: queryOffset, Limit: limit})
				if err != nil {
					return nil, err
				}
				items := []Notice{}
				if offset == queryOffset {
					for _, record := range rows.Items {
						item, err := Decode(record)
						if err != nil {
							return nil, err
						}
						items = append(items, item)
					}
				}
				return moduleapi.Result(map[string]any{"items": items, "total": rows.Total, "page": page, "page_size": limit})
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "preview", Title: "預覽通知", Kind: moduleapi.Query, Access: admin},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				return Preview(c.Input)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "create", Title: "新增通知", Kind: moduleapi.Command, Access: admin, Emits: []string{"notice.created"}},
			Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
				var in Input
				if err := moduleapi.Decode(raw, &in); err != nil {
					return nil, err
				}
				if err := Validate(&in); err != nil {
					return nil, err
				}
				return moduleapi.Result(in)
			},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in Input
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				item, err := createRecord(c.Data, in)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(item)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "update", Title: "更新通知", Kind: moduleapi.Command, Access: admin, Emits: []string{"notice.updated"}},
			Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
				var in updateInput
				if err := moduleapi.Decode(raw, &in); err != nil {
					return nil, err
				}
				if err := Validate(&in.Input); err != nil {
					return nil, err
				}
				return moduleapi.Result(in)
			},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in updateInput
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				item, err := updateRecord(c.Data, in.ID, in.Revision, in.Input, in.Reprompt)
				if err != nil {
					return nil, err
				}
				return moduleapi.Result(item)
			},
		},
		{
			Descriptor: moduleapi.Descriptor{Name: "delete", Title: "刪除通知", Kind: moduleapi.Command, Access: admin, Emits: []string{"notice.deleted"}},
			Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
				var in deleteInput
				if err := moduleapi.Decode(raw, &in); err != nil {
					return nil, err
				}
				return moduleapi.Result(in)
			},
			Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
				var in deleteInput
				if err := moduleapi.Decode(c.Input, &in); err != nil {
					return nil, err
				}
				if err := deleteRecord(c.Data, in.ID, in.Revision); err != nil {
					return nil, err
				}
				return moduleapi.Result(true)
			},
		},
	}
}
