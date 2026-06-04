package config

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"marketplace/internal/shared"
)

type PoolTarget struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Endpoint   string `json:"endpoint"`
	Token      string `json:"token"`
	Controller string `json:"controller"`
}

type NodeTarget struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Address string            `json:"address"`
	Token   string            `json:"token"`
	Labels  map[string]string `json:"labels"`
}

type ServerConfig struct {
	ListenAddr                  string       `json:"listen_addr"`
	AdminRoot                   string       `json:"admin_root"`
	DashboardRoot               string       `json:"dashboard_root"`
	DownloadRoot                string       `json:"download_root"`
	DataDir                     string       `json:"data_dir"`
	AuthUsername                string       `json:"auth_username"`
	AuthPassword                string       `json:"auth_password"`
	RetentionDays               int          `json:"retention_days"`
	PostgresDSN                 string       `json:"postgres_dsn"`
	ClickHouseURL               string       `json:"clickhouse_url"`
	ClickHouseDB                string       `json:"clickhouse_db"`
	ClickHouseUser              string       `json:"clickhouse_user"`
	ClickHousePassword          string       `json:"clickhouse_password"`
	ConfigPath                  string       `json:"config_path"`
	EnvFilePath                 string       `json:"env_file_path"`
	MarketplaceEndpoint         string       `json:"marketplace_endpoint,omitempty"`
	MarketplaceIntegrationToken string       `json:"marketplace_integration_token,omitempty"`
	CQYDGatewayEndpoint         string       `json:"cqyd_gateway_endpoint,omitempty"`
	UseTLS                      bool         `json:"use_tls"`
	TLSCertFile                 string       `json:"tls_cert_file"`
	TLSKeyFile                  string       `json:"tls_key_file"`
	InternalTLSListen           string       `json:"internal_tls_listen"`
	Pools                       []PoolTarget `json:"pools"`
}

type MarketplaceConfig struct {
	ListenAddr         string `json:"listen_addr"`
	WebRoot            string `json:"web_root"`
	DataDir            string `json:"data_dir"`
	AuthUsername       string `json:"auth_username"`
	AuthPassword       string `json:"auth_password"`
	IntegrationToken   string `json:"integration_token"`
	RetentionDays      int    `json:"retention_days"`
	PostgresDSN        string `json:"postgres_dsn"`
	ClickHouseURL      string `json:"clickhouse_url"`
	ClickHouseDB       string `json:"clickhouse_db"`
	ClickHouseUser     string `json:"clickhouse_user"`
	ClickHousePassword string `json:"clickhouse_password"`
	ConfigPath         string `json:"config_path"`
	UseTLS             bool   `json:"use_tls"`
	TLSCertFile        string `json:"tls_cert_file"`
	TLSKeyFile         string `json:"tls_key_file"`
	InternalTLSListen  string `json:"internal_tls_listen"`
}

type PoolConfig struct {
	ListenAddr         string       `json:"listen_addr"`
	AdminRoot          string       `json:"admin_root"`
	DashboardRoot      string       `json:"dashboard_root"`
	ArtifactRoot       string       `json:"artifact_root"`
	DataDir            string       `json:"data_dir"`
	BMCToolPath        string       `json:"bmc_tool_path"`
	AuthUsername       string       `json:"auth_username"`
	AuthPassword       string       `json:"auth_password"`
	PostgresDSN        string       `json:"postgres_dsn"`
	ConfigPath         string       `json:"config_path"`
	PoolID             string       `json:"pool_id"`
	PoolName           string       `json:"pool_name"`
	ControllerID       string       `json:"controller_id"`
	Token              string       `json:"token"`
	ScrapeIntervalSecs int          `json:"scrape_interval_seconds"`
	K3sURL             string       `json:"k3s_url"`
	K3sToken           string       `json:"k3s_token"`
	K3sInsecureSkipTLS bool         `json:"k3s_insecure_skip_tls"`
	UseTLS             bool         `json:"use_tls"`
	TLSCertFile        string       `json:"tls_cert_file"`
	TLSKeyFile         string       `json:"tls_key_file"`
	InternalTLSListen  string       `json:"internal_tls_listen"`
	AgentUseTLS        bool         `json:"agent_use_tls"`
	Nodes              []NodeTarget `json:"nodes"`
}

type AgentConfig struct {
	ListenAddr        string                  `json:"listen_addr"`
	ConfigPath        string                  `json:"config_path"`
	Node              shared.NodeInfo         `json:"node"`
	State             shared.LocalConfigState `json:"state"`
	UseTLS            bool                    `json:"use_tls"`
	TLSCertFile       string                  `json:"tls_cert_file"`
	TLSKeyFile        string                  `json:"tls_key_file"`
	InternalTLSListen string                  `json:"internal_tls_listen"`
}

func LoadServerConfig() (ServerConfig, error) {
	baseDir := executableDir()
	fs := flag.NewFlagSet("cqyd-server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := ServerConfig{
		ListenAddr:                  envOr("cqyd_SERVER_LISTEN", ":8080"),
		AdminRoot:                   envOr("cqyd_SERVER_ADMIN_ROOT", filepath.Join(baseDir, "web", "admin")),
		DashboardRoot:               envOr("cqyd_SERVER_DASHBOARD_ROOT", filepath.Join(baseDir, "web", "dashboard")),
		DownloadRoot:                envOr("cqyd_SERVER_DOWNLOAD_ROOT", filepath.Join(baseDir, "dist", "packages")),
		DataDir:                     envOr("cqyd_SERVER_DATA_DIR", filepath.Join(baseDir, "data", "server")),
		AuthUsername:                envOr("cqyd_SERVER_AUTH_USERNAME", "admin"),
		AuthPassword:                envOr("cqyd_SERVER_AUTH_PASSWORD", "change-me-now"),
		RetentionDays:               envInt("cqyd_SERVER_RETENTION_DAYS", 7),
		PostgresDSN:                 envOr("cqyd_SERVER_POSTGRES_DSN", "host=127.0.0.1 port=35432 user=cqyd password=cqyd_pg_change_me dbname=cqyd sslmode=disable"),
		ClickHouseURL:               envOr("cqyd_SERVER_CLICKHOUSE_URL", "http://127.0.0.1:38123"),
		ClickHouseDB:                envOr("cqyd_SERVER_CLICKHOUSE_DB", "cqyd"),
		ClickHouseUser:              envOr("cqyd_SERVER_CLICKHOUSE_USER", "cqyd"),
		ClickHousePassword:          envOr("cqyd_SERVER_CLICKHOUSE_PASSWORD", "cqyd_ch_change_me"),
		ConfigPath:                  envOr("cqyd_SERVER_CONFIG", filepath.Join(baseDir, "configs", "server.json")),
		EnvFilePath:                 envOr("cqyd_SERVER_ENV_FILE", ""),
		MarketplaceEndpoint:         envOr("cqyd_SERVER_MARKETPLACE_ENDPOINT", ""),
		MarketplaceIntegrationToken: envOr("cqyd_SERVER_MARKETPLACE_INTEGRATION_TOKEN", ""),
		CQYDGatewayEndpoint:         envOr("cqyd_SERVER_GATEWAY_ENDPOINT", ""),
		UseTLS:                      envBool("cqyd_SERVER_USE_TLS"),
		TLSCertFile:                 envOr("cqyd_SERVER_TLS_CERT_FILE", ""),
		TLSKeyFile:                  envOr("cqyd_SERVER_TLS_KEY_FILE", ""),
		InternalTLSListen:           envOr("cqyd_SERVER_INTERNAL_TLS_LISTEN", ":28443"),
	}
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.AdminRoot, "admin-root", cfg.AdminRoot, "admin web root")
	fs.StringVar(&cfg.DashboardRoot, "dashboard-root", cfg.DashboardRoot, "dashboard web root")
	fs.StringVar(&cfg.DownloadRoot, "download-root", cfg.DownloadRoot, "package root")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "local data root")
	fs.StringVar(&cfg.AuthUsername, "auth-username", cfg.AuthUsername, "web login username")
	fs.StringVar(&cfg.AuthPassword, "auth-password", cfg.AuthPassword, "web login password")
	fs.IntVar(&cfg.RetentionDays, "retention-days", cfg.RetentionDays, "retention days")
	fs.StringVar(&cfg.PostgresDSN, "postgres-dsn", cfg.PostgresDSN, "PostgreSQL DSN")
	fs.StringVar(&cfg.ClickHouseURL, "clickhouse-url", cfg.ClickHouseURL, "ClickHouse HTTP URL")
	fs.StringVar(&cfg.ClickHouseDB, "clickhouse-db", cfg.ClickHouseDB, "ClickHouse database")
	fs.StringVar(&cfg.ClickHouseUser, "clickhouse-user", cfg.ClickHouseUser, "ClickHouse user")
	fs.StringVar(&cfg.ClickHousePassword, "clickhouse-password", cfg.ClickHousePassword, "ClickHouse password")
	fs.StringVar(&cfg.ConfigPath, "config", cfg.ConfigPath, "server config path")
	fs.StringVar(&cfg.MarketplaceEndpoint, "marketplace-endpoint", cfg.MarketplaceEndpoint, "external Marketplace endpoint")
	fs.StringVar(&cfg.MarketplaceIntegrationToken, "marketplace-integration-token", cfg.MarketplaceIntegrationToken, "Marketplace integration token")
	fs.StringVar(&cfg.CQYDGatewayEndpoint, "gateway-endpoint", cfg.CQYDGatewayEndpoint, "public cqyd server gateway endpoint")
	_ = fs.Parse(os.Args[1:])

	fileCfg := cfg
	if err := loadJSON(cfg.ConfigPath, &fileCfg); err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	mergeServerConfig(&cfg, fileCfg)
	return cfg, nil
}

func LoadMarketplaceConfig() (MarketplaceConfig, error) {
	baseDir := executableDir()
	fs := flag.NewFlagSet("marketplace", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := MarketplaceConfig{
		ListenAddr:         envOrAny(":28083", "MARKETPLACE_LISTEN"),
		WebRoot:            envOrAny(filepath.Join(baseDir, "web", "marketplace"), "MARKETPLACE_WEB_ROOT"),
		DataDir:            envOrAny(filepath.Join(baseDir, "data", "marketplace"), "MARKETPLACE_DATA_DIR"),
		AuthUsername:       envOrAny("admin", "MARKETPLACE_AUTH_USERNAME"),
		AuthPassword:       envOrAny("change-me-now", "MARKETPLACE_AUTH_PASSWORD"),
		IntegrationToken:   envOrAny("", "MARKETPLACE_INTEGRATION_TOKEN"),
		RetentionDays:      envIntAny(30, "MARKETPLACE_RETENTION_DAYS"),
		PostgresDSN:        envOrAny("host=127.0.0.1 port=35433 user=marketplace password=marketplace_pg_change_me dbname=marketplace sslmode=disable", "MARKETPLACE_POSTGRES_DSN"),
		ClickHouseURL:      envOrAny("http://127.0.0.1:38124", "MARKETPLACE_CLICKHOUSE_URL"),
		ClickHouseDB:       envOrAny("marketplace", "MARKETPLACE_CLICKHOUSE_DB"),
		ClickHouseUser:     envOrAny("marketplace", "MARKETPLACE_CLICKHOUSE_USER"),
		ClickHousePassword: envOrAny("marketplace_ch_change_me", "MARKETPLACE_CLICKHOUSE_PASSWORD"),
		ConfigPath:         envOrAny(filepath.Join(baseDir, "configs", "marketplace.json"), "MARKETPLACE_CONFIG"),
		UseTLS:             envBoolAny("MARKETPLACE_USE_TLS"),
		TLSCertFile:        envOrAny("", "MARKETPLACE_TLS_CERT_FILE"),
		TLSKeyFile:         envOrAny("", "MARKETPLACE_TLS_KEY_FILE"),
		InternalTLSListen:  envOrAny(":28446", "MARKETPLACE_INTERNAL_TLS_LISTEN"),
	}
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.WebRoot, "web-root", cfg.WebRoot, "marketplace web root")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "local data root")
	fs.StringVar(&cfg.AuthUsername, "auth-username", cfg.AuthUsername, "bootstrap admin username")
	fs.StringVar(&cfg.AuthPassword, "auth-password", cfg.AuthPassword, "bootstrap admin password")
	fs.StringVar(&cfg.IntegrationToken, "integration-token", cfg.IntegrationToken, "cqyd integration token")
	fs.IntVar(&cfg.RetentionDays, "retention-days", cfg.RetentionDays, "retention days")
	fs.StringVar(&cfg.PostgresDSN, "postgres-dsn", cfg.PostgresDSN, "PostgreSQL DSN")
	fs.StringVar(&cfg.ClickHouseURL, "clickhouse-url", cfg.ClickHouseURL, "ClickHouse HTTP URL")
	fs.StringVar(&cfg.ClickHouseDB, "clickhouse-db", cfg.ClickHouseDB, "ClickHouse database")
	fs.StringVar(&cfg.ClickHouseUser, "clickhouse-user", cfg.ClickHouseUser, "ClickHouse user")
	fs.StringVar(&cfg.ClickHousePassword, "clickhouse-password", cfg.ClickHousePassword, "ClickHouse password")
	fs.StringVar(&cfg.ConfigPath, "config", cfg.ConfigPath, "marketplace config path")
	_ = fs.Parse(os.Args[1:])

	fileCfg := cfg
	if err := loadJSON(cfg.ConfigPath, &fileCfg); err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	mergeMarketplaceConfig(&cfg, fileCfg)
	overlayMarketplaceEnv(&cfg)
	return cfg, nil
}

func LoadPoolConfig() (PoolConfig, error) {
	baseDir := executableDir()
	fs := flag.NewFlagSet("cqyd-poold", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := PoolConfig{
		ListenAddr:         envOr("cqyd_POOLD_LISTEN", ":18080"),
		AdminRoot:          envOr("cqyd_POOLD_ADMIN_ROOT", filepath.Join(baseDir, "web", "pool-admin")),
		DashboardRoot:      envOr("cqyd_POOLD_DASHBOARD_ROOT", filepath.Join(baseDir, "web", "pool-dashboard")),
		ArtifactRoot:       envOr("cqyd_POOLD_ARTIFACT_ROOT", filepath.Join(baseDir, "artifacts")),
		DataDir:            envOr("cqyd_POOLD_DATA_DIR", filepath.Join(baseDir, "data", "poold")),
		BMCToolPath:        envOr("cqyd_POOLD_BMC_TOOL_PATH", "ipmitool"),
		AuthUsername:       envOr("cqyd_POOLD_AUTH_USERNAME", "admin"),
		AuthPassword:       envOr("cqyd_POOLD_AUTH_PASSWORD", "change-me-now"),
		PostgresDSN:        envOr("cqyd_POOLD_POSTGRES_DSN", "host=127.0.0.1 port=45432 user=cqyd password=cqyd_pool_change_me dbname=cqyd_pool sslmode=disable"),
		ConfigPath:         envOr("cqyd_POOLD_CONFIG", filepath.Join(baseDir, "configs", "pool.json")),
		ScrapeIntervalSecs: 15,
		K3sURL:             envOr("cqyd_POOLD_K3S_URL", ""),
		K3sToken:           envOr("cqyd_POOLD_K3S_TOKEN", ""),
		K3sInsecureSkipTLS: true,
		PoolID:             envOr("cqyd_POOL_ID", ""),
		PoolName:           envOr("cqyd_POOL_NAME", ""),
		Token:              envOr("cqyd_POOL_TOKEN", ""),
		UseTLS:             envBool("cqyd_POOLD_USE_TLS"),
		TLSCertFile:        envOr("cqyd_POOLD_TLS_CERT_FILE", ""),
		TLSKeyFile:         envOr("cqyd_POOLD_TLS_KEY_FILE", ""),
		InternalTLSListen:  envOr("cqyd_POOLD_INTERNAL_TLS_LISTEN", ":28444"),
		AgentUseTLS:        envBool("cqyd_POOLD_AGENT_USE_TLS"),
	}
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.AdminRoot, "admin-root", cfg.AdminRoot, "pool admin web root")
	fs.StringVar(&cfg.DashboardRoot, "dashboard-root", cfg.DashboardRoot, "pool dashboard web root")
	fs.StringVar(&cfg.ArtifactRoot, "artifact-root", cfg.ArtifactRoot, "artifact root")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "local data root")
	fs.StringVar(&cfg.BMCToolPath, "bmc-tool-path", cfg.BMCToolPath, "ipmitool executable path")
	fs.StringVar(&cfg.AuthUsername, "auth-username", cfg.AuthUsername, "web login username")
	fs.StringVar(&cfg.AuthPassword, "auth-password", cfg.AuthPassword, "web login password")
	fs.StringVar(&cfg.PostgresDSN, "postgres-dsn", cfg.PostgresDSN, "PostgreSQL DSN")
	fs.StringVar(&cfg.ConfigPath, "config", cfg.ConfigPath, "pool config path")
	_ = fs.Parse(os.Args[1:])

	fileCfg := cfg
	if err := loadJSON(cfg.ConfigPath, &fileCfg); err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	mergePoolConfig(&cfg, fileCfg)
	return cfg, nil
}

func LoadAgentConfig() (AgentConfig, error) {
	baseDir := executableDir()
	fs := flag.NewFlagSet("cqyd-agent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := AgentConfig{
		ListenAddr:        envOr("cqyd_AGENT_LISTEN", ":19090"),
		ConfigPath:        envOr("cqyd_AGENT_CONFIG", filepath.Join(baseDir, "configs", "agent.json")),
		UseTLS:            envBool("cqyd_AGENT_USE_TLS"),
		TLSCertFile:       envOr("cqyd_AGENT_TLS_CERT_FILE", ""),
		TLSKeyFile:        envOr("cqyd_AGENT_TLS_KEY_FILE", ""),
		InternalTLSListen: envOr("cqyd_AGENT_INTERNAL_TLS_LISTEN", ":28445"),
		Node: shared.NodeInfo{
			ID:      "node-local",
			Name:    "node-local",
			Address: "127.0.0.1:19090",
			Labels:  map[string]string{"env": "dev"},
			Profile: defaultProfile(),
		},
	}
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.ConfigPath, "config", cfg.ConfigPath, "agent config path")
	_ = fs.Parse(os.Args[1:])

	fileCfg := cfg
	if err := loadJSON(cfg.ConfigPath, &fileCfg); err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	mergeAgentConfig(&cfg, fileCfg)
	cfg.State = shared.LocalConfigState{LoadedAt: time.Now().UTC(), Path: cfg.ConfigPath}
	return cfg, nil
}

func MarketplaceAsServerConfig(cfg MarketplaceConfig) ServerConfig {
	return ServerConfig{
		ListenAddr:                  cfg.ListenAddr,
		AdminRoot:                   cfg.WebRoot,
		DashboardRoot:               cfg.WebRoot,
		DownloadRoot:                filepath.Join(cfg.DataDir, "downloads"),
		DataDir:                     cfg.DataDir,
		AuthUsername:                cfg.AuthUsername,
		AuthPassword:                cfg.AuthPassword,
		MarketplaceIntegrationToken: cfg.IntegrationToken,
		RetentionDays:               cfg.RetentionDays,
		PostgresDSN:                 cfg.PostgresDSN,
		ClickHouseURL:               cfg.ClickHouseURL,
		ClickHouseDB:                cfg.ClickHouseDB,
		ClickHouseUser:              cfg.ClickHouseUser,
		ClickHousePassword:          cfg.ClickHousePassword,
		ConfigPath:                  cfg.ConfigPath,
		UseTLS:                      cfg.UseTLS,
		TLSCertFile:                 cfg.TLSCertFile,
		TLSKeyFile:                  cfg.TLSKeyFile,
		InternalTLSListen:           cfg.InternalTLSListen,
	}
}

func defaultProfile() shared.CollectorProfile {
	return shared.DefaultCollectorProfile("default-linux", "default-linux", "Default Linux pull profile", 15)
}

func loadJSON(path string, out any) error {
	// #nosec G304 — config path is an administrative trust boundary set at deploy time.
	// Path traversal and symlink attacks require filesystem access that implies admin compromise.
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func mergeMarketplaceConfig(dst *MarketplaceConfig, src MarketplaceConfig) {
	if src.ListenAddr != "" {
		dst.ListenAddr = src.ListenAddr
	}
	if src.WebRoot != "" {
		dst.WebRoot = src.WebRoot
	}
	if src.DataDir != "" {
		dst.DataDir = src.DataDir
	}
	if src.AuthUsername != "" {
		dst.AuthUsername = src.AuthUsername
	}
	if src.AuthPassword != "" {
		dst.AuthPassword = src.AuthPassword
	}
	if src.IntegrationToken != "" {
		dst.IntegrationToken = src.IntegrationToken
	}
	if src.RetentionDays > 0 {
		dst.RetentionDays = src.RetentionDays
	}
	if src.PostgresDSN != "" {
		dst.PostgresDSN = src.PostgresDSN
	}
	if src.ClickHouseURL != "" {
		dst.ClickHouseURL = src.ClickHouseURL
	}
	if src.ClickHouseDB != "" {
		dst.ClickHouseDB = src.ClickHouseDB
	}
	if src.ClickHouseUser != "" {
		dst.ClickHouseUser = src.ClickHouseUser
	}
	if src.ClickHousePassword != "" {
		dst.ClickHousePassword = src.ClickHousePassword
	}
	if src.ConfigPath != "" {
		dst.ConfigPath = src.ConfigPath
	}
	if src.TLSCertFile != "" {
		dst.TLSCertFile = src.TLSCertFile
	}
	if src.TLSKeyFile != "" {
		dst.TLSKeyFile = src.TLSKeyFile
	}
	if src.InternalTLSListen != "" {
		dst.InternalTLSListen = src.InternalTLSListen
	}
	dst.UseTLS = dst.UseTLS || src.UseTLS
}

func overlayMarketplaceEnv(cfg *MarketplaceConfig) {
	if v := envAny("MARKETPLACE_LISTEN"); v != "" {
		cfg.ListenAddr = v
	}
	if v := envAny("MARKETPLACE_WEB_ROOT"); v != "" {
		cfg.WebRoot = v
	}
	if v := envAny("MARKETPLACE_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := envAny("MARKETPLACE_AUTH_USERNAME"); v != "" {
		cfg.AuthUsername = v
	}
	if v := envAny("MARKETPLACE_AUTH_PASSWORD"); v != "" {
		cfg.AuthPassword = v
	}
	if v := envAny("MARKETPLACE_INTEGRATION_TOKEN"); v != "" {
		cfg.IntegrationToken = v
	}
	if v, ok := envIntValue("MARKETPLACE_RETENTION_DAYS"); ok {
		cfg.RetentionDays = v
	}
	if v := envAny("MARKETPLACE_POSTGRES_DSN"); v != "" {
		cfg.PostgresDSN = v
	}
	if v := envAny("MARKETPLACE_CLICKHOUSE_URL"); v != "" {
		cfg.ClickHouseURL = v
	}
	if v := envAny("MARKETPLACE_CLICKHOUSE_DB"); v != "" {
		cfg.ClickHouseDB = v
	}
	if v := envAny("MARKETPLACE_CLICKHOUSE_USER"); v != "" {
		cfg.ClickHouseUser = v
	}
	if v := envAny("MARKETPLACE_CLICKHOUSE_PASSWORD"); v != "" {
		cfg.ClickHousePassword = v
	}
	if v := envAny("MARKETPLACE_CONFIG"); v != "" {
		cfg.ConfigPath = v
	}
	if v, ok := envBoolValue("MARKETPLACE_USE_TLS"); ok {
		cfg.UseTLS = v
	}
	if v := envAny("MARKETPLACE_TLS_CERT_FILE"); v != "" {
		cfg.TLSCertFile = v
	}
	if v := envAny("MARKETPLACE_TLS_KEY_FILE"); v != "" {
		cfg.TLSKeyFile = v
	}
	if v := envAny("MARKETPLACE_INTERNAL_TLS_LISTEN"); v != "" {
		cfg.InternalTLSListen = v
	}
}

func mergeServerConfig(dst *ServerConfig, src ServerConfig) {
	if src.ListenAddr != "" {
		dst.ListenAddr = src.ListenAddr
	}
	if src.AdminRoot != "" {
		dst.AdminRoot = src.AdminRoot
	}
	if src.DashboardRoot != "" {
		dst.DashboardRoot = src.DashboardRoot
	}
	if src.DownloadRoot != "" {
		dst.DownloadRoot = src.DownloadRoot
	}
	if src.DataDir != "" {
		dst.DataDir = src.DataDir
	}
	if src.AuthUsername != "" {
		dst.AuthUsername = src.AuthUsername
	}
	if src.AuthPassword != "" {
		dst.AuthPassword = src.AuthPassword
	}
	if src.RetentionDays > 0 {
		dst.RetentionDays = src.RetentionDays
	}
	if src.PostgresDSN != "" {
		dst.PostgresDSN = src.PostgresDSN
	}
	if src.ClickHouseURL != "" {
		dst.ClickHouseURL = src.ClickHouseURL
	}
	if src.ClickHouseDB != "" {
		dst.ClickHouseDB = src.ClickHouseDB
	}
	if src.ClickHouseUser != "" {
		dst.ClickHouseUser = src.ClickHouseUser
	}
	if src.ClickHousePassword != "" {
		dst.ClickHousePassword = src.ClickHousePassword
	}
	if src.ConfigPath != "" {
		dst.ConfigPath = src.ConfigPath
	}
	if src.MarketplaceEndpoint != "" {
		dst.MarketplaceEndpoint = src.MarketplaceEndpoint
	}
	if src.MarketplaceIntegrationToken != "" {
		dst.MarketplaceIntegrationToken = src.MarketplaceIntegrationToken
	}
	if src.CQYDGatewayEndpoint != "" {
		dst.CQYDGatewayEndpoint = src.CQYDGatewayEndpoint
	}
	if len(src.Pools) > 0 {
		dst.Pools = src.Pools
	}
}

func mergePoolConfig(dst *PoolConfig, src PoolConfig) {
	if src.ListenAddr != "" {
		dst.ListenAddr = src.ListenAddr
	}
	if src.AdminRoot != "" {
		dst.AdminRoot = src.AdminRoot
	}
	if src.DashboardRoot != "" {
		dst.DashboardRoot = src.DashboardRoot
	}
	if src.ArtifactRoot != "" {
		dst.ArtifactRoot = src.ArtifactRoot
	}
	if src.DataDir != "" {
		dst.DataDir = src.DataDir
	}
	if src.AuthUsername != "" {
		dst.AuthUsername = src.AuthUsername
	}
	if src.AuthPassword != "" {
		dst.AuthPassword = src.AuthPassword
	}
	if src.PostgresDSN != "" {
		dst.PostgresDSN = src.PostgresDSN
	}
	if src.ConfigPath != "" {
		dst.ConfigPath = src.ConfigPath
	}
	if src.PoolID != "" {
		dst.PoolID = src.PoolID
	}
	if src.PoolName != "" {
		dst.PoolName = src.PoolName
	}
	if src.ControllerID != "" {
		dst.ControllerID = src.ControllerID
	}
	if src.Token != "" {
		dst.Token = src.Token
	}
	if src.ScrapeIntervalSecs > 0 {
		dst.ScrapeIntervalSecs = src.ScrapeIntervalSecs
	}
	if src.K3sURL != "" {
		dst.K3sURL = src.K3sURL
	}
	if src.K3sToken != "" {
		dst.K3sToken = src.K3sToken
	}
	if len(src.Nodes) > 0 {
		dst.Nodes = src.Nodes
	}
}

func mergeAgentConfig(dst *AgentConfig, src AgentConfig) {
	if src.ListenAddr != "" {
		dst.ListenAddr = src.ListenAddr
	}
	if src.ConfigPath != "" {
		dst.ConfigPath = src.ConfigPath
	}
	if src.Node.ID != "" {
		dst.Node = src.Node
	}
}

func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envOrAny(fallback string, keys ...string) string {
	if v := envAny(keys...); v != "" {
		return v
	}
	return fallback
}

func envAny(keys ...string) string {
	for _, key := range keys {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return ""
}

func envBool(key string) bool {
	v := os.Getenv(key)
	return v == "1" || v == "true" || v == "yes"
}

func envBoolAny(keys ...string) bool {
	v, _ := envBoolValue(keys...)
	return v
}

func envBoolValue(keys ...string) (bool, bool) {
	for _, key := range keys {
		v := os.Getenv(key)
		if v == "" {
			continue
		}
		switch v {
		case "1", "true", "yes":
			return true, true
		case "0", "false", "no":
			return false, true
		}
	}
	return false, false
}

func envInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envIntAny(fallback int, keys ...string) int {
	if v, ok := envIntValue(keys...); ok {
		return v
	}
	return fallback
}

func envIntValue(keys ...string) (int, bool) {
	for _, key := range keys {
		v := os.Getenv(key)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err == nil {
			return n, true
		}
	}
	return 0, false
}
