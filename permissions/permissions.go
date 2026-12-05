// Package permissions declares capabilities contributed by trusted modules.
// The host registers them before serving requests. Registration makes a
// capability assignable; it never grants that capability to a member.
package permissions

import (
	"errors"
	"regexp"
)

var (
	ErrInvalid  = errors.New("invalid permission definition")
	ErrConflict = errors.New("permission catalog is already configured differently")
)

const MaxDefinitions = 512

type Definition struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Provider configures one immutable active catalog for this store instance.
// ConfigurePermissions accepts module definitions only; built-in definitions
// are always included. Repeating the same set is idempotent, independent of
// ordering. A different set returns ErrConflict. Returned catalogs are copies.
// A new store instance is required when the enabled module set changes.
type Provider interface {
	ConfigurePermissions([]Definition) error
	PermissionCatalog() []Definition
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

func ValidID(id string) bool { return len(id) <= 96 && identifier.MatchString(id) }
