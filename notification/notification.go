// Package notification defines the delivery boundary for Hoshiki notifications.
// Delivery providers own their configuration, authentication and wire formats.
package notification

import (
	"context"
	"time"
)

type Message struct {
	ID, To, Subject, Text, HTML, Unsubscribe string
}

// Sender delivers one message. Implementations must honor cancellation and
// return nil only after the destination accepts the message. ID remains stable
// across retries and should be used for deduplication when supported.
type Sender interface {
	Send(context.Context, Message) error
}

// SenderOptions supplies an external delivery provider. A zero Timeout uses
// the default delivery budget; positive values must not exceed 45 seconds.
type SenderOptions struct {
	Sender  Sender
	Timeout time.Duration
}

// DeliveryError reports a retry decision without exposing provider responses.
// Code should be one of the constants below; unknown codes are replaced by
// CodeFailed before they are logged or persisted.
type DeliveryError struct {
	Code      string
	Permanent bool
}

func (e *DeliveryError) Error() string { return e.Code }

const (
	CodeConfiguration  = "delivery_configuration"
	CodeMessageInvalid = "message_invalid"
	CodeConnect        = "delivery_connect"
	CodeProtocol       = "delivery_protocol"
	CodeAuthentication = "delivery_auth"
	CodeRecipient      = "delivery_recipient"
	CodeUnavailable    = "delivery_unavailable"
	CodeFailed         = "delivery_failed"
)
