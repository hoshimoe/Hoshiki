// Package authstate defines the persistence boundary for authentication.
// Provider tokens and login flow secrets must be encrypted before storage.
package authstate

import (
	"context"
	"errors"
)

var (
	ErrNotFound    = errors.New("authentication state not found")
	ErrRateLimited = errors.New("authentication flow limit reached")
)

type Flow struct {
	StateHash   string
	BindingHash string
	Ciphertext  string
	Expires     int64
}

type Session struct {
	Hash        string
	MemberID    string
	Issuer      string
	Subject     string
	DisplayName string
	CSRF        string
	Ciphertext  string
	Created     int64
	LastSeen    int64
	Expires     int64
}

// Store methods that consume, rotate or compare state must be atomic across
// all application processes, not just concurrent requests in one process.
type Store interface {
	CreateAuthFlow(context.Context, Flow, int64) error
	ConsumeAuthFlow(context.Context, string, string, int64) (string, error)
	RotateAuthSession(context.Context, string, Session, int64, int64) error
	AuthSession(context.Context, string) (Session, error)
	SwapAuthCiphertext(context.Context, string, string, string) (bool, error)
	TouchAuthSession(context.Context, string, int64, int64) (bool, error)
	DeleteAuthSession(context.Context, string) error
	ConsumeAuthSession(context.Context, string) (string, error)
	BindAuthAdministrator(context.Context, string, string) error
	AuthAdministrator(context.Context, string) (string, error)
}
