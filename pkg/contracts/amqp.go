package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ExchangeName    = "pulsewatch.direct"
	DLXExchangeName = "pulsewatch.dlx"

	ChecksQueue          = "monitor.checks"
	ResultsQueue         = "monitor.results"
	EmailQueue           = "notifications.email"
	WebhookQueue         = "notifications.webhook"
	DeliveryOutcomeQueue = "notifications.delivery_outcome"

	ChecksDLQ          = "monitor.checks.dlq"
	ResultsDLQ         = "monitor.results.dlq"
	EmailDLQ           = "notifications.email.dlq"
	WebhookDLQ         = "notifications.webhook.dlq"
	DeliveryOutcomeDLQ = "notifications.delivery_outcome.dlq"

	RoutingKeyCheck                   = "monitor.check"
	RoutingKeyResult                  = "monitor.result"
	RoutingKeyEmailVerification       = "notification.email.verification.requested"
	RoutingKeyEmailPasswordReset      = "notification.email.password_reset.requested"
	RoutingKeyEmailResendVerification = "notification.email.resend_verification.requested"
	RoutingKeyEmailIncidentOpened     = "notification.email.incident.opened"
	RoutingKeyEmailIncidentResolved   = "notification.email.incident.resolved"
	RoutingKeyWebhookDispatch         = "notification.webhook.dispatch"
	RoutingKeyDeliveryOutcome         = "notification.delivery.outcome"

	SchemaVersionV1           = "1.0"
	HeaderRetryCount          = "x-retry-count"
	DefaultMaxConsumerRetries = 3
)

// BaseEvent is the canonical envelope for all asynchronous events across PulseWatch.
type BaseEvent struct {
	EventID       uuid.UUID       `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion string          `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// NewBaseEvent wraps payload inside a canonical v1.0 BaseEvent JSON byte slice.
func NewBaseEvent(eventID uuid.UUID, eventType, correlationID string, payload any) ([]byte, error) {
	if eventID == uuid.Nil {
		eventID = uuid.New()
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal event payload: %w", err)
	}
	evt := BaseEvent{
		EventID:       eventID,
		EventType:     eventType,
		SchemaVersion: SchemaVersionV1,
		OccurredAt:    time.Now().UTC(),
		CorrelationID: correlationID,
		Payload:       raw,
	}
	return json.Marshal(evt)
}

// UnwrapPayload extracts the inner payload from a BaseEvent envelope, falling back to raw bytes for backward compatibility.
func UnwrapPayload(body []byte) (payload []byte, correlationID string) {
	var evt BaseEvent
	if err := json.Unmarshal(body, &evt); err == nil && len(evt.Payload) > 0 && evt.EventType != "" {
		return evt.Payload, evt.CorrelationID
	}
	return body, ""
}

// CheckJob represents a scheduled probe task published to monitor.checks.
type CheckJob struct {
	JobID              uuid.UUID         `json:"job_id"`
	MonitorID          uuid.UUID         `json:"monitor_id"`
	UserID             uuid.UUID         `json:"user_id"`
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	Method             string            `json:"method"`
	TimeoutSeconds     int               `json:"timeout_seconds"`
	ExpectedStatusCode int               `json:"expected_status_code"`
	Headers            map[string]string `json:"headers"`
	Body               string            `json:"body,omitempty"`
	SSLCheckEnabled    bool              `json:"ssl_check_enabled"`
	ScheduledAt        time.Time         `json:"scheduled_at"`
}

// CheckResult represents the outcome of a probe check published to monitor.results.
type CheckResult struct {
	JobID          uuid.UUID `json:"job_id"`
	MonitorID      uuid.UUID `json:"monitor_id"`
	UserID         uuid.UUID `json:"user_id"`
	Status         string    `json:"status"` // UP, DOWN, DEGRADED
	StatusCode     int       `json:"status_code"`
	ResponseTimeMs int       `json:"response_time_ms"`
	DNSLookupMs    int       `json:"dns_lookup_ms"`
	TCPConnectMs   int       `json:"tcp_connect_ms"`
	TLSHandshakeMs int       `json:"tls_handshake_ms"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	Region         string    `json:"region"`
	CheckedAt      time.Time `json:"checked_at"`
}

type VerificationEmailPayload struct {
	UserID            uuid.UUID `json:"user_id"`
	Email             string    `json:"email"`
	Name              string    `json:"name"`
	VerificationToken string    `json:"verification_token"`
	ExpiresAt         time.Time `json:"expires_at"`
	FrontendURL       string    `json:"frontend_url,omitempty"`
}

type PasswordResetEmailPayload struct {
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	ResetToken  string    `json:"reset_token"`
	ExpiresAt   time.Time `json:"expires_at"`
	FrontendURL string    `json:"frontend_url,omitempty"`
}

type IncidentOpenedEmailPayload struct {
	DeliveryID  uuid.UUID `json:"delivery_id,omitempty"`
	IncidentID  uuid.UUID `json:"incident_id,omitempty"`
	ChannelID   uuid.UUID `json:"channel_id,omitempty"`
	MonitorID   uuid.UUID `json:"monitor_id"`
	MonitorName string    `json:"monitor_name"`
	MonitorURL  string    `json:"monitor_url"`
	Email       string    `json:"email"`
	Cause       string    `json:"cause"`
	StartedAt   time.Time `json:"started_at"`
}

type IncidentResolvedEmailPayload struct {
	DeliveryID      uuid.UUID `json:"delivery_id,omitempty"`
	IncidentID      uuid.UUID `json:"incident_id,omitempty"`
	ChannelID       uuid.UUID `json:"channel_id,omitempty"`
	MonitorID       uuid.UUID `json:"monitor_id"`
	MonitorName     string    `json:"monitor_name"`
	MonitorURL      string    `json:"monitor_url"`
	Email           string    `json:"email"`
	DurationSeconds int       `json:"duration_seconds"`
	ResolvedAt      time.Time `json:"resolved_at"`
}

type WebhookDispatchPayload struct {
	DeliveryID      uuid.UUID  `json:"delivery_id"`
	ChannelID       uuid.UUID  `json:"channel_id"`
	TargetURL       string     `json:"target_url"`
	Secret          string     `json:"secret,omitempty"`
	EventType       string     `json:"event_type"`
	IncidentID      uuid.UUID  `json:"incident_id"`
	MonitorID       uuid.UUID  `json:"monitor_id"`
	MonitorName     string     `json:"monitor_name"`
	MonitorURL      string     `json:"monitor_url,omitempty"`
	Status          string     `json:"status"`
	CauseSummary    string     `json:"cause_summary,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
	DurationSeconds *int       `json:"duration_seconds,omitempty"`
	Timestamp       time.Time  `json:"timestamp"`
}

type DeliveryOutcomePayload struct {
	DeliveryID   uuid.UUID `json:"delivery_id"`
	IncidentID   uuid.UUID `json:"incident_id"`
	ChannelID    uuid.UUID `json:"channel_id"`
	ChannelType  string    `json:"channel_type"`
	Status       string    `json:"status"` // DELIVERED, FAILED
	AttemptCount int       `json:"attempt_count"`
	LastError    string    `json:"last_error,omitempty"`
}

type queueSpec struct {
	queue       string
	dlq         string
	routingKeys []string
}

var allQueues = []queueSpec{
	{
		queue:       ChecksQueue,
		dlq:         ChecksDLQ,
		routingKeys: []string{RoutingKeyCheck},
	},
	{
		queue:       ResultsQueue,
		dlq:         ResultsDLQ,
		routingKeys: []string{RoutingKeyResult},
	},
	{
		queue: EmailQueue,
		dlq:   EmailDLQ,
		routingKeys: []string{
			RoutingKeyEmailVerification,
			RoutingKeyEmailPasswordReset,
			RoutingKeyEmailResendVerification,
			RoutingKeyEmailIncidentOpened,
			RoutingKeyEmailIncidentResolved,
		},
	},
	{
		queue:       WebhookQueue,
		dlq:         WebhookDLQ,
		routingKeys: []string{RoutingKeyWebhookDispatch},
	},
	{
		queue:       DeliveryOutcomeQueue,
		dlq:         DeliveryOutcomeDLQ,
		routingKeys: []string{RoutingKeyDeliveryOutcome},
	},
}

// DeclareTopology idempotently declares primary and dead-letter exchanges, queues, and bindings identically across all services.
func DeclareTopology(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(DLXExchangeName, "direct", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare DLX exchange %s: %w", DLXExchangeName, err)
	}
	if err := ch.ExchangeDeclare(ExchangeName, "direct", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare primary exchange %s: %w", ExchangeName, err)
	}

	for _, spec := range allQueues {
		if _, err := ch.QueueDeclare(spec.dlq, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare DLQ %s: %w", spec.dlq, err)
		}
		for _, rk := range spec.routingKeys {
			if err := ch.QueueBind(spec.dlq, rk, DLXExchangeName, false, nil); err != nil {
				return fmt.Errorf("bind DLQ %s to %s: %w", spec.dlq, rk, err)
			}
		}

		args := amqp.Table{
			"x-dead-letter-exchange": DLXExchangeName,
		}
		if _, err := ch.QueueDeclare(spec.queue, true, false, false, false, args); err != nil {
			return fmt.Errorf("declare queue %s: %w", spec.queue, err)
		}
		for _, rk := range spec.routingKeys {
			if err := ch.QueueBind(spec.queue, rk, ExchangeName, false, nil); err != nil {
				return fmt.Errorf("bind queue %s to %s: %w", spec.queue, rk, err)
			}
		}
	}

	return nil
}

// DeliveryRetryCount extracts the current x-retry-count integer from an AMQP delivery.
func DeliveryRetryCount(d amqp.Delivery) int {
	if d.Headers == nil {
		return 0
	}
	switch v := d.Headers[HeaderRetryCount].(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	default:
		return 0
	}
}

// RetryOrDeadLetter republishes a failed message with an incremented retry count after a short backoff,
// or dead-letters it via Nack(false, false) once maxRetries is reached.
func RetryOrDeadLetter(ctx context.Context, pubCh *amqp.Channel, d amqp.Delivery, maxRetries int, logger *slog.Logger) error {
	if maxRetries <= 0 {
		maxRetries = DefaultMaxConsumerRetries
	}
	retries := DeliveryRetryCount(d)
	if retries >= maxRetries || pubCh == nil {
		if logger != nil {
			logger.Warn("Max retries reached, routing delivery to dead-letter queue",
				"routing_key", d.RoutingKey,
				"message_id", d.MessageId,
				"retries", retries,
			)
		}
		return d.Nack(false, false)
	}

	backoff := time.Duration(retries+1) * 250 * time.Millisecond
	select {
	case <-ctx.Done():
		return d.Nack(false, true)
	case <-time.After(backoff):
	}

	headers := amqp.Table{}
	for k, v := range d.Headers {
		headers[k] = v
	}
	headers[HeaderRetryCount] = int32(retries + 1)

	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	err := pubCh.PublishWithContext(
		pubCtx,
		ExchangeName,
		d.RoutingKey,
		false,
		false,
		amqp.Publishing{
			Headers:       headers,
			ContentType:   d.ContentType,
			DeliveryMode:  amqp.Persistent,
			MessageId:     d.MessageId,
			CorrelationId: d.CorrelationId,
			Timestamp:     time.Now().UTC(),
			Body:          d.Body,
		},
	)
	if err != nil {
		return d.Nack(false, true)
	}
	return d.Ack(false)
}
