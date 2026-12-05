package config

import (
	"errors"
	"net/mail"
	"slices"
	"strings"
)

// Setup identifies the owner through the configured OIDC provider.
type Setup struct {
	AdminEmail string `yaml:"admin_email"`
}

func (c Config) validateSetup() error {
	email := c.Setup.AdminEmail
	if email == "" {
		return nil
	}
	parsed, err := mail.ParseAddress(email)
	if len(email) > 254 || email != strings.ToLower(strings.TrimSpace(email)) || strings.ContainsAny(email, "\r\n\x00") ||
		err != nil || parsed.Name != "" || parsed.Address != email {
		return errors.New("setup.admin_email must be a canonical email address")
	}
	if !c.AuthEnabled() {
		return errors.New("setup.admin_email requires OIDC issuer and client_id")
	}
	if !slices.Contains(c.OIDC.Scopes, "email") {
		return errors.New("setup.admin_email requires the OIDC email scope")
	}
	return nil
}
