package control

import (
	"os"
	"strings"
	"testing"
)

func TestMarketplaceSecurityAuditScriptContract(t *testing.T) {
	bodyBytes, err := os.ReadFile("../../scripts/marketplace_security_audit.sh")
	if err != nil {
		t.Fatalf("security audit script missing: %v", err)
	}
	body := string(bodyBytes)
	for _, token := range []string{
		"govulncheck", "gosec", "go test", "shellcheck", "node --check", "secret", "MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS", "docker-compose.yml", "marketplace_security_smoke.sh", "GOTOOLCHAIN", "go1.25.11", "-severity=medium",
	} {
		if !strings.Contains(body, token) {
			t.Fatalf("security audit script missing coverage token %s", token)
		}
	}
	if !strings.Contains(body, "--strict") || !strings.Contains(body, "MARKETPLACE_SECURITY_STRICT") {
		t.Fatalf("security audit script should support strict failure mode")
	}
}

func TestMarketplaceCapacityScriptTenKContract(t *testing.T) {
	bodyBytes, err := os.ReadFile("../../scripts/marketplace_capacity_check.sh")
	if err != nil {
		t.Fatalf("capacity script missing: %v", err)
	}
	body := string(bodyBytes)
	for _, token := range []string{"10000", "LimitNOFILE=1048576", "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS", "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST", "ulimit", "postgres max_connections"} {
		if !strings.Contains(body, token) {
			t.Fatalf("capacity script missing 10k readiness token %s", token)
		}
	}
}

func TestMarketplaceDeployConfigRequiresExplicitSecrets(t *testing.T) {
	configBytes, err := os.ReadFile("../../configs/marketplace.json")
	if err != nil {
		t.Fatalf("marketplace config missing: %v", err)
	}
	composeBytes, err := os.ReadFile("../../deploy/marketplace/docker-compose.yml")
	if err != nil {
		t.Fatalf("marketplace compose missing: %v", err)
	}
	combined := string(configBytes) + "\n" + string(composeBytes)
	for _, forbidden := range []string{"change-me-now", "change-this-integration-token", "_pg_change_me", "_ch_change_me"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("deploy/config must not contain default placeholder secret %s", forbidden)
		}
	}
	compose := string(composeBytes)
	for _, token := range []string{
		"${MARKETPLACE_PG_PASSWORD:?",
		"${MARKETPLACE_CH_PASSWORD:?",
		"${MARKETPLACE_AUTH_PASSWORD:?",
		"MARKETPLACE_POSTGRES_DSN",
		"MARKETPLACE_CLICKHOUSE_PASSWORD",
		"read_only: true",
	} {
		if !strings.Contains(compose, token) {
			t.Fatalf("compose should require explicit secret/hardening token %s", token)
		}
	}
}

func TestMarketplaceProductionImageExcludesDevAssets(t *testing.T) {
	dockerfileBytes, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatalf("Dockerfile missing: %v", err)
	}
	ignoreBytes, err := os.ReadFile("../../.dockerignore")
	if err != nil {
		t.Fatalf(".dockerignore missing: %v", err)
	}
	composeBytes, err := os.ReadFile("../../deploy/marketplace/docker-compose.yml")
	if err != nil {
		t.Fatalf("marketplace compose missing: %v", err)
	}
	dockerfile := string(dockerfileBytes)
	if strings.Contains(dockerfile, " curl") || strings.Contains(dockerfile, "curl -") {
		t.Fatalf("production image should not install or require curl; use busybox wget for healthcheck")
	}
	for _, token := range []string{"ARG TARGETOS", "ARG TARGETARCH", "COPY web/marketplace/ ./web/marketplace/", "COPY configs/marketplace.json ./configs/marketplace.json"} {
		if !strings.Contains(dockerfile, token) {
			t.Fatalf("Dockerfile missing lean image token %s", token)
		}
	}
	ignore := string(ignoreBytes)
	for _, token := range []string{".git", "docs/", "load/", "scripts/", "**/*_test.go", "scripts/mock_openai_upstream.py", ".env"} {
		if !strings.Contains(ignore, token) {
			t.Fatalf(".dockerignore should exclude development/test asset %s", token)
		}
	}
	if strings.Contains(string(composeBytes), "curl") {
		t.Fatalf("compose healthcheck should not require curl inside production image")
	}
}
