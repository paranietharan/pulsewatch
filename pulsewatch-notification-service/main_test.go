package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"pulsewatch-notification-service/internal/notifier"
)

type MailpitMessage struct {
	ID      string `json:"ID"`
	Subject string `json:"Subject"`
	To      []struct {
		Address string `json:"Address"`
	} `json:"To"`
}

type MailpitMessagesResponse struct {
	Total    int              `json:"total"`
	Messages []MailpitMessage `json:"messages"`
}

func TestProcessEmailDelivery_InvalidAndUnknownRoutingKey(t *testing.T) {
	sender := notifier.NewEmailSender()
	logger := slog.Default()

	resUnknown := processEmailDelivery(context.Background(), amqp.Delivery{
		RoutingKey: "notification.email.unknown",
		Body:       []byte(`{}`),
	}, sender, nil, "http://localhost:3000", logger, nil)
	if resUnknown != discard {
		t.Fatalf("expected unknown routing key to be discarded, got %v", resUnknown)
	}

	resMalformed := processEmailDelivery(context.Background(), amqp.Delivery{
		RoutingKey: RoutingKeyEmailVerification,
		Body:       []byte(`not-json`),
	}, sender, nil, "http://localhost:3000", logger, nil)
	if resMalformed != discard {
		t.Fatalf("expected malformed payload to be discarded, got %v", resMalformed)
	}

	if got := maskEmail("alice@example.com"); got != "a***e@example.com" {
		t.Errorf("unexpected maskEmail output: %s", got)
	}
}

func TestEmailSender_Mailpit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Mailpit integration test in short mode")
	}

	smtpHost := os.Getenv("SMTP_HOST")
	if smtpHost == "" {
		smtpHost = "localhost"
	}
	smtpPort := os.Getenv("SMTP_PORT")
	if smtpPort == "" {
		smtpPort = "1025"
	}

	if conn, err := net.DialTimeout("tcp", net.JoinHostPort(smtpHost, smtpPort), 1*time.Second); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("Mailpit SMTP must be reachable in CI (%s:%s): %v", smtpHost, smtpPort, err)
		}
		t.Skipf("Skipping Mailpit integration test: SMTP %s:%s not reachable (%v)", smtpHost, smtpPort, err)
	} else {
		_ = conn.Close()
	}

	sender := notifier.NewEmailSender()

	testRecipient := fmt.Sprintf("test-%d@example.com", time.Now().UnixNano())
	testSubject := "Test Email Verification"
	testText := "Hello, please verify your account."
	testHTML := "<p>Hello, please verify your account.</p>"

	if err := sender.Send(testRecipient, testSubject, testText, testHTML); err != nil {
		t.Fatalf("Failed to send email to Mailpit: %v", err)
	}

	apiURL := os.Getenv("MAILPIT_API_URL")
	if apiURL == "" {
		apiURL = "http://localhost:8025"
	}
	resp, err := http.Get(apiURL + "/api/v1/messages")
	if err != nil {
		t.Fatalf("Failed to reach Mailpit API: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Expected 200 OK from Mailpit API, got %d", resp.StatusCode)
	}

	var mailpitData MailpitMessagesResponse
	if err := json.NewDecoder(resp.Body).Decode(&mailpitData); err != nil {
		t.Fatalf("Failed to decode Mailpit response: %v", err)
	}

	found := false
	for _, m := range mailpitData.Messages {
		if m.Subject == testSubject {
			for _, to := range m.To {
				if to.Address == testRecipient {
					found = true
					break
				}
			}
		}
	}

	if !found {
		t.Fatalf("Sent email with subject '%s' to '%s' was not found in Mailpit messages", testSubject, testRecipient)
	}
}
