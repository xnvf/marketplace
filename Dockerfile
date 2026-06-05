FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=1.0.0
ARG BUILD_TIME
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
  go build -buildvcs=false \
  -ldflags="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}" \
  -o /marketplace ./cmd/marketplace

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
  && adduser -D -h /app marketplace
WORKDIR /app
COPY --from=builder /marketplace ./
COPY web/marketplace/ ./web/marketplace/
COPY configs/marketplace.json ./configs/marketplace.json
USER marketplace
EXPOSE 28083
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O- http://127.0.0.1:28083/api/health >/dev/null || exit 1
CMD ["./marketplace"]
