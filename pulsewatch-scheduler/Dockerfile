# Multi-stage build for pulsewatch-scheduler
FROM golang:1.27.3-alpine3.24 AS builder

WORKDIR /src

RUN apk add --no-cache ca-certificates tzdata

COPY pkg/contracts/ ./pkg/contracts/
COPY pulsewatch-scheduler/go.mod pulsewatch-scheduler/go.sum ./pulsewatch-scheduler/
WORKDIR /src/pulsewatch-scheduler
RUN go mod download

COPY pulsewatch-scheduler/ ./

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /app/bin/pulsewatch-scheduler ./cmd/scheduler

FROM alpine:3.24

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata curl && \
    addgroup -S -g 10001 appgroup && \
    adduser -S -u 10001 -G appgroup appuser

COPY --from=builder /app/bin/pulsewatch-scheduler /app/pulsewatch-scheduler

USER 10001:10001

EXPOSE 8081

HEALTHCHECK --interval=15s --timeout=3s --retries=3 \
  CMD curl -fsS http://localhost:8081/health || exit 1

ENTRYPOINT ["/app/pulsewatch-scheduler"]
