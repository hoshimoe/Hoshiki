package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/notification"
)

type Message = notification.Message
type DeliveryError = notification.DeliveryError
type Sender = notification.Sender

func smtpFailure(code string, err error) *DeliveryError {
	var reply *textproto.Error
	permanent := errors.As(err, &reply) && reply.Code >= 500 && reply.Code < 600
	return &DeliveryError{Code: code, Permanent: permanent}
}

type SMTPSender struct {
	Config  config.Config
	RootCAs *x509.CertPool
}

func (s *SMTPSender) Send(ctx context.Context, message Message) error {
	if err := s.Config.Notify.Validate(s.Config.Secrets); err != nil || !s.Config.Notify.Enabled || s.Config.Notify.Transport == config.TransportExternal {
		return &DeliveryError{Code: "smtp_configuration", Permanent: true}
	}
	data, err := MIME(s.Config, message)
	if err != nil {
		return &DeliveryError{Code: "message_invalid", Permanent: true}
	}
	n := s.Config.Notify
	address := net.JoinHostPort(n.SMTPHost, strconv.Itoa(n.SMTPPort))
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsConfig := &tls.Config{ServerName: n.SMTPHost, MinVersion: tls.VersionTLS12, RootCAs: s.RootCAs}
	var connection net.Conn
	if n.SMTPTLS == "tls" {
		connection, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		connection, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return &DeliveryError{Code: "smtp_connect"}
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { connection.Close() })
	defer stop()
	deadline := time.Now().Add(20 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	if err = connection.SetDeadline(deadline); err != nil {
		return &DeliveryError{Code: "smtp_connect"}
	}
	client, err := smtp.NewClient(connection, n.SMTPHost)
	if err != nil {
		return smtpFailure("smtp_protocol", err)
	}
	defer client.Close()
	if origin, parseErr := url.Parse(s.Config.PublicURL); parseErr == nil && origin.Hostname() != "" {
		if err = client.Hello(origin.Hostname()); err != nil {
			return smtpFailure("smtp_protocol", err)
		}
	}
	if n.SMTPTLS == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return &DeliveryError{Code: "smtp_tls_required", Permanent: true}
		}
		if err = client.StartTLS(tlsConfig); err != nil {
			failure := smtpFailure("smtp_tls", err)
			var certificateError *tls.CertificateVerificationError
			if errors.As(err, &certificateError) {
				failure.Permanent = true
			}
			return failure
		}
	}
	if n.SMTPUser != "" {
		if err = client.Auth(smtp.PlainAuth("", n.SMTPUser, s.Config.Secrets.SMTPPassword, n.SMTPHost)); err != nil {
			return smtpFailure("smtp_auth", err)
		}
	}
	if err = client.Mail(n.FromEmail); err != nil {
		return smtpFailure("smtp_envelope", err)
	}
	if err = client.Rcpt(message.To); err != nil {
		return smtpFailure("smtp_recipient", err)
	}
	writer, err := client.Data()
	if err != nil {
		return smtpFailure("smtp_data", err)
	}
	if _, err = writer.Write(data); err != nil {
		return smtpFailure("smtp_data", err)
	}
	if err = writer.Close(); err != nil {
		return smtpFailure("smtp_data", err)
	}
	// DATA's successful completion is the delivery acknowledgement. A failed
	// connection shutdown must not turn it into an unnecessary retry.
	_ = client.Quit()
	return nil
}

func MIME(cfg config.Config, message Message) ([]byte, error) {
	to, err := mail.ParseAddress(message.To)
	if err != nil || to.Address != message.To || strings.ContainsAny(message.To+message.ID, "\r\n") {
		return nil, store.ErrInvalid
	}
	from, err := mail.ParseAddress(cfg.Notify.FromEmail)
	if err != nil || from.Address != cfg.Notify.FromEmail {
		return nil, store.ErrInvalid
	}
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for _, part := range []struct{ contentType, body string }{{"text/plain; charset=UTF-8", message.Text}, {"text/html; charset=UTF-8", message.HTML}} {
		header := textproto.MIMEHeader{}
		header.Set("Content-Type", part.contentType)
		header.Set("Content-Transfer-Encoding", "quoted-printable")
		writer, err := parts.CreatePart(header)
		if err != nil {
			return nil, err
		}
		encoded := quotedprintable.NewWriter(writer)
		if _, err = io.WriteString(encoded, part.body); err != nil {
			return nil, err
		}
		if err = encoded.Close(); err != nil {
			return nil, err
		}
	}
	if err = parts.Close(); err != nil {
		return nil, err
	}
	domain := strings.SplitN(from.Address, "@", 2)[1]
	var result bytes.Buffer
	fmt.Fprintf(&result, "From: %s\r\n", (&mail.Address{Name: cfg.Notify.FromName, Address: from.Address}).String())
	fmt.Fprintf(&result, "To: %s\r\n", to.String())
	subject := strings.NewReplacer("\r", " ", "\n", " ").Replace(message.Subject)
	fmt.Fprintf(&result, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", subject))
	fmt.Fprintf(&result, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&result, "Message-ID: <%s@%s>\r\n", message.ID, domain)
	if message.Unsubscribe != "" && !strings.ContainsAny(message.Unsubscribe, "\r\n") {
		fmt.Fprintf(&result, "List-Unsubscribe: <%s>\r\n", message.Unsubscribe)
	}
	fmt.Fprintf(&result, "MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", parts.Boundary())
	result.Write(body.Bytes())
	return result.Bytes(), nil
}

func messageFor(cfg config.Config, job store.NotificationJob) Message {
	message := Message{ID: job.ID, To: job.Recipient}
	if job.Kind == "verify" {
		link := cfg.PublicURL + "/notifications/verify#" + job.Token
		message.Subject = cfg.Title + "｜驗證回覆通知信箱"
		message.Text = "你已要求啟用留言回覆通知。請在 30 分鐘內開啟連結並確認信箱：\n\n" + link + "\n\n若不是你提出要求，可忽略這封信。"
		message.HTML = "<p>你已要求啟用留言回覆通知。請在 30 分鐘內開啟連結並確認信箱。</p><p><a href=\"" + html.EscapeString(link) + "\">驗證信箱</a></p><p>若不是你提出要求，可忽略這封信。</p>"
		return message
	}
	link := cfg.PublicURL + job.EntryPath
	label := "有新的留言"
	if job.Kind == "reply" {
		label = "有人回覆你的留言"
	}
	if job.Pending {
		label = "有新的待審留言"
	}
	message.Subject = cfg.Title + "｜" + label
	message.Text = job.Title + "\n" + job.AuthorName + "\n\n" + job.Body + "\n\n" + link
	message.HTML = "<h2>" + html.EscapeString(job.Title) + "</h2><p>" + html.EscapeString(job.AuthorName) + "</p><p>" + strings.ReplaceAll(html.EscapeString(job.Body), "\n", "<br>") + "</p><p><a href=\"" + html.EscapeString(link) + "\">查看留言</a></p>"
	if job.Kind == "reply" {
		message.Unsubscribe = cfg.PublicURL + "/notifications/unsubscribe#" + job.Token
		message.Text += "\n\n取消回覆通知：" + message.Unsubscribe
		message.HTML += "<p><a href=\"" + html.EscapeString(message.Unsubscribe) + "\">取消回覆通知</a></p>"
	}
	return message
}
