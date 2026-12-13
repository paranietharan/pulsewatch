package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-probe-worker/internal/probe"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ExchangeName     = contracts.ExchangeName
	ChecksQueue      = contracts.ChecksQueue
	RoutingKeyCheck  = contracts.RoutingKeyCheck
	ResultsQueue     = contracts.ResultsQueue
	RoutingKeyResult = contracts.RoutingKeyResult
)

type WorkerPool struct {
	session     *contracts.AMQPSession
	prober      *probe.Prober
	logger      *slog.Logger
	metrics     *contracts.Metrics
	workerCount int
	prefetch    int
}

func NewWorkerPool(session *contracts.AMQPSession, prober *probe.Prober, workerCount, prefetch int, logger *slog.Logger, metrics ...*contracts.Metrics) *WorkerPool {
	var m *contracts.Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &WorkerPool{
		session:     session,
		prober:      prober,
		logger:      logger,
		metrics:     m,
		workerCount: workerCount,
		prefetch:    prefetch,
	}
}

// Run supervises the auto-reconnecting worker pool until stopCtx is canceled,
// then drains all in-flight probes cleanly without canceling their HTTP requests prematurely.
func (wp *WorkerPool) Run(stopCtx context.Context) {
	wp.session.RunConsumer(
		stopCtx,
		ChecksQueue,
		"pulsewatch-probe-worker",
		wp.workerCount,
		wp.prefetch,
		15*time.Second,
		wp.processDelivery,
	)
}

func (wp *WorkerPool) processDelivery(ctx context.Context, d amqp.Delivery, retryFn contracts.RetryFunc) {
	payloadBytes, _ := contracts.UnwrapPayload(d.Body)

	var job probe.CheckJob
	if err := json.Unmarshal(payloadBytes, &job); err != nil {
		wp.logger.Error("Malformed check job body, routing to DLQ", "error", err)
		_ = d.Nack(false, false)
		return
	}

	start := time.Now()
	result := wp.prober.Execute(ctx, job)
	duration := time.Since(start)

	wp.metrics.IncCounter(fmt.Sprintf(`pulsewatch_probes_executed_total{status=%q}`, result.Status), 1)
	wp.logger.Debug("Probe executed",
		"job_id", job.JobID,
		"monitor_id", job.MonitorID,
		"status", result.Status,
		"status_code", result.StatusCode,
		"latency_ms", result.ResponseTimeMs,
		"duration_ms", duration.Milliseconds(),
	)

	resultData, err := json.Marshal(result)
	if err != nil {
		wp.logger.Error("Failed to serialize check result, routing to DLQ", "error", err)
		_ = d.Nack(false, false)
		return
	}

	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := wp.session.PublishConfirm(pubCtx, RoutingKeyResult, resultData, result.JobID.String(), job.JobID.String()); err != nil {
		wp.metrics.IncCounter("pulsewatch_probe_publish_errors_total", 1)
		wp.logger.Error("Failed to publish confirmed check result, scheduling bounded retry",
			"job_id", job.JobID,
			"error", err,
		)
		_ = retryFn(ctx, d)
		return
	}

	if err := d.Ack(false); err != nil {
		wp.logger.Error("Failed to ack check job delivery", "job_id", job.JobID, "error", err)
	}
}
