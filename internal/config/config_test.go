package config

import (
	"os"
	"testing"
)

func TestEnvOr(t *testing.T) {
	os.Setenv("cqyd_TEST_VAR", "custom")
	defer os.Unsetenv("cqyd_TEST_VAR")

	if v := envOr("cqyd_TEST_VAR", "fallback"); v != "custom" {
		t.Errorf("expected 'custom', got %q", v)
	}
	if v := envOr("cqyd_NONEXISTENT", "fallback"); v != "fallback" {
		t.Errorf("expected 'fallback', got %q", v)
	}
}

func TestServerConfigDefaults(t *testing.T) {
	os.Setenv("cqyd_SERVER_AUTH_USERNAME", "testuser")
	os.Setenv("cqyd_SERVER_AUTH_PASSWORD", "testpass")
	os.Setenv("cqyd_SERVER_NETBOX_URL", "http://netbox:8080")
	defer func() {
		os.Unsetenv("cqyd_SERVER_AUTH_USERNAME")
		os.Unsetenv("cqyd_SERVER_AUTH_PASSWORD")
		os.Unsetenv("cqyd_SERVER_NETBOX_URL")
	}()

	cfg, err := LoadServerConfig()
	if err != nil {
		t.Fatalf("LoadServerConfig: %v", err)
	}
	if cfg.AuthUsername != "testuser" {
		t.Errorf("AuthUsername: %s", cfg.AuthUsername)
	}
	if cfg.AuthPassword != "testpass" {
		t.Errorf("AuthPassword: %s", cfg.AuthPassword)
	}
	if cfg.RetentionDays != 7 {
		t.Errorf("RetentionDays: %d", cfg.RetentionDays)
	}
	if cfg.ListenAddr != ":8080" || cfg.RetentionDays != 7 {
		t.Error("server config defaults not set correctly")
	}
}

func TestMarketplaceConfigDefaults(t *testing.T) {
	cfg, err := LoadMarketplaceConfig()
	if err != nil {
		t.Fatalf("LoadMarketplaceConfig: %v", err)
	}
	if cfg.ListenAddr != ":28083" {
		t.Fatalf("ListenAddr: %s", cfg.ListenAddr)
	}
	if cfg.WebRoot == "" {
		t.Fatal("WebRoot should be set")
	}
	if cfg.PostgresDSN == "" || cfg.ClickHouseURL == "" {
		t.Fatal("database defaults should be set")
	}
}

func TestMarketplaceConfigDoesNotFallBackToServerDatabase(t *testing.T) {
	t.Setenv("cqyd_SERVER_POSTGRES_DSN", "host=server-db port=9999 user=server dbname=server sslmode=disable")
	t.Setenv("cqyd_SERVER_CLICKHOUSE_URL", "http://server-clickhouse:8123")
	t.Setenv("cqyd_SERVER_CLICKHOUSE_DB", "server")
	t.Setenv("cqyd_SERVER_CLICKHOUSE_USER", "server")
	t.Setenv("cqyd_SERVER_CLICKHOUSE_PASSWORD", "server-secret")
	t.Setenv("MARKETPLACE_CONFIG", t.TempDir()+"/missing.json")

	cfg, err := LoadMarketplaceConfig()
	if err != nil {
		t.Fatalf("LoadMarketplaceConfig: %v", err)
	}
	if cfg.PostgresDSN == os.Getenv("cqyd_SERVER_POSTGRES_DSN") {
		t.Fatalf("marketplace postgres dsn fell back to server dsn")
	}
	if cfg.ClickHouseURL == os.Getenv("cqyd_SERVER_CLICKHOUSE_URL") || cfg.ClickHouseDB == "server" || cfg.ClickHouseUser == "server" || cfg.ClickHousePassword == "server-secret" {
		t.Fatalf("marketplace clickhouse config fell back to server config: %#v", cfg)
	}
	if cfg.PostgresDSN == "" || cfg.ClickHouseURL == "" {
		t.Fatalf("marketplace database defaults should be independent")
	}
}

func TestMergeServerConfig(t *testing.T) {
	dst := ServerConfig{
		ListenAddr:   ":8080",
		AuthUsername: "admin",
	}
	src := ServerConfig{
		ListenAddr: ":9090",
	}
	mergeServerConfig(&dst, src)
	if dst.ListenAddr != ":9090" {
		t.Errorf("ListenAddr not merged: %s", dst.ListenAddr)
	}
	if dst.AuthUsername != "admin" {
		t.Errorf("AuthUsername should not be overwritten: %s", dst.AuthUsername)
	}
	if dst.ListenAddr != ":9090" {
		t.Errorf("ListenAddr not merged: %s", dst.ListenAddr)
	}
}
