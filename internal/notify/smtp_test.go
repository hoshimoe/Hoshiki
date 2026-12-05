package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
)

type smtpCapture struct {
	data                     []byte
	authenticated, encrypted bool
	err                      error
}

func fakeSMTP(t *testing.T, mode string, advertiseTLS bool, startTLSFailure ...string) (config.Config, *x509.CertPool, <-chan smtpCapture) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	_, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	cfg := config.Defaults()
	cfg.Notify = config.Notify{Enabled: true, SMTPHost: "127.0.0.1", SMTPPort: port, SMTPTLS: mode, SMTPUser: "smtp-user", FromEmail: "sender@example.test", OwnerEmail: "owner@example.test", FromName: "星記"}
	cfg.Secrets.SMTPPassword = "test-password"
	result := make(chan smtpCapture, 1)
	go func() {
		capture := smtpCapture{}
		defer func() { result <- capture }()
		connection, err := listener.Accept()
		if err != nil {
			capture.err = err
			return
		}
		defer connection.Close()
		connection.SetDeadline(time.Now().Add(10 * time.Second))
		if mode == "tls" {
			secured := tls.Server(connection, tlsConfig)
			if err = secured.Handshake(); err != nil {
				capture.err = err
				return
			}
			connection = secured
			capture.encrypted = true
		}
		reader := bufio.NewReader(connection)
		writer := bufio.NewWriter(connection)
		reply := func(value string) { fmt.Fprint(writer, value+"\r\n"); writer.Flush() }
		reply("220 localhost test SMTP")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				if err != io.EOF {
					capture.err = err
				}
				return
			}
			command := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(command, "EHLO"), strings.HasPrefix(command, "HELO"):
				if advertiseTLS && !capture.encrypted {
					reply("250-localhost\r\n250-STARTTLS\r\n250 AUTH PLAIN")
				} else {
					reply("250-localhost\r\n250 AUTH PLAIN")
				}
			case command == "STARTTLS":
				if len(startTLSFailure) > 0 {
					if startTLSFailure[0] != "" {
						reply(startTLSFailure[0])
					}
					return
				}
				reply("220 ready")
				secured := tls.Server(connection, tlsConfig)
				if err = secured.Handshake(); err != nil {
					capture.err = err
					return
				}
				connection = secured
				capture.encrypted = true
				reader = bufio.NewReader(connection)
				writer = bufio.NewWriter(connection)
			case strings.HasPrefix(command, "AUTH PLAIN"):
				capture.authenticated = true
				if !capture.encrypted {
					capture.err = fmt.Errorf("AUTH before TLS")
					return
				}
				reply("235 authenticated")
			case strings.HasPrefix(command, "MAIL FROM"), strings.HasPrefix(command, "RCPT TO"):
				reply("250 accepted")
			case command == "DATA":
				reply("354 send data")
				capture.data, err = textproto.NewReader(reader).ReadDotBytes()
				if err != nil {
					capture.err = err
					return
				}
				reply("250 queued")
			case command == "QUIT":
				reply("221 goodbye")
				return
			default:
				reply("500 unsupported")
			}
		}
	}()
	return cfg, roots, result
}

func TestSMTPEncryptedDeliveryAndMIME(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			cfg, roots, result := fakeSMTP(t, mode, true)
			sender := &SMTPSender{Config: cfg, RootCAs: roots}
			message := Message{ID: "stable-message", To: "reader@example.test", Subject: "星記 回覆通知", Text: "繁體內容\nSecond line", HTML: "<p>繁體內容 &lt;script&gt;</p>", Unsubscribe: "https://example.test/notifications/unsubscribe#secret"}
			if err := sender.Send(context.Background(), message); err != nil {
				t.Fatal(err)
			}
			capture := <-result
			if capture.err != nil || !capture.encrypted || !capture.authenticated {
				t.Fatalf("SMTP state %#v", capture)
			}
			parsed, err := mail.ReadMessage(bytes.NewReader(capture.data))
			if err != nil {
				t.Fatal(err)
			}
			subject, err := (&mime.WordDecoder{}).DecodeHeader(parsed.Header.Get("Subject"))
			if err != nil || subject != message.Subject {
				t.Fatalf("subject %q %v", subject, err)
			}
			if parsed.Header.Get("Message-ID") != "<stable-message@example.test>" {
				t.Fatal("unstable Message-ID")
			}
			kind, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
			if err != nil || kind != "multipart/alternative" {
				t.Fatal("invalid MIME content type")
			}
			parts := multipart.NewReader(parsed.Body, params["boundary"])
			for _, want := range []string{message.Text, message.HTML} {
				part, err := parts.NextPart()
				if err != nil {
					t.Fatal(err)
				}
				content, err := io.ReadAll(part)
				if err != nil || strings.ReplaceAll(string(content), "\r\n", "\n") != want {
					t.Fatalf("MIME part %q %v", content, err)
				}
			}
		})
	}
}

func TestSMTPRefusesPlaintextAuthentication(t *testing.T) {
	cfg, roots, result := fakeSMTP(t, "starttls", false)
	err := (&SMTPSender{Config: cfg, RootCAs: roots}).Send(context.Background(), Message{ID: "test", To: "reader@example.test", Text: "plain", HTML: "plain"})
	if failure, ok := err.(*DeliveryError); !ok || failure.Code != "smtp_tls_required" {
		t.Fatalf("TLS error %v", err)
	}
	if capture := <-result; capture.authenticated || len(capture.data) > 0 {
		t.Fatal("transmitted credentials or mail without TLS")
	}
}

func TestSMTPRejectsUntrustedCertificate(t *testing.T) {
	cfg, _, result := fakeSMTP(t, "tls", true)
	err := (&SMTPSender{Config: cfg}).Send(context.Background(), Message{ID: "test", To: "reader@example.test"})
	if err == nil {
		t.Fatal("accepted untrusted certificate")
	}
	if capture := <-result; capture.authenticated || len(capture.data) > 0 {
		t.Fatal("transmitted private data before certificate validation")
	}
}

func TestSMTPReplyFailureClassification(t *testing.T) {
	for _, code := range []int{421, 450, 451, 452, 500, 535, 550, 554} {
		failure := smtpFailure("smtp_auth", &textproto.Error{Code: code, Msg: "private server reply"})
		if failure.Permanent != (code >= 500) || failure.Error() != "smtp_auth" {
			t.Fatalf("classification %d: %#v", code, failure)
		}
	}
	if smtpFailure("smtp_data", io.EOF).Permanent {
		t.Fatal("connection EOF must remain retryable")
	}
}

func TestSMTPSTARTTLSFailureClassification(t *testing.T) {
	for _, test := range []struct {
		name, reply string
		permanent   bool
	}{
		{name: "temporary SMTP failure", reply: "454 TLS temporarily unavailable"},
		{name: "connection closed"},
		{name: "permanent SMTP failure", reply: "554 TLS unavailable", permanent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg, roots, result := fakeSMTP(t, "starttls", true, test.reply)
			err := (&SMTPSender{Config: cfg, RootCAs: roots}).Send(context.Background(), Message{ID: "test", To: "reader@example.test"})
			if failure, ok := err.(*DeliveryError); !ok || failure.Code != "smtp_tls" || failure.Permanent != test.permanent {
				t.Fatalf("STARTTLS classification: %#v", err)
			}
			if capture := <-result; capture.authenticated || len(capture.data) > 0 {
				t.Fatal("transmitted credentials or mail after STARTTLS failure")
			}
		})
	}
}

func TestSMTPSTARTTLSRejectsUntrustedCertificatePermanently(t *testing.T) {
	cfg, _, result := fakeSMTP(t, "starttls", true)
	err := (&SMTPSender{Config: cfg}).Send(context.Background(), Message{ID: "test", To: "reader@example.test"})
	if failure, ok := err.(*DeliveryError); !ok || failure.Code != "smtp_tls" || !failure.Permanent {
		t.Fatalf("certificate verification classification: %#v", err)
	}
	if capture := <-result; capture.authenticated || len(capture.data) > 0 {
		t.Fatal("transmitted private data before certificate validation")
	}
}
