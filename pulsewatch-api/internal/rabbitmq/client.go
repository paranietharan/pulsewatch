package rabbitmq

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	contracts "pulsewatch-contracts"
)

// Client wraps contracts.AMQPSession for resilient RabbitMQ publishing and consuming in pulsewatch-api.
type Client struct {
	session *contracts.AMQPSession
}

// Connect establishes a self-healing RabbitMQ session and declares platform topology (including DLQs).
func Connect(url string, loggers ...*slog.Logger) (*Client, error) {
	var logger *slog.Logger
	if len(loggers) > 0 {
		logger = loggers[0]
	}
	sess, err := contracts.DialAMQPSession(url, logger)
	if err != nil {
		return nil, err
	}
	return &Client{session: sess}, nil
}

// Session returns the underlying self-healing AMQPSession.
func (c *Client) Session() *contracts.AMQPSession {
	if c == nil {
		return nil
	}
	return c.session
}

// OpenChannel opens a dedicated channel from the active session, reconnecting if necessary.
func (c *Client) OpenChannel() (*amqp.Channel, error) {
	return c.session.OpenChannel()
}

// IsHealthy reports whether the AMQP connection and publisher channel are currently active.
func (c *Client) IsHealthy() bool {
	return c != nil && c.session != nil && c.session.IsHealthy()
}

// PublishConfirm ensures body is wrapped in a canonical BaseEvent envelope and blocks for broker confirmation.
func (c *Client) PublishConfirm(ctx context.Context, routingKey string, body []byte, messageID string) error {
	var evt contracts.BaseEvent
	var wireBody []byte
	var correlationID string

	if err := json.Unmarshal(body, &evt); err == nil && len(evt.Payload) > 0 && evt.EventType != "" {
		wireBody = body
		correlationID = evt.CorrelationID
	} else {
		evtID, parseErr := uuid.Parse(messageID)
		if parseErr != nil {
			evtID = uuid.New()
		}
		correlationID = contracts.CorrelationIDFromContext(ctx)
		wrapped, wrapErr := json.Marshal(contracts.BaseEvent{
			EventID:       evtID,
			EventType:     routingKey,
			SchemaVersion: contracts.SchemaVersionV1,
			OccurredAt:    evt.OccurredAt,
			CorrelationID: correlationID,
			Payload:       body,
		})
		if wrapErr != nil {
			wireBody = body
		} else {
			wireBody = wrapped
		}
	}

	return c.session.PublishConfirm(ctx, routingKey, wireBody, messageID, correlationID)
}

// Close gracefully closes the AMQP session.
func (c *Client) Close() error {
	if c == nil || c.session == nil {
		return nil
	}
	return c.session.Close()
}
