package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultsAndStrictLoading(t *testing.T) {
	if err := Defaults().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"unknown_key: true\n", "secrets:\n  token_key: test\n", "listen: []\n", "---\ntitle: one\n---\ntitle: two\n"} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path, ""); err == nil {
			t.Fatalf("accepted %q", text)
		}
	}
}

func TestOversizeConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	text := "title: Hoshiki\n" + strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, ""); err == nil {
		t.Fatal("accepted oversized trailing content")
	}
}

func TestKeyVersion(t *testing.T) {
	for _, bad := range []string{"", "v1.rotated", "../key", "a b", strings.Repeat("v", 33)} {
		if validKeyVersion(bad) {
			t.Errorf("accepted invalid key version %q", bad)
		}
	}
	if !validKeyVersion("key_2026-11") {
		t.Fatal("rejected valid key version")
	}
}
func TestInvalidSecuritySettings(t *testing.T) {
	for name, modify := range map[string]func(*Config){"plain external": func(c *Config) { c.PublicURL = "http://blog.example" }, "public developer bind": func(c *Config) { c.Listen = "0.0.0.0:1234" }, "external return host": func(c *Config) { c.PublicURL = "https://blog.example/path" }, "multiple writer": func(c *Config) { c.SingleNode = false }, "admin without issuer": func(c *Config) { c.Admins = []Admin{{Subject: "first-user"}} }, "partially configured identity": func(c *Config) { c.OIDC.ClientID = "client" }} {
		t.Run(name, func(t *testing.T) {
			c := Defaults()
			modify(&c)
			if c.Validate() == nil {
				t.Fatal("accepted unsafe config")
			}
		})
	}
}

func TestSessionLifetimeBounds(t *testing.T) {
	c := Defaults()
	if c.SessionIdleMinutes != 7*24*60 || c.SessionAbsoluteHours != 30*24 {
		t.Fatalf("default sign-in lifetime = %d minutes idle, %d hours absolute", c.SessionIdleMinutes, c.SessionAbsoluteHours)
	}
	for _, valid := range [][2]int{{1, 1}, {MaxSessionIdleMinutes, MaxSessionAbsoluteHours}, {60, 12}} {
		c.SessionIdleMinutes, c.SessionAbsoluteHours = valid[0], valid[1]
		if err := c.Validate(); err != nil {
			t.Fatalf("rejected session lifetime %v: %v", valid, err)
		}
	}
	for _, invalid := range [][2]int{{0, 12}, {60, 0}, {MaxSessionIdleMinutes + 1, 12}, {60, MaxSessionAbsoluteHours + 1}} {
		c.SessionIdleMinutes, c.SessionAbsoluteHours = invalid[0], invalid[1]
		if c.Validate() == nil {
			t.Fatalf("accepted session lifetime %v", invalid)
		}
	}
}

// A public CSP source is joined into the policy header as written, so only an
// exact https origin may pass: never a keyword, wildcard, path or a second
// directive smuggled in with a separator.
func TestPublicCSPOrigins(t *testing.T) {
	c := Defaults()
	c.PublicCSP = PublicCSP{ScriptSrc: []string{"https://static.analytics.example"}, ConnectSrc: []string{"https://beacon.analytics.example:8443"}}
	if err := c.Validate(); err != nil {
		t.Fatal("rejected exact https origins:", err)
	}
	for _, bad := range []string{
		"", "'unsafe-inline'", "*", "https:", "https://", "http://analytics.example", "https://*.analytics.example",
		"https://analytics.example/", "https://analytics.example/script.js", "https://analytics.example?x=1",
		"https://analytics.example#x", "https://user@analytics.example", "https://analytics.example; script-src *",
		"https://analytics.example 'unsafe-eval'", "HTTPS://analytics.example", "data:", "javascript:alert(1)",
	} {
		for _, place := range []string{"script", "connect"} {
			c := Defaults()
			if place == "script" {
				c.PublicCSP.ScriptSrc = []string{bad}
			} else {
				c.PublicCSP.ConnectSrc = []string{bad}
			}
			if c.Validate() == nil {
				t.Errorf("accepted %s-src %q", place, bad)
			}
		}
	}
	c = Defaults()
	for range 17 {
		c.PublicCSP.ScriptSrc = append(c.PublicCSP.ScriptSrc, "https://analytics.example")
	}
	if c.Validate() == nil {
		t.Fatal("accepted an unbounded origin list")
	}
}

func TestOIDCDisplayName(t *testing.T) {
	c := Defaults()
	c.OIDC.DisplayName = "Hoshi ID"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"two\nlines", "carriage\rreturn", strings.Repeat("名", 30)} {
		c.OIDC.DisplayName = bad
		if c.Validate() == nil {
			t.Errorf("accepted display name %q", bad)
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	text := "oidc:\n  display_name: Example ID\npublic_csp:\n  script_src: [https://static.analytics.example]\n  connect_src: [https://beacon.analytics.example]\n"
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path, "")
	if err != nil || loaded.OIDC.DisplayName != "Example ID" || len(loaded.PublicCSP.ScriptSrc) != 1 || len(loaded.PublicCSP.ConnectSrc) != 1 {
		t.Fatal("new settings did not load from YAML", err, loaded.OIDC.DisplayName, loaded.PublicCSP)
	}
}
