# Build Stage
FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o motor-bolsa . && \
    CGO_ENABLED=0 GOOS=linux go build -o agentes ./cmd/random-trader

# Run Stage
FROM alpine:latest
WORKDIR /app
COPY --from=builder /app/motor-bolsa .
COPY --from=builder /app/agentes .
COPY --from=builder /app/index.html ./index.html
COPY dashboard_bolsa.html .
# Expor a porta do WebSocket e pprof
EXPOSE 8080
CMD ["./motor-bolsa"]
