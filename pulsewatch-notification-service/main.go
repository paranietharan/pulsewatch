package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-notification-service/internal/config"
	"pulsewatch-notification-service/internal/notifier"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ExchangeName                      = contracts.ExchangeName
	EmailQueue                        = contracts.EmailQueue
	WebhookQueue                      = contracts.WebhookQueue
	RoutingKeyEmailVerification       = contracts.RoutingKeyEmailVerification
	RoutingKeyEmailPasswordReset      = contracts.RoutingKeyEmailPasswordReset
	RoutingKeyEmailResendVerification = contracts.RoutingKeyEmailResendVerification
	RoutingKeyEmailIncidentOpened     = contracts.RoutingKeyEmailIncidentOpened
	RoutingKeyEmailIncidentResolved   = contracts.RoutingKeyEmailIncidentResolved
	RoutingKeyWebhookDispatch         = contracts.RoutingKeyWebhookDispatch
	RoutingKeyDeliveryOutcome         = contracts.RoutingKeyDeliveryOutcome
)

type (
	BaseEvent                    = contracts.BaseEvent
	VerificationEmailPayload     = contracts.VerificationEmailPayload
	PasswordResetEmailPayload    = contracts.PasswordResetEmailPayload
	IncidentOpenedEmailPayload   = contracts.IncidentOpenedEmailPayload
	IncidentResolvedEmailPayload = contracts.IncidentResolvedEmailPayload
	WebhookDispatchPayload       = contracts.WebhookDispatchPayload
	DeliveryOutcomePayload       = contracts.DeliveryOutcomePayload
)

func main() {
	logger, logLevel := contracts.NewLogger("info")
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}
	contracts.SetLogLevel(logLevel, cfg.LogLevel)

	logger.Info("Starting PulseWatch Notification Dispatch Service...")

	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()

	pgCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		logger.Error("Invalid DATABASE_URL", "error", err)
		os.Exit(1)
	}
	pgCfg.MaxConns = 15
	pgCfg.MinConns = 2
	pgCfg.MaxConnLifetime = 30 * time.Minute
	pgCfg.MaxConnIdleTime = 10 * time.Minute

	dbPool, err := pgxpool.NewWithConfig(initCtx, pgCfg)
	if err != nil {
		logger.Error("Failed to create PostgreSQL pool", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()

	if err := dbPool.Ping(initCtx); err != nil {
		logger.Error("Failed to ping PostgreSQL", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to PostgreSQL successfully")

	rmqSession, err := contracts.DialAMQPSession(cfg.RabbitMQURL, logger)
	if err != nil {
		logger.Error("Failed to connect to RabbitMQ", "error", err)
		os.Exit(1)
	}
	defer func() { _ = rmqSession.Close() }()
	logger.Info("Connected to RabbitMQ successfully")

	metrics := contracts.NewMetrics()
	emailSender := notifier.NewEmailSenderWithConfig(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPPassword, cfg.SMTPFrom)
	webhookNotifier := notifier.NewWebhookNotifierWithPolicy(cfg.AllowInternalHooks)

	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		pCtx, pCancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer pCancel()
		if err := dbPool.Ping(pCtx); err != nil || !rmqSession.IsHealthy() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"degraded","service":"pulsewatch-notification-service"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"pulsewatch-notification-service"}`))
	})
	healthMux.Handle("/metrics", metrics.Handler())

	healthSrv := &http.Server{
		Addr:              cfg.HealthAddr,
		Handler:           healthMux,
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("Notification health server stopped", "error", err)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		rmqSession.RunConsumer(
			ctx,
			EmailQueue,
			"notification-email-worker",
			4,
			10,
			15*time.Second,
			func(handlerCtx context.Context, d amqp.Delivery, retryFn contracts.RetryFunc) {
				settle(handlerCtx, dbPool, d, retryFn, logger, func() deliveryResult {
					return processEmailDelivery(handlerCtx, d, emailSender, rmqSession, cfg.FrontendURL, logger, metrics)
				})
			},
		)
	}()

	go func() {
		defer wg.Done()
		rmqSession.RunConsumer(
			ctx,
			WebhookQueue,
			"notification-webhook-worker",
			4,
			10,
			15*time.Second,
			func(handlerCtx context.Context, d amqp.Delivery, retryFn contracts.RetryFunc) {
				settle(handlerCtx, dbPool, d, retryFn, logger, func() deliveryResult {
					return processWebhookDelivery(handlerCtx, d, webhookNotifier, rmqSession, logger, metrics)
				})
			},
		)
	}()

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	sig := <-shutdown
	logger.Info("Shutdown signal received, draining notification consumers...", "signal", sig.String())
	cancel()

	wg.Wait()

	hCtx, hCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer hCancel()
	_ = healthSrv.Shutdown(hCtx)

	logger.Info("PulseWatch Notification Service stopped gracefully")
}

func processEmailDelivery(
	ctx context.Context,
	d amqp.Delivery,
	sender *notifier.EmailSender,
	rmqSession *contracts.AMQPSession,
	frontendURL string,
	logger *slog.Logger,
	metrics *contracts.Metrics,
) deliveryResult {
	start := time.Now()
	payloadBytes, _ := contracts.UnwrapPayload(d.Body)

	var (
		sendErr      error
		recipient    string
		deliveryID   uuid.UUID
		incidentID   uuid.UUID
		channelID    uuid.UUID
		trackOutcome bool
	)

	switch d.RoutingKey {
	case RoutingKeyEmailVerification, RoutingKeyEmailResendVerification:
		var p VerificationEmailPayload
		if err := json.Unmarshal(payloadBytes, &p); err != nil {
			logger.Error("Failed to deserialize verification payload", "error", err)
			return discard
		}
		recipient = p.Email
		baseLink := strings.TrimRight(p.FrontendURL, "/")
		if baseLink == "" {
			baseLink = strings.TrimRight(frontendURL, "/")
		}
		verificationLink := fmt.Sprintf("%s/verify-email?token=%s", baseLink, p.VerificationToken)
		sendErr = sender.SendVerification(ctx, p.Email, p.Name, verificationLink, p.ExpiresAt, d.MessageId)

	case RoutingKeyEmailPasswordReset:
		var p PasswordResetEmailPayload
		if err := json.Unmarshal(payloadBytes, &p); err != nil {
			logger.Error("Failed to deserialize password reset payload", "error", err)
			return discard
		}
		recipient = p.Email
		baseLink := strings.TrimRight(p.FrontendURL, "/")
		if baseLink == "" {
			baseLink = strings.TrimRight(frontendURL, "/")
		}
		resetLink := fmt.Sprintf("%s/reset-password?token=%s", baseLink, p.ResetToken)
		sendErr = sender.SendPasswordReset(ctx, p.Email, p.Name, resetLink, p.ExpiresAt, d.MessageId)

	case RoutingKeyEmailIncidentOpened:
		var p IncidentOpenedEmailPayload
		if err := json.Unmarshal(payloadBytes, &p); err != nil {
			logger.Error("Failed to deserialize incident opened payload", "error", err)
			return discard
		}
		recipient = p.Email
		deliveryID = p.DeliveryID
		incidentID = p.IncidentID
		channelID = p.ChannelID
		trackOutcome = deliveryID != uuid.Nil
		sendErr = sender.SendIncidentOpened(ctx, p.Email, p.MonitorName, p.MonitorURL, p.Cause, p.StartedAt, d.MessageId)

	case RoutingKeyEmailIncidentResolved:
		var p IncidentResolvedEmailPayload
		if err := json.Unmarshal(payloadBytes, &p); err != nil {
			logger.Error("Failed to deserialize incident resolved payload", "error", err)
			return discard
		}
		recipient = p.Email
		deliveryID = p.DeliveryID
		incidentID = p.IncidentID
		channelID = p.ChannelID
		trackOutcome = deliveryID != uuid.Nil
		sendErr = sender.SendIncidentResolved(ctx, p.Email, p.MonitorName, p.MonitorURL, p.DurationSeconds, p.ResolvedAt, d.MessageId)

	default:
		logger.Warn("Unknown routing key received on email queue, routing to DLQ", "routing_key", d.RoutingKey)
		return discard
	}

	if sendErr != nil {
		metrics.IncCounter(`pulsewatch_notifications_total{channel="email",status="failed"}`, 1)
		logger.Error("Failed to deliver email via SMTP",
			"event_type", d.RoutingKey,
			"recipient", maskEmail(recipient),
			"error", sendErr,
		)
		if trackOutcome && rmqSession != nil && contracts.DeliveryRetryCount(d) >= contracts.DefaultMaxConsumerRetries {
			_ = publishDeliveryOutcome(ctx, rmqSession, DeliveryOutcomePayload{
				DeliveryID:   deliveryID,
				IncidentID:   incidentID,
				ChannelID:    channelID,
				ChannelType:  "EMAIL",
				Status:       "FAILED",
				AttemptCount: contracts.DeliveryRetryCount(d) + 1,
				LastError:    sendErr.Error(),
			})
		}
		return retry
	}

	if trackOutcome && rmqSession != nil {
		if err := publishDeliveryOutcome(ctx, rmqSession, DeliveryOutcomePayload{
			DeliveryID:   deliveryID,
			IncidentID:   incidentID,
			ChannelID:    channelID,
			ChannelType:  "EMAIL",
			Status:       "DELIVERED",
			AttemptCount: contracts.DeliveryRetryCount(d) + 1,
		}); err != nil {
			logger.Warn("Failed to publish email delivery outcome", "delivery_id", deliveryID, "error", err)
		}
	}

	metrics.IncCounter(`pulsewatch_notifications_total{channel="email",status="delivered"}`, 1)
	logger.Info("Email successfully delivered via SMTP",
		"event_type", d.RoutingKey,
		"recipient", maskEmail(recipient),
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return delivered
}

func processWebhookDelivery(
	ctx context.Context,
	d amqp.Delivery,
	notifierInstance *notifier.WebhookNotifier,
	rmqSession *contracts.AMQPSession,
	logger *slog.Logger,
	metrics *contracts.Metrics,
) deliveryResult {
	start := time.Now()
	payloadBytes, _ := contracts.UnwrapPayload(d.Body)

	var p WebhookDispatchPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		logger.Error("Failed to deserialize webhook dispatch payload", "error", err)
		return discard
	}

	webhookPayload := notifier.WebhookPayload{
		EventID:         p.DeliveryID,
		EventType:       p.EventType,
		IncidentID:      p.IncidentID,
		MonitorID:       p.MonitorID,
		MonitorName:     p.MonitorName,
		TargetURL:       p.TargetURL,
		Status:          p.Status,
		CauseSummary:    p.CauseSummary,
		StartedAt:       p.StartedAt,
		ResolvedAt:      p.ResolvedAt,
		DurationSeconds: p.DurationSeconds,
		Timestamp:       p.Timestamp,
	}

	status, attempts, deliverErr := notifierInstance.Deliver(ctx, p.DeliveryID, p.TargetURL, p.Secret, webhookPayload)
	var lastErrStr string
	if deliverErr != nil {
		lastErrStr = deliverErr.Error()
	}

	if err := publishDeliveryOutcome(ctx, rmqSession, DeliveryOutcomePayload{
		DeliveryID:   p.DeliveryID,
		IncidentID:   p.IncidentID,
		ChannelID:    p.ChannelID,
		ChannelType:  "WEBHOOK",
		Status:       status,
		AttemptCount: attempts,
		LastError:    lastErrStr,
	}); err != nil {
		logger.Error("Failed to publish webhook delivery outcome", "delivery_id", p.DeliveryID, "error", err)
		return retry
	}

	metrics.IncCounter(fmt.Sprintf(`pulsewatch_notifications_total{channel="webhook",status=%q}`, strings.ToLower(status)), 1)
	logger.Info("Webhook dispatch completed",
		"delivery_id", p.DeliveryID,
		"target_url", p.TargetURL,
		"status", status,
		"attempts", attempts,
		"duration_ms", time.Since(start).Milliseconds(),
	)

	return delivered
}

func publishDeliveryOutcome(ctx context.Context, rmqSession *contracts.AMQPSession, outcome DeliveryOutcomePayload) error {
	outcomeBytes, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return rmqSession.PublishConfirm(pubCtx, RoutingKeyDeliveryOutcome, outcomeBytes, outcome.DeliveryID.String(), outcome.IncidentID.String())
}

func maskEmail(email string) string {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return "***"
	}
	name := parts[0]
	if len(name) <= 2 {
		return "**@" + parts[1]
	}
	return string(name[0]) + "***" + string(name[len(name)-1]) + "@" + parts[1]
}
