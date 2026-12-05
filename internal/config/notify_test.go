package config

import (
	"testing"
)

func TestNotificationConfigurationRequiresVerifiedTLS(t *testing.T) {
	if err := (Notify{}).Validate(Secrets{}); err != nil {
		t.Fatal("disabled SMTP must allow empty configuration", err)
	}
	valid := Notify{Enabled: true, SMTPHost: "smtp.example.test", SMTPPort: 465, SMTPTLS: "tls", OwnerEmail: "owner@example.test", FromEmail: "from@example.test", SMTPUser: "user"}
	password := Secrets{SMTPPassword: "password"}
	if err := valid.Validate(password); err != nil {
		t.Fatal(err)
	}
	explicit := valid
	explicit.Transport = TransportSMTP
	if err := explicit.Validate(password); err != nil {
		t.Fatal("explicit smtp transport rejected", err)
	}
	for _, change := range []func(*Notify){
		func(n *Notify) { n.SMTPTLS = "none" },
		func(n *Notify) { n.OwnerEmail = "owner@example.test\r\nBcc: bad@example.test" },
		func(n *Notify) { n.SMTPHost = "smtp.example.test/path" },
		func(n *Notify) { n.RatePerMinute = 61 },
		func(n *Notify) { n.MaxAttempts = 11 },
		func(n *Notify) { n.Transport = "sendmail" },
	} {
		invalid := valid
		change(&invalid)
		if err := invalid.Validate(password); err == nil {
			t.Fatal("accepted unsafe notification settings")
		}
	}
	if err := valid.Validate(Secrets{}); err == nil {
		t.Fatal("SMTP username without password accepted")
	}
}

func TestExternalNotificationConfiguration(t *testing.T) {
	valid := Notify{Enabled: true, Transport: TransportExternal, OwnerEmail: "owner@example.test"}
	secrets := Secrets{}
	if err := valid.Validate(secrets); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Notify, *Secrets){
		"SMTP password kept": func(_ *Notify, s *Secrets) { s.SMTPPassword = "password" },
		"SMTP host kept":     func(n *Notify, _ *Secrets) { n.SMTPHost = "smtp.example.test" },
		"SMTP port kept":     func(n *Notify, _ *Secrets) { n.SMTPPort = 465 },
		"SMTP user kept":     func(n *Notify, _ *Secrets) { n.SMTPUser = "user" },
		"SMTP TLS kept":      func(n *Notify, _ *Secrets) { n.SMTPTLS = "tls" },
		"From address kept":  func(n *Notify, _ *Secrets) { n.FromEmail = "from@example.test" },
		"From name kept":     func(n *Notify, _ *Secrets) { n.FromName = "Example" },
		"invalid owner":      func(n *Notify, _ *Secrets) { n.OwnerEmail = "owner" },
		"invalid rate":       func(n *Notify, _ *Secrets) { n.RatePerMinute = 61 },
		"invalid attempts":   func(n *Notify, _ *Secrets) { n.MaxAttempts = 11 },
	} {
		invalid, invalidSecrets := valid, secrets
		change(&invalid, &invalidSecrets)
		if err := invalid.Validate(invalidSecrets); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
