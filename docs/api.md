# API reference

The API listens on port 8080 by default. Routes under `/api/v1` return JSON with consistent `{"error": "...", "message": "..."}` error envelopes and `X-Request-ID` correlation headers.

## Health, Readiness & Metrics
- `GET /health` — Service liveness probe (`200 OK`)
- `GET /readyz` — Deep readiness probe verifying PostgreSQL and RabbitMQ connectivity (`200 OK` or `503 Service Unavailable`)
- `GET /metrics` — Prometheus text exposition metrics (`pulsewatch_http_requests_total`, `pulsewatch_results_processed_total`, `pulsewatch_incidents_*`, `pulsewatch_outbox_*`)

## Authentication (Public / Rate-Limited)
- `POST /api/v1/auth/signup` — Create account and queue verification email via outbox (`201 Created`, body limit 64 KiB)
- `POST /api/v1/auth/verify-email` — Consume single-use verification token (`200 OK`)
- `POST /api/v1/auth/resend-verification` — Queue fresh verification link (`200 OK`, enumeration-safe)
- `POST /api/v1/auth/login` — Authenticate and receive JWT access token + `HttpOnly` rotating refresh token (`200 OK`)
- `POST /api/v1/auth/refresh` — Rotate refresh token atomically with reuse/theft family revocation (`200 OK`)
- `POST /api/v1/auth/logout` — Revoke active session and clear refresh cookie (`200 OK`)
- `POST /api/v1/auth/forgot-password` — Queue single-use password reset link (`200 OK`, enumeration-safe)
- `POST /api/v1/auth/reset-password` — Reset password and revoke all user sessions (`200 OK`)
- `GET /api/v1/auth/me` — Get authenticated user profile (Bearer Auth)

## Monitors, Incidents & Alert Channels (Bearer Auth)
- `GET /api/v1/dashboard/summary` — Aggregate uptime (`avg_uptime_24h`), monitor status counts (`healthy`, `degraded`, `down`, `paused`), latency, and active incidents
- `POST /api/v1/monitors` — Create an HTTP/HTTPS monitor with SSRF validation and optional owned `alert_channel_ids` (`201 Created`)
- `GET /api/v1/monitors` — Paginated monitor list (`?page=1&limit=20&status=PENDING|UP|DOWN|DEGRADED`) including `alert_channel_ids` and rolling `uptime_24h`/`7d`/`30d`
- `GET /api/v1/monitors/{monitorID}` — Get monitor configuration, `alert_channel_ids`, and current status
- `PATCH /api/v1/monitors/{monitorID}` — Update monitor interval, timeout, thresholds, SSL verification, or `alert_channel_ids`
- `DELETE /api/v1/monitors/{monitorID}` — Delete a monitor
- `POST /api/v1/monitors/{monitorID}/enable` — Resume scheduled checks
- `POST /api/v1/monitors/{monitorID}/disable` — Pause scheduled checks and resolve any active incidents cleanly
- `GET /api/v1/monitors/{monitorID}/results` — Paginated probe heartbeat history with DNS/TCP/TLS latency breakdowns
- `GET /api/v1/monitors/{monitorID}/incidents` — Paginated incident history including chronological `updates`
- `POST /api/v1/monitors/{monitorID}/incidents/{incidentID}/acknowledge` — Acknowledge an open incident and append an `INVESTIGATING` update
- `GET /api/v1/alert-channels` — List configured email and webhook alert channels (webhook signing secrets are redacted)
- `POST /api/v1/alert-channels` — Add a validated `EMAIL` or SSRF-checked HMAC-signed `WEBHOOK` alert channel
- `PATCH /api/v1/alert-channels/{channelID}` — Update alert channel name, enabled flag, or validated config
- `DELETE /api/v1/alert-channels/{channelID}` — Remove an alert channel
