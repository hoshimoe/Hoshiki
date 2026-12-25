package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func ownerSettingsFixture() Config {
	c := Defaults()
	c.Setup.AdminEmail = "owner@blog.example"
	c.OIDC = OIDC{Issuer: "https://identity.example", ClientID: "blog", Scopes: []string{"openid", "profile", "email", "offline_access"}}
	c.Secrets.OIDCClientSecret = "fixture-client-secret"
	c.Secrets.TokenKey = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("t", 32)))
	c.Secrets.IPHashKey = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("i", 32)))
	c.Secrets.TokenKeyVersion = "v1"
	return c
}

func TestSetupOwnerRequiresOIDCAndEmailScope(t *testing.T) {
	if err := ownerSettingsFixture().Validate(); err != nil {
		t.Fatal("valid OIDC owner configuration failed", err)
	}
	for name, mutate := range map[string]func(*Config){
		"without OIDC":        func(c *Config) { c.OIDC.Issuer, c.OIDC.ClientID = "", "" },
		"without email scope": func(c *Config) { c.OIDC.Scopes = []string{"openid", "profile"} },
		"invalid email":       func(c *Config) { c.Setup.AdminEmail = "not an email" },
		"display name":        func(c *Config) { c.Setup.AdminEmail = "Owner <owner@blog.example>" },
		"noncanonical email":  func(c *Config) { c.Setup.AdminEmail = " OWNER@BLOG.EXAMPLE " },
		"header injection":    func(c *Config) { c.Setup.AdminEmail = "owner@blog.example\r\nother@example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			c := ownerSettingsFixture()
			mutate(&c)
			if c.Validate() == nil {
				t.Fatal("invalid owner setup accepted")
			}
		})
	}
	c := ownerSettingsFixture()
	c.Setup.AdminEmail = ""
	c.OIDC.Scopes = []string{"openid", "profile", "offline_access"}
	if err := c.Validate(); err != nil {
		t.Fatal("generic OIDC without a setup owner must remain compatible", err)
	}
	if !slices.Contains(Defaults().OIDC.Scopes, "email") {
		t.Fatal("defaults must request the email scope for OIDC email sync")
	}
}

func TestLoadCanonicalizesSetupOwnerAndRejectsRetiredPasswordSecret(t *testing.T) {
	root := t.TempDir()
	configPath, secretPath := filepath.Join(root, "config.yaml"), filepath.Join(root, "secrets.yaml")
	settings := "setup:\n  admin_email: ' OWNER@BLOG.EXAMPLE '\noidc:\n  issuer: https://identity.example\n  client_id: blog\n  scopes: [openid, profile, email]\n"
	if err := os.WriteFile(configPath, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	c := ownerSettingsFixture()
	secrets := "oidc_client_secret: fixture-client-secret\ntoken_key: '" + c.Secrets.TokenKey + "'\nip_hash_key: '" + c.Secrets.IPHashKey + "'\ntoken_key_version: v1\n"
	if err := os.WriteFile(secretPath, []byte(secrets), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(configPath, secretPath)
	if err != nil || loaded.Setup.AdminEmail != "owner@blog.example" {
		t.Fatal("loaded owner email was not canonicalized", err)
	}
	if err := os.WriteFile(secretPath, []byte(secrets+"admin_password_hash: retired-fixture-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(configPath, secretPath); err == nil || strings.Contains(err.Error(), "retired-fixture-value") {
		t.Fatal("retired password credentials must be rejected without echoing their value", err)
	}
}
