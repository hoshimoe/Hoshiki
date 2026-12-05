package config

import (
	"errors"
	"net/mail"
	"strings"
)

// External transports are supplied by the application that assembles Hoshiki.
// Their settings and credentials belong to that application.
const (
	TransportSMTP     = "smtp"
	TransportExternal = "external"
)

type Notify struct {
	Enabled       bool   `yaml:"enabled"`
	Transport     string `yaml:"transport"`
	OwnerEmail    string `yaml:"owner_email" json:"-"`
	FromEmail     string `yaml:"from_email" json:"-"`
	FromName      string `yaml:"from_name"`
	SMTPHost      string `yaml:"smtp_host"`
	SMTPPort      int    `yaml:"smtp_port"`
	SMTPUser      string `yaml:"smtp_user" json:"-"`
	SMTPTLS       string `yaml:"smtp_tls"`
	RatePerMinute int    `yaml:"rate_per_minute"`
	MaxAttempts   int    `yaml:"max_attempts"`
}

func (n Notify) Rate() int {
	if n.RatePerMinute == 0 {
		return 10
	}
	return n.RatePerMinute
}

func (n Notify) Attempts() int {
	if n.MaxAttempts == 0 {
		return 5
	}
	return n.MaxAttempts
}

func (n Notify) Validate(secrets Secrets) error {
	if !n.Enabled {
		return nil
	}
	switch n.Transport {
	case "", TransportSMTP:
		if err := n.validateSMTP(secrets); err != nil {
			return err
		}
	case TransportExternal:
		if n.FromEmail != "" || n.FromName != "" || n.SMTPHost != "" || n.SMTPPort != 0 || n.SMTPUser != "" || n.SMTPTLS != "" || secrets.SMTPPassword != "" {
			return errors.New("external notification transport does not use SMTP settings")
		}
	default:
		return errors.New("notification transport must be smtp or external")
	}
	if !mailbox(n.OwnerEmail) {
		return errors.New("notification owner address must be a valid mailbox")
	}
	if n.Rate() < 1 || n.Rate() > 60 || n.Attempts() < 1 || n.Attempts() > 10 {
		return errors.New("notification delivery limits are out of range")
	}
	return nil
}

func (n Notify) validateSMTP(secrets Secrets) error {
	if n.SMTPHost == "" || strings.ContainsAny(n.SMTPHost, " \t\r\n/:@") || n.SMTPPort < 1 || n.SMTPPort > 65535 {
		return errors.New("notification SMTP host and port are required")
	}
	if n.SMTPTLS != "starttls" && n.SMTPTLS != "tls" {
		return errors.New("notification SMTP requires starttls or tls")
	}
	if !mailbox(n.FromEmail) {
		return errors.New("notification sender and owner addresses must be valid mailboxes")
	}
	if strings.ContainsAny(n.FromName+n.SMTPUser, "\r\n") || len(n.FromName) > 200 {
		return errors.New("invalid notification sender metadata")
	}
	if (n.SMTPUser == "") != (secrets.SMTPPassword == "") {
		return errors.New("notification SMTP username and password must be configured together")
	}
	return nil
}

func mailbox(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address && !strings.ContainsAny(address, "\r\n")
}
