# PulseWatch

Distributed HTTP/HTTPS uptime monitoring and incident alerting backend built with Go, PostgreSQL, and RabbitMQ.

![PulseWatch Architecture](docs/architecture.svg)

## Commands

| Command | Description |
| :--- | :--- |
| `make up-seed` | Migrate, seed, and start all infra and application services |
| `make up-migrate` | Migrate and start all infra and application services (without seeding) |
| `make up` | Start all infra and application services (without migrating or seeding) |
| `make db-seed` | Start backing infra/DB services (`postgres`, `rabbitmq`, `mailpit`), migrate, and seed |
| `make db` | Start backing infra/DB services (`postgres`, `rabbitmq`, `mailpit`) without migrating or seeding |
| `make down` | Stop and remove all containers |
| `make down-volumes` | Stop and remove all containers and volumes |
