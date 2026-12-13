# Multi-stage build for pulse-watch-db migration runner
FROM golang:1.27.4-alpine3.24 AS builder

WORKDIR /src

RUN apk add --no-cache ca-certificates tzdata

COPY pulse-watch-db/go.mod pulse-watch-db/go.sum ./pulse-watch-db/
WORKDIR /src/pulse-watch-db
RUN go mod download

COPY pulse-watch-db/ ./

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /app/bin/pulsewatch-migrator .

FROM alpine:3.25

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S -g 10001 appgroup && \
    adduser -S -u 10001 -G appgroup appuser

COPY --from=builder /app/bin/pulsewatch-migrator /app/pulsewatch-migrator
COPY --from=builder /src/pulse-watch-db/migrations /app/migrations

USER 10001:10001

ENTRYPOINT ["/app/pulsewatch-migrator"]
CMD ["up"]
