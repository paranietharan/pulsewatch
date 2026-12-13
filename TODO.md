# PulseWatch — Technical Audit & Engineering TODO

This document records verified bugs, security vulnerabilities, operational risks, and prioritized engineering improvements identified during a full source-level audit of the PulseWatch backend repository.

Each item is tagged by classification:
- **[Verified Security Vulnerability]** — Confirmed exploitable security defect in current source code.
- **[Verified Bug]** — Confirmed functional, concurrency, or data-consistency defect in current source code.
- **[Potential Risk]** — Verified failure mode under concurrency, load, partial outage, or production deployment.
- **[Engineering Recommendation]** — Structural, maintainability, testing, or operational improvement expected of a production backend system.

---

## 1. Critical Bugs and Security Issues

- [ ] **[P0] [Verified Security Vulnerability] Arbitrary CORS origin reflection with `Access-Control-Allow-Credentials: true`**
  - **Specific problem**: `middleware.CORS` (`cors.go:11-19`) only falls back to `allowedOrigin` (`cfg.FrontendURL`) when the incoming `Origin` header is empty (`if origin == ""`). Whenever any browser sends a non-empty `Origin` header (e.g., `https://attacker.example`), the middleware echoes that arbitrary origin into `Access-Control-Allow-Origin` alongside `Access-Control-Allow-Credentials: true` and omits `Vary: Origin`.
  - **Why it matters**: Completely bypasses Same-Origin Policy protections across the entire API. Combined with cookie-authenticated endpoints (`/api/v1/auth/refresh`, `/api/v1/auth/logout`) that return plaintext access and refresh tokens in JSON responses, a malicious site can perform credentialed cross-origin requests where cookies are sent, and intermediate caches can serve poisoned CORS headers.
  - **Suggested solution**: Parse an explicit allowlist of origins from `FRONTEND_URL` (comma-separated if multiple), set `Vary: Origin`, and only emit `Access-Control-Allow-Origin` and `Access-Control-Allow-Credentials: true` when `r.Header.Get("Origin")` matches an allowlisted origin exactly.
  - **Relevant file / package**: `pulsewatch-api/internal/middleware/cors.go`

- [ ] **[P0] [Verified Security Vulnerability] Password reset and email verification link poisoning via untrusted HTTP headers**
  - **Specific problem**: `getRequestBaseURL` (`auth_handler.go:273-300`) extracts the base URL for verification and password-reset links directly from caller-controlled `Origin`, `Referer`, `X-Forwarded-Host`, and `Host` headers, passing it into `Signup`, `ForgotPassword`, and `ResendVerification` to override `cfg.FrontendURL`. Furthermore, `Origin` is not parsed or URL-validated before being interpolated into HTML `<a href="%s">` email bodies.
  - **Why it matters**: Classic **Password Reset Poisoning (Account Takeover)**. An unauthenticated attacker can send `POST /api/v1/auth/forgot-password` for a victim's email with `Origin: https://evil.example`, causing PulseWatch to email the victim a legitimate password-reset message whose link leaks the live single-use reset token to `https://evil.example/reset-password?token=...`. In addition, non-browser API calls without `Origin` resolve `r.Host` (`localhost:8080`, the API host rather than the web dashboard), generating broken links.
  - **Suggested solution**: Remove `getRequestBaseURL` completely and always construct email action links strictly from the server-configured `cfg.FrontendURL` (or validate caller origin against a strict server-side allowlist).
  - **Relevant file / package**: `pulsewatch-api/internal/handler/auth_handler.go`, `pulsewatch-api/internal/service/auth_service.go`

- [ ] **[P0] [Verified Security Vulnerability] Unmitigated Server-Side Request Forgery (SSRF) in webhook notifications**
  - **Specific problem**: `validateWebhookURL` (`webhook.go:124-147`) checks `if host == "localhost" || host == "127.0.0.1" || host == "::1" { return nil }` and then `return nil` for all hosts, and `NewWebhookNotifier` (`webhook.go:40-60`) uses a plain `net.Dialer` without IP range validation or DNS-rebinding protection.
  - **Why it matters**: Any authenticated user can register a `WEBHOOK` alert channel targeting cloud instance metadata (`http://169.254.169.254/latest/meta-data/`), internal Docker/VPC services (`http://rabbitmq:15672`, `http://mailpit:8025/api/v1/messages`), or loopback services, trigger an incident on a monitor they own, and force `pulsewatch-notification-service` to issue arbitrary `POST` requests inside the private network.
  - **Suggested solution**: Extract `pulsewatch-probe-worker/internal/ssrf` into a shared workspace package (also hardening IPv6 NAT64 `64:ff9b::/96`, 6to4 `2002::/16`, and IPv4-compatible `::/96` ranges), enforce `SafeDialContext()` and `SafeCheckRedirect` on `WebhookNotifier`'s `http.Transport`, and validate webhook URLs at API creation time in `CreateAlertChannelRequest.Validate()`.
  - **Relevant file / package**: `pulsewatch-notification-service/internal/notifier/webhook.go`, `pulsewatch-probe-worker/internal/ssrf/ssrf.go`, `pulsewatch-api/internal/handler/monitor_dto.go`

- [ ] **[P0] [Verified Security Vulnerability] Cross-tenant IDOR when binding alert channels to a monitor**
  - **Specific problem**: `MonitorHandler.CreateMonitor` (`monitor_handler.go:68`) passes `req.AlertChannelIDs` directly to `MonitorRepository.Create` (`monitor_repository.go:85-94`), which inserts `(monitor_id, alert_channel_id)` into `monitor_alert_channels` without verifying that each `alert_channel_id` belongs to `m.UserID`.
  - **Why it matters**: An authenticated user who obtains or guesses another tenant's `alert_channel_id` can bind that tenant's email or webhook channel to their own monitors (spamming another tenant's paging/webhook endpoints or probing channel existence via 500 FK errors vs 201 Created). Passing a non-existent UUID also triggers an unhandled foreign-key violation (`500 Internal Server Error`).
  - **Suggested solution**: Insert via `INSERT INTO monitor_alert_channels (monitor_id, alert_channel_id) SELECT $1, id FROM alert_channels WHERE user_id = $2 AND id = ANY($3)` and return `400`/`404` if the number of bound rows does not match the deduplicated `len(channelIDs)`.
  - **Relevant file / package**: `pulsewatch-api/internal/repository/monitor_repository.go`, `pulsewatch-api/internal/handler/monitor_handler.go`

- [ ] **[P0] [Verified Bug] Deleting a monitor with an in-flight probe check causes a PostgreSQL FK error and infinite RabbitMQ requeue storm**
  - **Specific problem**: `ResultProcessor.processResultTx` (`processor.go:196-248`) executes `INSERT INTO heartbeats (monitor_id, ...)` *before* querying `SELECT ... FROM monitors WHERE id = $1 FOR UPDATE`. Because `heartbeats.monitor_id` has `REFERENCES monitors(id) ON DELETE CASCADE` (`003_create_heartbeats_table.up.sql:13`), a check result arriving after its monitor was deleted immediately fails `INSERT INTO heartbeats` with PostgreSQL FK violation `23503`. The `if err == pgx.ErrNoRows { return tx.Commit(ctx) }` guard on line 244 is unreachable dead code, and `processResultDelivery` (`processor.go:166`) calls `d.Nack(false, true)`, infinitely requeuing the unprocessable message at line speed.
  - **Why it matters**: Routine monitor deletion while a check is queued or executing creates a permanent poison message in `monitor.results` that saturates PostgreSQL and CPU with failing transactions indefinitely.
  - **Suggested solution**: Lock and fetch the monitor row (`SELECT ... FROM monitors WHERE id = $1 FOR UPDATE`) *first*; if `errors.Is(err, pgx.ErrNoRows)`, discard/ack the result immediately without inserting into `heartbeats`.
  - **Relevant file / package**: `pulsewatch-api/internal/processor/processor.go`

- [ ] **[P0] [Verified Bug] Probe worker shutdown aborts in-flight checks as false `"DOWN"` and closes AMQP channels before workers finish**
  - **Specific problem**: On `SIGINT`/`SIGTERM`, `pulsewatch-probe-worker/cmd/worker/main.go:61` cancels the root `ctx` passed to `pool.Start(ctx)`. Inside `worker.go:137-141`, a goroutine waiting on `<-ctx.Done()` immediately closes both the consumer channel `ch` and publisher channel `pubCh` *before* `pool.Stop()` (`wp.wg.Wait()`) returns. Simultaneously, every in-flight `wp.prober.Execute(ctx, job)` fails immediately with `context canceled` -> `result.Status = "DOWN"`, and then fails to publish on the closed `pubCh` / canceled `ctx` or ack on the closed `ch`.
  - **Why it matters**: Rolling deployments or pod scale-in events corrupt monitoring telemetry with false downtime results or lose publisher confirmations during worker drain.
  - **Suggested solution**: Separate consumer cancellation from probe execution context: on shutdown, call `ch.Cancel("pulsewatch-probe-worker", false)` to stop new deliveries and close `msgs`, allow active probes to finish within the 10s drain deadline using an active drain context, await `wp.wg.Wait()`, and close `pubCh` and `ch` only after all workers exit.
  - **Relevant file / package**: `pulsewatch-probe-worker/internal/worker/worker.go`, `pulsewatch-probe-worker/cmd/worker/main.go`

- [ ] **[P0] [Verified Bug] Disabling and re-enabling a `DOWN` monitor leaves open incidents permanently unresolved and breaks future alerting**
  - **Specific problem**: `MonitorRepository.SetEnabled` (`monitor_repository.go:316-325`) resets `monitors.status = 'PENDING'` when `enabled = false` without resolving active `OPEN`/`ACKNOWLEDGED` incidents or resetting consecutive counters. When the monitor is re-enabled and checks succeed, `ResultProcessor.processResultTx` (`processor.go:309`) only resolves incidents when `m.Status == "DOWN"`; instead, it hits `else if m.ConsecutiveSuccesses > 0 && m.Status == "PENDING"` (`processor.go:346`) and sets `monitors.status = 'UP'`, leaving the old `incidents` row permanently `'OPEN'`. On any subsequent outage, `processor.go:276-282` finds that stale `'OPEN'` incident (`err != pgx.ErrNoRows`), so it never opens a new incident, never transitions `monitors.status` back to `'DOWN'`, and never sends alerts again.
  - **Why it matters**: Any user who pauses a failing monitor during maintenance permanently wedges incident tracking and alerting for that monitor.
  - **Suggested solution**: Either resolve active incidents (with an explicit `"Monitor paused by user"` `incident_updates` entry) and reset `consecutive_failures`/`consecutive_successes` inside a transaction when disabling a monitor, or check for active `OPEN`/`ACKNOWLEDGED` incidents directly during recovery regardless of whether `m.Status` is `PENDING`, `DEGRADED`, or `DOWN`.
  - **Relevant file / package**: `pulsewatch-api/internal/repository/monitor_repository.go`, `pulsewatch-api/internal/processor/processor.go`

- [ ] **[P1] [Verified Security Vulnerability] SMTP header injection and stored HTML injection in outgoing emails**
  - **Specific problem**: `EmailSender.SendWithID` (`email.go:51-53`) concatenates `s.from`, `to`, and `subject` (which embeds user-controlled `monitorName`) directly into raw RFC 5322 headers (`fmt.Sprintf("Subject: %s\r\n", subject)`) without stripping `\r` / `\n`. Additionally, user-supplied `Name`, `MonitorName`, `MonitorURL`, and `Cause` are interpolated directly into HTML email templates via `fmt.Sprintf("%s")` without `html.EscapeString` (`pulsewatch-notification-service/main.go:251-295`, `email.go:133-177`).
  - **Why it matters**: CRLF sequences in monitor names or email addresses enable arbitrary SMTP header injection (`Bcc:`, MIME boundary spoofing), while unescaped HTML in monitor names or user names enables phishing/HTML injection from the trusted sender address.
  - **Suggested solution**: Strip/reject `\r` and `\n` in all header values, format addresses via `net/mail.Address`, and render HTML email templates using Go's `html/template` package for contextual auto-escaping.
  - **Relevant file / package**: `pulsewatch-notification-service/internal/notifier/email.go`, `pulsewatch-notification-service/main.go`

- [ ] **[P1] [Verified Security Vulnerability] Unbounded HTTP request bodies across all JSON endpoints**
  - **Specific problem**: Every handler in `AuthHandler` and `MonitorHandler` runs `json.NewDecoder(r.Body).Decode(&req)` directly on an unbounded `r.Body` without `http.MaxBytesReader` (violating the security checklist in `AGENTS.md` §5).
  - **Why it matters**: An unauthenticated or authenticated client can stream multi-gigabyte JSON payloads to `/api/v1/auth/login` or `/api/v1/monitors` and trigger Out-Of-Memory (OOM) termination of `pulsewatch-api`.
  - **Suggested solution**: Add an HTTP body-limit middleware (`r.Body = http.MaxBytesReader(w, r.Body, 1<<20)` or 64 KB for auth endpoints), handle `*http.MaxBytesError` with `413 Payload Too Large`, and call `dec.DisallowUnknownFields()` where appropriate.
  - **Relevant file / package**: `pulsewatch-api/internal/handler/auth_handler.go`, `pulsewatch-api/internal/handler/monitor_handler.go`, `pulsewatch-api/cmd/api/main.go`

- [ ] **[P1] [Verified Security Vulnerability] Plaintext webhook signing secrets exposed in API responses and unvalidated alert-channel configs**
  - **Specific problem**:
    1. `GET /api/v1/alert-channels` and `POST /api/v1/alert-channels` (`monitor_handler.go:431,466`) return `models.AlertChannel.Config` verbatim, exposing HMAC webhook `secret` values in plaintext to any session reading channels.
    2. `CreateAlertChannelRequest.Validate()` (`monitor_dto.go:175-191`) only checks `len(r.Config) == 0 || string(r.Config) == "{}"` without validating typed `EMAIL` (`{"email": ...}`) or `WEBHOOK` (`{"url": ..., "secret": ...}`) schemas.
  - **Why it matters**: Signing secrets should be write-only (or masked on read) so a leaked read token or XSS cannot steal webhook HMAC keys; invalid `config` JSON currently succeeds with `201 Created` and silently drops alerts at incident time (`processor.go:421,432`).
  - **Suggested solution**: Unmarshal and strictly validate `Config` per `Type` in `CreateAlertChannelRequest.Validate()`, redact/mask `"secret"` in `AlertChannel` read DTOs, and consider encrypting webhook secrets at rest rather than duplicating raw secrets into `auth_outbox_events.payload`.
  - **Relevant file / package**: `pulsewatch-api/internal/handler/monitor_handler.go`, `pulsewatch-api/internal/handler/monitor_dto.go`, `pulsewatch-api/internal/processor/processor.go`

- [ ] **[P1] [Verified Security Vulnerability] Hardcoded fallback credentials and JWT secret in Go configuration loaders**
  - **Specific problem**: `pulsewatch-api/internal/config/config.go:43,51-60`, `pulsewatch-scheduler/internal/config/config.go:25-35`, `pulsewatch-probe-worker/internal/config/config.go:33`, `pulsewatch-notification-service/main.go:118,126`, and `pulse-watch-db/main.go:22-29` contain hardcoded fallback passwords (`pulsewatch_secret`) and a fallback JWT signing key (`super_secret_jwt_key_change_in_production`).
  - **Why it matters**: Directly violates `AGENTS.md` §3.1.1. If `JWT_SECRET` is accidentally omitted in a production deployment, `pulsewatch-api` boots without error using a publicly known signing secret, allowing trivial forgery of arbitrary `ADMIN` JWTs.
  - **Suggested solution**: Fail fast at startup (`config.Load()`) when `JWT_SECRET` (minimum 32 bytes), `DATABASE_URL`, or `RABBITMQ_URL` are unset outside explicit local test harnesses.
  - **Relevant file / package**: `pulsewatch-api/internal/config/config.go`, `pulsewatch-scheduler/internal/config/config.go`, `pulsewatch-probe-worker/internal/config/config.go`, `pulsewatch-notification-service/main.go`, `pulse-watch-db/main.go`

---

## 2. Architecture and Design Improvements

- [ ] **[P1] [Potential Risk] Zero RabbitMQ connection/channel recovery leaves zombie processes on broker restart**
  - **Specific problem**: All four RabbitMQ-connected services (`pulsewatch-api`, `pulsewatch-scheduler`, `pulsewatch-probe-worker`, `pulsewatch-notification-service`) dial `amqp.Dial` once at startup and never listen to `conn.NotifyClose` / `ch.NotifyClose` or recreate channels. When RabbitMQ restarts or drops a channel, consumer delivery channels close (`ok == false`), background consumer goroutines exit silently, and `main()` stays alive waiting on OS signals—while `pulsewatch-scheduler` continues advancing `next_check_at` in PostgreSQL and failing `publishJob` on the dead channel.
  - **Why it matters**: Any transient broker restart permanently halts monitoring and alerting while container health appears `Up`, preventing orchestrators from restarting affected services.
  - **Suggested solution**: Implement a resilient AMQP connection/session manager with exponential-backoff reconnection and topology re-declaration, or propagate unexpected consumer/channel closures to exit non-zero so the container supervisor restarts cleanly (and check broker health before claiming monitors in `pulsewatch-scheduler`).
  - **Relevant file / package**: `pulsewatch-api/internal/rabbitmq/client.go`, `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-scheduler/internal/scheduler/scheduler.go`, `pulsewatch-probe-worker/internal/worker/worker.go`, `pulsewatch-notification-service/main.go`

- [ ] **[P1] [Potential Risk] Dead-letter queues unconfigured and transient failures cause tight infinite requeue loops**
  - **Specific problem**:
    1. `pulsewatch-scheduler/internal/scheduler/scheduler.go:49-76` declares `pulsewatch.dlx` and `monitor.checks.dlq`, but declares `monitor.checks` with `args = nil` (missing `x-dead-letter-exchange: pulsewatch.dlx`), as does `worker.go:67`. Consequently, `d.Nack(false, false)` silently drops messages instead of dead-lettering them.
    2. `pulsewatch-notification-service/receipts.go:56`, `pulsewatch-api/internal/processor/processor.go:145,166`, and `pulsewatch-probe-worker/internal/worker/worker.go:200,210` all execute immediate `d.Nack(false, true)` on errors with no backoff, retry counter, or DLQ.
  - **Why it matters**: A single unsendable email (e.g., SMTP 550 or down SMTP relay) or malformed DB state triggers thousands of immediate redeliveries per second at the head of the queue.
  - **Suggested solution**: Configure consistent `x-dead-letter-exchange` arguments across all queue declarations (centralized in one shared topology package to avoid AMQP `PRECONDITION_FAILED` mismatches) and use bounded retry queues (TTL + DLX) or quorum queue delivery limits (`x-delivery-limit`) before dead-lettering.
  - **Relevant file / package**: `pulsewatch-scheduler/internal/scheduler/scheduler.go`, `pulsewatch-probe-worker/internal/worker/worker.go`, `pulsewatch-api/internal/rabbitmq/client.go`, `pulsewatch-notification-service/main.go`, `pulsewatch-notification-service/receipts.go`

- [ ] **[P1] [Potential Risk] Open PostgreSQL transactions held across external SMTP, HTTP webhook, and RabbitMQ network I/O**
  - **Specific problem**:
    1. `withReceipt` (`pulsewatch-notification-service/receipts.go:25-45`) opens a DB transaction (`db.BeginTx`), inserts into `notification_receipts`, and holds the transaction open across external `EmailSender.SendWithID` (which has **no dial/socket timeout** in `email.go:88,123`) or `WebhookNotifier.Deliver` (up to 3 HTTP attempts x 10s timeout + 1.5s backoff = 31.5s).
    2. `OutboxRepository.DispatchOne` (`outbox_repository.go:47-69`) holds an open DB transaction across synchronous `PublishConfirm` broker network round-trips (up to 5s).
  - **Why it matters**: Slow or unresponsive external webhook receivers / SMTP servers quickly exhaust PostgreSQL connections, hold row locks, and trigger `idle_in_transaction_session_timeout` failures.
  - **Suggested solution**: Use a two-phase claim/lease pattern (short transaction to claim row with `status = 'SENDING'` and `locked_until`, commit, perform external I/O with strict context deadlines, then short transaction to record `DELIVERED` or schedule backoff retry), and add explicit dial/command timeouts to `EmailSender`.
  - **Relevant file / package**: `pulsewatch-notification-service/receipts.go`, `pulsewatch-notification-service/internal/notifier/email.go`, `pulsewatch-api/internal/repository/outbox_repository.go`

- [ ] **[P2] [Engineering Recommendation] Duplicated message contracts across modules in the Go workspace**
  - **Specific problem**: Despite using `go.work` at the root, `CheckJob`, `CheckResult`, `BaseEvent`, all notification payloads, queue names, and routing keys are duplicated across `pulsewatch-scheduler`, `pulsewatch-probe-worker`, `pulsewatch-api`, and `pulsewatch-notification-service`. Furthermore, auth events use `BaseEvent` envelopes while incident alerts in `processor.go:456` publish raw unwrapped payloads.
  - **Why it matters**: Schema drift across services is caught only at runtime (for example, `MonitorURL` was omitted in `processor.go:429`), and consumers require fragile dual-format JSON fallback parsing (`pulsewatch-notification-service/main.go:221-227`).
  - **Suggested solution**: Introduce a small shared `pkg/contracts` (or `internal/contracts` module in `go.work`) owning AMQP topology constants, `BaseEvent` envelope constructors, `CheckJob`, `CheckResult`, notification payloads, and `ssrf` utilities, and standardize all outbox events on `BaseEvent`.
  - **Relevant file / package**: `go.work`, `pulsewatch-api/internal/rabbitmq/events.go`, `pulsewatch-notification-service/main.go`, `pulsewatch-scheduler/internal/models/job.go`, `pulsewatch-probe-worker/internal/probe/prober.go`

- [ ] **[P2] [Engineering Recommendation] Decouple background RabbitMQ consumers and outbox dispatcher lifecycle from HTTP server in `pulsewatch-api`**
  - **Specific problem**: `pulsewatch-api/cmd/api/main.go:84-96,190-200` runs the HTTP API, `outbox.Dispatcher`, and `processor.ResultProcessor` in the same process and shared `pgxpool`, and on shutdown cancels `outboxCtx` without awaiting `dispatcher` or `resultProcessor` completion before `defer db.Close()` and `defer rmqClient.Close()` execute.
  - **Why it matters**: In-flight result transactions and outbox updates race against `db.Close()` during shutdown, and horizontal scaling of stateless HTTP pods implicitly multiplies stateful consumers and pollers.
  - **Suggested solution**: At minimum, track `dispatcher` and `resultProcessor` with a `sync.WaitGroup` and gracefully cancel AMQP consumers before closing `rmqClient` and `db`; as workload grows, allow running the API, result processor, and outbox dispatcher as selectable subcommands/modes from the same binary.
  - **Relevant file / package**: `pulsewatch-api/cmd/api/main.go`, `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-api/internal/outbox/dispatcher.go`

---

## 3. Code Quality and Maintainability

- [ ] **[P2] [Verified Bug] `LOG_LEVEL` configuration is loaded and completely ignored in every service**
  - **Specific problem**: `pulsewatch-api/cmd/api/main.go:29`, `pulsewatch-scheduler/cmd/scheduler/main.go:19`, `pulsewatch-probe-worker/cmd/worker/main.go:19`, and `pulsewatch-notification-service/main.go:111` all initialize `slog` hardcoded to `slog.LevelDebug` *before* reading `LOG_LEVEL` from configuration.
  - **Why it matters**: Production deployments configured with `LOG_LEVEL=info` or `warn` still emit verbose debug logs for every single probe and tick.
  - **Suggested solution**: Parse `LOG_LEVEL` (`debug`, `info`, `warn`, `error`) via a `slog.LevelVar` and update it immediately after `config.Load()`.
  - **Relevant file / package**: `pulsewatch-api/cmd/api/main.go`, `pulsewatch-scheduler/cmd/scheduler/main.go`, `pulsewatch-probe-worker/cmd/worker/main.go`, `pulsewatch-notification-service/main.go`

- [ ] **[P2] [Verified Bug] HTTP 500 internal errors are never logged in `AuthHandler` or `MonitorHandler`**
  - **Specific problem**: Neither `AuthHandler` nor `MonitorHandler` holds a `*slog.Logger`. Whenever repository or service calls fail unexpectedly, handlers return generic `500 Internal Server Error` JSON responses and discard `err` completely.
  - **Why it matters**: Operators cannot diagnose database, serialization, or constraint failures in production because the underlying `err` never appears in logs.
  - **Suggested solution**: Inject `*slog.Logger` into `AuthHandler` and `MonitorHandler` (or attach request-scoped logger with `request_id` in `RequestLogger` middleware) and log every 5xx failure with structured context (`request_id`, `user_id`, `error`).
  - **Relevant file / package**: `pulsewatch-api/internal/handler/auth_handler.go`, `pulsewatch-api/internal/handler/monitor_handler.go`, `pulsewatch-api/internal/middleware/logging.go`

- [ ] **[P2] [Verified Bug] Silent error discarding and misleading error mapping in repositories and consumers**
  - **Specific problem**:
    1. `MonitorRepository.GetResults` (`monitor_repository.go:350`) and `GetIncidents` (`monitor_repository.go:419`) check `if err != nil || !exists { return nil, 0, ErrMonitorNotFound }`, turning database timeouts/outages into false `404 Not Found` responses.
    2. `MonitorRepository.GetDashboardSummary` (`monitor_repository.go:514`) discards the `ActiveIncidents` query error (`_ = ...`), silently returning `0` active incidents on failure, and `ListAlertChannels` (`monitor_repository.go:535`) silently skips rows that fail `rows.Scan`.
    3. `pulsewatch-notification-service/main.go:173-187,359-363` discards all `ExchangeDeclare`, `QueueDeclare`, `QueueBind`, and `Qos` errors with `_`, and lines 319-337 mark unknown routing keys on `notifications.email` as successfully `delivered`.
  - **Why it matters**: Masks real infrastructure failures with corrupted/empty API responses and violates `AGENTS.md` §3.3.4.
  - **Suggested solution**: Propagate and wrap all database and AMQP setup errors (`fmt.Errorf("...: %w", err)`), return `discard` for unknown routing keys, and distinguish `err != nil` (500) from `!exists` (404).
  - **Relevant file / package**: `pulsewatch-api/internal/repository/monitor_repository.go`, `pulsewatch-notification-service/main.go`

- [ ] **[P2] [Verified Bug] DTO validation mismatches with PostgreSQL column constraints cause HTTP 500 errors**
  - **Specific problem**:
    1. `CreateMonitorRequest.Validate()` and `UpdateMonitorRequest.Validate()` (`monitor_dto.go:32,117`) allow `name` up to 255 characters, whereas `monitors.name` is `VARCHAR(150)` (`002_create_monitors_table.up.sql:17`).
    2. `CreateAlertChannelRequest.Name` (`VARCHAR(100)`), `SignupRequest.FirstName` (`VARCHAR(100)`), `SignupRequest.LastName` (`VARCHAR(100)`), and `SignupRequest.Email` (`VARCHAR(255)`) lack max-length checks.
    3. `SignupRequest.Validate()` uses `mail.ParseAddress(r.Email)` (`dto.go:27`), which accepts RFC 5322 display names (`"Alice <alice@example.com>"`) rather than bare email addresses (`parsed.Address == r.Email`).
    4. `GET /api/v1/monitors?status=INVALID` (`monitor_handler.go:91`, `monitor_repository.go:114`) passes unvalidated strings into `$2::monitor_status`, triggering a PostgreSQL enum cast error (`500 Internal Server Error`).
    5. `AuthMiddleware` (`auth_middleware.go:27,33,39`) writes JSON strings via `http.Error`, setting `Content-Type: text/plain; charset=utf-8` instead of `application/json`.
  - **Why it matters**: Invalid client input must deterministically return `400`/`422` JSON responses rather than leaking through to PostgreSQL errors and `500` alerts.
  - **Suggested solution**: Align DTO rune/byte length bounds with SQL `VARCHAR` definitions, require `parsed.Address == r.Email`, validate `status` query filters against `PENDING|UP|DOWN|DEGRADED`, and use `handler.JSONError` (or explicit `Content-Type: application/json`) in `AuthMiddleware`.
  - **Relevant file / package**: `pulsewatch-api/internal/handler/monitor_dto.go`, `pulsewatch-api/internal/handler/dto.go`, `pulsewatch-api/internal/handler/monitor_handler.go`, `pulsewatch-api/internal/middleware/auth_middleware.go`

- [ ] **[P2] [Engineering Recommendation] Refactor monolithic `pulsewatch-notification-service` and standardize on `pgx/v5` + proper graceful shutdown**
  - **Specific problem**:
    1. `pulsewatch-notification-service/main.go` puts 480+ lines of config, `database/sql` (`github.com/lib/pq` without `SetMaxOpenConns`/`SetMaxIdleConns`/`SetConnMaxLifetime` or startup `PingContext`), AMQP consumers, HTML templates, and outcome publishing into `package main`, and shuts down via hardcoded `time.Sleep(2 * time.Second)` (`main.go:160`).
    2. `pulsewatch-scheduler/cmd/scheduler/main.go:92-95` unconditionally blocks 5 full seconds on `<-shutdownCtx.Done()` instead of awaiting a completion signal from `sched.Start`.
    3. `pulsewatch-probe-worker/internal/config/config.go:16,38` loads `AllowInternalProbes`, never injects it into `ssrf`, while `ssrf.go:77` reads `os.Getenv("ALLOW_INTERNAL_PROBES")` directly.
    4. Directory `pulse-watch-db` uses inconsistent hyphenation relative to `pulsewatch-*` and declares `module pulsewatch-db`.
  - **Why it matters**: Inconsistent database drivers, unpooled SQL connections, sleep-based shutdowns, and global `os.Getenv` reads inside library functions hurt testability and operational reliability.
  - **Suggested solution**: Split `pulsewatch-notification-service` into `cmd/notifier` and `internal/{config,consumer,receipt,templates}`, migrate from `lib/pq` to `pgx/v5` (matching `api` and `scheduler`), replace `time.Sleep` shutdowns with `sync.WaitGroup` + `select` timeouts, and pass `AllowInternalProbes` explicitly into `NewProber` / `SafeDialContext`.
  - **Relevant file / package**: `pulsewatch-notification-service/main.go`, `pulsewatch-scheduler/cmd/scheduler/main.go`, `pulsewatch-probe-worker/internal/config/config.go`, `pulsewatch-probe-worker/internal/ssrf/ssrf.go`

---

## 4. Missing Features and Incomplete Implementations

- [ ] **[P1] [Verified Bug] `MonitorURL` omitted from incident-resolved email payload (`Target:` renders blank)**
  - **Specific problem**: `queueIncidentAlerts` (`processor.go:429`) constructs `rabbitmq.IncidentResolvedEmailPayload{MonitorID: m.ID, MonitorName: m.Name, Email: cfg.Email, DurationSeconds: duration, ResolvedAt: checkedAt}`, omitting `MonitorURL: m.URL` (which *is* populated on line 426 for `IncidentOpenedEmailPayload`).
  - **Why it matters**: Every recovery email sent by `EmailSender.SendIncidentResolved` renders an empty `Target:` / `Target URL:` field.
  - **Suggested solution**: Set `MonitorURL: m.URL` on `IncidentResolvedEmailPayload` in `processor.go:429` and add an assertion in `processor_test.go`.
  - **Relevant file / package**: `pulsewatch-api/internal/processor/processor.go`

- [ ] **[P1] [Verified Bug] `uptime_24h`, `uptime_7d`, and `uptime_30d` are never calculated (always report `100.00%`)**
  - **Specific problem**: `monitors` defines `uptime_24h`, `uptime_7d`, and `uptime_30d` (`DEFAULT 100.00` in `002_create_monitors_table.up.sql:30-32`), and both `Monitor` endpoints and `GetDashboardSummary` (`monitor_repository.go:487`) return them, yet no code in `ResultProcessor`, `MonitorRepository`, or any background worker ever updates or computes them.
  - **Why it matters**: Core product telemetry for an uptime monitoring platform is permanently hardcoded to `100.00%` even when an endpoint has been down for days.
  - **Suggested solution**: Compute rolling 24h/7d/30d uptime percentages from `heartbeats` (`COUNT(*) FILTER (WHERE status = 'UP') * 100.0 / NULLIF(COUNT(*), 0)`) either during result processing / periodic aggregation into `monitors` or via indexed time-window queries.
  - **Relevant file / package**: `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-api/internal/repository/monitor_repository.go`

- [ ] **[P1] [Verified Bug] `DEGRADED` probe results never set monitor status to `DEGRADED` and trigger false `DOWN` outage incidents**
  - **Specific problem**: `Prober.Execute` (`prober.go:182-185`) sets `result.Status = "DEGRADED"` when HTTP status matches expectations but latency exceeds hardcoded `2500ms`. However, `ResultProcessor.processResultTx` (`processor.go:251-308`) treats every non-`"UP"` status identically (`m.ConsecutiveFailures++`), never assigns `newStatus = "DEGRADED"`, and opens a `"DOWN"` outage incident after `FailureThreshold` slow responses. Consequently, `monitors.status = 'DEGRADED'` and `DashboardSummary.DegradedMonitors` are unreachable (`0` forever).
  - **Why it matters**: Slow-but-healthy endpoints falsely page operators as complete `"DOWN"` outages while the `DEGRADED` status shown on the dashboard never functions.
  - **Suggested solution**: Handle `DEGRADED` explicitly in the state machine (transitioning `monitors.status` to `DEGRADED` after threshold without falsely claiming full `DOWN`, and allowing `DEGRADED -> UP` recovery when `ConsecutiveSuccesses >= RecoveryThreshold`), and make the degraded latency threshold configurable per monitor rather than hardcoded at `2500ms`.
  - **Relevant file / package**: `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-probe-worker/internal/probe/prober.go`

- [ ] **[P1] [Verified Bug] `SSLCheckEnabled` flag is persisted and scheduled but completely ignored by the prober**
  - **Specific problem**: `ssl_check_enabled` is stored on `monitors`, editable via `POST`/`PATCH /api/v1/monitors`, claimed by `pulsewatch-scheduler`, and serialized in `CheckJob.SSLCheckEnabled` (`prober.go:30`), but `Prober.Execute` never reads `job.SSLCheckEnabled` and uses a single static `http.Client` (`MinVersion: tls.VersionTLS12`).
  - **Why it matters**: Users who disable SSL verification (`ssl_check_enabled: false`) for self-signed staging endpoints still fail TLS verification, while users expecting SSL expiry checks receive none.
  - **Suggested solution**: Maintain two `http.Client` instances on `Prober` (strict TLS verification for `SSLCheckEnabled == true`, `InsecureSkipVerify: true` for `SSLCheckEnabled == false`) and optionally inspect `resp.TLS.PeerCertificates[0].NotAfter` to flag expiring certificates.
  - **Relevant file / package**: `pulsewatch-probe-worker/internal/probe/prober.go`

- [ ] **[P2] [Engineering Recommendation] Complete missing monitor-channel association, email delivery tracking, outbox dead-letter state, and incident acknowledgement APIs**
  - **Specific problem**:
    1. Alert channels can only be attached during `POST /api/v1/monitors`; `GET /api/v1/monitors/{id}` does not return attached `alert_channel_ids`, `PATCH /api/v1/monitors/{id}` cannot update them, and there is no `PATCH /api/v1/alert-channels/{id}` endpoint.
    2. `alert_deliveries` rows and `DeliveryOutcomePayload` events are recorded only for `WEBHOOK` alerts (`processor.go:431-449`), leaving `EMAIL` alert deliveries completely untracked in `alert_deliveries`.
    3. `auth_outbox_events` defines `status = 'FAILED'` (`OutboxStatusFailed`), yet `OutboxRepository.DispatchOne` (`outbox_repository.go:61`) increments `retry_count` indefinitely without ever transitioning permanently failing events to `'FAILED'`.
    4. `incidents` (`ACKNOWLEDGED`) and `incident_updates` (`INVESTIGATING`, `IDENTIFIED`, `MONITORING`) exist in schema `004` and `models.Incident.Updates`, but no API endpoints read or mutate them.
  - **Why it matters**: Exposes half-wired database features to the frontend and allows broken outbox events to retry forever.
  - **Suggested solution**: Expose `alert_channel_ids` on monitor read/update DTOs, record `alert_deliveries` outcomes for email notifications, transition outbox events to `'FAILED'` after a configurable max retry count (e.g., 15 attempts), and implement incident detail/acknowledge endpoints (or trim unused enum states until implemented).
  - **Relevant file / package**: `pulsewatch-api/internal/handler/monitor_handler.go`, `pulsewatch-api/internal/repository/monitor_repository.go`, `pulsewatch-api/internal/repository/outbox_repository.go`, `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-notification-service/main.go`

---

## 5. Database and Performance Improvements

- [ ] **[P1] [Verified Bug] Race conditions in check-result deduplication, out-of-order results, and refresh-token rotation**
  - **Specific problem**:
    1. `ResultProcessor.ProcessResult` (`processor.go:176-185`) checks `SELECT EXISTS(SELECT 1 FROM heartbeats WHERE job_id = $1)` *outside* the transaction, and `idx_heartbeats_job_id` (`008_enhance_monitors_and_alerts.up.sql:15`) is a non-unique index. Concurrent duplicate deliveries across replicas can both pass `EXISTS` and double-increment `consecutive_failures` or open duplicate active incidents (since `idx_incidents_active` in `004_create_incidents_table.up.sql:26` is also non-unique).
    2. `processResultTx` (`processor.go:318,354`) does not check `m.LastCheckedAt`, so delayed out-of-order probe results overwrite newer monitor state and can produce negative `incidents.duration_seconds`.
    3. `AuthService.RefreshToken` (`auth_service.go:236-288`) reads `refresh_tokens` outside the rotation transaction and `RevokeRefreshToken` (`token_repository.go:88-92`) lacks `AND is_revoked = FALSE`, causing concurrent tab refreshes either to issue duplicate active tokens or trigger false-positive family revocation.
  - **Why it matters**: Causes corrupted state transitions, duplicate incident alerts, negative outage durations, and spurious user session logouts under normal concurrency.
  - **Suggested solution**: Add a new migration creating `UNIQUE` partial indexes on `heartbeats(job_id) WHERE job_id IS NOT NULL` and `incidents(monitor_id) WHERE status IN ('OPEN', 'ACKNOWLEDGED')`; perform `INSERT INTO heartbeats ... ON CONFLICT (job_id) WHERE job_id IS NOT NULL DO NOTHING` inside `processResultTx` after locking `monitors FOR UPDATE`; skip state transitions (and clamp duration >= 0) when `m.LastCheckedAt != nil && result.CheckedAt.Before(*m.LastCheckedAt)`; and lock/revoke refresh tokens atomically with `UPDATE refresh_tokens SET is_revoked = TRUE ... WHERE token_hash = $2 AND is_revoked = FALSE`.
  - **Relevant file / package**: `pulsewatch-api/internal/processor/processor.go`, `pulsewatch-api/internal/service/auth_service.go`, `pulsewatch-api/internal/repository/token_repository.go`, `pulse-watch-db/migrations/`

- [ ] **[P1] [Potential Risk] Scheduler throughput is capped at `BatchSize / PollInterval` (10 checks/sec default)**
  - **Specific problem**: `Scheduler.sweepAndDispatch` (`scheduler.go:122-156`) claims only a single batch (`BatchSize = 50`) per `PollInterval` (`5s`) and returns to wait for the next tick, even when hundreds more monitors are already overdue (`next_check_at <= NOW()`). Additionally, all `publishJob` calls execute sequentially one-by-one waiting for synchronous broker confirms.
  - **Why it matters**: With just 600 active monitors at a 60s interval (or 100 monitors at a 10s interval), the scheduler falls permanently behind schedule despite idle DB and worker capacity.
  - **Suggested solution**: Loop `ClaimDueMonitors` within `sweepAndDispatch` until `len(jobs) < s.batchSize` (or `ctx.Err() != nil`), and pipeline AMQP `PublishWithDeferredConfirmWithContext` calls across the batch before awaiting all confirmations together.
  - **Relevant file / package**: `pulsewatch-scheduler/internal/scheduler/scheduler.go`

- [ ] **[P2] [Verified Bug] Missing functional/partial indexes, redundant duplicate unique indexes, and unused database objects**
  - **Specific problem**:
    1. `UserRepository.GetByEmail` (`user_repository.go:106`) queries `WHERE LOWER(email) = LOWER($1)`, which cannot use `users_email_key` or `idx_users_email` on `users(email)` (`001_create_users_table.up.sql:17,25`), forcing a sequential scan on every login/password-reset lookup.
    2. `OutboxRepository.DispatchOne` (`outbox_repository.go:50`) filters `WHERE status='PENDING' AND ready_at<=now() ORDER BY created_at,id`, while `idx_auth_outbox_pending` (`007_create_auth_tables.up.sql:66`) is on `(status, created_at ASC) WHERE status = 'PENDING'` (redundant leading `status` column and unindexed `ready_at`).
    3. `idx_users_email`, `idx_refresh_tokens_hash`, `idx_email_verification_tokens_hash`, and `idx_password_reset_tokens_hash` duplicate the implicit B-tree indexes already created by PostgreSQL `UNIQUE` constraints on those exact columns.
    4. View `v_monitor_dashboard_summary` (`006`, `008`) is never referenced anywhere, and migration `009` omits `IF NOT EXISTS` / `IF EXISTS` guards (`AGENTS.md` §3.2.5).
  - **Why it matters**: Wastes write IOPS and RAM on 4 duplicate indexes while leaving hot login and outbox-polling queries under-indexed.
  - **Suggested solution**: Add a new sequential migration (`010_...`, never editing `001`–`009` per `AGENTS.md` §3.2.4) that drops the 4 redundant duplicate indexes and unused view, adds a unique expression index `ON users (LOWER(email))`, and replaces `idx_auth_outbox_pending` with `ON auth_outbox_events (created_at, id) INCLUDE (ready_at) WHERE status = 'PENDING'` (or `(ready_at, created_at, id) WHERE status = 'PENDING'`).
  - **Relevant file / package**: `pulse-watch-db/migrations/`, `pulsewatch-api/internal/repository/user_repository.go`, `pulsewatch-api/internal/repository/outbox_repository.go`

- [ ] **[P2] [Potential Risk] Unbounded growth of `heartbeats`, `auth_outbox_events`, `notification_receipts`, and token tables**
  - **Specific problem**: No TTL pruning or partitioning exists for `heartbeats`, published `auth_outbox_events`, `notification_receipts`, or expired/revoked rows in `refresh_tokens`, `email_verification_tokens`, and `password_reset_tokens`. Moreover, `GetResults` (`monitor_repository.go:363`) executes `SELECT COUNT(*) FROM heartbeats WHERE monitor_id = $1` on every page load, and `RateLimiter` (`ratelimit.go:26`) holds an uncapped in-memory IP map per replica.
  - **Why it matters**: At 10s intervals, a single monitor generates 259,200 `heartbeats` rows/month; table bloat and exact `COUNT(*)` scans degrade pagination latency and exhaust disk space over time.
  - **Suggested solution**: Partition `heartbeats` by time range (e.g., weekly/monthly native PostgreSQL declarative partitioning) or run a scheduled retention cleanup job pruning `heartbeats` older than 30–90 days, published outbox/receipt rows older than 7 days, and expired auth tokens; cap `RateLimiter` map size (or back rate limiting with Redis if multi-replica).
  - **Relevant file / package**: `pulse-watch-db/migrations/`, `pulsewatch-api/internal/repository/monitor_repository.go`, `pulsewatch-api/internal/middleware/ratelimit.go`

- [ ] **[P2] [Verified Bug] Multi-hop redirect tracing can record negative `dns_lookup_ms`, `tcp_connect_ms`, or `tls_handshake_ms`**
  - **Specific problem**: `Prober.Execute` (`prober.go:113-158`) mutates single `dnsStart`/`dnsDone`, `connStart`/`connDone`, and `tlsStart`/`tlsDone` timestamps across HTTP redirect hops. If hop 1 completes TLS (`tlsDone = t1`) and hop 2 starts TLS (`tlsStart = t2 > t1`) and times out before `TLSHandshakeDone`, `!tlsStart.IsZero() && !tlsDone.IsZero()` evaluates true and computes `t1 - t2 < 0`.
  - **Why it matters**: Persists impossible negative latency breakdowns into `heartbeats`.
  - **Suggested solution**: Accumulate per-hop durations inside the `Done` callbacks (only when `err == nil` and `done.After(start)`) and reset `start` on each new hop, or guard `done.After(start)` before subtracting.
  - **Relevant file / package**: `pulsewatch-probe-worker/internal/probe/prober.go`

---

## 6. Testing Improvements

- [ ] **[P1] [Verified Bug] `go test ./...` fails out of the box when Mailpit is offline and integration tests use inconsistent env vars and leak DB rows**
  - **Specific problem**:
    1. `TestEmailSender_Mailpit` (`pulsewatch-notification-service/main_test.go:27-38`) unconditionally dials `localhost:1025` and calls `t.Fatalf` when Mailpit is not running, whereas PostgreSQL/RabbitMQ integration tests gracefully `t.Skipf`.
    2. `outbox_recovery_test.go:13` and `receipts_test.go:12` require `TEST_DATABASE_URL` (skipping silently even when `DATABASE_URL` and Postgres are running!), whereas `auth_integration_test.go`, `monitor_test.go`, `processor_test.go`, `live_e2e_test.go`, and `scheduler_test.go` read `DATABASE_URL` with hardcoded fallback credentials.
    3. `setupMonitorTestApp` (`pulsewatch-api/internal/handler/monitor_test.go:108-162`) inserts two `users` rows (`userA_ID`, `userB_ID`), creates monitors, and never deletes the test users or closes `db` on test completion.
    4. `TestLiveE2E_DistributedPipeline` (`live_e2e_test.go:84-126`) publishes to the shared `monitor.results` queue, racing with any running `pulsewatch-api` container consuming from the same local broker.
  - **Why it matters**: Developers running `go test ./...` locally get an immediate failure without Docker running, silently skip recovery tests in CI unless `TEST_DATABASE_URL` is also exported (notice the former `.github/workflows/ci.yml` only set `DATABASE_URL`, meaning `outbox_recovery_test.go` and `receipts_test.go` were **silently skipped in CI**!), and pollute local databases.
  - **Suggested solution**: Standardize integration test gating (e.g., `-short` skip or consistent `TEST_DATABASE_URL` / `DATABASE_URL` resolution across all modules, failing loudly in CI when `CI=true`), skip `TestEmailSender_Mailpit` cleanly when `-short` or Mailpit is unreachable locally while enforcing it in CI, add `t.Cleanup` to `setupMonitorTestApp` to delete test rows and `db.Close()`, and isolate RabbitMQ E2E queues/vhosts per test run.
  - **Relevant file / package**: `pulsewatch-notification-service/main_test.go`, `pulsewatch-notification-service/receipts_test.go`, `pulsewatch-api/internal/repository/outbox_recovery_test.go`, `pulsewatch-api/internal/handler/monitor_test.go`, `pulsewatch-api/internal/processor/live_e2e_test.go`

- [ ] **[P1] [Engineering Recommendation] Close major unit and integration test coverage gaps across workers, outbox, notifier, and security boundaries**
  - **Specific problem**: Verified statement coverage with full infrastructure running shows `0.0%` in `pulsewatch-probe-worker/internal/worker`, `0.0%` in `pulsewatch-api/internal/outbox`, `0.0%` in `pulsewatch-api/internal/rabbitmq`, `3.4%` in `pulsewatch-notification-service` (`processEmailDelivery` and `processWebhookDelivery` are completely untested), `3.7%` in `pulsewatch-api/internal/repository`, `13.6%` in `pulsewatch-api/internal/service`, and `17.5%` in `pulsewatch-notification-service/internal/notifier`. Additionally, `TestProber_TimeoutAndFailure` (`prober_test.go:126-131`) only asserts `Status == "DOWN"` and non-empty `ErrorMessage` (passing even when loopback dialing fails immediately instead of timing out).
  - **Why it matters**: The low coverage in `middleware/cors.go` (0%), `notifier/webhook.go` SSRF validation, `monitor_handler.go` alert-channel binding, and `worker.go` shutdown directly allowed the P0 bugs in Section 1 to ship undetected.
  - **Suggested solution**: Add targeted tests for:
    1. CORS allowlist rejection vs allowed origin (`middleware/cors_test.go`).
    2. Password reset link generation ignoring spoofed `Origin`/`Host` headers (`handler/auth_integration_test.go`).
    3. Cross-tenant `alert_channel_ids` rejection on `POST /api/v1/monitors` (`handler/monitor_test.go`).
    4. Deleted-monitor result handling, `DEGRADED` transitions, pause/resume with open incidents, and `MonitorURL` presence in recovery emails (`processor/processor_test.go`).
    5. `processEmailDelivery`, `processWebhookDelivery`, and webhook SSRF blocking (`pulsewatch-notification-service`).
    6. Worker pool graceful drain without aborting in-flight probes (`pulsewatch-probe-worker/internal/worker`).
    7. Tighten `TestProber_TimeoutAndFailure` to assert `strings.Contains(result.ErrorMessage, "timed out")`.
  - **Relevant file / package**: `pulsewatch-api/`, `pulsewatch-probe-worker/`, `pulsewatch-notification-service/`, `pulsewatch-scheduler/`

---

## 7. Infrastructure and Deployment

- [ ] **[P1] [Verified Bug] Restore GitHub Actions CI workflow (`.github/workflows/ci.yml`)**
  - **Specific problem**: Commit `cb9b989` removed `.github/workflows/ci.yml` alongside the expired AWS EKS deployment workflow (`deploy.yml`), leaving the repository with zero automated CI checks on pushes or pull requests.
  - **Why it matters**: A portfolio distributed-systems repository without automated build, `go vet`, formatting, migration up/down, and `go test -race` verification in GitHub Actions signals weak engineering rigor to technical reviewers.
  - **Suggested solution**: Add a focused `.github/workflows/ci.yml` spinning up `postgres:16-alpine`, `rabbitmq:3.13-management-alpine`, and `axllent/mailpit:v1.31` service containers (no cloud account required), verifying `gofmt`, `go vet`, `docker compose config`, migration `up`/`down`/`up`, and `go test -race` across all five modules with both `DATABASE_URL` and `TEST_DATABASE_URL` exported (`CI=true`).
  - **Relevant file / package**: `.github/workflows/ci.yml` (to be created)

- [ ] **[P1] [Verified Bug] Missing `postgres` and `migrator` startup dependencies on `notification-service` in `docker-compose.yml`**
  - **Specific problem**: `notification-service` (`docker-compose.yml:165-187`) requires PostgreSQL and table `notification_receipts` (created in migration `009`), yet its `depends_on` block lists only `rabbitmq` and `mailpit`—omitting `postgres: condition: service_healthy` and `migrator: condition: service_completed_successfully`.
  - **Why it matters**: On cold `docker compose up`, `notification-service` can start consuming auth verification emails before migration `009` completes, failing `INSERT INTO notification_receipts` with `relation "notification_receipts" does not exist`.
  - **Suggested solution**: Add `postgres` (`condition: service_healthy`) and `migrator` (`condition: service_completed_successfully`) to `notification-service.depends_on`, and add `db.PingContext` with bounded startup retry in `pulsewatch-notification-service`.
  - **Relevant file / package**: `docker-compose.yml`, `pulsewatch-notification-service/main.go`

- [ ] **[P2] [Engineering Recommendation] Add deep readiness checks, container healthchecks, and `.dockerignore` files**
  - **Specific problem**:
    1. `GET /health` in `pulsewatch-api/cmd/api/main.go:110-115` returns static `200 OK` without verifying PostgreSQL or RabbitMQ connectivity, and `docker-compose.yml` defines no `healthcheck` for `api`, `mailpit`, `scheduler`, `probe-worker`, or `notification-service`.
    2. None of the five service directories contain a `.dockerignore` file, so `COPY . .` sends test files, READMEs, and local artifacts into Docker build contexts.
  - **Why it matters**: Load balancers route traffic to unhealthy API instances whose database or broker connections have failed, and Docker builds transfer unnecessary context.
  - **Suggested solution**: Split `/healthz` (liveness) and `/readyz` (verifying `db.Pool.Ping` and open AMQP connection), expose lightweight health probes for worker services, and add `.dockerignore` files to all five build contexts.
  - **Relevant file / package**: `pulsewatch-api/cmd/api/main.go`, `docker-compose.yml`, `pulse-watch-db/`, `pulsewatch-api/`, `pulsewatch-scheduler/`, `pulsewatch-probe-worker/`, `pulsewatch-notification-service/`

---

## 8. Documentation and Developer Experience

- [ ] **[P2] [Verified Bug] Outdated architecture diagram and repository layout in `AGENTS.md`**
  - **Specific problem**: `AGENTS.md` §1 depicts `pulsewatch-notif-svc` consuming `monitor.results` and writing incident state to PostgreSQL (and claims Redis is used for distributed locking/caching and workers probe TCP endpoints), whereas in reality `pulsewatch-api` runs `ResultProcessor` and `outbox.Dispatcher`, Redis is unused, and probes are HTTP/HTTPS only. `AGENTS.md` §2 also lists deleted files (`context.md`, `docs/overall diagram.png`, service `Readme.md` stubs).
  - **Why it matters**: Misleads contributors and coding tools reading `AGENTS.md` about service ownership and message flows.
  - **Suggested solution**: Update `AGENTS.md` to reflect the verified architecture (`pulsewatch-api` result processor + transactional outbox, `pulsewatch-notification-service` receipt deduplication + webhook delivery outcomes, HTTP/HTTPS probing, and current directory structure).
  - **Relevant file / package**: `AGENTS.md`

- [ ] **[P2] [Engineering Recommendation] Add a root `Makefile` and OpenAPI 3.x specification**
  - **Specific problem**: Running migrations, starting local infra, tidying five separate Go modules, and running full `-race` tests with the right environment variables requires multi-step manual commands across subdirectories, and `docs/api.md` lists only one-line route summaries without request/response schemas or error codes.
  - **Why it matters**: One-command workflows (`make up`, `make migrate`, `make test`, `make lint`) and a machine-readable OpenAPI spec make reviewing and running the project effortless for hiring managers and frontend consumers.
  - **Suggested solution**: Add a concise root `Makefile` wrapping common Docker Compose, migration, `go vet`, and test commands, and document exact request/response schemas in `docs/openapi.yaml` (or expand `docs/api.md`).
  - **Relevant file / package**: `Makefile` (to be created), `docs/api.md`

---

## 9. Nice-to-Have Improvements

- [ ] **[P3] [Engineering Recommendation] Prometheus metrics (`/metrics`) and end-to-end request/job correlation IDs**
  - **Specific problem**: `BaseEvent.CorrelationID` (`events.go:32`) is never populated, `RequestLogger` (`logging.go:32-36`) neither bounds client-supplied `X-Request-ID` length nor stores `request_id` in `r.Context()`, and no Prometheus metrics exist for scheduler lag, queue processing latency, probe outcome counts, or outbox backlog depth.
  - **Why it matters**: Metrics and correlation IDs (`request_id` / `job_id`) across logs and RabbitMQ headers elevate a distributed backend from a working prototype to an observable production service.
  - **Suggested solution**: Propagate validated `request_id` / `job_id` through `context.Context` and AMQP `CorrelationId` headers, and expose core Prometheus counters/histograms (`probes_executed_total`, `probe_duration_seconds`, `scheduler_claimed_monitors_total`, `outbox_pending_events`).
  - **Relevant file / package**: `pulsewatch-api/internal/middleware/logging.go`, `pulsewatch-api/internal/rabbitmq/events.go`, all services

- [ ] **[P3] [Engineering Recommendation] Mitigate login timing side-channel, rate-limit `/auth/refresh` and `/auth/verify-email`, and speed up password tests**
  - **Specific problem**:
    1. `AuthService.Login` (`auth_service.go:168-179`) returns immediately (~0.5ms) when an email does not exist instead of running a dummy bcrypt comparison (~250ms at cost 12), creating an email-enumeration timing side-channel.
    2. `POST /api/v1/auth/refresh` and `POST /api/v1/auth/verify-email` (`cmd/api/main.go:128-130`) are unthrottled by `RateLimiter`, and `RateLimiter.cleanupLoop` (`ratelimit.go:66`) cannot be stopped on shutdown.
    3. Hardcoded `bcryptCost = 12` (`password_service.go:9`) makes `TestAuthFlow_EndToEnd` and `TestPasswordService_HashAndCompare` spend ~21s under `-race`.
  - **Why it matters**: Hardens public authentication endpoints against timing enumeration and token brute-forcing while cutting test feedback time from ~20s to <3s.
  - **Suggested solution**: Compare against a precomputed dummy bcrypt hash when `ErrUserNotFound` occurs in `Login`, apply rate limiting to `/auth/refresh` and `/auth/verify-email`, add a `Stop()` channel to `RateLimiter`, and allow injecting `bcrypt.MinCost` in unit/integration tests via `NewPasswordServiceWithCost`.
  - **Relevant file / package**: `pulsewatch-api/internal/service/auth_service.go`, `pulsewatch-api/internal/service/password_service.go`, `pulsewatch-api/internal/middleware/ratelimit.go`, `pulsewatch-api/cmd/api/main.go`
