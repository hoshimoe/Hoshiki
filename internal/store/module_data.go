package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/moduledata"
)

var _ moduledata.Provider = (*Store)(nil)

var moduleIdentifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

type moduleDefinition struct {
	definition  moduledata.Definition
	canonical   string
	collections map[string]map[string]bool
}

func normalizeModuleDefinition(input moduledata.Definition) (moduleDefinition, error) {
	out := moduleDefinition{definition: moduledata.Definition{ID: input.ID, Version: input.Version}, collections: map[string]map[string]bool{}}
	if !moduleName(input.ID, 64) || input.Version < 1 || input.Version > math.MaxInt32 || len(input.Collections) < 1 || len(input.Collections) > moduledata.MaxCollections {
		return out, moduledata.ErrInvalid
	}
	for _, collection := range input.Collections {
		if !moduleName(collection.Name, 48) || len(collection.Indexes) > moduledata.MaxIndexes {
			return out, moduledata.ErrInvalid
		}
		if _, exists := out.collections[collection.Name]; exists {
			return out, moduledata.ErrInvalid
		}
		indexes := map[string]bool{}
		item := moduledata.Collection{Name: collection.Name, Indexes: []string{}}
		for _, index := range collection.Indexes {
			if !moduleName(index, 48) || indexes[index] {
				return out, moduledata.ErrInvalid
			}
			indexes[index] = true
			item.Indexes = append(item.Indexes, index)
		}
		sort.Strings(item.Indexes)
		out.collections[collection.Name] = indexes
		out.definition.Collections = append(out.definition.Collections, item)
	}
	sort.Slice(out.definition.Collections, func(i, j int) bool { return out.definition.Collections[i].Name < out.definition.Collections[j].Name })
	raw, err := json.Marshal(out.definition)
	if err != nil || len(raw) > 64<<10 {
		return out, moduledata.ErrInvalid
	}
	out.canonical = string(raw)
	return out, nil
}

func moduleName(value string, max int) bool {
	return len(value) <= max && moduleIdentifier.MatchString(value)
}

func moduleText(value string, max int, empty bool) bool {
	if (!empty && strings.TrimSpace(value) == "") || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func moduleJSON(value json.RawMessage, max int) bool {
	return len(value) <= max && utf8.Valid(value) && json.Valid(value)
}

// EnsureModuleData creates only the generic private storage tables. Namespace
// migrations remain separate explicit transactions. Call on an unbound Store.
func (s *Store) EnsureModuleData(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// EnsureLock rejects caller-owned transactions before any implicit-commit DDL.
	if err := s.db.EnsureLock(ctx); err != nil {
		return err
	}
	indexType := "VARCHAR(512)"
	if s.Driver() == "mysql" {
		indexType = "VARBINARY(512)"
	}
	schema := `CREATE TABLE IF NOT EXISTS module_namespaces (
namespace_id VARCHAR(64) PRIMARY KEY,version INTEGER NOT NULL,definition TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS module_records (
namespace_id VARCHAR(64) NOT NULL,collection_name VARCHAR(48) NOT NULL,record_id VARCHAR(160) NOT NULL,
data TEXT NOT NULL,index_data TEXT NOT NULL,revision INTEGER NOT NULL,deleted INTEGER NOT NULL,
created_at VARCHAR(64) NOT NULL,updated_at VARCHAR(64) NOT NULL,
PRIMARY KEY(namespace_id,collection_name,record_id),
FOREIGN KEY(namespace_id) REFERENCES module_namespaces(namespace_id));
CREATE TABLE IF NOT EXISTS module_indexes (
namespace_id VARCHAR(64) NOT NULL,collection_name VARCHAR(48) NOT NULL,record_id VARCHAR(160) NOT NULL,
index_name VARCHAR(48) NOT NULL,index_value ` + indexType + ` NOT NULL,
PRIMARY KEY(namespace_id,collection_name,record_id,index_name),
FOREIGN KEY(namespace_id,collection_name,record_id) REFERENCES module_records(namespace_id,collection_name,record_id) ON DELETE CASCADE);
CREATE INDEX IF NOT EXISTS module_indexes_lookup ON module_indexes(namespace_id,collection_name,index_name,index_value,record_id);
CREATE TABLE IF NOT EXISTS module_mutations (
namespace_id VARCHAR(64) NOT NULL,actor VARCHAR(160) NOT NULL,operation VARCHAR(96) NOT NULL,mutation_key VARCHAR(160) NOT NULL,
payload_hash VARCHAR(64) NOT NULL,result TEXT NOT NULL,created_at VARCHAR(64) NOT NULL,
PRIMARY KEY(namespace_id,actor,operation,mutation_key),
FOREIGN KEY(namespace_id) REFERENCES module_namespaces(namespace_id));`
	if s.Driver() == "postgres" {
		// Consistent bytewise ordering/equality across deployment locales.
		schema = regexp.MustCompile(`VARCHAR\(([0-9]+)\)`).ReplaceAllString(schema, `VARCHAR($1) COLLATE "C"`)
	}
	_, err := s.db.ExecContext(ctx, schema)
	if err != nil {
		return err
	}
	if s.Driver() == "sqlite" {
		// Self-heal any orphaned index rows from external deletions and enforce
		// cleanup via triggers even on existing tables lacking ON DELETE CASCADE.
		if _, err = s.db.ExecContext(ctx, `DELETE FROM module_indexes WHERE NOT EXISTS (SELECT 1 FROM module_records r WHERE r.namespace_id=module_indexes.namespace_id AND r.collection_name=module_indexes.collection_name AND r.record_id=module_indexes.record_id AND r.deleted=0)`); err != nil {
			return err
		}
		if raw := s.db.Raw(); raw != nil {
			for _, stmt := range []string{
				`CREATE TRIGGER IF NOT EXISTS module_records_after_delete AFTER DELETE ON module_records BEGIN DELETE FROM module_indexes WHERE namespace_id=OLD.namespace_id AND collection_name=OLD.collection_name AND record_id=OLD.record_id; END`,
				`CREATE TRIGGER IF NOT EXISTS module_records_after_soft_delete AFTER UPDATE OF deleted ON module_records WHEN NEW.deleted<>0 BEGIN DELETE FROM module_indexes WHERE namespace_id=NEW.namespace_id AND collection_name=NEW.collection_name AND record_id=NEW.record_id; END`,
			} {
				if _, err = raw.ExecContext(ctx, stmt); err != nil {
					return err
				}
			}
		}
	}
	return s.ensureModuleEvents(ctx)
}

func moduleTablesReady(ctx context.Context, db *database.DB) error {
	for _, table := range []string{"module_namespaces", "module_records", "module_indexes", "module_mutations"} {
		exists, err := db.TableExists(ctx, table)
		if err != nil {
			return err
		}
		if !exists {
			return moduledata.ErrNotReady
		}
	}
	return moduleEventTablesReady(ctx, db)
}

func requireModuleDefinition(ctx context.Context, q querier, definition moduleDefinition) error {
	var version int
	var stored string
	err := q.QueryRowContext(ctx, "SELECT version,definition FROM module_namespaces WHERE namespace_id=?", definition.definition.ID).Scan(&version, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return moduledata.ErrNotReady
	}
	if err != nil {
		return err
	}
	if version != definition.definition.Version || stored != definition.canonical {
		return moduledata.ErrNotReady
	}
	return nil
}

func (s *Store) OpenModule(ctx context.Context, input moduledata.Definition) (moduledata.Namespace, error) {
	definition, err := normalizeModuleDefinition(input)
	if err != nil {
		return nil, err
	}
	if err := moduleTablesReady(ctx, s.db); err != nil {
		return nil, err
	}
	if err := requireModuleDefinition(ctx, s.db, definition); err != nil {
		return nil, err
	}
	return &moduleNamespace{store: s, definition: definition}, nil
}

func (s *Store) MigrateModule(ctx context.Context, input moduledata.Definition, migrate func(moduledata.Tx, int) error) error {
	definition, err := normalizeModuleDefinition(input)
	if err != nil {
		return err
	}
	if err := moduleTablesReady(ctx, s.db); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldVersion int
	var stored string
	err = tx.QueryRowContext(ctx, "SELECT version,definition FROM module_namespaces WHERE namespace_id=?", input.ID).Scan(&oldVersion, &stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if oldVersion > input.Version || oldVersion == input.Version && stored != definition.canonical {
			return moduledata.ErrConflict
		}
		if oldVersion == input.Version {
			return tx.Commit()
		}
	} else {
		oldVersion = 0
		if _, err := tx.ExecContext(ctx, "INSERT INTO module_namespaces(namespace_id,version,definition) VALUES(?,?,?)", input.ID, input.Version, definition.canonical); err != nil {
			return err
		}
	}
	view := newModuleTx(ctx, tx, definition)
	defer view.active.Store(false)
	if migrate != nil {
		if err := migrate(view, oldVersion); err != nil {
			return err
		}
	}
	view.active.Store(false)
	if err := rebuildModuleIndexes(ctx, tx, definition); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE module_namespaces SET version=?,definition=? WHERE namespace_id=?", input.Version, definition.canonical, input.ID); err != nil {
		return err
	}
	return tx.Commit()
}

type moduleNamespace struct {
	store      *Store
	definition moduleDefinition
}

func (n *moduleNamespace) View(ctx context.Context, callback func(moduledata.Tx) error) error {
	if callback == nil {
		return moduledata.ErrInvalid
	}
	tx, err := n.store.db.BeginSnapshot(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireModuleDefinition(ctx, tx, n.definition); err != nil {
		return err
	}
	view := newModuleTx(ctx, tx, n.definition)
	view.readOnly = true
	defer view.active.Store(false)
	if err := callback(view); err != nil {
		return err
	}
	view.active.Store(false)
	return tx.Commit()
}

func (n *moduleNamespace) Get(ctx context.Context, collection, id string) (moduledata.Record, error) {
	if !n.definition.validRecordID(collection, id) {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	tx, err := n.store.db.BeginSnapshot(ctx)
	if err != nil {
		return moduledata.Record{}, err
	}
	defer tx.Rollback()
	if err := requireModuleDefinition(ctx, tx, n.definition); err != nil {
		return moduledata.Record{}, err
	}
	value, err := readModuleRecord(ctx, tx, n.definition.definition.ID, collection, id, false)
	if err != nil {
		return moduledata.Record{}, err
	}
	return value.record, tx.Commit()
}

func (n *moduleNamespace) List(ctx context.Context, query moduledata.Query) (moduledata.Page, error) {
	if !n.definition.validQuery(query) {
		return moduledata.Page{}, moduledata.ErrInvalid
	}
	tx, err := n.store.db.BeginSnapshot(ctx)
	if err != nil {
		return moduledata.Page{}, err
	}
	defer tx.Rollback()
	if err := requireModuleDefinition(ctx, tx, n.definition); err != nil {
		return moduledata.Page{}, err
	}
	page, err := listModuleRecords(ctx, tx, n.definition, query)
	if err != nil {
		return moduledata.Page{}, err
	}
	return page, tx.Commit()
}

func (n *moduleNamespace) Update(ctx context.Context, actor, operation, key string, payload json.RawMessage, callback func(moduledata.Tx) (json.RawMessage, error)) (json.RawMessage, error) {
	if !moduleText(actor, 160, false) || !moduleText(operation, 96, false) || !moduleText(key, 160, false) || !moduleJSON(payload, moduledata.MaxMutationBytes) || callback == nil {
		return nil, moduledata.ErrInvalid
	}
	if err := moduleEventTablesReady(ctx, n.store.db); err != nil {
		return nil, err
	}
	tx, err := n.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireModuleDefinition(ctx, tx, n.definition); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	var priorHash, result string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,result FROM module_mutations WHERE namespace_id=? AND actor=? AND operation=? AND mutation_key=?", n.definition.definition.ID, actor, operation, key).Scan(&priorHash, &result)
	if err == nil {
		if priorHash != hash {
			return nil, moduledata.ErrConflict
		}
		if !moduleJSON(json.RawMessage(result), moduledata.MaxMutationBytes) {
			return nil, moduledata.ErrInvalid
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return json.RawMessage(result), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	view := newModuleTx(ctx, tx, n.definition)
	view.eventActor, view.eventOperation = actor, operation
	defer view.active.Store(false)
	out, err := callback(view)
	view.active.Store(false)
	if err != nil {
		return nil, err
	}
	if !moduleJSON(out, moduledata.MaxMutationBytes) {
		return nil, moduledata.ErrInvalid
	}
	// Copy caller-owned memory before recording or returning the result.
	out = append(json.RawMessage(nil), out...)
	if err := view.flushEvents(); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO module_mutations(namespace_id,actor,operation,mutation_key,payload_hash,result,created_at) VALUES(?,?,?,?,?,?,?)", n.definition.definition.ID, actor, operation, key, hash, string(out), now()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

type moduleTx struct {
	ctx            context.Context
	tx             *database.Tx
	definition     moduleDefinition
	active         atomic.Bool
	readOnly       bool
	eventActor     string
	eventOperation string
	events         []moduledata.Event
}

func newModuleTx(ctx context.Context, tx *database.Tx, definition moduleDefinition) *moduleTx {
	view := &moduleTx{ctx: ctx, tx: tx, definition: definition}
	view.active.Store(true)
	return view
}

func (t *moduleTx) ready() error {
	if !t.active.Load() {
		return moduledata.ErrNotReady
	}
	return t.ctx.Err()
}

func (d moduleDefinition) validRecordID(collection, id string) bool {
	_, exists := d.collections[collection]
	return exists && moduleText(id, 160, false)
}

func (d moduleDefinition) validRecord(collection string, record moduledata.Record) bool {
	if !d.validRecordID(collection, record.ID) || !moduleJSON(record.Data, moduledata.MaxDataBytes) {
		return false
	}
	indexes := d.collections[collection]
	if len(record.Indexes) != len(indexes) {
		return false
	}
	for name, value := range record.Indexes {
		if !indexes[name] || !moduleText(value, moduledata.MaxIndexBytes, true) {
			return false
		}
	}
	return true
}

func (d moduleDefinition) validQuery(query moduledata.Query) bool {
	indexes, exists := d.collections[query.Collection]
	if !exists || query.Limit < 1 || query.Limit > 100 || query.Offset < 0 || query.Offset > 1000000 || query.OrderBy != "" && !indexes[query.OrderBy] {
		return false
	}
	for name, value := range query.Filters {
		if !indexes[name] || !moduleText(value, moduledata.MaxIndexBytes, true) {
			return false
		}
	}
	return true
}

type moduleStoredRecord struct {
	record  moduledata.Record
	deleted bool
}

const moduleRecordFields = "r.record_id,r.data,r.index_data,r.revision,r.created_at,r.updated_at,r.deleted"

func scanModuleRecord(row scanner) (moduleStoredRecord, error) {
	var value moduleStoredRecord
	var data, indexes, created, updated string
	err := row.Scan(&value.record.ID, &data, &indexes, &value.record.Revision, &created, &updated, &value.deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return value, moduledata.ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if !moduleJSON(json.RawMessage(data), moduledata.MaxDataBytes) || len(indexes) > 64<<10 || json.Unmarshal([]byte(indexes), &value.record.Indexes) != nil || value.record.Revision < 1 {
		return value, moduledata.ErrInvalid
	}
	value.record.Data = json.RawMessage(data)
	value.record.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return value, moduledata.ErrInvalid
	}
	value.record.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return value, moduledata.ErrInvalid
	}
	if value.record.Indexes == nil {
		value.record.Indexes = map[string]string{}
	}
	return value, nil
}

func readModuleRecord(ctx context.Context, q querier, namespace, collection, id string, tombstone bool) (moduleStoredRecord, error) {
	value, err := scanModuleRecord(q.QueryRowContext(ctx, "SELECT "+moduleRecordFields+" FROM module_records r WHERE r.namespace_id=? AND r.collection_name=? AND r.record_id=?", namespace, collection, id))
	if err == nil && value.deleted && !tombstone {
		return moduleStoredRecord{}, moduledata.ErrNotFound
	}
	return value, err
}

func (t *moduleTx) Get(collection, id string) (moduledata.Record, error) {
	if err := t.ready(); err != nil {
		return moduledata.Record{}, err
	}
	if !t.definition.validRecordID(collection, id) {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	value, err := readModuleRecord(t.ctx, t.tx, t.definition.definition.ID, collection, id, false)
	return value.record, err
}

func (t *moduleTx) List(query moduledata.Query) (moduledata.Page, error) {
	if err := t.ready(); err != nil {
		return moduledata.Page{}, err
	}
	if !t.definition.validQuery(query) {
		return moduledata.Page{}, moduledata.ErrInvalid
	}
	return listModuleRecords(t.ctx, t.tx, t.definition, query)
}

func listModuleRecords(ctx context.Context, tx *database.Tx, definition moduleDefinition, query moduledata.Query) (moduledata.Page, error) {
	from := " FROM module_records r"
	args := []any{}
	if query.OrderBy != "" {
		from += " JOIN module_indexes sort_index ON sort_index.namespace_id=r.namespace_id AND sort_index.collection_name=r.collection_name AND sort_index.record_id=r.record_id AND sort_index.index_name=?"
		args = append(args, query.OrderBy)
	}
	from += " WHERE r.namespace_id=? AND r.collection_name=? AND r.deleted=0"
	args = append(args, definition.definition.ID, query.Collection)
	keys := make([]string, 0, len(query.Filters))
	for name := range query.Filters {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		from += " AND EXISTS(SELECT 1 FROM module_indexes filter_index WHERE filter_index.namespace_id=r.namespace_id AND filter_index.collection_name=r.collection_name AND filter_index.record_id=r.record_id AND filter_index.index_name=? AND filter_index.index_value=?)"
		args = append(args, name, query.Filters[name])
	}
	result := moduledata.Page{Items: []moduledata.Record{}}
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&result.Total); err != nil {
		return result, err
	}
	order := "r.record_id"
	if query.OrderBy != "" {
		order = "sort_index.index_value"
	}
	if query.Descending {
		order += " DESC"
	} else {
		order += " ASC"
	}
	if query.OrderBy != "" {
		order += ",r.record_id ASC"
	}
	pageArgs := append(append([]any(nil), args...), query.Limit, query.Offset)
	rows, err := tx.QueryContext(ctx, "SELECT "+moduleRecordFields+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", pageArgs...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		value, err := scanModuleRecord(rows)
		if err != nil {
			return moduledata.Page{}, err
		}
		result.Items = append(result.Items, value.record)
	}
	return result, rows.Err()
}

func (t *moduleTx) Put(collection string, record moduledata.Record, expected int64) (moduledata.Record, error) {
	if err := t.ready(); err != nil {
		return moduledata.Record{}, err
	}
	if t.readOnly || expected < 0 || expected == math.MaxInt64 || !t.definition.validRecord(collection, record) {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	namespace := t.definition.definition.ID
	prior, err := readModuleRecord(t.ctx, t.tx, namespace, collection, record.ID, true)
	exists := err == nil
	if err != nil && !errors.Is(err, moduledata.ErrNotFound) {
		return moduledata.Record{}, err
	}
	if expected == 0 {
		if exists && !prior.deleted {
			return moduledata.Record{}, moduledata.ErrConflict
		}
	} else if !exists || prior.deleted || prior.record.Revision != expected {
		return moduledata.Record{}, moduledata.ErrConflict
	}
	if exists && prior.record.Revision == math.MaxInt64 {
		return moduledata.Record{}, moduledata.ErrConflict
	}
	record.Data = append(json.RawMessage(nil), record.Data...)
	indexes := make(map[string]string, len(record.Indexes))
	for name, value := range record.Indexes {
		indexes[name] = value
	}
	record.Indexes = indexes
	record.Revision = 1
	record.CreatedAt, record.UpdatedAt = time.Now().UTC(), time.Now().UTC()
	if exists {
		record.Revision = prior.record.Revision + 1
		if !prior.deleted {
			record.CreatedAt = prior.record.CreatedAt
		}
	}
	rawIndexes, err := json.Marshal(record.Indexes)
	if err != nil {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	if exists {
		_, err = t.tx.ExecContext(t.ctx, "UPDATE module_records SET data=?,index_data=?,revision=?,deleted=0,created_at=?,updated_at=? WHERE namespace_id=? AND collection_name=? AND record_id=?", string(record.Data), string(rawIndexes), record.Revision, stamp(record.CreatedAt), stamp(record.UpdatedAt), namespace, collection, record.ID)
	} else {
		_, err = t.tx.ExecContext(t.ctx, "INSERT INTO module_records(namespace_id,collection_name,record_id,data,index_data,revision,deleted,created_at,updated_at) VALUES(?,?,?,?,?,?,0,?,?)", namespace, collection, record.ID, string(record.Data), string(rawIndexes), record.Revision, stamp(record.CreatedAt), stamp(record.UpdatedAt))
	}
	if err != nil {
		return moduledata.Record{}, moduleSQLError(err)
	}
	if err := writeModuleIndexes(t.ctx, t.tx, namespace, collection, record); err != nil {
		return moduledata.Record{}, err
	}
	return record, nil
}

func (t *moduleTx) Delete(collection, id string, expected int64) error {
	if err := t.ready(); err != nil {
		return err
	}
	if t.readOnly || expected < 1 || expected == math.MaxInt64 || !t.definition.validRecordID(collection, id) {
		return moduledata.ErrInvalid
	}
	namespace := t.definition.definition.ID
	prior, err := readModuleRecord(t.ctx, t.tx, namespace, collection, id, true)
	if err != nil {
		return err
	}
	if prior.deleted || prior.record.Revision != expected {
		return moduledata.ErrConflict
	}
	if _, err := t.tx.ExecContext(t.ctx, "DELETE FROM module_indexes WHERE namespace_id=? AND collection_name=? AND record_id=?", namespace, collection, id); err != nil {
		return err
	}
	// Keep the counter while discarding document/index values. This prevents an
	// old CAS revision from becoming valid after a record with the same ID returns.
	_, err = t.tx.ExecContext(t.ctx, "UPDATE module_records SET data='null',index_data='{}',revision=?,deleted=1,updated_at=? WHERE namespace_id=? AND collection_name=? AND record_id=?", prior.record.Revision+1, now(), namespace, collection, id)
	return err
}

func moduleSQLError(err error) error {
	if database.IsConstraint(err) {
		return moduledata.ErrConflict
	}
	return err
}

func writeModuleIndexes(ctx context.Context, tx *database.Tx, namespace, collection string, record moduledata.Record) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM module_indexes WHERE namespace_id=? AND collection_name=? AND record_id=?", namespace, collection, record.ID); err != nil {
		return err
	}
	keys := make([]string, 0, len(record.Indexes))
	for name := range record.Indexes {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if _, err := tx.ExecContext(ctx, "INSERT INTO module_indexes(namespace_id,collection_name,record_id,index_name,index_value) VALUES(?,?,?,?,?)", namespace, collection, record.ID, name, record.Indexes[name]); err != nil {
			return moduleSQLError(err)
		}
	}
	return nil
}

func rebuildModuleIndexes(ctx context.Context, tx *database.Tx, definition moduleDefinition) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM module_indexes WHERE namespace_id=?", definition.definition.ID); err != nil {
		return err
	}
	lastCollection, lastID := "", ""
	for {
		rows, err := tx.QueryContext(ctx, "SELECT r.collection_name,"+moduleRecordFields+" FROM module_records r WHERE r.namespace_id=? AND r.deleted=0 AND (r.collection_name>? OR (r.collection_name=? AND r.record_id>?)) ORDER BY r.collection_name,r.record_id LIMIT 20", definition.definition.ID, lastCollection, lastCollection, lastID)
		if err != nil {
			return err
		}
		type item struct {
			collection string
			record     moduledata.Record
		}
		batch := []item{}
		for rows.Next() {
			var collection, id, data, indexes, created, updated string
			var revision int64
			var deleted bool
			if err := rows.Scan(&collection, &id, &data, &indexes, &revision, &created, &updated, &deleted); err != nil {
				rows.Close()
				return err
			}
			var indexValues map[string]string
			if len(data) > moduledata.MaxDataBytes || len(indexes) > 64<<10 || json.Unmarshal([]byte(indexes), &indexValues) != nil {
				rows.Close()
				return moduledata.ErrInvalid
			}
			record := moduledata.Record{ID: id, Data: json.RawMessage(data), Indexes: indexValues}
			if !definition.validRecord(collection, record) {
				rows.Close()
				return moduledata.ErrInvalid
			}
			batch = append(batch, item{collection: collection, record: record})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, item := range batch {
			if err := writeModuleIndexes(ctx, tx, definition.definition.ID, item.collection, item.record); err != nil {
				return err
			}
			lastCollection, lastID = item.collection, item.record.ID
		}
	}
}
