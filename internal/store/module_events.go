package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"regexp"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/moduledata"
)

var (
	_                moduledata.EventWriter = (*moduleTx)(nil)
	_                moduledata.EventReader = (*moduleNamespace)(nil)
	moduleEventTopic                        = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
)

func (s *Store) ensureModuleEvents(ctx context.Context) error {
	schema := `CREATE TABLE IF NOT EXISTS module_event_sequences (
namespace_id VARCHAR(64) PRIMARY KEY,sequence INTEGER NOT NULL,
FOREIGN KEY(namespace_id) REFERENCES module_namespaces(namespace_id));
CREATE TABLE IF NOT EXISTS module_events (
namespace_id VARCHAR(64) NOT NULL,sequence INTEGER NOT NULL,topic VARCHAR(96) NOT NULL,
data TEXT NOT NULL,actor VARCHAR(160) NOT NULL,operation VARCHAR(96) NOT NULL,created_at VARCHAR(64) NOT NULL,
PRIMARY KEY(namespace_id,sequence),
FOREIGN KEY(namespace_id) REFERENCES module_namespaces(namespace_id));`
	if s.Driver() == "postgres" {
		schema = regexp.MustCompile(`VARCHAR\(([0-9]+)\)`).ReplaceAllString(schema, `VARCHAR($1) COLLATE "C"`)
	}
	_, err := s.db.ExecContext(ctx, schema)
	return err
}

func moduleEventTablesReady(ctx context.Context, db *database.DB) error {
	for _, table := range []struct {
		name    string
		columns []string
	}{
		{"module_event_sequences", []string{"namespace_id", "sequence"}},
		{"module_events", []string{"namespace_id", "sequence", "topic", "data", "actor", "operation", "created_at"}},
	} {
		exists, err := db.TableExists(ctx, table.name)
		if err != nil {
			return err
		}
		if !exists {
			return moduledata.ErrNotReady
		}
		for _, column := range table.columns {
			exists, err := db.ColumnExists(ctx, table.name, column)
			if err != nil {
				return err
			}
			if !exists {
				return moduledata.ErrNotReady
			}
		}
	}
	return nil
}

func validModuleEvent(event moduledata.Event) bool {
	return event.Sequence > 0 && len(event.Topic) <= 96 && moduleEventTopic.MatchString(event.Topic) &&
		moduleJSON(event.Data, moduledata.MaxEventBytes) && moduleText(event.Actor, 160, false) &&
		moduleText(event.Operation, 96, false) && !event.CreatedAt.IsZero()
}

func (t *moduleTx) Emit(topic string, data json.RawMessage) error {
	if err := t.ready(); err != nil {
		return err
	}
	if t.readOnly || t.eventActor == "" || t.eventOperation == "" || len(t.events) >= moduledata.MaxEventsPerUpdate || len(topic) > 96 || !moduleEventTopic.MatchString(topic) || !moduleJSON(data, moduledata.MaxEventBytes) {
		return moduledata.ErrInvalid
	}
	t.events = append(t.events, moduledata.Event{Topic: topic, Data: append(json.RawMessage(nil), data...), Actor: t.eventActor, Operation: t.eventOperation, CreatedAt: time.Now().UTC()})
	return nil
}

func moduleEventSequence(ctx context.Context, q querier, namespace string) (int64, bool, error) {
	var sequence int64
	err := q.QueryRowContext(ctx, "SELECT sequence FROM module_event_sequences WHERE namespace_id=?", namespace).Scan(&sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err == nil && sequence < 0 {
		err = moduledata.ErrInvalid
	}
	return sequence, err == nil, err
}

func insertModuleEvent(ctx context.Context, tx *database.Tx, namespace string, event moduledata.Event) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO module_events(namespace_id,sequence,topic,data,actor,operation,created_at) VALUES(?,?,?,?,?,?,?)", namespace, event.Sequence, event.Topic, string(event.Data), event.Actor, event.Operation, stamp(event.CreatedAt))
	return err
}

func setModuleEventSequence(ctx context.Context, tx *database.Tx, namespace string, sequence int64, exists bool) error {
	if exists {
		_, err := tx.ExecContext(ctx, "UPDATE module_event_sequences SET sequence=? WHERE namespace_id=?", sequence, namespace)
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO module_event_sequences(namespace_id,sequence) VALUES(?,?)", namespace, sequence)
	return err
}

func (t *moduleTx) flushEvents() error {
	if len(t.events) == 0 {
		return t.ctx.Err()
	}
	namespace := t.definition.definition.ID
	sequence, exists, err := moduleEventSequence(t.ctx, t.tx, namespace)
	if err != nil {
		return err
	}
	if sequence > math.MaxInt64-int64(len(t.events)) {
		return moduledata.ErrConflict
	}
	for _, event := range t.events {
		sequence++
		event.Sequence = sequence
		if err := insertModuleEvent(t.ctx, t.tx, namespace, event); err != nil {
			return err
		}
	}
	return setModuleEventSequence(t.ctx, t.tx, namespace, sequence, exists)
}

const moduleEventFields = "sequence,topic,data,actor,operation,created_at"

func scanModuleEvent(row scanner) (moduledata.Event, error) {
	var event moduledata.Event
	var data, created string
	if err := row.Scan(&event.Sequence, &event.Topic, &data, &event.Actor, &event.Operation, &created); err != nil {
		return event, err
	}
	event.Data = json.RawMessage(data)
	var err error
	event.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil || !validModuleEvent(event) {
		return moduledata.Event{}, moduledata.ErrInvalid
	}
	return event, nil
}

func readModuleEvents(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, namespace string, after int64, limit int) (moduledata.EventPage, error) {
	page := moduledata.EventPage{Items: []moduledata.Event{}, Next: after}
	rows, err := q.QueryContext(ctx, "SELECT "+moduleEventFields+" FROM module_events WHERE namespace_id=? AND sequence>? ORDER BY sequence ASC LIMIT ?", namespace, after, limit)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		event, err := scanModuleEvent(rows)
		if err != nil {
			return moduledata.EventPage{}, err
		}
		page.Items = append(page.Items, event)
		page.Next = event.Sequence
	}
	return page, rows.Err()
}

func (n *moduleNamespace) Events(ctx context.Context, after int64, limit int) (moduledata.EventPage, error) {
	if after < 0 || limit < 1 || limit > 100 {
		return moduledata.EventPage{}, moduledata.ErrInvalid
	}
	if err := moduleEventTablesReady(ctx, n.store.db); err != nil {
		return moduledata.EventPage{}, err
	}
	tx, err := n.store.db.BeginSnapshot(ctx)
	if err != nil {
		return moduledata.EventPage{}, err
	}
	defer tx.Rollback()
	if err := requireModuleDefinition(ctx, tx, n.definition); err != nil {
		return moduledata.EventPage{}, err
	}
	page, err := readModuleEvents(ctx, tx, n.definition.definition.ID, after, limit)
	if err != nil {
		return moduledata.EventPage{}, err
	}
	return page, tx.Commit()
}

// importModuleEvents merges an entire namespace journal without emitting new
// events. Existing cursors and facts may never be rolled back or overwritten.
func importModuleEvents(ctx context.Context, tx *database.Tx, namespace string, events []moduledata.Event, highWater int64) error {
	if highWater < 0 || len(events) > maxModuleSnapshotItems {
		return ErrInvalid
	}
	var last int64
	for _, event := range events {
		if !validModuleEvent(event) || event.Sequence != last+1 {
			return ErrInvalid
		}
		last = event.Sequence
	}
	if last != highWater {
		return ErrInvalid
	}
	current, exists, err := moduleEventSequence(ctx, tx, namespace)
	if err != nil {
		return err
	}
	if current > highWater {
		return ErrConflict
	}
	for _, event := range events {
		event.CreatedAt = event.CreatedAt.UTC()
		if event.Sequence <= current {
			prior, err := scanModuleEvent(tx.QueryRowContext(ctx, "SELECT "+moduleEventFields+" FROM module_events WHERE namespace_id=? AND sequence=?", namespace, event.Sequence))
			if errors.Is(err, sql.ErrNoRows) || err == nil && !reflect.DeepEqual(prior, event) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			continue
		}
		if err := insertModuleEvent(ctx, tx, namespace, event); err != nil {
			return err
		}
	}
	if current == highWater {
		return nil
	}
	return setModuleEventSequence(ctx, tx, namespace, highWater, exists)
}
