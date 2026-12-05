// Package notices owns site-wide announcements (banner, hero, and fullscreen
// confirmation notices). Its only persistence dependency is the core's scoped
// moduledata contract.
package notices

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/moduledata"
)

const (
	ModuleID   = "notices"
	Collection = "items"

	KindBanner     = "banner"
	KindHero       = "hero"
	KindFullscreen = "fullscreen"

	ToneInfo    = "info"
	ToneAccent  = "accent"
	ToneWarning = "warning"
	ToneDanger  = "danger"

	ScopeAll   = "all"
	ScopeHome  = "home"
	ScopePaths = "paths"

	DefaultConfirmLabel = "我已知悉"

	maxPaths       = 32
	maxActiveFetch = 100
)

func Definition() moduledata.Definition {
	return moduledata.Definition{
		ID:      ModuleID,
		Version: 1,
		Collections: []moduledata.Collection{
			{Name: Collection, Indexes: []string{"enabled", "kind", "order"}},
		},
	}
}

type Input struct {
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	Kind         string     `json:"kind"`
	Tone         string     `json:"tone"`
	Scope        string     `json:"scope"`
	Paths        []string   `json:"paths,omitempty"`
	ActionLabel  string     `json:"action_label,omitempty"`
	ActionURL    string     `json:"action_url,omitempty"`
	ConfirmLabel string     `json:"confirm_label,omitempty"`
	Dismissible  bool       `json:"dismissible"`
	Enabled      bool       `json:"enabled"`
	StartAt      *time.Time `json:"start_at,omitempty"`
	EndAt        *time.Time `json:"end_at,omitempty"`
	SortOrder    int        `json:"sort_order"`
}

type Notice struct {
	ID string `json:"id"`
	Input
	AckVersion int64     `json:"ack_version"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	Revision   int64     `json:"revision"`
}

type updateInput struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Input    Input  `json:"input"`
	Reprompt bool   `json:"reprompt,omitempty"`
}

type deleteInput struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

type Repository struct{ data moduledata.Namespace }

func Open(ctx context.Context, provider moduledata.Provider) (*Repository, error) {
	data, err := provider.OpenModule(ctx, Definition())
	if err != nil {
		return nil, err
	}
	return New(data), nil
}

func New(data moduledata.Namespace) *Repository { return &Repository{data: data} }

func validText(value string, multiline bool) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			if multiline && (r == '\n' || r == '\t') {
				continue
			}
			return false
		}
	}
	return true
}

func validActionURL(value string) bool {
	if value == "" || len(value) > 4096 || strings.ContainsAny(value, "\\\r\n\t\x00") {
		return false
	}
	if strings.HasPrefix(value, "/") {
		return !strings.HasPrefix(value, "//")
	}
	parsed, err := url.Parse(value)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil && parsed.Opaque == ""
}

func normalizeScopePath(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 256 || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "", false
	}
	if strings.ContainsAny(value, "\\?# \t\r\n\x00") || !validText(value, false) {
		return "", false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." || segment == "." {
			return "", false
		}
	}
	if value != "/" {
		value = strings.TrimRight(value, "/")
	}
	return value, true
}

func ValidKind(kind string) bool {
	return slices.Contains([]string{KindBanner, KindHero, KindFullscreen}, kind)
}

func BoundedPage(page, limit int) (int, int) {
	return boundedPage(page, limit)
}

func Validate(in *Input) error {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(in.Body))
	in.Kind = strings.TrimSpace(in.Kind)
	in.Tone = strings.TrimSpace(in.Tone)
	in.Scope = strings.TrimSpace(in.Scope)
	in.ActionLabel = strings.TrimSpace(in.ActionLabel)
	in.ActionURL = strings.TrimSpace(in.ActionURL)
	in.ConfirmLabel = strings.TrimSpace(in.ConfirmLabel)

	if !ValidKind(in.Kind) {
		return moduledata.ErrInvalid
	}
	if in.Tone == "" {
		in.Tone = ToneInfo
	}
	if !slices.Contains([]string{ToneInfo, ToneAccent, ToneWarning, ToneDanger}, in.Tone) {
		return moduledata.ErrInvalid
	}
	if in.Scope == "" {
		if in.Kind == KindHero {
			in.Scope = ScopeHome
		} else {
			in.Scope = ScopeAll
		}
	}
	if !slices.Contains([]string{ScopeAll, ScopeHome, ScopePaths}, in.Scope) {
		return moduledata.ErrInvalid
	}
	if len(in.Title) > 200 || len(in.Body) > 16000 || len(in.ActionLabel) > 80 || len(in.ConfirmLabel) > 80 {
		return moduledata.ErrInvalid
	}
	if !validText(in.Title, false) || !validText(in.Body, true) || !validText(in.ActionLabel, false) || !validText(in.ConfirmLabel, false) {
		return moduledata.ErrInvalid
	}
	if in.Title == "" && in.Body == "" {
		return moduledata.ErrInvalid
	}
	if in.Kind == KindFullscreen && in.Title == "" {
		return moduledata.ErrInvalid
	}
	if (in.ActionLabel == "") != (in.ActionURL == "") {
		return moduledata.ErrInvalid
	}
	if in.ActionURL != "" && !validActionURL(in.ActionURL) {
		return moduledata.ErrInvalid
	}
	if in.Kind == KindFullscreen && in.ConfirmLabel == "" {
		in.ConfirmLabel = DefaultConfirmLabel
	}
	if in.Scope == ScopePaths {
		if len(in.Paths) == 0 || len(in.Paths) > maxPaths {
			return moduledata.ErrInvalid
		}
		seen := map[string]bool{}
		clean := make([]string, 0, len(in.Paths))
		for _, raw := range in.Paths {
			p, ok := normalizeScopePath(raw)
			if !ok {
				return moduledata.ErrInvalid
			}
			if !seen[p] {
				seen[p] = true
				clean = append(clean, p)
			}
		}
		in.Paths = clean
	} else {
		in.Paths = nil
	}
	if in.StartAt != nil {
		u := in.StartAt.UTC()
		in.StartAt = &u
	}
	if in.EndAt != nil {
		u := in.EndAt.UTC()
		in.EndAt = &u
	}
	if in.StartAt != nil && in.EndAt != nil && !in.EndAt.After(*in.StartAt) {
		return moduledata.ErrInvalid
	}
	return nil
}

func (n Notice) ActiveAt(now time.Time) bool {
	if !n.Enabled {
		return false
	}
	if n.StartAt != nil && now.Before(*n.StartAt) {
		return false
	}
	if n.EndAt != nil && !now.Before(*n.EndAt) {
		return false
	}
	return true
}

func (n Notice) MatchesPath(reqPath string, isHome bool) bool {
	switch n.Scope {
	case ScopeAll:
		return true
	case ScopeHome:
		return isHome || reqPath == "/"
	case ScopePaths:
		clean := reqPath
		if clean == "" {
			clean = "/"
		}
		if clean != "/" {
			clean = strings.TrimRight(clean, "/")
		}
		for _, prefix := range n.Paths {
			if prefix == "/" {
				return true
			}
			if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func identifier() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value[:])
}

func orderKey(n Notice) string {
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], uint64(int64(n.SortOrder))^(1<<63))
	return hex.EncodeToString(number[:]) + "/" + n.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func Encode(n Notice) (moduledata.Record, error) {
	if n.ID == "" || n.Revision < 1 || n.AckVersion < 1 || n.CreatedAt.IsZero() || n.UpdatedAt.IsZero() {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	if err := Validate(&n.Input); err != nil {
		return moduledata.Record{}, err
	}
	data, err := json.Marshal(n)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	enabled := "0"
	if n.Enabled {
		enabled = "1"
	}
	return moduledata.Record{
		ID:   n.ID,
		Data: data,
		Indexes: map[string]string{
			"enabled": enabled,
			"kind":    n.Kind,
			"order":   orderKey(n),
		},
	}, nil
}

func Decode(record moduledata.Record) (Notice, error) {
	var n Notice
	if err := json.Unmarshal(record.Data, &n); err != nil {
		return Notice{}, err
	}
	if n.ID != record.ID {
		return Notice{}, moduledata.ErrInvalid
	}
	if n.AckVersion < 1 {
		n.AckVersion = 1
	}
	return n, nil
}

func emitChange(tx moduledata.Tx, topic string, n Notice) error {
	writer, ok := tx.(moduledata.EventWriter)
	if !ok {
		return nil
	}
	data, _ := json.Marshal(struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		Enabled    bool   `json:"enabled"`
		Revision   int64  `json:"revision"`
		AckVersion int64  `json:"ack_version"`
	}{n.ID, n.Kind, n.Enabled, n.Revision, n.AckVersion})
	return writer.Emit(topic, data)
}

func createRecord(tx moduledata.Tx, in Input) (Notice, error) {
	if err := Validate(&in); err != nil {
		return Notice{}, err
	}
	now := time.Now().UTC()
	n := Notice{ID: identifier(), Input: in, AckVersion: 1, CreatedAt: now, UpdatedAt: now, Revision: 1}
	record, err := Encode(n)
	if err != nil {
		return Notice{}, err
	}
	if _, err = tx.Put(Collection, record, 0); err != nil {
		return Notice{}, err
	}
	if err = emitChange(tx, "notice.created", n); err != nil {
		return Notice{}, err
	}
	return n, nil
}

func updateRecord(tx moduledata.Tx, id string, expected int64, in Input, reprompt bool) (Notice, error) {
	if err := Validate(&in); err != nil {
		return Notice{}, err
	}
	current, err := tx.Get(Collection, id)
	if err != nil {
		return Notice{}, err
	}
	n, err := Decode(current)
	if err != nil {
		return Notice{}, err
	}
	if n.Revision != expected {
		return Notice{}, moduledata.ErrConflict
	}
	n.Input = in
	n.Revision++
	if reprompt {
		n.AckVersion++
	}
	n.UpdatedAt = time.Now().UTC()
	record, err := Encode(n)
	if err != nil {
		return Notice{}, err
	}
	if _, err = tx.Put(Collection, record, current.Revision); err != nil {
		return Notice{}, err
	}
	if err = emitChange(tx, "notice.updated", n); err != nil {
		return Notice{}, err
	}
	return n, nil
}

func deleteRecord(tx moduledata.Tx, id string, expected int64) error {
	current, err := tx.Get(Collection, id)
	if err != nil {
		return err
	}
	n, err := Decode(current)
	if err != nil {
		return err
	}
	if n.Revision != expected {
		return moduledata.ErrConflict
	}
	if err = tx.Delete(Collection, id, current.Revision); err != nil {
		return err
	}
	n.Enabled = false
	return emitChange(tx, "notice.deleted", n)
}

func boundedPage(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}

func resultNotice(raw json.RawMessage, err error) (Notice, error) {
	if err != nil {
		return Notice{}, err
	}
	var n Notice
	err = json.Unmarshal(raw, &n)
	return n, err
}

func (r *Repository) Get(ctx context.Context, id string) (Notice, error) {
	record, err := r.data.Get(ctx, Collection, id)
	if err != nil {
		return Notice{}, err
	}
	return Decode(record)
}

func (r *Repository) List(ctx context.Context, page, limit int, kind string) ([]Notice, int, error) {
	page, limit = boundedPage(page, limit)
	offset := (page - 1) * limit
	filters := map[string]string{}
	if kind != "" {
		if !slices.Contains([]string{KindBanner, KindHero, KindFullscreen}, kind) {
			return nil, 0, moduledata.ErrInvalid
		}
		filters["kind"] = kind
	}
	queryOffset := offset
	if queryOffset > 1000000 {
		queryOffset = 0
	}
	rows, err := r.data.List(ctx, moduledata.Query{Collection: Collection, Filters: filters, OrderBy: "order", Offset: queryOffset, Limit: limit})
	if err != nil {
		return nil, 0, err
	}
	items := []Notice{}
	if offset == queryOffset {
		for _, record := range rows.Items {
			item, err := Decode(record)
			if err != nil {
				return nil, 0, err
			}
			items = append(items, item)
		}
	}
	return items, rows.Total, nil
}

func (r *Repository) Active(ctx context.Context, now time.Time) ([]Notice, error) {
	out := []Notice{}
	for offset := 0; ; offset += maxActiveFetch {
		rows, err := r.data.List(ctx, moduledata.Query{
			Collection: Collection,
			Filters:    map[string]string{"enabled": "1"},
			OrderBy:    "order",
			Offset:     offset,
			Limit:      maxActiveFetch,
		})
		if err != nil {
			return nil, err
		}
		for _, record := range rows.Items {
			item, err := Decode(record)
			if err != nil {
				return nil, err
			}
			if item.ActiveAt(now) {
				out = append(out, item)
			}
		}
		if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
			break
		}
	}
	return out, nil
}

func (r *Repository) Create(ctx context.Context, actor string, in Input, key string) (Notice, error) {
	if len(key) < 8 || len(key) > 160 {
		return Notice{}, moduledata.ErrInvalid
	}
	if err := Validate(&in); err != nil {
		return Notice{}, err
	}
	payload, _ := json.Marshal(in)
	return resultNotice(r.data.Update(ctx, actor, "operation.create", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		n, err := createRecord(tx, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(n)
	}))
}

func (r *Repository) Update(ctx context.Context, actor, id string, expected int64, in Input, reprompt bool, key string) (Notice, error) {
	if len(key) < 8 || len(key) > 160 {
		return Notice{}, moduledata.ErrInvalid
	}
	if err := Validate(&in); err != nil {
		return Notice{}, err
	}
	payload, _ := json.Marshal(updateInput{ID: id, Revision: expected, Input: in, Reprompt: reprompt})
	return resultNotice(r.data.Update(ctx, actor, "operation.update", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		n, err := updateRecord(tx, id, expected, in, reprompt)
		if err != nil {
			return nil, err
		}
		return json.Marshal(n)
	}))
}

func (r *Repository) Delete(ctx context.Context, actor, id string, expected int64, key string) error {
	if len(key) < 8 || len(key) > 160 {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(deleteInput{ID: id, Revision: expected})
	_, err := r.data.Update(ctx, actor, "operation.delete", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		if err := deleteRecord(tx, id, expected); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return err
}
