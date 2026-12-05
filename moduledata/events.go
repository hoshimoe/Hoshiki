package moduledata

import (
	"context"
	"encoding/json"
	"time"
)

const (
	MaxEventsPerUpdate = 64
	MaxEventBytes      = 64 << 10
)

// Event is a private, durable fact in one module's journal. Sequence is scoped
// to its namespace and increases in commit order. Data must be valid UTF-8 JSON.
type Event struct {
	Sequence  int64           `json:"sequence"`
	Topic     string          `json:"topic"`
	Data      json.RawMessage `json:"data"`
	Actor     string          `json:"actor,omitempty"`
	Operation string          `json:"operation"`
	CreatedAt time.Time       `json:"created_at"`
}

type EventPage struct {
	Items []Event `json:"items"`
	Next  int64   `json:"next"`
}

// EventWriter is an optional Tx capability. Emit copies a JSON payload of at
// most MaxEventBytes; topics are lowercase identifiers of at most 96 bytes,
// separated by dots or hyphens. At most MaxEventsPerUpdate events may be emitted
// in an Update callback. Actor and Operation come from that Update. Emission is
// forbidden in View and migration callbacks. Events commit atomically with the
// records and mutation receipt; a replay does not emit again. The Tx must not be
// retained or used concurrently after its callback.
type EventWriter interface {
	Emit(topic string, data json.RawMessage) error
}

// EventReader is an optional Namespace capability. Events returns only this
// namespace's committed events, ordered by Sequence ascending, after the given
// exclusive cursor. after must be nonnegative and limit must be 1..100. Next is
// the last returned sequence, or after when there are no results. A cursor is
// advanced only after the consumer has successfully processed its page.
type EventReader interface {
	Events(ctx context.Context, after int64, limit int) (EventPage, error)
}
