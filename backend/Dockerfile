# Stage 1: Build Go binaries (api, worker, seed) from single codebase
FROM golang:1.27.4-alpine AS builder

WORKDIR /src

# Cache dependencies before copying source code
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/seed ./cmd/seed && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate

# Stage 2: Minimal hardened runtime image
FROM alpine:3.20 AS runtime

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -g 10001 -S appgroup && \
    adduser -u 10001 -S appuser -G appgroup && \
    mkdir -p /app /data/uploads && \
    chown -R appuser:appgroup /app /data/uploads

WORKDIR /app

COPY --from=builder --chown=appuser:appgroup /out/api /app/api
COPY --from=builder --chown=appuser:appgroup /out/worker /app/worker
COPY --from=builder --chown=appuser:appgroup /out/seed /app/seed
COPY --from=builder --chown=appuser:appgroup /out/migrate /app/migrate

USER appuser

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/app/api", "-healthcheck"]

CMD ["/app/api"]
