// Package moduledata defines isolated, transactional document storage for
// application modules. Providers expose declared collections and exact indexes,
// never SQL or another module's namespace. Module data is private site data.
package moduledata

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrInvalid  = errors.New("invalid module data")
	ErrConflict = errors.New("module data conflict")
	ErrNotFound = errors.New("module record not found")
	ErrNotReady = errors.New("module data is not initialized for this definition")
)

const (
	MaxCollections   = 32
	MaxIndexes       = 16
	MaxDataBytes     = 1 << 20
	MaxMutationBytes = 1 << 20
	MaxIndexBytes    = 512
)

type Definition struct {
	ID          string       `json:"id"`
	Version     int          `json:"version"`
	Collections []Collection `json:"collections"`
}

type Collection struct {
	Name    string   `json:"name"`
	Indexes []string `json:"indexes"`
}

// Record has an opaque valid JSON document and a value for every declared index,
// including empty strings. Put assigns its revision and UTC timestamps; incoming
// Revision, CreatedAt and UpdatedAt do not override provider-managed values.
type Record struct {
	ID        string            `json:"id"`
	Data      json.RawMessage   `json:"data"`
	Indexes   map[string]string `json:"indexes"`
	Revision  int64             `json:"revision"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Query filters are exact, case-sensitive matches on declared indexes. OrderBy
// is a declared index or empty for ID order. Ties use ID ascending. Index and ID
// comparisons use binary Unicode ordering, without normalization or folding.
// Limit must be 1..100 and Offset 0..1,000,000. Total precedes pagination.
type Query struct {
	Collection string
	Filters    map[string]string
	OrderBy    string
	Descending bool
	Offset     int
	Limit      int
}

type Page struct {
	Items []Record `json:"items"`
	Total int      `json:"total"`
}

type Namespace interface {
	Get(context.Context, string, string) (Record, error)
	List(context.Context, Query) (Page, error)
	// View supplies one consistent read snapshot. Put and Delete return
	// ErrInvalid in this callback; the Tx expires when the callback returns.
	View(context.Context, func(Tx) error) error
	// Update atomically commits callback changes and its valid JSON result.
	// Reusing namespace/actor/operation/key with byte-identical valid JSON payload
	// returns the original result without calling fn. A different payload conflicts.
	// Whitespace and object-member order are significant for payload identity.
	Update(ctx context.Context, actor, operation, key string, payload json.RawMessage, fn func(Tx) (json.RawMessage, error)) (json.RawMessage, error)
}

// Tx is valid only during its callback and must be used by one goroutine. The
// callback must use this Tx, not re-enter its Namespace or caller's repository.
// CAS expected=0 creates an absent record; expected>0 updates an existing one.
// Delete requires its current positive revision. Recreating a deleted ID gets a
// greater revision, so stale writes cannot succeed through deletion/recreation.
type Tx interface {
	Get(collection, id string) (Record, error)
	List(Query) (Page, error)
	Put(collection string, record Record, expected int64) (Record, error)
	Delete(collection, id string, expected int64) error
}

type Provider interface {
	// MigrateModule explicitly creates or advances a namespace transactionally.
	// oldVersion=0 denotes first creation. Repeating an identical initialized
	// definition does not run fn again. No schema downgrade is allowed. Callback
	// operations use the new definition; all surviving records must satisfy it.
	MigrateModule(ctx context.Context, definition Definition, fn func(Tx, int) error) error
	// OpenModule validates an already migrated definition and performs no DDL.
	OpenModule(context.Context, Definition) (Namespace, error)
}
