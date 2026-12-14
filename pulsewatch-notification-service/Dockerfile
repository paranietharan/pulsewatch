# Multi-stage build for pulsewatch-notification-service
FROM golang:1.27.4-alpine3.24 AS builder

WORKDIR /src

RUN apk add --no-cache ca-certificates tzdata

COPY pkg/contracts/ ./pkg/contracts/
COPY pulsewatch-notification-service/go.mod pulsewatch-notification-service/go.sum ./pulsewatch-notification-service/
WORKDIR /src/pulsewatch-notification-service
RUN go mod download

COPY pulsewatch-notification-service/ ./

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /app/bin/pulsewatch-notification-service .

FROM alpine:3.25

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata curl && \
    addgroup -S -g 10001 appgroup && \
    adduser -S -u 10001 -G appgroup appuser

COPY --from=builder /app/bin/pulsewatch-notification-service /app/pulsewatch-notification-service

USER 10001:10001

EXPOSE 8083

HEALTHCHECK --interval=15s --timeout=3s --retries=3 \
  CMD curl -fsS http://localhost:8083/health || exit 1

ENTRYPOINT ["/app/pulsewatch-notification-service"]
