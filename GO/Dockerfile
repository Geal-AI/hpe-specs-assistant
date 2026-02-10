# Build stage
FROM golang:1.24-alpine AS builder

# Install build dependencies
RUN apk add --no-cache git

WORKDIR /app

# Copy go mod files first for caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary with embedded master key
ARG MASTER_KEY
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w -X 'hpe-specs/internal/license.EmbeddedMasterKey=${MASTER_KEY}'" \
    -o /hpe-specs-server ./cmd/server

# Runtime stage
FROM alpine:3.19

# Install CA certificates for HTTPS and curl for healthcheck
RUN apk add --no-cache ca-certificates curl

WORKDIR /app

# Copy the binary from builder
COPY --from=builder /hpe-specs-server /app/server

# Copy required data files
COPY hpe-proliant-gen12.gealkb /app/
COPY hpe-test.license /app/
COPY learning-migrated.gealai /app/

# Create non-root user
RUN adduser -D -u 1000 appuser && \
    chown -R appuser:appuser /app
USER appuser

# Expose default port
EXPOSE 8088

# Health check
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
    CMD curl -f http://localhost:8088/ready || exit 1

# Environment variables (can be overridden)
ENV LLM_ENDPOINTS="http://ollama:11434/v1"
ENV LLM_MODEL="qwen3:32b"
ENV GEAL_LEARNING_FILE="learning-migrated.gealai"
ENV PORT=8088

# Run the server
ENTRYPOINT ["/app/server"]
CMD ["-port", "8088"]
