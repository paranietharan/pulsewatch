# Multi-stage build for pulsewatch-probe-worker
FROM golang:1.27.4-alpine3.24 AS builder

WORKDIR /src

RUN apk add --no-cache ca-certificates tzdata

COPY pkg/contracts/ ./pkg/contracts/
COPY pulsewatch-probe-worker/go.mod pulsewatch-probe-worker/go.sum ./pulsewatch-probe-worker/
WORKDIR /src/pulsewatch-probe-worker
RUN go mod download

COPY pulsewatch-probe-worker/ ./

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /app/bin/pulsewatch-probe-worker ./cmd/worker

FROM alpine:3.25

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata curl && \
    addgroup -S -g 10001 appgroup && \
    adduser -S -u 10001 -G appgroup appuser

COPY --from=builder /app/bin/pulsewatch-probe-worker /app/pulsewatch-probe-worker

USER 10001:10001

EXPOSE 8082

HEALTHCHECK --interval=15s --timeout=3s --retries=3 \
  CMD curl -fsS http://localhost:8082/health || exit 1

ENTRYPOINT ["/app/pulsewatch-probe-worker"]
