package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"reflect"

	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/moduledata"
)

const maxModuleSnapshotItems = 100000

// Export and import share the same total budgets across all namespaces. Refuse
// an oversized portable archive rather than exporting one we cannot restore.
func addModuleSnapshotItems(total *int, added int) error {
	if *total < 0 || added < 0 || added > maxModuleSnapshotItems || *total > maxModuleSnapshotItems-added {
		return ErrInvalid
	}
	*total += added
	return nil
}

func (s *Store) exportModuleData(ctx context.Context) ([]moduledata.Snapshot, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT definition FROM module_namespaces ORDER BY namespace_id")
	if err != nil {
		return nil, err
	}
	items := []moduledata.Snapshot{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		var definition moduledata.Definition
		if err = json.Unmarshal([]byte(raw), &definition); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, moduledata.Snapshot{Definition: definition, Records: []moduledata.StoredRecord{}})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	records, events := 0, 0
	for i := range items {
		if items[i].Definition.ID != "friends" {
			rows, err := s.db.QueryContext(ctx, "SELECT collection_name,record_id,data,index_data,revision,created_at,updated_at,deleted FROM module_records WHERE namespace_id=? ORDER BY collection_name,record_id", items[i].Definition.ID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				if err := addModuleSnapshotItems(&records, 1); err != nil {
					rows.Close()
					return nil, err
				}
				var value moduledata.StoredRecord
				var raw, indexes, created, updated string
				if err = rows.Scan(&value.Collection, &value.Record.ID, &raw, &indexes, &value.Record.Revision, &created, &updated, &value.Deleted); err != nil {
					rows.Close()
					return nil, err
				}
				value.Record.Data = json.RawMessage(raw)
				if err = json.Unmarshal([]byte(indexes), &value.Record.Indexes); err != nil {
					rows.Close()
					return nil, err
				}
				value.Record.CreatedAt, value.Record.UpdatedAt = parseTime(created), parseTime(updated)
				items[i].Records = append(items[i].Records, value)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		sequence, _, err := moduleEventSequence(ctx, s.db, items[i].Definition.ID)
		if err != nil {
			return nil, err
		}
		items[i].EventSequence = sequence
		var cursor int64
		for cursor < sequence {
			page, err := readModuleEvents(ctx, s.db, items[i].Definition.ID, cursor, 100)
			if err != nil {
				return nil, err
			}
			if page.Next <= cursor || page.Next > sequence {
				return nil, moduledata.ErrInvalid
			}
			if err := addModuleSnapshotItems(&events, len(page.Items)); err != nil {
				return nil, err
			}
			items[i].Events = append(items[i].Events, page.Items...)
			cursor = page.Next
		}
	}
	portable := items[:0]
	for _, item := range items {
		if item.Definition.ID == "friends" && item.EventSequence == 0 {
			continue
		}
		if item.Definition.ID == "notices" && len(item.Records) == 0 && item.EventSequence == 0 {
			continue
		}
		if item.Definition.ID == "linkapply" && len(item.Records) == 0 && item.EventSequence == 0 {
			continue
		}
		if item.Definition.ID == "circle" && len(item.Records) == 0 && item.EventSequence == 0 {
			continue
		}
		portable = append(portable, item)
	}
	return portable, nil
}

func importModuleData(ctx context.Context, tx *database.Tx, items []moduledata.Snapshot) error {
	if len(items) > 128 {
		return ErrInvalid
	}
	seen := map[string]bool{}
	records := 0
	events := 0
	for _, item := range items {
		definition, err := normalizeModuleDefinition(item.Definition)
		if err != nil {
			return moduleError(err)
		}
		id := item.Definition.ID
		// Friends retain their established record projection and migration IDs;
		// their module snapshot carries only the durable journal.
		if seen[id] || id == "friends" && len(item.Records) != 0 {
			return ErrInvalid
		}
		seen[id] = true
		if err := addModuleSnapshotItems(&records, len(item.Records)); err != nil {
			return err
		}
		if err := addModuleSnapshotItems(&events, len(item.Events)); err != nil {
			return err
		}
		var version int
		var raw string
		err = tx.QueryRowContext(ctx, "SELECT version,definition FROM module_namespaces WHERE namespace_id=?", id).Scan(&version, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			if id == "friends" {
				return ErrConflict
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO module_namespaces(namespace_id,version,definition) VALUES(?,?,?)", id, item.Definition.Version, definition.canonical); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if raw != definition.canonical || version != item.Definition.Version {
			return ErrConflict
		}
		if id == "friends" {
			if err := importModuleEvents(ctx, tx, id, item.Events, item.EventSequence); err != nil {
				return err
			}
			continue
		}
		seenRecords := map[string]bool{}
		for _, value := range item.Records {
			record := value.Record
			if record.Indexes == nil {
				record.Indexes = map[string]string{}
			}
			record.CreatedAt = record.CreatedAt.UTC()
			record.UpdatedAt = record.UpdatedAt.UTC()
			identity := value.Collection + "\x00" + record.ID
			if seenRecords[identity] || !moduleName(value.Collection, 48) || !moduleText(record.ID, 160, false) || record.Revision < 1 || record.Revision == math.MaxInt64 || record.CreatedAt.IsZero() || record.UpdatedAt.IsZero() || record.UpdatedAt.Before(record.CreatedAt) {
				return ErrInvalid
			}
			seenRecords[identity] = true
			if value.Deleted {
				if string(record.Data) != "null" || len(record.Indexes) != 0 {
					return ErrInvalid
				}
			} else if !definition.validRecord(value.Collection, record) {
				return ErrInvalid
			}
			prior, err := readModuleRecord(ctx, tx, id, value.Collection, record.ID, true)
			if err == nil {
				if prior.deleted != value.Deleted || !reflect.DeepEqual(prior.record, record) {
					return ErrConflict
				}
				continue
			}
			if !errors.Is(err, moduledata.ErrNotFound) {
				return err
			}
			indexes, _ := json.Marshal(record.Indexes)
			if _, err = tx.ExecContext(ctx, "INSERT INTO module_records(namespace_id,collection_name,record_id,data,index_data,revision,deleted,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)", id, value.Collection, record.ID, string(record.Data), string(indexes), record.Revision, value.Deleted, stamp(record.CreatedAt), stamp(record.UpdatedAt)); err != nil {
				return constraint(err)
			}
		}
		if err = rebuildModuleIndexes(ctx, tx, definition); err != nil {
			return moduleError(err)
		}
		if err = importModuleEvents(ctx, tx, id, item.Events, item.EventSequence); err != nil {
			return err
		}
	}
	return nil
}
