package control

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const marketplaceDefaultMaxRequestBodyMB = 128
const marketplaceMaxConfigurableRequestBodyMB = 2048
const marketplaceMaxAdminBodyBytes int64 = 8 << 20

func (s *Server) marketplaceBodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.ContentLength != 0 {
			limit := marketplaceMaxAdminBodyBytes
			if strings.HasPrefix(r.URL.Path, "/v1/") {
				limit = s.marketplaceRequestBodyLimitBytes(r.Context())
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) marketplaceRequestBodyLimitBytes(ctx context.Context) int64 {
	if s != nil && s.store != nil {
		if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_max_request_body_mb"); strings.TrimSpace(raw) != "" {
			return marketplaceRequestBodyLimitBytesFromOption(raw)
		}
	}
	return int64(marketplaceDefaultMaxRequestBodyMB) << 20
}

func marketplaceRequestBodyLimitBytesFromOption(raw string) int64 {
	mb, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || mb < 1 {
		mb = marketplaceDefaultMaxRequestBodyMB
	}
	if mb > marketplaceMaxConfigurableRequestBodyMB {
		mb = marketplaceMaxConfigurableRequestBodyMB
	}
	return int64(mb) << 20
}

func marketplaceAllowPrivateUpstreams() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS")))
	return v == "1" || v == "true" || v == "yes"
}

func validateMarketplaceUpstreamBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid base_url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base_url scheme must be http or https")
	}
	if u.User != nil {
		return fmt.Errorf("base_url must not include user info")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("base_url host required")
	}
	if marketplaceAllowPrivateUpstreams() {
		return nil
	}
	return rejectMarketplacePrivateHost(host)
}

func rejectMarketplacePrivateHost(host string) error {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "" {
		return fmt.Errorf("upstream host required")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("upstream host %q is not allowed", host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return rejectMarketplacePrivateAddr(addr)
	}
	return nil
}

func rejectMarketplacePrivateAddr(addr netip.Addr) error {
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return fmt.Errorf("upstream address %s is not allowed", addr.String())
	}
	if addr.Is4() {
		o := addr.As4()
		if o[0] == 169 && o[1] == 254 {
			return fmt.Errorf("upstream address %s is not allowed", addr.String())
		}
	}
	return nil
}

var marketplaceSecureTransportState struct {
	once      sync.Once
	transport *http.Transport
}

type marketplaceTransportPoolSettings struct {
	MaxIdleConns        int
	MaxIdleConnsPerHost int
	MaxConnsPerHost     int
	IdleConnTimeout     time.Duration
}

func marketplaceSecureTransportPoolSettings() marketplaceTransportPoolSettings {
	return marketplaceTransportPoolSettings{
		MaxIdleConns:        marketplaceEnvInt("MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS", 20000),
		MaxIdleConnsPerHost: marketplaceEnvInt("MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST", 10000),
		MaxConnsPerHost:     marketplaceEnvInt("MARKETPLACE_UPSTREAM_MAX_CONNS_PER_HOST", 0),
		IdleConnTimeout:     time.Duration(marketplaceEnvInt("MARKETPLACE_UPSTREAM_IDLE_CONN_TIMEOUT_SECONDS", 90)) * time.Second,
	}
}

func marketplaceEnvInt(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return def
	}
	return v
}

func marketplaceSecureTransport() *http.Transport {
	marketplaceSecureTransportState.once.Do(func() {
		pool := marketplaceSecureTransportPoolSettings()
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		transport.Proxy = http.ProxyFromEnvironment
		transport.DialContext = marketplaceSecureDialContext
		transport.MaxIdleConns = pool.MaxIdleConns
		transport.MaxIdleConnsPerHost = pool.MaxIdleConnsPerHost
		transport.MaxConnsPerHost = pool.MaxConnsPerHost
		transport.IdleConnTimeout = pool.IdleConnTimeout
		transport.ResponseHeaderTimeout = 30 * time.Second
		transport.TLSHandshakeTimeout = 10 * time.Second
		transport.ExpectContinueTimeout = 1 * time.Second
		transport.DisableKeepAlives = false
		transport.MaxResponseHeaderBytes = 1 << 20
		marketplaceSecureTransportState.transport = transport
	})
	return marketplaceSecureTransportState.transport
}

func marketplaceSecureHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: marketplaceSecureTransport()}
}

func marketplaceSecureDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if marketplaceAllowPrivateUpstreams() {
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	if err := rejectMarketplacePrivateHost(host); err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	d := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, DualStack: true}
	for _, ip := range ips {
		if err := rejectMarketplacePrivateAddr(ip); err != nil {
			lastErr = err
			continue
		}
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("upstream host %q resolved no usable address", host)
}
