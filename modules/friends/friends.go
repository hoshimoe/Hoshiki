// Package friends owns the friend directory's data and domain operations.
// Its only persistence dependency is the core's scoped moduledata contract.
package friends

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/moduledata"
)

const Collection = "links"

func Definition() moduledata.Definition {
	return moduledata.Definition{ID: "friends", Version: 1, Collections: []moduledata.Collection{
		{Name: Collection, Indexes: []string{"visible", "category", "order"}},
	}}
}

type FriendInput struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Category     string `json:"category"`
	Description  string `json:"description"`
	AvatarURL    string `json:"avatar_url"`
	IconURL      string `json:"icon_url"`
	PreviewURL   string `json:"preview_url"`
	RSSURL       string `json:"rss_url"`
	CardTemplate string `json:"card_template,omitempty"`
	Visible      bool   `json:"visible"`
	SortOrder    int    `json:"sort_order"`
}

type Input = FriendInput

type Friend struct {
	ID string `json:"id"`
	FriendInput
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Revision       int64           `json:"revision"`
	LegacySource   string          `json:"legacy_source,omitempty"`
	LegacyID       string          `json:"legacy_id,omitempty"`
	LegacyMetadata json.RawMessage `json:"legacy_metadata,omitempty"`
}

type ListOptions struct {
	Sort, Direction, Category, Seed string
	Page                            int
	Snapshot                        bool
}

type List struct {
	Items      []Friend `json:"items"`
	Total      int      `json:"total"`
	Page       int      `json:"page"`
	PageSize   int      `json:"page_size"`
	Sort       string   `json:"sort"`
	Direction  string   `json:"direction"`
	Category   string   `json:"category"`
	Seed       string   `json:"seed"`
	Categories []string `json:"categories"`
	Snapshot   []Friend `json:"-"`
}

// Policy is supplied by the host's reading settings. The module does not read
// the core settings table or hold a database connection.
type Policy struct {
	Sort, Direction               string
	AllowedSorts                  []string
	AllowDirection, AllowCategory bool
	PageSize                      int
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

func validURL(value string, required bool) bool {
	if value == "" {
		return !required
	}
	if len(value) > 4096 || strings.ContainsAny(value, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Opaque == ""
}

func Validate(in *Input) error {
	in.Name, in.Category, in.URL, in.CardTemplate = strings.TrimSpace(in.Name), strings.TrimSpace(in.Category), strings.TrimSpace(in.URL), strings.TrimSpace(in.CardTemplate)
	if !slices.Contains([]string{"", "hoshivel", "shattered-realms", "celestial-star", "aurora-prism"}, in.CardTemplate) || in.Name == "" || len(in.Name) > 400 || len(in.Category) > 400 || len(in.Description) > 16000 || !utf8.ValidString(in.Name+in.Category+in.Description) || !validURL(in.URL, true) {
		return moduledata.ErrInvalid
	}
	for _, value := range []string{in.AvatarURL, in.IconURL, in.PreviewURL, in.RSSURL} {
		if !validURL(value, false) {
			return moduledata.ErrInvalid
		}
	}
	return nil
}

func identifier() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value[:])
}

func orderKey(friend Friend) string {
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], uint64(int64(friend.SortOrder))^(1<<63))
	return hex.EncodeToString(number[:]) + "/" + friend.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func categoryKey(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// Encode is shared by the explicit legacy migration and portable import.
// Domain revision and dates are retained, independently of storage revisions.
func Encode(friend Friend) (moduledata.Record, error) {
	if friend.ID == "" || friend.Revision < 1 || friend.CreatedAt.IsZero() || friend.UpdatedAt.IsZero() {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	if err := Validate(&friend.FriendInput); err != nil {
		return moduledata.Record{}, err
	}
	data, err := json.Marshal(friend)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	visible := "0"
	if friend.Visible {
		visible = "1"
	}
	return moduledata.Record{ID: friend.ID, Data: data, Indexes: map[string]string{"visible": visible, "category": categoryKey(friend.Category), "order": orderKey(friend)}}, err
}

func Decode(record moduledata.Record) (Friend, error) {
	var friend Friend
	if err := json.Unmarshal(record.Data, &friend); err != nil {
		return friend, err
	}
	if friend.ID != record.ID {
		return Friend{}, moduledata.ErrInvalid
	}
	return friend, nil
}

func (r *Repository) Friend(ctx context.Context, id string) (Friend, error) {
	record, err := r.data.Get(ctx, Collection, id)
	if err != nil {
		return Friend{}, err
	}
	return Decode(record)
}

func resultFriend(data json.RawMessage, err error) (Friend, error) {
	if err != nil {
		return Friend{}, err
	}
	var friend Friend
	err = json.Unmarshal(data, &friend)
	return friend, err
}

func (r *Repository) Create(ctx context.Context, actor string, in Input, key string) (Friend, error) {
	if len(key) < 8 || len(key) > 160 {
		return Friend{}, moduledata.ErrInvalid
	}
	if err := Validate(&in); err != nil {
		return Friend{}, err
	}
	payload, _ := json.Marshal(in)
	return resultFriend(r.data.Update(ctx, actor, "create", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		friend, err := createRecord(tx, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(friend)
	}))
}
func (r *Repository) Update(ctx context.Context, actor, id string, expected int64, in Input, key string) (Friend, error) {
	if len(key) < 8 || len(key) > 160 {
		return Friend{}, moduledata.ErrInvalid
	}
	if err := Validate(&in); err != nil {
		return Friend{}, err
	}
	payload, _ := json.Marshal(updateInput{id, expected, in})
	return resultFriend(r.data.Update(ctx, actor, "update", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		friend, err := updateRecord(tx, id, expected, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(friend)
	}))
}
func (r *Repository) Delete(ctx context.Context, actor, id string, expected int64, key string) error {
	if len(key) < 8 || len(key) > 160 {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(deleteInput{id, expected})
	_, err := r.data.Update(ctx, actor, "delete", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		if err := deleteRecord(tx, id, expected); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return err
}

type updateInput struct {
	ID       string
	Revision int64
	Input    Input
}
type deleteInput struct {
	ID       string
	Revision int64
}

func emitChange(tx moduledata.Tx, topic string, friend Friend) error {
	writer, ok := tx.(moduledata.EventWriter)
	if !ok {
		return nil
	} // Older external providers retain CRUD compatibility.
	data, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
		Visible  bool   `json:"visible"`
	}{friend.ID, friend.Revision, friend.Visible})
	return writer.Emit(topic, data)
}
func createRecord(tx moduledata.Tx, in Input) (Friend, error) {
	if err := Validate(&in); err != nil {
		return Friend{}, err
	}
	now := time.Now().UTC()
	friend := Friend{ID: identifier(), FriendInput: in, CreatedAt: now, UpdatedAt: now, Revision: 1}
	record, err := Encode(friend)
	if err != nil {
		return Friend{}, err
	}
	if _, err = tx.Put(Collection, record, 0); err != nil {
		return Friend{}, err
	}
	if err = emitChange(tx, "friend.created", friend); err != nil {
		return Friend{}, err
	}
	return friend, nil
}
func updateRecord(tx moduledata.Tx, id string, expected int64, in Input) (Friend, error) {
	if err := Validate(&in); err != nil {
		return Friend{}, err
	}
	current, err := tx.Get(Collection, id)
	if err != nil {
		return Friend{}, err
	}
	friend, err := Decode(current)
	if err != nil {
		return Friend{}, err
	}
	if friend.Revision != expected {
		return Friend{}, moduledata.ErrConflict
	}
	friend.FriendInput = in
	friend.Revision++
	friend.UpdatedAt = time.Now().UTC()
	record, err := Encode(friend)
	if err != nil {
		return Friend{}, err
	}
	if _, err = tx.Put(Collection, record, current.Revision); err != nil {
		return Friend{}, err
	}
	if err = emitChange(tx, "friend.updated", friend); err != nil {
		return Friend{}, err
	}
	return friend, nil
}
func deleteRecord(tx moduledata.Tx, id string, expected int64) error {
	current, err := tx.Get(Collection, id)
	if err != nil {
		return err
	}
	friend, err := Decode(current)
	if err != nil {
		return err
	}
	if friend.Revision != expected {
		return moduledata.ErrConflict
	}
	if err = tx.Delete(Collection, id, current.Revision); err != nil {
		return err
	}
	friend.Revision++
	friend.Visible = false
	return emitChange(tx, "friend.deleted", friend)
}

func boundedPage(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if page > 1000000 {
		page = 1000000
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}
func public(friend Friend) Friend {
	friend.LegacyMetadata = nil
	friend.LegacyID = ""
	friend.LegacySource = ""
	return friend
}

func (r *Repository) List(ctx context.Context, page, limit int, publicOnly bool) ([]Friend, int, error) {
	page, limit = boundedPage(page, limit)
	filters := map[string]string{}
	if publicOnly {
		filters["visible"] = "1"
	}
	offset := (page - 1) * limit
	queryOffset := offset
	if queryOffset > 1000000 {
		queryOffset = 0
	}
	rows, err := r.data.List(ctx, moduledata.Query{Collection: Collection, Filters: filters, OrderBy: "order", Limit: limit, Offset: queryOffset})
	if err != nil {
		return nil, 0, err
	}
	if queryOffset != offset {
		return []Friend{}, rows.Total, nil
	}
	items := make([]Friend, 0, len(rows.Items))
	for _, record := range rows.Items {
		friend, err := Decode(record)
		if err != nil {
			return nil, 0, err
		}
		if publicOnly {
			friend = public(friend)
		}
		items = append(items, friend)
	}
	return items, rows.Total, nil
}

var seedPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func shuffleKey(id string) int64 {
	sum := sha256.Sum256([]byte(id))
	return int64(binary.BigEndian.Uint32(sum[:4]) & 0x7fffffff)
}

func (r *Repository) Public(ctx context.Context, options ListOptions, policy Policy) (List, error) {
	result := List{Sort: options.Sort, Direction: options.Direction, Category: options.Category, Seed: options.Seed, Page: options.Page, PageSize: policy.PageSize, Items: []Friend{}, Categories: []string{}}
	if !slices.Contains(policy.AllowedSorts, result.Sort) {
		result.Sort = policy.Sort
	}
	if !policy.AllowDirection || !slices.Contains([]string{"asc", "desc"}, result.Direction) {
		result.Direction = policy.Direction
	}
	if !policy.AllowCategory {
		result.Category = ""
	}
	if len(result.Category) > 400 {
		return result, moduledata.ErrInvalid
	}
	result.Page, result.PageSize = boundedPage(result.Page, result.PageSize)
	if result.Sort == "random" {
		if result.Seed == "" {
			result.Seed = identifier()
		}
		if !seedPattern.MatchString(result.Seed) {
			return result, moduledata.ErrInvalid
		}
	}
	all := []Friend{}
	err := r.data.View(ctx, func(tx moduledata.Tx) error {
		for offset := 0; ; offset += 100 {
			page, err := tx.List(moduledata.Query{Collection: Collection, Filters: map[string]string{"visible": "1"}, Offset: offset, Limit: 100})
			if err != nil {
				return err
			}
			for _, record := range page.Items {
				friend, err := Decode(record)
				if err != nil {
					return err
				}
				all = append(all, friend)
			}
			if offset+len(page.Items) >= page.Total {
				return nil
			}
		}
	})
	if err != nil {
		return result, err
	}
	categories := map[string]bool{}
	for _, friend := range all {
		if friend.Category != "" {
			categories[friend.Category] = true
		}
	}
	for category := range categories {
		result.Categories = append(result.Categories, category)
	}
	slices.SortFunc(result.Categories, func(a, b string) int {
		if cmp := strings.Compare(strings.ToLower(a), strings.ToLower(b)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a, b)
	})
	sum := sha256.Sum256([]byte(result.Seed))
	factor := int64(binary.BigEndian.Uint32(sum[:4])%2147483646) + 1
	offset := int64(binary.BigEndian.Uint32(sum[4:8]) & 0x7fffffff)
	slices.SortFunc(all, func(a, b Friend) int {
		cmp := 0
		switch result.Sort {
		case "order":
			cmp = compareInt(a.SortOrder, b.SortOrder)
			if cmp == 0 {
				cmp = a.CreatedAt.Compare(b.CreatedAt)
			}
			if cmp == 0 {
				an, _ := strconv.ParseInt(a.LegacyID, 10, 64)
				bn, _ := strconv.ParseInt(b.LegacyID, 10, 64)
				cmp = compareInt64(an, bn)
			}
		case "name":
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case "category":
			cmp = strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
			if cmp == 0 {
				cmp = compareInt(a.SortOrder, b.SortOrder)
			}
			if cmp == 0 {
				cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			}
		case "random":
			cmp = compareInt64((shuffleKey(a.ID)*factor+offset)%2147483647, (shuffleKey(b.ID)*factor+offset)%2147483647)
		default:
			cmp = a.CreatedAt.Compare(b.CreatedAt)
			if cmp == 0 {
				cmp = compareInt(a.SortOrder, b.SortOrder)
			}
			if cmp == 0 {
				an, _ := strconv.ParseInt(a.LegacyID, 10, 64)
				bn, _ := strconv.ParseInt(b.LegacyID, 10, 64)
				cmp = compareInt64(an, bn)
			}
		}
		if cmp == 0 {
			cmp = strings.Compare(a.ID, b.ID)
		}
		if result.Direction == "desc" {
			cmp = -cmp
		}
		return cmp
	})
	if options.Snapshot {
		result.Snapshot = make([]Friend, len(all))
		for i, friend := range all {
			result.Snapshot[i] = public(friend)
		}
	}
	start := (result.Page - 1) * result.PageSize
	for _, friend := range all {
		if result.Category != "" && friend.Category != result.Category {
			continue
		}
		if result.Total >= start && len(result.Items) < result.PageSize {
			result.Items = append(result.Items, public(friend))
		}
		result.Total++
	}
	return result, nil
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
func compareInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
