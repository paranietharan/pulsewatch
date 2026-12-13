# PulseWatch

PulseWatch is a distributed HTTP/HTTPS uptime monitoring and incident alerting backend written in Go. It schedules periodic endpoint checks via PostgreSQL row-locking claims and RabbitMQ work queues, collects probe latency telemetry with SSRF protection, evaluates threshold-based incident state transitions, and dispatches email and HMAC-signed webhook notifications through a transactional outbox with idempotent delivery receipts.

![PulseWatch Architecture](docs/architecture.svg)
