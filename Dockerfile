FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.0.0
ARG BUILD_TIME
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -buildvcs=false \
  -ldflags="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}" \
  -o /marketplace ./cmd/marketplace

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata curl
RUN adduser -D -h /app marketplace
WORKDIR /app
COPY --from=builder /marketplace ./
COPY web/ ./web/
COPY configs/ ./configs/
USER marketplace
EXPOSE 28083
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD curl -sf http://localhost:28083/api/health || exit 1
CMD ["./marketplace"]
