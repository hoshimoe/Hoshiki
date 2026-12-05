package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A deployment tool that writes only generated and operator-provided values
// into the secrets file cannot also write a fixed label, so the key version must
// have a default rather than being required there.
func TestTokenKeyVersionDefaultsWhenTheSecretsFileOmitsIt(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	secretsPath := filepath.Join(dir, "secrets.yaml")
	key := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // gitleaks:allow base64 of a fixed test pattern
	if err := os.WriteFile(configPath, []byte("public_url: https://help.example.test\ndevelopment: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretsPath, []byte("token_key: "+key+"\nip_hash_key: "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(configPath, secretsPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Secrets.TokenKeyVersion != "v1" {
		t.Fatalf("token_key_version = %q, want the v1 default", cfg.Secrets.TokenKeyVersion)
	}
	if err := os.WriteFile(secretsPath, []byte("token_key: "+key+"\nip_hash_key: "+key+"\ntoken_key_version: v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Load(configPath, secretsPath); err != nil || cfg.Secrets.TokenKeyVersion != "v2" {
		t.Fatalf("explicit token_key_version not kept: %q, %v", cfg.Secrets.TokenKeyVersion, err)
	}
}

func TestKeyAcceptsPaddedAndUnpaddedBase64(t *testing.T) {
	raw := []byte("0123456789abcdef0123456789abcdef")
	for _, value := range []string{
		"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
		"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY",
	} {
		got, err := Key(value)
		if err != nil || string(got) != string(raw) {
			t.Fatalf("Key(%q) = %q, %v", value, got, err)
		}
	}
	for _, value := range []string{
		"",
		"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZQ==",  // 31 bytes
		"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY==", // extra padding
		"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWZ",   // non-zero trailing bits
	} {
		if _, err := Key(value); err == nil {
			t.Fatalf("Key(%q) accepted", value)
		}
	}
}
