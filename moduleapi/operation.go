// Package moduleapi defines the transport-independent operations exposed by
// trusted Hoshiki modules. The host authenticates callers; modules receive no
// login tokens, SQL connection or HTTP response writer.
package moduleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/moduledata"
)

var (
	ErrUnauthenticated = errors.New("module operation requires authentication")
	ErrForbidden       = errors.New("module operation forbidden")
	ErrClosed          = errors.New("module runtime is closed")
	ErrUnsupported     = errors.New("module provider does not support this capability")
	ErrInvalidResult   = errors.New("module operation returned an invalid result")
	ErrHandler         = errors.New("module operation handler failed")
	ErrReentrant       = errors.New("nested module operation would reenter a data transaction")
)

type Kind string

const Version = 1

const (
	Query   Kind = "query"
	Command Kind = "command"
)

// Principal is constructed by the trusted host, never decoded from request
// bodies. Permissions are site-resolved, not identity-provider claims.
type Principal struct {
	MemberID    string
	DisplayName string
	Permissions []string
	CanAdmin    bool
	Owner       bool
}

type Access struct {
	Public     bool   `json:"public,omitempty"`
	Admin      bool   `json:"admin,omitempty"`
	Permission string `json:"permission,omitempty"`
}

func (a Access) Check(p Principal) error {
	if a.Public {
		if a.Admin || a.Permission != "" {
			return ErrForbidden
		}
		return nil
	}
	if p.MemberID == "" {
		return ErrUnauthenticated
	}
	if a.Admin && !p.CanAdmin {
		return ErrForbidden
	}
	if a.Permission != "" && !p.Owner && !slices.Contains(p.Permissions, a.Permission) {
		return ErrForbidden
	}
	return nil
}

type Descriptor struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	Kind   Kind     `json:"kind"`
	Access Access   `json:"access"`
	Emits  []string `json:"emits,omitempty"`
}

type Operation struct {
	Descriptor
	// Prepare validates and canonicalizes input before receipt hashing. Receipt
	// optionally preserves a pre-existing operation's idempotency namespace.
	Prepare func(json.RawMessage) (json.RawMessage, error)
	Receipt string
	Handle  func(context.Context, Call) (json.RawMessage, error)
}

// Invoker calls registered operations using an explicit host principal.
// Module-scoped invokers additionally enforce declared dependency boundaries.
type Invoker interface {
	Call(context.Context, string, string, Principal, json.RawMessage, string) (json.RawMessage, error)
}

// Call.Data is read-only for queries and writable for commands. Command
// handlers must keep effects within this transaction. External network effects
// belong in an event consumer, not an idempotent command callback.
type Call struct {
	Principal Principal
	Input     json.RawMessage
	Data      moduledata.Tx
}

func (c Call) Emit(topic string, data any) error {
	writer, ok := c.Data.(moduledata.EventWriter)
	if !ok {
		return ErrUnsupported
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return moduledata.ErrInvalid
	}
	return writer.Emit(topic, raw)
}

func Decode(input json.RawMessage, out any) error {
	if len(input) > moduledata.MaxDataBytes || !utf8.Valid(input) {
		return moduledata.ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return moduledata.ErrInvalid
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return moduledata.ErrInvalid
	}
	return nil
}

func Result(value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > moduledata.MaxDataBytes {
		return nil, moduledata.ErrInvalid
	}
	return raw, nil
}
