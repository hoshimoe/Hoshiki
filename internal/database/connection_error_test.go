package database

import (
	"strings"
	"testing"
)

func TestMalformedConnectionConfigurationDoesNotExposeSecrets(t *testing.T) {
	const secret = "private-connection-secret"
	for _, dialect := range []string{"postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			_, err := Open(t.Context(), dialect, secret)
			if err == nil {
				t.Fatal("malformed connection accepted")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("connection error exposed configuration: %s", err)
			}
		})
	}
}
