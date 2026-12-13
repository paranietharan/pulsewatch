package contracts

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// AMQPSession manages a self-healing RabbitMQ connection and confirmed publisher channel,
// plus auto-reconnecting consumer loops when transient broker disconnects occur.
type AMQPSession struct {
	url      string
	logger   *slog.Logger
	mu       sync.Mutex
	conn     *amqp.Connection
	pubCh    *amqp.Channel
	isClosed bool
}

// DialAMQPSession connects to RabbitMQ, declares platform topology, and enables publisher confirms.
func DialAMQPSession(url string, logger *slog.Logger) (*AMQPSession, error) {
	if logger == nil {
		logger = slog.Default()
	}
	s := &AMQPSession{
		url:    url,
		logger: logger,
	}
	if err := s.reconnectLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *AMQPSession) reconnectLocked() error {
	if s.isClosed {
		return fmt.Errorf("amqp session is closed")
	}
	if s.pubCh != nil {
		_ = s.pubCh.Close()
		s.pubCh = nil
	}
	if s.conn != nil && !s.conn.IsClosed() {
		_ = s.conn.Close()
	}

	conn, err := amqp.Dial(s.url)
	if err != nil {
		return fmt.Errorf("dial RabbitMQ: %w", err)
	}

	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("open publisher channel: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return fmt.Errorf("enable publisher confirms: %w", err)
	}
	if err := DeclareTopology(ch); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return fmt.Errorf("declare topology: %w", err)
	}

	s.conn = conn
	s.pubCh = ch
	return nil
}

// IsHealthy reports whether the underlying AMQP connection is open.
func (s *AMQPSession) IsHealthy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.isClosed && s.conn != nil && !s.conn.IsClosed() && s.pubCh != nil && !s.pubCh.IsClosed()
}

// EnsureConnected attempts to re-establish the connection if it dropped.
func (s *AMQPSession) EnsureConnected() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosed {
		return fmt.Errorf("amqp session is closed")
	}
	if s.conn != nil && !s.conn.IsClosed() && s.pubCh != nil && !s.pubCh.IsClosed() {
		return nil
	}
	s.logger.Warn("Reconnecting AMQP session...")
	return s.reconnectLocked()
}

// OpenChannel returns a new AMQP channel from the active connection, reconnecting if needed.
func (s *AMQPSession) OpenChannel() (*amqp.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosed {
		return nil, fmt.Errorf("amqp session is closed")
	}
	if s.conn == nil || s.conn.IsClosed() {
		if err := s.reconnectLocked(); err != nil {
			return nil, err
		}
	}
	ch, err := s.conn.Channel()
	if err != nil {
		if recErr := s.reconnectLocked(); recErr != nil {
			return nil, fmt.Errorf("open channel failed (%v) and reconnect failed: %w", err, recErr)
		}
		return s.conn.Channel()
	}
	return ch, nil
}

// PublishConfirm publishes a persistent JSON message and waits for broker confirmation,
// reconnecting automatically once if the channel was closed by a transient broker fault.
func (s *AMQPSession) PublishConfirm(ctx context.Context, routingKey string, body []byte, messageID, correlationID string) error {
	d, err := s.PublishAsync(ctx, routingKey, body, messageID, correlationID)
	if err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ack, err := d.WaitContext(waitCtx)
	if err != nil {
		return fmt.Errorf("wait for publisher confirm: %w", err)
	}
	if !ack {
		return fmt.Errorf("broker rejected publication %s", messageID)
	}
	return nil
}

// PublishAsync publishes a persistent JSON message and returns its DeferredConfirmation so callers can pipeline batches.
func (s *AMQPSession) PublishAsync(ctx context.Context, routingKey string, body []byte, messageID, correlationID string) (*amqp.DeferredConfirmation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isClosed {
		return nil, fmt.Errorf("amqp session is closed")
	}
	if s.conn == nil || s.conn.IsClosed() || s.pubCh == nil || s.pubCh.IsClosed() {
		if err := s.reconnectLocked(); err != nil {
			return nil, err
		}
	}

	pub := amqp.Publishing{
		MessageId:     messageID,
		CorrelationId: correlationID,
		DeliveryMode:  amqp.Persistent,
		ContentType:   "application/json",
		Timestamp:     time.Now().UTC(),
		Body:          body,
	}

	conf, err := s.pubCh.PublishWithDeferredConfirmWithContext(ctx, ExchangeName, routingKey, false, false, pub)
	if err != nil {
		s.logger.Warn("Publish failed, attempting immediate AMQP reconnect", "error", err)
		if recErr := s.reconnectLocked(); recErr != nil {
			return nil, fmt.Errorf("publish failed (%v) and reconnect failed: %w", err, recErr)
		}
		conf, err = s.pubCh.PublishWithDeferredConfirmWithContext(ctx, ExchangeName, routingKey, false, false, pub)
		if err != nil {
			return nil, fmt.Errorf("publish after reconnect: %w", err)
		}
	}
	return conf, nil
}

// RetryFunc safely retries a failed delivery with bounded backoff or routes it to the DLQ.
type RetryFunc func(ctx context.Context, d amqp.Delivery) error

// RunConsumer supervises a worker pool consuming from queueName.
// On SIGTERM (stopCtx cancellation), it cancels the AMQP consumer subscription cleanly, drains all in-flight
// handlers using drainTimeout before closing channels, and automatically reconnects with exponential backoff if the broker drops.
func (s *AMQPSession) RunConsumer(
	stopCtx context.Context,
	queueName, consumerTag string,
	concurrency, prefetch int,
	drainTimeout time.Duration,
	handler func(handlerCtx context.Context, d amqp.Delivery, retryFn RetryFunc),
) {
	if concurrency < 1 {
		concurrency = 1
	}
	if prefetch < 1 {
		prefetch = concurrency
	}
	if drainTimeout <= 0 {
		drainTimeout = 10 * time.Second
	}

	backoff := 500 * time.Millisecond
	const maxBackoff = 15 * time.Second

	for {
		if stopCtx.Err() != nil {
			return
		}

		ranCleanly := s.consumeOnce(stopCtx, queueName, consumerTag, concurrency, prefetch, drainTimeout, handler)
		if stopCtx.Err() != nil {
			return
		}
		if ranCleanly {
			backoff = 500 * time.Millisecond
		}

		s.logger.Warn("AMQP consumer disconnected, reconnecting after backoff",
			"queue", queueName,
			"backoff", backoff.String(),
		)
		select {
		case <-stopCtx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (s *AMQPSession) consumeOnce(
	stopCtx context.Context,
	queueName, consumerTag string,
	concurrency, prefetch int,
	drainTimeout time.Duration,
	handler func(handlerCtx context.Context, d amqp.Delivery, retryFn RetryFunc),
) bool {
	ch, err := s.OpenChannel()
	if err != nil {
		s.logger.Error("Failed to open consumer channel", "queue", queueName, "error", err)
		return false
	}

	retryCh, err := s.OpenChannel()
	if err != nil {
		_ = ch.Close()
		s.logger.Error("Failed to open retry publisher channel", "queue", queueName, "error", err)
		return false
	}

	if err := DeclareTopology(ch); err != nil {
		_ = retryCh.Close()
		_ = ch.Close()
		s.logger.Error("Failed to declare topology for consumer", "queue", queueName, "error", err)
		return false
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		_ = retryCh.Close()
		_ = ch.Close()
		s.logger.Error("Failed to configure consumer QoS", "queue", queueName, "error", err)
		return false
	}

	tag := fmt.Sprintf("%s-%d", consumerTag, time.Now().UnixNano())
	msgs, err := ch.Consume(queueName, tag, false, false, false, false, nil)
	if err != nil {
		_ = retryCh.Close()
		_ = ch.Close()
		s.logger.Error("Failed to register AMQP consumer", "queue", queueName, "error", err)
		return false
	}

	s.logger.Info("AMQP consumer listening",
		"queue", queueName,
		"concurrency", concurrency,
		"prefetch", prefetch,
	)

	// Dedicated execution context for handlers: NOT canceled immediately on stopCtx!
	// Only canceled if drainTimeout expires after stopCtx is signaled.
	handlerCtx, cancelHandlers := context.WithCancel(context.Background())
	defer cancelHandlers()

	var wg sync.WaitGroup
	var retryMu sync.Mutex
	retryFn := func(rCtx context.Context, del amqp.Delivery) error {
		retryMu.Lock()
		defer retryMu.Unlock()
		return RetryOrDeadLetter(rCtx, retryCh, del, DefaultMaxConsumerRetries, s.logger)
	}

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range msgs {
				handler(handlerCtx, d, retryFn)
			}
		}()
	}

	chClosed := ch.NotifyClose(make(chan *amqp.Error, 1))

	select {
	case <-stopCtx.Done():
		// Stop new deliveries so msgs closes cleanly once buffered messages are read
		_ = ch.Cancel(tag, false)

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(drainTimeout):
			s.logger.Warn("Timed out draining in-flight consumer workers, canceling active handlers", "queue", queueName)
			cancelHandlers()
			<-done
		}

		_ = retryCh.Close()
		_ = ch.Close()
		return true

	case amqpErr := <-chClosed:
		if amqpErr != nil {
			s.logger.Warn("AMQP consumer channel closed unexpectedly", "queue", queueName, "error", amqpErr)
		}
		wg.Wait()
		_ = retryCh.Close()
		_ = ch.Close()
		return true
	}
}

// Close closes the publisher channel and connection.
func (s *AMQPSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.isClosed = true
	var err error
	if s.pubCh != nil {
		err = s.pubCh.Close()
		s.pubCh = nil
	}
	if s.conn != nil && !s.conn.IsClosed() {
		if cErr := s.conn.Close(); cErr != nil && err == nil {
			err = cErr
		}
		s.conn = nil
	}
	return err
}
