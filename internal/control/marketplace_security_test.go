package control

import (
	"os"
	"strings"
	"testing"
	"time"

	"marketplace/internal/shared"
)

func TestValidateMarketplaceUpstreamBaseURLRejectsLocalAndPrivate(t *testing.T) {
	tests := []string{
		"http://localhost:11434",
		"http://127.0.0.1:28080/v1",
		"http://[::1]:28080/v1",
		"http://10.0.0.8/v1",
		"http://172.16.0.8/v1",
		"http://192.168.1.8/v1",
		"http://169.254.169.254/latest/meta-data",
		"ftp://api.example.com/v1",
		"https://user:pass@api.example.com/v1",
	}
	for _, raw := range tests {
		if err := validateMarketplaceUpstreamBaseURL(raw); err == nil {
			t.Fatalf("expected %s to be rejected", raw)
		}
	}
}

func TestValidateMarketplaceUpstreamBaseURLAllowsPublicHTTP(t *testing.T) {
	for _, raw := range []string{"https://api.example.com/v1", "http://203.0.113.10/v1"} {
		if err := validateMarketplaceUpstreamBaseURL(raw); err != nil {
			t.Fatalf("expected %s to be allowed: %v", raw, err)
		}
	}
}

func TestNormalizeMarketplaceChannelPayloadRejectsPrivateBaseURL(t *testing.T) {
	_, err := normalizeMarketplaceChannelPayload(sharedMarketplaceChannelForSecurityTest("http://127.0.0.1:11434"), true)
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("expected private base_url rejection, got %v", err)
	}
}

func TestMarketplaceCQYDPublishValidatesGatewayURLContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceCQYDPublish(")
	if start < 0 {
		t.Fatalf("handleMarketplaceCQYDPublish missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	if !strings.Contains(fn, "validateMarketplaceUpstreamBaseURL(req.CQYDGatewayURL)") {
		t.Fatalf("cqyd publish must validate gateway url before storing provider/channel upstream")
	}
}

func TestMarketplaceProviderWritesValidateBaseURLContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, name := range []string{"handleMarketplaceProviders", "handleMarketplaceProviderByID"} {
		start := strings.Index(src, "func (s *Server) "+name+"(")
		if start < 0 {
			t.Fatalf("%s missing", name)
		}
		fn := src[start:]
		if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
			fn = fn[:next+1]
		}
		if !strings.Contains(fn, "validateMarketplaceUpstreamBaseURL(") {
			t.Fatalf("%s must validate provider base_url before writing", name)
		}
	}
}

func sharedMarketplaceChannelForSecurityTest(baseURL string) shared.MarketplaceChannel {
	return shared.MarketplaceChannel{Name: "bad", ProviderType: "openai", BaseURL: baseURL}
}

func TestValidateMarketplaceUpstreamBaseURLAllowPrivateStillValidatesURLShape(t *testing.T) {
	t.Setenv("MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS", "true")
	if err := validateMarketplaceUpstreamBaseURL("http://127.0.0.1:11434/v1"); err != nil {
		t.Fatalf("private upstream should be allowed for local smoke tests: %v", err)
	}
	for _, raw := range []string{"ftp://127.0.0.1/v1", "https://user:pass@api.example.com/v1", "http:///missing-host"} {
		if err := validateMarketplaceUpstreamBaseURL(raw); err == nil {
			t.Fatalf("expected malformed/unsafe url %s to stay rejected", raw)
		}
	}
}

func TestMarketplaceURLSecretRedaction(t *testing.T) {
	got := redactMarketplaceURLSecrets("https://generativelanguage.googleapis.com/v1beta/models?key=secret-key&alt=sse&api_key=other&access_token=token")
	for _, leaked := range []string{"secret-key", "other", "token"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("redacted URL leaked %q in %s", leaked, got)
		}
	}
	for _, kept := range []string{"alt=sse"} {
		if !strings.Contains(got, kept) {
			t.Fatalf("redacted URL missing %q in %s", kept, got)
		}
	}
	for _, removed := range []string{"key=", "api_key=", "access_token=", "token="} {
		if strings.Contains(got, removed) {
			t.Fatalf("redacted URL kept sensitive query key %q in %s", removed, got)
		}
	}
}

func TestMarketplaceSecureTransportPoolSettingsSupportTenKConcurrency(t *testing.T) {
	settings := marketplaceSecureTransportPoolSettings()
	if settings.MaxIdleConns < 20000 || settings.MaxIdleConnsPerHost < 10000 {
		t.Fatalf("transport pool too small for 10k gateway concurrency: %#v", settings)
	}
	if settings.IdleConnTimeout < 60*time.Second {
		t.Fatalf("idle timeout too low for connection reuse: %#v", settings)
	}

	t.Setenv("MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS", "30000")
	t.Setenv("MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST", "15000")
	t.Setenv("MARKETPLACE_UPSTREAM_IDLE_CONN_TIMEOUT_SECONDS", "120")
	settings = marketplaceSecureTransportPoolSettings()
	if settings.MaxIdleConns != 30000 || settings.MaxIdleConnsPerHost != 15000 || settings.IdleConnTimeout != 120*time.Second {
		t.Fatalf("transport pool env overrides not applied: %#v", settings)
	}
}
