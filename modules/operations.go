package modules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
)

// Services is scoped to one module. Context lasts until runtime shutdown;
// the context supplied to Start bounds initialization only.
type Services struct {
	Context     context.Context
	Data        moduledata.Namespace
	Events      moduledata.EventReader
	Actions     moduleapi.Invoker
	EventSource func(string) (moduledata.EventReader, error)
}

type Stop func(context.Context) error
type Starter func(context.Context, Services) (Stop, error)

func copyDescriptor(d moduleapi.Descriptor) moduleapi.Descriptor {
	d.Emits = slices.Clone(d.Emits)
	return d
}

func validateOperations(entry *Registration) error {
	if len(entry.Operations) > 64 {
		return moduledata.ErrInvalid
	}
	seen := map[string]bool{}
	receipts := map[string]bool{}
	entry.Operations = slices.Clone(entry.Operations)
	entry.Manifest.Operations = nil
	for i, op := range entry.Operations {
		d := copyDescriptor(op.Descriptor)
		if !identifier.MatchString(d.Name) || len(d.Name) > 48 || seen[d.Name] || strings.TrimSpace(d.Title) == "" || len(d.Title) > 200 || !utf8.ValidString(d.Title) || strings.ContainsAny(d.Title, "\r\n\x00") || op.Handle == nil {
			return moduledata.ErrInvalid
		}
		if d.Kind != moduleapi.Query && d.Kind != moduleapi.Command {
			return moduledata.ErrInvalid
		}
		if d.Access.Public && (d.Kind != moduleapi.Query || d.Access.Admin || d.Access.Permission != "") {
			return moduledata.ErrInvalid
		}
		if d.Access.Permission != "" && (!identifier.MatchString(d.Access.Permission) || len(d.Access.Permission) > 96) {
			return moduledata.ErrInvalid
		}
		if d.Kind == moduleapi.Query && len(d.Emits) > 0 || len(d.Emits) > 32 {
			return moduledata.ErrInvalid
		}
		if op.Receipt != "" && (!identifier.MatchString(op.Receipt) || len(op.Receipt) > 96) {
			return moduledata.ErrInvalid
		}
		if d.Kind == moduleapi.Command {
			receipt := op.Receipt
			if receipt == "" {
				receipt = "operation." + d.Name
			}
			if receipts[receipt] {
				return moduledata.ErrInvalid
			}
			receipts[receipt] = true
		}
		topics := map[string]bool{}
		for _, topic := range d.Emits {
			if len(topic) > 96 || !identifier.MatchString(topic) || strings.Contains(topic, "_") || topics[topic] {
				return moduledata.ErrInvalid
			}
			topics[topic] = true
		}
		seen[d.Name] = true
		entry.Operations[i].Descriptor = d
		entry.Manifest.Operations = append(entry.Manifest.Operations, copyDescriptor(d))
	}
	if entry.Events != nil {
		a := *entry.Events
		if a.Public || a.Permission != "" && (!identifier.MatchString(a.Permission) || len(a.Permission) > 96) {
			return moduledata.ErrInvalid
		}
		entry.Events = &a
		entry.Manifest.Events = &a
	} else {
		entry.Manifest.Events = nil
	}
	return nil
}

func (r *Runtime) begin(ctx context.Context) (context.Context, func(), error) {
	r.gate.Lock()
	if r.closed {
		r.gate.Unlock()
		return nil, nil, moduleapi.ErrClosed
	}
	if !r.started {
		r.gate.Unlock()
		return nil, nil, moduledata.ErrNotReady
	}
	r.active.Add(1)
	r.gate.Unlock()
	linked, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.lifetime, cancel)
	return linked, func() { stop(); cancel(); r.active.Done() }, nil
}

func (r *Runtime) Operation(id, name string) (moduleapi.Descriptor, error) {
	operations, ok := r.operations[id]
	if !ok {
		return moduleapi.Descriptor{}, moduledata.ErrNotFound
	}
	op, ok := operations[name]
	if !ok {
		return moduleapi.Descriptor{}, moduledata.ErrNotFound
	}
	return copyDescriptor(op.Descriptor), nil
}

func (r *Runtime) EventsAccess(id string) (moduleapi.Access, error) {
	a, ok := r.eventAccess[id]
	if !ok {
		return moduleapi.Access{}, moduledata.ErrNotFound
	}
	return a, nil
}

// Catalog contains only operations/events the supplied principal may use.
// It never exposes handlers, documents or provider authentication material.
func (r *Runtime) Catalog(principal moduleapi.Principal) []Manifest {
	out := []Manifest{}
	for _, source := range r.manifests {
		m := copyManifest(source)
		m.Operations = nil
		m.Events = nil
		for _, op := range source.Operations {
			if op.Access.Check(principal) == nil {
				m.Operations = append(m.Operations, copyDescriptor(op))
			}
		}
		if source.Events != nil && source.Events.Check(principal) == nil {
			access := *source.Events
			m.Events = &access
		}
		if len(m.Operations) > 0 || m.Events != nil {
			out = append(out, m)
		}
	}
	return out
}

// Call applies authorization before reading data. Commands are one idempotent
// transaction including all emitted events; queries get a consistent read view.
func (r *Runtime) Call(ctx context.Context, id, name string, principal moduleapi.Principal, input json.RawMessage, key string) (json.RawMessage, error) {
	if ctx.Value(operationContextKey{}) != nil {
		return nil, moduleapi.ErrReentrant
	}
	ctx, end, err := r.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	op, ok := r.operations[id][name]
	if !ok {
		return nil, moduledata.ErrNotFound
	}
	if err = op.Access.Check(principal); err != nil {
		return nil, err
	}
	if r.readOnly && op.Kind == moduleapi.Command {
		return nil, moduleapi.ErrForbidden
	}
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	if len(input) > moduledata.MaxDataBytes || !utf8.Valid(input) || !json.Valid(input) {
		return nil, moduledata.ErrInvalid
	}
	input = append(json.RawMessage(nil), input...)
	if op.Prepare != nil {
		input, err = safePrepare(op.Prepare, input)
		if err != nil {
			return nil, err
		}
		if len(input) > moduledata.MaxDataBytes || !utf8.Valid(input) || !json.Valid(input) {
			return nil, moduledata.ErrInvalid
		}
		input = append(json.RawMessage(nil), input...)
	}
	principal.Permissions = slices.Clone(principal.Permissions)
	if op.Access.Public {
		principal = moduleapi.Principal{}
	}
	namespace := r.data[id]
	call := func(tx moduledata.Tx) (json.RawMessage, error) {
		if len(op.Emits) > 0 {
			if _, ok := tx.(moduledata.EventWriter); !ok {
				return nil, moduleapi.ErrUnsupported
			}
		}
		wrapped := &operationTx{tx: tx, topics: op.Emits}
		out, err := safeHandle(context.WithValue(ctx, operationContextKey{}, true), op.Handle, moduleapi.Call{Principal: principal, Input: input, Data: wrapped})
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if len(out) > moduledata.MaxDataBytes || !utf8.Valid(out) || !json.Valid(out) {
			return nil, moduleapi.ErrInvalidResult
		}
		return append(json.RawMessage(nil), out...), nil
	}
	if op.Kind == moduleapi.Command {
		if principal.MemberID == "" {
			return nil, moduleapi.ErrUnauthenticated
		}
		if len(key) < 8 || len(key) > 160 {
			return nil, moduledata.ErrInvalid
		}
		receipt := op.Receipt
		if receipt == "" {
			receipt = "operation." + name
		}
		return namespace.Update(ctx, principal.MemberID, receipt, key, input, call)
	}
	var result json.RawMessage
	err = namespace.View(ctx, func(tx moduledata.Tx) error { var err error; result, err = call(tx); return err })
	return result, err
}

func (r *Runtime) Events(ctx context.Context, id string, principal moduleapi.Principal, after int64, limit int) (moduledata.EventPage, error) {
	if ctx.Value(operationContextKey{}) != nil {
		return moduledata.EventPage{}, moduleapi.ErrReentrant
	}
	ctx, end, err := r.begin(ctx)
	if err != nil {
		return moduledata.EventPage{}, err
	}
	defer end()
	a, err := r.EventsAccess(id)
	if err != nil {
		return moduledata.EventPage{}, err
	}
	if err = a.Check(principal); err != nil {
		return moduledata.EventPage{}, err
	}
	reader, ok := r.data[id].(moduledata.EventReader)
	if !ok {
		return moduledata.EventPage{}, moduleapi.ErrUnsupported
	}
	return reader.Events(ctx, after, limit)
}

type operationTx struct {
	tx     moduledata.Tx
	topics []string
}

type operationContextKey struct{}

func (t *operationTx) Get(collection, id string) (moduledata.Record, error) {
	return t.tx.Get(collection, id)
}
func (t *operationTx) List(query moduledata.Query) (moduledata.Page, error) { return t.tx.List(query) }
func (t *operationTx) Put(collection string, record moduledata.Record, expected int64) (moduledata.Record, error) {
	return t.tx.Put(collection, record, expected)
}
func (t *operationTx) Delete(collection, id string, expected int64) error {
	return t.tx.Delete(collection, id, expected)
}
func (t *operationTx) Emit(topic string, data json.RawMessage) error {
	if !slices.Contains(t.topics, topic) {
		return moduleapi.ErrForbidden
	}
	writer, ok := t.tx.(moduledata.EventWriter)
	if !ok {
		return moduleapi.ErrUnsupported
	}
	return writer.Emit(topic, data)
}

// Start initializes hooks in dependency order. Any failure cancels the module
// lifetime and unwinds completed hooks before returning the error.
func (r *Runtime) Start(ctx context.Context) error { return r.start(ctx, false) }

// StartReadOnly exposes queries without running module hooks or accepting commands.
func (r *Runtime) StartReadOnly(ctx context.Context) error { return r.start(ctx, true) }
func (r *Runtime) start(ctx context.Context, readOnly bool) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	r.lifecycle.Lock()
	cleanupOnFailure := false
	defer func() {
		r.lifecycle.Unlock()
		if err != nil && cleanupOnFailure {
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = errors.Join(err, r.Close(cleanup))
		}
	}()
	r.gate.Lock()
	closed := r.closed
	r.gate.Unlock()
	if closed {
		return moduleapi.ErrClosed
	}
	if r.started {
		if r.readOnly != readOnly {
			return moduledata.ErrConflict
		}
		return nil
	}
	cleanupOnFailure = true
	linked, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(r.lifetime, cancel)
	defer stop()
	for _, entry := range r.entries {
		if readOnly {
			break
		}
		if err = linked.Err(); err != nil {
			return err
		}
		if entry.Start == nil {
			continue
		}
		namespace := r.data[entry.Manifest.ID]
		reader, _ := namespace.(moduledata.EventReader)
		allowed := map[string]bool{entry.Manifest.ID: true}
		for _, id := range entry.Manifest.Requires {
			allowed[id] = true
		}
		scope := &dependencyScope{runtime: r, allowed: allowed}
		cleanup, problem := safeStart(linked, entry.Start, Services{Context: r.lifetime, Data: namespace, Events: reader, Actions: scope, EventSource: scope.Events})
		if cleanup != nil {
			r.stops = append(r.stops, cleanup)
		}
		if problem != nil {
			return fmt.Errorf("start module %q: %w", entry.Manifest.ID, problem)
		}
	}
	if err = linked.Err(); err != nil {
		return err
	}
	r.gate.Lock()
	r.readOnly = readOnly
	r.started = true
	r.gate.Unlock()
	return nil
}

// Close rejects new operations, cancels admitted calls, waits for their data
// transactions, then stops hooks in reverse order. Caller deadlines are honored;
// providers must remain alive until shutdown has completed successfully.
func (r *Runtime) Close(ctx context.Context) error {
	r.closeOnce.Do(func() {
		r.gate.Lock()
		r.closed = true
		r.cancel()
		r.gate.Unlock()
		go func() {
			r.active.Wait()
			r.lifecycle.Lock()
			defer r.lifecycle.Unlock()
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for i := len(r.stops) - 1; i >= 0; i-- {
				if err := safeStop(cleanup, r.stops[i]); err != nil {
					r.closeErr = errors.Join(r.closeErr, err)
				}
			}
			close(r.done)
		}()
	})
	select {
	case <-r.done:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func safeStop(ctx context.Context, stop Stop) (err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("module stop panicked")
		}
	}()
	return stop(ctx)
}
func safeStart(ctx context.Context, start Starter, services Services) (stop Stop, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("module start panicked")
		}
	}()
	return start(ctx, services)
}
func safeHandle(ctx context.Context, handle func(context.Context, moduleapi.Call) (json.RawMessage, error), call moduleapi.Call) (out json.RawMessage, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = moduleapi.ErrHandler
		}
	}()
	return handle(ctx, call)
}
func safePrepare(prepare func(json.RawMessage) (json.RawMessage, error), input json.RawMessage) (out json.RawMessage, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = moduleapi.ErrHandler
		}
	}()
	return prepare(input)
}

// Runtime state is declared separately from immutable registration metadata.
type runtimeState struct {
	lifetime  context.Context
	cancel    context.CancelFunc
	gate      sync.Mutex
	closed    bool
	active    sync.WaitGroup
	lifecycle sync.Mutex
	started   bool
	readOnly  bool
	stops     []Stop
	closeOnce sync.Once
	done      chan struct{}
	closeErr  error
}

type dependencyScope struct {
	runtime *Runtime
	allowed map[string]bool
}

func (s *dependencyScope) Call(ctx context.Context, id, name string, p moduleapi.Principal, input json.RawMessage, key string) (json.RawMessage, error) {
	if !s.allowed[id] {
		return nil, moduleapi.ErrForbidden
	}
	return s.runtime.Call(ctx, id, name, p, input, key)
}
func (s *dependencyScope) Events(id string) (moduledata.EventReader, error) {
	if !s.allowed[id] {
		return nil, moduleapi.ErrForbidden
	}
	reader, ok := s.runtime.data[id].(moduledata.EventReader)
	if !ok {
		return nil, moduleapi.ErrUnsupported
	}
	return scopedEventReader{read: func(ctx context.Context, after int64, limit int) (moduledata.EventPage, error) {
		if ctx.Value(operationContextKey{}) != nil {
			return moduledata.EventPage{}, moduleapi.ErrReentrant
		}
		s.runtime.gate.Lock()
		if s.runtime.closed {
			s.runtime.gate.Unlock()
			return moduledata.EventPage{}, moduleapi.ErrClosed
		}
		s.runtime.active.Add(1)
		s.runtime.gate.Unlock()
		defer s.runtime.active.Done()
		linked, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(s.runtime.lifetime, cancel)
		defer stop()
		return reader.Events(linked, after, limit)
	}}, nil
}

type scopedEventReader struct {
	read func(context.Context, int64, int) (moduledata.EventPage, error)
}

func (r scopedEventReader) Events(ctx context.Context, after int64, limit int) (moduledata.EventPage, error) {
	return r.read(ctx, after, limit)
}
