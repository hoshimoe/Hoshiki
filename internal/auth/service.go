package auth

import (
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/internal/config"
)

// Service retains the internal name for the public authentication contract.
type Service = identity.Service

var _ Service = (*Manager)(nil)

func IsAdministrator(bindings []config.Admin, provider, subject string) bool {
	for _, binding := range bindings {
		if binding.Issuer == provider && binding.Subject == subject {
			return true
		}
	}
	return false
}
