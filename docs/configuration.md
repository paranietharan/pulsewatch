# Configuration

Copy `.env.example` to `.env` for Docker Compose and adjust the values for your environment. Compose sets container-specific connection addresses; host processes use the connection URLs configured for the host. See `.env.example` for the complete list of variables.

### PostgreSQL
| Variable | Example Value | Description |
| :--- | :--- | :--- |
| `DATABASE_URL` | `postgres://pulsewatch:pulsewatch_secret@localhost:5432/pulsewatch?sslmode=disable` | PostgreSQL connection URI required by API, scheduler, notification service, and migration runner |
| `TEST_DATABASE_URL` | `postgres://pulsewatch:pulsewatch_secret@localhost:5432/pulsewatch?sslmode=disable` | PostgreSQL connection URI used by integration and recovery tests |
| `POSTGRES_USER` | `pulsewatch` | PostgreSQL user |
| `POSTGRES_PASSWORD` | `pulsewatch_secret` | PostgreSQL password |
| `POSTGRES_DB` | `pulsewatch` | Database name |
| `POSTGRES_PORT` | `5432` | Exposed host port |

### RabbitMQ
| Variable | Example Value | Description |
| :--- | :--- | :--- |
| `RABBITMQ_URL` | `amqp://pulsewatch:pulsewatch_secret@localhost:5672/` | AMQP connection URI required by publishers and consumers |
| `RABBITMQ_DEFAULT_USER` | `pulsewatch` | RabbitMQ username |
| `RABBITMQ_DEFAULT_PASS` | `pulsewatch_secret` | RabbitMQ password |
| `RABBITMQ_PORT` | `5672` | AMQP port |
| `RABBITMQ_MANAGEMENT_PORT` | `15672` | Management UI port |

### API Service (`pulsewatch-api`)
| Variable | Example Value | Description |
| :--- | :--- | :--- |
| `API_HOST` | `0.0.0.0` | HTTP bind address |
| `API_PORT` | `8080` | HTTP server port |
| `JWT_SECRET` | `change-me-local-dev-jwt-secret-min-32-chars` | Required secret key (min 16 chars) for signing JWT access tokens |
| `FRONTEND_URL` | `http://localhost:3000` | Allowed CORS origin(s) (comma-separated) and canonical base URL for emailed auth links |
| `HEARTBEAT_RETENTION_DAYS` | `30` | Days to retain raw `heartbeats` rows before automated pruning |
| `CLIENT_IP_STRATEGY` | `remote_addr` | Client IP extraction strategy (`remote_addr`, `cloudflare`, `header`, `xff`, `proxy_hops`) |
| `LOG_LEVEL` | `info` | Structured JSON log level (`debug`, `info`, `warn`, `error`) |

### Scheduler, Probe Worker & Notifications
| Variable | Example Value | Description |
| :--- | :--- | :--- |
| `SCHEDULER_POLL_INTERVAL_SEC` | `5` | How often the scheduler polls PostgreSQL for due checks |
| `SCHEDULER_BATCH_SIZE` | `50` | Maximum monitors claimed per batch sweep (drains until caught up) |
| `PROBE_WORKER_CONCURRENCY` | `20` | Concurrent probe goroutines per worker instance |
| `PROBE_WORKER_PREFETCH` | `20` | RabbitMQ QoS prefetch count |
| `DEGRADED_THRESHOLD_MS` | `2500` | Response time threshold (ms) above which healthy HTTP checks are classified `DEGRADED` |
| `ALLOW_INTERNAL_PROBES` | `false` | Set to `false` in production to block private/loopback/metadata IPs (SSRF protection on probes and webhooks) |
| `SMTP_HOST` | `localhost` | SMTP server host (`mailpit` inside Docker) |
| `SMTP_PORT` | `1025` | SMTP server port (`1025` for Mailpit, `465` for implicit TLS, `587` for STARTTLS) |
| `SMTP_FROM` | `PulseWatch <alerts@pulsewatch.dev>` | Sender address for outgoing alert emails |
