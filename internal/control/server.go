package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"marketplace/internal/ai"
	"marketplace/internal/authz"
	"marketplace/internal/config"
	"marketplace/internal/serverdb"
	"marketplace/internal/shared"
	"marketplace/internal/tlsutil"
	"marketplace/internal/webauth"

	"golang.org/x/crypto/bcrypt"
)

type Server struct {
	cfg            config.ServerConfig
	httpClient     *http.Client
	longPollClient *http.Client
	store          *serverdb.Store
	tlsCfg         *tls.Config
	mktCache       marketplaceRuntimeCache

	mu       sync.RWMutex
	latest   map[string]shared.PoolScrapeResponse
	settings shared.ServerRuntimeSettings
	auth     *webauth.Manager
	enforcer *authz.Enforcer
}

type marketplaceCQYDPublishRequest struct {
	ServiceInstanceID string  `json:"service_instance_id"`
	ModelAlias        string  `json:"model_alias"`
	DisplayName       string  `json:"display_name"`
	PricePer1K        float64 `json:"price_per_1k"`
	CQYDGatewayURL    string  `json:"cqyd_gateway_url"`
	CQYDServiceKey    string  `json:"cqyd_service_key"`
}

type marketplaceCQYDUnpublishRequest struct {
	ModelID           string `json:"model_id"`
	ServiceInstanceID string `json:"service_instance_id,omitempty"`
}

func NewServer(cfg config.ServerConfig) (*Server, error) {
	store, err := serverdb.Open(cfg.PostgresDSN, cfg.ClickHouseURL, cfg.ClickHouseDB, cfg.ClickHouseUser, cfg.ClickHousePassword, cfg.RetentionDays)
	if err != nil {
		return nil, err
	}
	if err := store.EnsureRootUser(context.Background(), cfg.AuthUsername); err != nil {
		return nil, err
	}
	if err := store.EnsureManagedPools(context.Background(), managedPoolsFromConfig(cfg.Pools)); err != nil {
		return nil, err
	}
	if err := store.BackfillAIServiceTemplateImageReleaseIDs(context.Background()); err != nil {
		return nil, err
	}
	settings, err := store.EnsureRuntimeSettings(context.Background(), shared.ServerRuntimeSettings{
		ScrapeIntervalSecs:          20,
		RetentionDays:               cfg.RetentionDays,
		MarketplaceEndpoint:         strings.TrimRight(strings.TrimSpace(cfg.MarketplaceEndpoint), "/"),
		MarketplaceIntegrationToken: strings.TrimSpace(cfg.MarketplaceIntegrationToken),
		CQYDGatewayEndpoint:         strings.TrimRight(strings.TrimSpace(cfg.CQYDGatewayEndpoint), "/"),
	})
	if err != nil {
		return nil, err
	}
	latest, err := store.LoadPoolSnapshots(context.Background())
	if err != nil {
		return nil, err
	}
	enforcer, err := authz.NewEnforcer()
	if err != nil {
		return nil, fmt.Errorf("init enforcer: %w", err)
	}
	if err := enforcer.SeedBasePolicies(); err != nil {
		return nil, fmt.Errorf("seed policies: %w", err)
	}
	enforcer.AddRoleBinding(authz.SubjectFromSession(cfg.AuthUsername), "super_admin")

	var tlsCfg *tls.Config
	transport := &http.Transport{}
	if cfg.UseTLS {
		var tlsErr error
		tlsCfg, tlsErr = tlsutil.LoadOrGenerate(tlsutil.Config{
			CertFile: cfg.TLSCertFile,
			KeyFile:  cfg.TLSKeyFile,
			DataDir:  cfg.DataDir,
			Host:     listenHost(cfg.ListenAddr),
		})
		if tlsErr != nil {
			return nil, fmt.Errorf("init tls: %w", tlsErr)
		}
	}
	return &Server{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
		},
		longPollClient: &http.Client{
			Timeout:   24 * time.Hour,
			Transport: transport,
		},
		store:    store,
		tlsCfg:   tlsCfg,
		latest:   latest,
		settings: settings,
		enforcer: enforcer,
		auth: webauth.New(webauth.Config{
			ServiceName:    "cqyd 主控",
			Username:       cfg.AuthUsername,
			Password:       cfg.AuthPassword,
			CookieName:     "cqyd_server_session",
			LoginPath:      "/login",
			DefaultNextURL: "/admin/",
			SessionTTL:     12 * time.Hour,
		}),
	}, nil
}

func NewMarketplaceServer(cfg config.MarketplaceConfig) (*Server, error) {
	serverCfg := config.MarketplaceAsServerConfig(cfg)
	store, err := serverdb.OpenMarketplace(serverCfg.PostgresDSN, serverCfg.ClickHouseURL, serverCfg.ClickHouseDB, serverCfg.ClickHouseUser, serverCfg.ClickHousePassword, serverCfg.RetentionDays)
	if err != nil {
		return nil, err
	}
	if err := store.EnsureMarketplaceAdmin(context.Background(), serverCfg.AuthUsername, serverCfg.AuthPassword); err != nil {
		return nil, err
	}
	settings, err := store.EnsureRuntimeSettings(context.Background(), shared.ServerRuntimeSettings{
		ScrapeIntervalSecs: 20,
		RetentionDays:      serverCfg.RetentionDays,
	})
	if err != nil {
		return nil, err
	}
	enforcer, err := authz.NewEnforcer()
	if err != nil {
		return nil, fmt.Errorf("init enforcer: %w", err)
	}
	if err := enforcer.SeedBasePolicies(); err != nil {
		return nil, fmt.Errorf("seed policies: %w", err)
	}
	var tlsCfg *tls.Config
	transport := &http.Transport{}
	if serverCfg.UseTLS {
		var tlsErr error
		tlsCfg, tlsErr = tlsutil.LoadOrGenerate(tlsutil.Config{
			CertFile: serverCfg.TLSCertFile,
			KeyFile:  serverCfg.TLSKeyFile,
			DataDir:  serverCfg.DataDir,
			Host:     listenHost(serverCfg.ListenAddr),
		})
		if tlsErr != nil {
			return nil, fmt.Errorf("init tls: %w", tlsErr)
		}
	}
	return &Server{
		cfg: serverCfg,
		httpClient: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
		},
		longPollClient: &http.Client{
			Timeout:   24 * time.Hour,
			Transport: transport,
		},
		store:    store,
		tlsCfg:   tlsCfg,
		latest:   map[string]shared.PoolScrapeResponse{},
		settings: settings,
		enforcer: enforcer,
		auth: webauth.New(webauth.Config{
			ServiceName:    "Marketplace",
			Username:       serverCfg.AuthUsername,
			Password:       serverCfg.AuthPassword,
			CookieName:     "marketplace_admin_session",
			LoginPath:      "/login",
			DefaultNextURL: "/marketplace/",
			SessionTTL:     12 * time.Hour,
		}),
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	go s.scrapeLoop(ctx)              // #nosec G118 -- server lifecycle loop is tied to the process context.
	go s.resumeImageProgressLoop(ctx) // #nosec G118 -- startup recovery loop is tied to the process context.
	go s.resumeModelProgressLoop(ctx) // #nosec G118 -- startup recovery loop is tied to the process context.

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRoot)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/login", s.handleLoginPage)
	mux.HandleFunc("/api/auth/login", s.handleLoginAPI)
	mux.HandleFunc("/api/auth/logout", s.auth.HandleLogoutAPI)
	mux.HandleFunc("/api/auth/session", s.auth.HandleSessionAPI)
	mux.HandleFunc("/api/auth/roles", s.auth.API(s.handleAuthRoles))
	mux.HandleFunc("/v1/models", s.handleOpenAIModels)
	mux.HandleFunc("/v1/models/", s.handleOpenAIModelDetail)
	mux.HandleFunc("/v1/chat/completions", s.handleOpenAIChatCompletions)
	mux.HandleFunc("/v1/completions", s.handleOpenAICompletions)
	mux.HandleFunc("/v1/embeddings", s.handleOpenAIEmbeddings)
	mux.Handle("/admin/", s.auth.Page(noCacheStatic(http.StripPrefix("/admin/", http.FileServer(http.Dir(s.cfg.AdminRoot))))))
	mux.Handle("/dashboard/", s.auth.Page(noCacheStatic(http.StripPrefix("/dashboard/", http.FileServer(http.Dir(s.cfg.DashboardRoot))))))
	mux.Handle("/workspace/", s.auth.Page(noCacheStatic(http.StripPrefix("/workspace/", http.FileServer(http.Dir(s.cfg.AdminRoot+"/../workspace"))))))
	mux.Handle("/downloads/", s.auth.Page(http.StripPrefix("/downloads/", http.FileServer(http.Dir(s.cfg.DownloadRoot)))))

	mux.HandleFunc("/api/admin/summary", s.auth.API(s.handleAdminSummary))
	mux.HandleFunc("/api/admin/settings", s.auth.API(s.handleAdminSettings))
	mux.HandleFunc("/api/admin/env-file", s.auth.API(s.handleAdminEnvFile))
	mux.HandleFunc("/api/admin/pools", s.auth.API(s.handleAdminPools))
	mux.HandleFunc("/api/admin/pools/", s.auth.API(s.handleAdminPoolDetail))
	mux.HandleFunc("/api/admin/enroll/pools", s.auth.API(s.handleAdminPoolEnroll))
	mux.HandleFunc("/api/admin/install-packages", s.auth.API(s.handleInstallPackages))
	mux.HandleFunc("/api/enroll/pool", s.handlePoolEnroll)
	mux.HandleFunc("/api/pools/task-result", s.handlePoolTaskResult)

	// Stage 5.0a: tenant/project management
	mux.HandleFunc("/api/admin/tenants", s.auth.API(s.handleAdminTenants))
	mux.HandleFunc("/api/admin/tenants/", s.auth.API(s.handleAdminTenantByID))
	mux.HandleFunc("/api/admin/projects", s.auth.API(s.handleAdminProjects))
	mux.HandleFunc("/api/admin/projects/", s.auth.API(s.handleAdminProjectByID))

	// Stage 5.1a: user/role/audit management (protected by Casbin)
	mux.HandleFunc("/api/admin/users", s.authzAPI(s.handleAdminUsers, "resource:user", "write"))
	mux.HandleFunc("/api/admin/users/", s.authzAPI(s.handleAdminUserByID, "resource:user", "write"))
	mux.HandleFunc("/api/admin/roles", s.authzAPI(s.handleAdminRoles, "resource:role", "write"))
	mux.HandleFunc("/api/admin/roles/", s.authzAPI(s.handleAdminRoleByID, "resource:role", "write"))
	mux.HandleFunc("/api/admin/audit-events", s.authzAPI(s.handleAdminAuditEvents, "resource:audit_log", "read"))
	mux.HandleFunc("/api/admin/operation-logs", s.authzAPI(s.handleAdminOperationLogs, "resource:audit_log", "read"))
	mux.HandleFunc("/api/admin/diagnostics", s.auth.API(s.handleAdminDiagnostics))
	mux.HandleFunc("/api/admin/connections", s.auth.API(s.handleAdminConnections))
	mux.HandleFunc("/api/admin/policies", s.auth.API(s.handleAdminPolicies))
	mux.HandleFunc("/api/auth/oidc/callback", s.handleOIDCCallback)
	mux.HandleFunc("/api/admin/restart", s.auth.API(s.handleAdminRestart))
	mux.HandleFunc("/api/admin/api-keys", s.auth.API(s.handleAdminAPIKeys))

	// quotas + workloads
	mux.HandleFunc("/api/admin/quotas", s.auth.API(s.handleAdminQuotas))
	mux.HandleFunc("/api/admin/quotas/", s.auth.API(s.handleAdminQuotaByID))
	mux.HandleFunc("/api/admin/workloads", s.auth.API(s.handleAdminWorkloads))
	mux.HandleFunc("/api/admin/organizations", s.auth.API(s.handleAdminOrganizations))
	mux.HandleFunc("/api/admin/organizations/", s.auth.API(s.handleAdminOrganizationByID))
	mux.HandleFunc("/api/admin/pool-grants", s.auth.API(s.handleAdminPoolGrants))
	mux.HandleFunc("/api/admin/compute-classes", s.auth.API(s.handleAdminComputeClasses))
	mux.HandleFunc("/api/admin/project-spaces", s.auth.API(s.handleProjectSpaces))
	mux.HandleFunc("/api/admin/project-spaces/", s.auth.API(s.handleProjectSpaceByID))
	mux.HandleFunc("/api/admin/compute-classes/", s.auth.API(s.handleAdminComputeClassByID))
	mux.HandleFunc("/api/admin/ai/model-releases", s.auth.API(s.handleAdminAIModelReleases))
	mux.HandleFunc("/api/admin/ai/model-releases/", s.auth.API(s.handleAdminAIModelReleaseByID))
	mux.HandleFunc("/api/admin/ai/templates", s.auth.API(s.handleAdminAIServiceTemplates))
	mux.HandleFunc("/api/admin/ai/templates/", s.auth.API(s.handleAdminAITemplateByID))
	mux.HandleFunc("/api/admin/ai/gateway-services", s.auth.API(s.handleAdminAIGatewayServices))
	mux.HandleFunc("/api/admin/ai/services", s.auth.API(s.handleAdminAIServices))
	mux.HandleFunc("/api/admin/ai/services/", s.auth.API(s.handleAdminAIServiceDetail))
	mux.HandleFunc("/api/admin/ai/usage", s.auth.API(s.handleAdminAIUsage))
	mux.HandleFunc("/api/admin/ai/organization-quotas", s.auth.API(s.handleAdminAIOrganizationQuotas))
	mux.HandleFunc("/api/admin/ai/deploy-specs", s.auth.API(s.handleAIDeploySpec))
	mux.HandleFunc("/api/admin/ai/deployments", s.auth.API(s.handleAIDeployments))
	mux.HandleFunc("/api/admin/marketplace/status", s.auth.API(s.handleAdminMarketplaceStatus))
	mux.HandleFunc("/api/admin/marketplace/publish", s.auth.API(s.handleAdminMarketplacePublish))
	mux.HandleFunc("/api/admin/marketplace/published", s.auth.API(s.handleAdminMarketplacePublished))
	mux.HandleFunc("/api/admin/marketplace/unpublish", s.auth.API(s.handleAdminMarketplaceUnpublish))
	mux.HandleFunc("/api/workspace/context", s.auth.API(s.handleWorkspaceContext))
	mux.HandleFunc("/api/workspace/resource-password", s.auth.API(s.handleWorkspaceResourcePassword))
	mux.HandleFunc("/api/workspace/storage-quota", s.auth.API(s.handleWorkspaceStorageQuota))
	mux.HandleFunc("/api/workspace/model-releases/upload-session", s.auth.API(s.handleWorkspaceModelUploadSession))
	mux.HandleFunc("/api/workspace/model-releases/import-url", s.auth.API(s.handleWorkspaceModelImportURL))
	mux.HandleFunc("/api/workspace/model-releases/", s.auth.API(s.handleWorkspaceModelReleaseDetail))
	mux.HandleFunc("/api/workspace/images", s.auth.API(s.handleWorkspaceImages))
	mux.HandleFunc("/api/workspace/images/", s.auth.API(s.handleWorkspaceImageDetail))
	mux.HandleFunc("/api/workspace/startup-scripts", s.auth.API(s.handleWorkspaceStartupScripts))
	mux.HandleFunc("/api/workspace/startup-scripts/", s.auth.API(s.handleWorkspaceStartupScriptDetail))
	mux.HandleFunc("/api/workspace/model-square", s.auth.API(s.handleWorkspaceModelSquare))
	mux.HandleFunc("/api/workspace/model-square/", s.auth.API(s.handleWorkspaceModelSquareDetail))
	mux.HandleFunc("/api/workspace/registry-info", s.auth.API(s.handleWorkspaceRegistryInfo))
	mux.HandleFunc("/api/workspace/storage-usage", s.auth.API(s.handleWorkspaceStorageUsage))
	mux.HandleFunc("/api/workspace/deployment-preflight", s.auth.API(s.handleWorkspaceDeploymentPreflight))
	mux.HandleFunc("/api/workspace/services", s.auth.API(s.handleWorkspaceServices))
	mux.HandleFunc("/api/workspace/services/", s.auth.API(s.handleWorkspaceServiceDetail))

	mux.HandleFunc("/api/dashboard/pools", s.auth.API(s.handleDashboardPools))
	mux.HandleFunc("/api/dashboard/pools/", s.auth.API(s.handleDashboardPoolOverview))

	server := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           securityHeadersMiddleware(s.withOperationLogging(mux)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() { // #nosec G118 -- shutdown watcher is tied to the process context, not a request.
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		debug.FreeOSMemory()
		if err := server.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(os.Stderr, "server shutdown: %v\n", err)
		}
	}()

	if s.cfg.UseTLS && s.tlsCfg != nil {
		tlsServer := &http.Server{
			Addr:              s.cfg.InternalTLSListen,
			Handler:           securityHeadersMiddleware(s.withOperationLogging(mux)),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    1 << 20,
			TLSConfig:         s.tlsCfg,
		}
		go func() {
			if err := tlsServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				fmt.Fprintf(os.Stderr, "tls serve: %v\n", err)
			}
		}()
	}
	return server.ListenAndServe()
}

func (s *Server) RunMarketplace(ctx context.Context, webRoot string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleMarketplaceRoot)
	mux.HandleFunc("/api/health", s.handleMarketplaceHealth)
	s.registerMarketplaceOpenAIRoutes(mux)
	s.registerMarketplaceStatic(mux, webRoot)
	s.registerMarketplaceAPIRoutes(mux)
	s.registerMarketplaceIntegrationRoutes(mux)

	server := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           securityHeadersMiddleware(s.withOperationLogging(s.marketplaceBodyLimitMiddleware(mux))),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() { // #nosec G118 -- marketplace shutdown watcher is tied to the process context, not a request.
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		debug.FreeOSMemory()
		if err := server.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(os.Stderr, "marketplace server shutdown: %v\n", err)
		}
	}()

	if s.cfg.UseTLS && s.tlsCfg != nil {
		tlsServer := &http.Server{
			Addr:              s.cfg.InternalTLSListen,
			Handler:           securityHeadersMiddleware(s.withOperationLogging(s.marketplaceBodyLimitMiddleware(mux))),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    1 << 20,
			TLSConfig:         s.tlsCfg,
		}
		go func() {
			if err := tlsServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				fmt.Fprintf(os.Stderr, "marketplace tls serve: %v\n", err)
			}
		}()
	}
	return server.ListenAndServe()
}

func (s *Server) registerMarketplaceStatic(mux *http.ServeMux, webRoot string) {
	mux.Handle("/marketplace/", marketplaceStaticCache(http.StripPrefix("/marketplace/", http.FileServer(http.Dir(webRoot)))))
}

func (s *Server) registerMarketplaceOpenAIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/models", s.handleMarketplaceOpenAIModels)
	mux.HandleFunc("/v1/models/", s.handleMarketplaceOpenAIModelDetail)
	mux.HandleFunc("/v1/chat/completions", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/completions", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/embeddings", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/responses", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/images/", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/audio/", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/rerank", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/reranks", s.handleMarketplaceOpenAIProxy)
	mux.HandleFunc("/v1/ws", s.handleMarketplaceWebSocket)
}

func (s *Server) registerMarketplaceAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/marketplace/auth/login", s.handleMarketplaceLogin)
	mux.HandleFunc("/api/marketplace/auth/logout", s.handleMarketplaceLogout)
	mux.HandleFunc("/api/marketplace/auth/session", s.handleMarketplaceSession)
	mux.HandleFunc("/api/marketplace/auth/register", s.handleMarketplaceRegister)
	mux.HandleFunc("/api/marketplace/auth/profile", s.authMktAPI(s.handleMarketplaceProfile))
	mux.HandleFunc("/api/marketplace/auth/password", s.authMktAPI(s.handleMarketplacePassword))
	mux.HandleFunc("/api/marketplace/public-settings", s.handleMarketplacePublicSettings)
	mux.HandleFunc("/api/marketplace/models", s.authMktAPI(s.handleMarketplaceModels))
	mux.HandleFunc("/api/marketplace/models/export", s.authMktAdmin(s.handleMarketplaceModelExport))
	mux.HandleFunc("/api/marketplace/models/import", s.authMktAdmin(s.handleMarketplaceModelImport))
	mux.HandleFunc("/api/marketplace/models/mapping-test", s.authMktAdmin(s.handleMarketplaceModelMappingTest))
	mux.HandleFunc("/api/marketplace/models/batch", s.authMktAdmin(s.handleMarketplaceModelBatch))
	mux.HandleFunc("/api/marketplace/models/", s.authMktAPI(s.handleMarketplaceModelByID))
	mux.HandleFunc("/api/marketplace/keys", s.authMktAPI(s.handleMarketplaceKeys))
	mux.HandleFunc("/api/marketplace/keys/", s.authMktAPI(s.handleMarketplaceKeyByID))
	mux.HandleFunc("/api/marketplace/usage", s.authMktAPI(s.handleMarketplaceUsage))
	mux.HandleFunc("/api/marketplace/request-logs", s.authMktAPI(s.handleMarketplaceRequestLogs))
	mux.HandleFunc("/api/marketplace/audit-events", s.authMktAdmin(s.handleMarketplaceAuditEvents))
	mux.HandleFunc("/api/marketplace/risk-settings", s.authMktAdmin(s.handleMarketplaceRiskSettings))

	mux.HandleFunc("/api/marketplace/risk/ip-bans", s.authMktAdmin(s.handleMarketplaceIPBans))
	mux.HandleFunc("/api/marketplace/system-options", s.authMktAdmin(s.handleMarketplaceSystemOptions))
	mux.HandleFunc("/api/marketplace/system-options/", s.authMktAdmin(s.handleMarketplaceSystemOptions))
	mux.HandleFunc("/api/marketplace/system-settings", s.authMktAdmin(s.handleMarketplaceSystemSettings))
	mux.HandleFunc("/api/marketplace/registration", s.authMktAdmin(s.handleMarketplaceRegistration))
	mux.HandleFunc("/api/marketplace/invites", s.authMktAdmin(s.handleMarketplaceInvites))
	mux.HandleFunc("/api/marketplace/invites/", s.authMktAdmin(s.handleMarketplaceInviteByID))
	mux.HandleFunc("/api/marketplace/users", s.authMktAdmin(s.handleMarketplaceUsers))
	mux.HandleFunc("/api/marketplace/users/", s.authMktAdmin(s.handleMarketplaceUserByID))
	mux.HandleFunc("/api/marketplace/providers", s.authMktAdmin(s.handleMarketplaceProviders))
	mux.HandleFunc("/api/marketplace/providers/", s.authMktAdmin(s.handleMarketplaceProviderByID))
	mux.HandleFunc("/api/marketplace/stats", s.authMktAPI(s.handleMarketplaceStats))
	mux.HandleFunc("/api/marketplace/playground/run", s.authMktAPI(s.handleMarketplacePlaygroundRun))
	mux.HandleFunc("/api/marketplace/channels", s.authMktAdmin(s.handleMarketplaceChannels))
	mux.HandleFunc("/api/marketplace/channels/export", s.authMktAdmin(s.handleMarketplaceChannelExport))
	mux.HandleFunc("/api/marketplace/channels/import", s.authMktAdmin(s.handleMarketplaceChannelImport))
	mux.HandleFunc("/api/marketplace/channels/batch", s.authMktAdmin(s.handleMarketplaceChannelBatch))
	mux.HandleFunc("/api/marketplace/channels/batch-check", s.authMktAdmin(s.handleMarketplaceChannelBatchCheck))
	mux.HandleFunc("/api/marketplace/channels/sync-models", s.authMktAdmin(s.handleMarketplaceChannelSyncModels))
	mux.HandleFunc("/api/marketplace/channels/", s.authMktAdmin(s.handleMarketplaceChannelByID))
	mux.HandleFunc("/api/marketplace/channels/check", s.authMktAdmin(s.handleMarketplaceChannelCheck))
	mux.HandleFunc("/api/marketplace/channels/fetch-models", s.authMktAdmin(s.handleMarketplaceChannelFetchModels))
	mux.HandleFunc("/api/marketplace/user-groups", s.authMktAPI(s.handleMarketplaceUserGroups))
	mux.HandleFunc("/api/marketplace/user-groups/", s.authMktAdmin(s.handleMarketplaceUserGroupByID))
	mux.HandleFunc("/api/marketplace/rate-groups", s.authMktAPI(s.handleMarketplaceRateGroups))
	mux.HandleFunc("/api/marketplace/rate-groups/", s.authMktAdmin(s.handleMarketplaceRateGroupByID))
	mux.HandleFunc("/api/marketplace/quotas", s.authMktAdmin(s.handleMarketplaceQuotas))
	mux.HandleFunc("/api/marketplace/quotas/", s.authMktAdmin(s.handleMarketplaceQuotaByID))
	mux.HandleFunc("/api/marketplace/bills", s.authMktAPI(s.handleMarketplaceBills))
	mux.HandleFunc("/api/marketplace/recharge/plans", s.authMktAPI(s.handleMarketplaceRechargePlans))
	mux.HandleFunc("/api/marketplace/recharge/orders", s.authMktAPI(s.handleMarketplaceRechargeOrders))
	mux.HandleFunc("/api/marketplace/recharge/orders/", s.authMktAPI(s.handleMarketplaceRechargeOrderByID))
	mux.HandleFunc("/api/marketplace/recharge/callback", s.handleMarketplaceRechargeCallback)
	mux.HandleFunc("/api/marketplace/redeem-codes", s.authMktAPI(s.handleMarketplaceRedeemCodes))
	mux.HandleFunc("/api/marketplace/stats/revenue", s.authMktAdmin(s.handleMarketplaceRevenueStats))
	mux.HandleFunc("/api/marketplace/models/update", s.authMktAdmin(s.handleMarketplaceModelUpdate))
}

func (s *Server) registerMarketplaceIntegrationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/integrations/cqyd/publish", s.handleMarketplaceCQYDPublish)
	mux.HandleFunc("/api/integrations/cqyd/published", s.handleMarketplaceCQYDPublished)
	mux.HandleFunc("/api/integrations/cqyd/unpublish", s.handleMarketplaceCQYDUnpublish)
}

func (s *Server) handleMarketplaceRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/marketplace/", http.StatusFound)
}

func (s *Server) handleMarketplaceHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"status": "ok", "role": "marketplace"})
}

func noCacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		next.ServeHTTP(w, r)
	})
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func marketplaceStaticCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimSpace(r.URL.Path)
		if path == "" || strings.HasSuffix(path, "/") || strings.HasSuffix(strings.ToLower(path), ".html") {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) scrapeLoop(ctx context.Context) {
	s.scrapeAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(maxInt(s.currentSettings().ScrapeIntervalSecs, 5)) * time.Second):
			s.scrapeAll(ctx)
		}
	}
}

func (s *Server) scrapeAll(ctx context.Context) {
	next := map[string]shared.PoolScrapeResponse{}
	pools, err := s.store.ListManagedPools(ctx)
	if err != nil {
		return
	}
	settings := s.currentSettings()
	for _, managed := range pools {
		if strings.TrimSpace(managed.Endpoint) == "" {
			continue
		}
		pool := poolTargetFromManaged(managed)
		response, err := s.fetchPoolScrape(ctx, pool)
		if err != nil {
			next[pool.ID] = shared.PoolScrapeResponse{
				PoolID:     pool.ID,
				PoolName:   pool.Name,
				ScrapedAt:  time.Now().UTC(),
				Controller: pool.Controller,
				Status:     err.Error(),
			}
			continue
		}
		next[pool.ID] = response
		_ = s.store.SavePoolSnapshot(ctx, response)
		_ = s.store.InsertSamples(ctx, response.AllSamples)
	}
	retention := time.Duration(maxInt(settings.RetentionDays, 1)) * 24 * time.Hour
	_ = s.store.Compact(ctx, retention)
	s.mu.Lock()
	s.latest = next
	s.mu.Unlock()
}

func (s *Server) fetchPoolScrape(ctx context.Context, pool config.PoolTarget) (shared.PoolScrapeResponse, error) {
	var out shared.PoolScrapeResponse
	baseEndpoint := s.normalizePoolEndpoint(pool.Endpoint)
	endpoint := strings.TrimRight(baseEndpoint, "/") + "/pool/scrape"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return out, fmt.Errorf("pool %s status %d", pool.ID, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func (s *Server) precacheModel(ctx context.Context, model shared.AIModelRelease, poolID string) {
	pool, err := s.store.GetManagedPool(context.Background(), poolID)
	if err != nil {
		return
	}
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache-model"
	body, _ := json.Marshal(map[string]string{
		"model_alias":      model.Name,
		"model_release_id": model.ID,
		"source_uri":       model.SourceURI,
		"download_mode":    model.DownloadMode,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), model.ID, "failed", "pool cache request invalid: "+err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), model.ID, "failed", "pool cache request failed: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), model.ID, "failed", fmt.Sprintf("pool cache status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody))))
	}
}

func (s *Server) precacheImage(ctx context.Context, poolID, image, templateName, imageReleaseID string) {
	pool, err := s.store.GetManagedPool(context.Background(), poolID)
	if err != nil {
		return
	}
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/pull-image"
	body, _ := json.Marshal(map[string]string{"image": image, "template_name": templateName, "image_release_id": imageReleaseID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "failed:precache: invalid pool endpoint: "+err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "failed:precache: "+err.Error())
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "failed:poold returned "+strconv.Itoa(resp.StatusCode))
		return
	}
	go s.pollImageProgress(context.Background(), templateName, image, pool) // #nosec G118 -- image pull progress must continue after the triggering request returns.
}

func imageProgressAlias(templateName, imageRef string) string {
	registry, repo, reference := normalizeDockerImageRef(imageRef)
	image := strings.TrimSpace(imageRef)
	if strings.TrimSpace(repo) != "" {
		if strings.TrimSpace(registry) == "" {
			registry = "docker.io"
		}
		if strings.TrimSpace(reference) == "" {
			reference = "latest"
		}
		image = registry + "/" + repo + ":" + reference
	}
	if strings.TrimSpace(image) == "" {
		image = strings.TrimSpace(templateName)
	}
	return "image:" + image
}

func (s *Server) pollImageProgress(ctx context.Context, templateName, image string, pool shared.ManagedPool) {
	alias := imageProgressAlias(templateName, image)
	progURL := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/model-progress?alias=" + url.QueryEscape(alias)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	totalEstimate := estimateRegistryImageSize(image)
	var lastBytes int64
	var lastAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, progURL, nil)
		if err != nil {
			s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "failed:progress endpoint invalid: "+err.Error())
			return
		}
		req.Header.Set("X-Cqyd-Token", pool.Token)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			continue
		}
		var prog struct {
			Status     string `json:"status"`
			Phase      string `json:"phase"`
			Message    string `json:"message"`
			Downloaded int64  `json:"downloaded_bytes"`
			Total      int64  `json:"total_bytes"`
			Speed      int64  `json:"speed_bytes_per_sec"`
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		json.Unmarshal(body, &prog)
		if prog.Status == "completed" {
			s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "ready")
			return
		}
		if prog.Status == "failed" {
			s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, "failed:"+prog.Message)
			return
		}
		if prog.Total <= 0 && totalEstimate > 0 {
			prog.Total = totalEstimate
		}
		if prog.Speed <= 0 && prog.Downloaded > 0 {
			now := time.Now()
			if !lastAt.IsZero() && prog.Downloaded > lastBytes {
				elapsed := now.Sub(lastAt).Seconds()
				if elapsed > 0.5 {
					prog.Speed = int64(float64(prog.Downloaded-lastBytes) / elapsed)
				}
			}
			lastBytes = prog.Downloaded
			lastAt = now
		}
		msg := prog.Message
		// Build rich status: "pulling:已下载 X / 总量 · 速度"
		extra := ""
		if prog.Downloaded > 0 {
			extra = fmtBytes(prog.Downloaded)
			if prog.Total > 0 {
				extra = fmt.Sprintf("%s / %s", fmtBytes(prog.Downloaded), fmtBytes(prog.Total))
			}
			if prog.Speed > 0 {
				extra = fmt.Sprintf("%s · %s/s", extra, fmtBytes(prog.Speed))
			}
		}
		status := "pulling:" + extra
		if msg != "" && extra != "" {
			status = "pulling:" + extra + " | " + msg
		}
		s.store.UpdateAIServiceTemplatePullStatus(context.Background(), templateName, status)
	}
}

func (s *Server) resumeImageProgressLoop(ctx context.Context) {
	templates, err := s.store.ListAIServiceTemplates(ctx)
	if err != nil {
		return
	}
	for _, template := range templates {
		if !strings.HasPrefix(strings.TrimSpace(template.PullStatus), "pulling:") || strings.TrimSpace(template.PoolID) == "" {
			continue
		}
		pool, err := s.store.GetManagedPool(ctx, template.PoolID)
		if err != nil {
			continue
		}
		go s.pollImageProgress(context.Background(), template.Name, template.Image, pool) // #nosec G118 -- resumed image pull progress is a background recovery task.
	}
}

func (s *Server) resumeModelProgressLoop(ctx context.Context) {
	models, err := s.store.ListAIModelReleases(ctx)
	if err != nil {
		return
	}
	for _, model := range models {
		if strings.ToLower(strings.TrimSpace(model.Status)) != "downloading" || strings.TrimSpace(model.PoolID) == "" {
			continue
		}
		pool, err := s.store.GetManagedPool(ctx, model.PoolID)
		if err != nil {
			continue
		}
		alias := strings.TrimSpace(model.Name)
		modelID := strings.TrimSpace(model.ID)
		go s.pollModelProgress(context.Background(), modelID, alias, pool) // #nosec G118 -- resumed model pull progress is a background recovery task.
	}
}

func estimateRegistryImageSize(imageRef string) int64 {
	registry, repo, reference := normalizeDockerImageRef(imageRef)
	if repo == "" || reference == "" {
		return 0
	}
	if registry != "" && registry != "docker.io" && registry != "index.docker.io" && registry != "registry-1.docker.io" {
		return 0
	}
	tokenURL := "https://auth.docker.io/token?service=registry.docker.io&scope=repository:" + url.QueryEscape(repo) + ":pull"
	client := &http.Client{Timeout: 12 * time.Second}
	tokenReq, err := http.NewRequest(http.MethodGet, tokenURL, nil)
	if err != nil {
		return 0
	}
	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return 0
	}
	var tokenBody struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(io.LimitReader(tokenResp.Body, 1<<20)).Decode(&tokenBody)
	tokenResp.Body.Close()
	if tokenBody.Token == "" {
		return 0
	}
	return fetchDockerManifestSize(client, repo, reference, tokenBody.Token, 0)
}

func normalizeDockerImageRef(imageRef string) (registry, repo, reference string) {
	imageRef = strings.TrimSpace(imageRef)
	if imageRef == "" {
		return "", "", ""
	}
	reference = "latest"
	if at := strings.LastIndex(imageRef, "@"); at > 0 {
		reference = imageRef[at+1:]
		imageRef = imageRef[:at]
	} else if colon := strings.LastIndex(imageRef, ":"); colon > strings.LastIndex(imageRef, "/") {
		reference = imageRef[colon+1:]
		imageRef = imageRef[:colon]
	}
	parts := strings.Split(imageRef, "/")
	if len(parts) == 1 {
		return "docker.io", "library/" + parts[0], reference
	}
	if strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost" {
		registry = parts[0]
		repo = strings.Join(parts[1:], "/")
		if registry == "index.docker.io" || registry == "registry-1.docker.io" {
			registry = "docker.io"
		}
		if registry == "docker.io" && !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
		return registry, repo, reference
	}
	return "docker.io", strings.Join(parts, "/"), reference
}

func fetchDockerManifestSize(client *http.Client, repo, reference, token string, depth int) int64 {
	if depth > 2 {
		return 0
	}
	manifestURL := "https://registry-1.docker.io/v2/" + repo + "/manifests/" + reference
	req, err := http.NewRequest(http.MethodGet, manifestURL, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.index.v1+json",
	}, ", "))
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var manifest struct {
		MediaType string `json:"mediaType"`
		Config    struct {
			Size int64 `json:"size"`
		} `json:"config"`
		Layers []struct {
			Size int64 `json:"size"`
		} `json:"layers"`
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&manifest); err != nil {
		return 0
	}
	if len(manifest.Layers) > 0 || manifest.Config.Size > 0 {
		total := manifest.Config.Size
		for _, layer := range manifest.Layers {
			total += layer.Size
		}
		return total
	}
	var maxTotal int64
	for _, item := range manifest.Manifests {
		if item.Platform.OS != "" && item.Platform.OS != "linux" {
			continue
		}
		total := fetchDockerManifestSize(client, repo, item.Digest, token, depth+1)
		if total > maxTotal {
			maxTotal = total
		}
	}
	return maxTotal
}

func (s *Server) queryPodStatus(ctx context.Context, poolID string, spec shared.AIServiceDeploySpec) (map[string]any, error) {
	pool, err := s.store.GetManagedPool(ctx, poolID)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") +
		fmt.Sprintf("/pool/pod-status?namespace=%s&deployment=%s", url.QueryEscape(spec.Namespace), url.QueryEscape(spec.K8sDeploymentName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("poold status %d", resp.StatusCode)
	}
	var ps struct {
		Phase     string `json:"phase"`
		Message   string `json:"message"`
		Ready     bool   `json:"ready"`
		Available int    `json:"available"`
		Replicas  int    `json:"replicas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ps); err != nil {
		return nil, err
	}
	return map[string]any{
		"phase": ps.Phase, "message": ps.Message,
		"ready": ps.Ready, "available": ps.Available, "replicas": ps.Replicas,
	}, nil
}

func (s *Server) fetchPoolModelCache(ctx context.Context, pool config.PoolTarget) ([]shared.PoolModelCacheEntry, error) {
	baseEndpoint := s.normalizePoolEndpoint(pool.Endpoint)
	endpoint := strings.TrimRight(baseEndpoint, "/") + "/pool/model-cache"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool %s status %d: %s", pool.ID, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []shared.PoolModelCacheEntry
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) fetchPoolCacheInventory(ctx context.Context, pool config.PoolTarget) (shared.PoolCacheInventory, error) {
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache-inventory"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return shared.PoolCacheInventory{}, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return shared.PoolCacheInventory{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return shared.PoolCacheInventory{}, fmt.Errorf("pool %s status %d: %s", pool.ID, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out shared.PoolCacheInventory
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return shared.PoolCacheInventory{}, err
	}
	return out, nil
}

func filterCacheInventoryForAssets(inv shared.PoolCacheInventory, models []shared.AIModelRelease, templates []shared.AIServiceTemplate, poolID string) shared.PoolCacheInventory {
	modelIDs := map[string]struct{}{}
	for _, model := range models {
		if strings.TrimSpace(model.ID) == "" {
			continue
		}
		if assetBelongsToPool(model.PoolID, poolID) {
			modelIDs[strings.TrimSpace(model.ID)] = struct{}{}
		}
	}
	imageIDs := map[string]struct{}{}
	imageNames := map[string]string{}
	imageRefs := map[string]string{}
	imageDigests := map[string]string{}
	for _, template := range templates {
		if !assetBelongsToPool(template.PoolID, poolID) || strings.TrimSpace(template.Image) == "" {
			continue
		}
		id := strings.TrimSpace(template.ImageReleaseID)
		if id == "" {
			id = stableControlImageReleaseID(template.Image, template.ImageDigest)
		}
		if id != "" {
			imageIDs[id] = struct{}{}
			if name := strings.TrimSpace(template.Name); name != "" {
				imageNames[id] = name
			}
		}
		if ref := canonicalControlDockerImageRef(template.Image); ref != "" {
			imageRefs[ref] = id
		}
		if digest := strings.TrimSpace(template.ImageDigest); digest != "" {
			imageDigests[digest] = id
		}
	}
	inv.Models = filterModelCacheEntries(inv.Models, modelIDs)
	inv.Images = filterImageCacheEntries(inv.Images, imageIDs, imageNames, imageRefs, imageDigests)
	for i := range inv.Nodes {
		inv.Nodes[i].Models = filterNodeModelCacheEntries(inv.Nodes[i].Models, modelIDs)
		inv.Nodes[i].Images = filterImageCacheEntries(inv.Nodes[i].Images, imageIDs, imageNames, imageRefs, imageDigests)
	}
	return inv
}

func assetBelongsToPool(assetPoolID, poolID string) bool {
	assetPoolID = strings.TrimSpace(assetPoolID)
	return assetPoolID == "" || assetPoolID == strings.TrimSpace(poolID)
}

func filterModelCacheEntries(items []shared.PoolModelCacheEntry, modelIDs map[string]struct{}) []shared.PoolModelCacheEntry {
	byID := map[string]shared.PoolModelCacheEntry{}
	order := []string{}
	for _, item := range items {
		id := strings.TrimSpace(item.ModelReleaseID)
		if id == "" {
			continue
		}
		if _, ok := modelIDs[id]; !ok {
			continue
		}
		if _, ok := byID[id]; !ok {
			order = append(order, id)
		}
		byID[id] = betterPoolModelCacheEntry(byID[id], item)
	}
	out := make([]shared.PoolModelCacheEntry, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func filterNodeModelCacheEntries(items []shared.NodeModelCacheEntry, modelIDs map[string]struct{}) []shared.NodeModelCacheEntry {
	byID := map[string]shared.NodeModelCacheEntry{}
	order := []string{}
	for _, item := range items {
		id := strings.TrimSpace(item.ModelReleaseID)
		if id == "" {
			continue
		}
		if _, ok := modelIDs[id]; !ok {
			continue
		}
		if _, ok := byID[id]; !ok {
			order = append(order, id)
		}
		byID[id] = betterNodeModelCacheEntry(byID[id], item)
	}
	out := make([]shared.NodeModelCacheEntry, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func betterPoolModelCacheEntry(current, candidate shared.PoolModelCacheEntry) shared.PoolModelCacheEntry {
	if strings.TrimSpace(current.ModelReleaseID) == "" {
		return candidate
	}
	if statusRank(candidate.Status) > statusRank(current.Status) {
		return candidate
	}
	if statusRank(candidate.Status) == statusRank(current.Status) && candidate.UpdatedAt.After(current.UpdatedAt) {
		return candidate
	}
	return current
}

func betterNodeModelCacheEntry(current, candidate shared.NodeModelCacheEntry) shared.NodeModelCacheEntry {
	if strings.TrimSpace(current.ModelReleaseID) == "" {
		return candidate
	}
	if statusRank(candidate.Status) > statusRank(current.Status) {
		return candidate
	}
	if statusRank(candidate.Status) == statusRank(current.Status) {
		if candidate.SizeBytes > current.SizeBytes {
			return candidate
		}
		if candidate.SizeBytes == current.SizeBytes && candidate.UpdatedAt.After(current.UpdatedAt) {
			return candidate
		}
	}
	return current
}

func statusRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready":
		return 3
	case "present", "cached":
		return 2
	case "syncing", "pulling", "downloading":
		return 1
	default:
		return 0
	}
}

func filterImageCacheEntries(items []shared.PoolImageCacheEntry, imageIDs map[string]struct{}, imageNames, imageRefs, imageDigests map[string]string) []shared.PoolImageCacheEntry {
	out := make([]shared.PoolImageCacheEntry, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		id := strings.TrimSpace(item.ImageReleaseID)
		ref := canonicalControlDockerImageRef(item.Ref)
		if id == "" {
			id = strings.TrimSpace(imageRefs[ref])
		}
		if id == "" {
			id = strings.TrimSpace(imageDigests[strings.TrimSpace(item.ImageDigest)])
		}
		if id == "" {
			continue
		}
		if _, ok := imageIDs[id]; !ok {
			continue
		}
		item.ImageReleaseID = id
		if strings.TrimSpace(item.Name) == "" {
			item.Name = strings.TrimSpace(imageNames[id])
		}
		key := id
		if strings.TrimSpace(item.ImageDigest) != "" {
			key += "|" + strings.TrimSpace(item.ImageDigest)
		} else {
			key += "|" + ref
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func canonicalControlDockerImageRef(imageRef string) string {
	registry, repo, reference := normalizeDockerImageRef(imageRef)
	if strings.TrimSpace(repo) == "" {
		return strings.TrimSpace(imageRef)
	}
	if strings.TrimSpace(registry) == "" {
		registry = "docker.io"
	}
	if strings.TrimSpace(reference) == "" {
		reference = "latest"
	}
	return registry + "/" + repo + ":" + reference
}

func stableControlImageReleaseID(imageRef, digest string) string {
	key := strings.TrimSpace(digest)
	if key == "" {
		key = canonicalControlDockerImageRef(imageRef)
	}
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return "image-" + hex.EncodeToString(sum[:])[:12]
}

func (s *Server) fetchPoolDashboardNodes(ctx context.Context, pool config.PoolTarget, hours int) ([]map[string]any, error) {
	if hours <= 0 {
		hours = 24
	}
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + fmt.Sprintf("/pool/dashboard-nodes?hours=%d", hours)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool %s status %d: %s", pool.ID, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) fetchPoolOperationLogs(ctx context.Context, pool config.PoolTarget, limit int) ([]shared.OperationLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	endpoint, err := buildPoolEndpoint(pool.Endpoint, "/pool/operation-logs", fmt.Sprintf("limit=%d", limit))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool %s status %d: %s", pool.ID, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []shared.OperationLog
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) deletePoolCacheAsset(ctx context.Context, pool config.PoolTarget, assetType, nodeID, value string) (map[string]any, error) {
	assetType = strings.TrimSpace(assetType)
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("cache asset identifier required")
	}
	var endpoint string
	var payload map[string]string
	switch assetType {
	case "model":
		endpoint = strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache/model"
		payload = map[string]string{"id": value}
	case "image":
		endpoint = strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache/image"
		payload = map[string]string{"ref": value}
	case "node-model":
		endpoint = strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache/node-model"
		payload = map[string]string{"node_id": strings.TrimSpace(nodeID), "path": value}
	case "node-image":
		endpoint = strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/cache/node-image"
		payload = map[string]string{"node_id": strings.TrimSpace(nodeID), "ref": value}
	default:
		return nil, fmt.Errorf("unsupported cache asset type %q", assetType)
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("pool %s status %d: %s", pool.ID, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out map[string]any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = map[string]any{"ok": true}
	}
	return out, nil
}

func (s *Server) fetchPoolConnections(ctx context.Context, pool config.PoolTarget) (shared.ConnectionInfo, error) {
	var out shared.ConnectionInfo
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/connections"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return out, fmt.Errorf("pool connections status %d", resp.StatusCode)
	}
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (s *Server) fetchPoolNodeConnections(ctx context.Context, pool config.PoolTarget) ([]shared.NodeConnectionInfo, error) {
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/node-connections"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if pool.Token != "" {
		req.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("pool node connections status %d", resp.StatusCode)
	}
	var out []shared.NodeConnectionInfo
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (s *Server) updatePoolNodeConnection(ctx context.Context, pool config.PoolTarget, req shared.NodeConnectionUpdateRequest) (map[string]any, error) {
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/node-connections"
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if pool.Token != "" {
		httpReq.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool node connection status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out map[string]any
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (s *Server) updatePoolArtifactConnection(ctx context.Context, pool config.PoolTarget, req shared.ConnectionEndpointUpdateRequest) (map[string]any, error) {
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/connections"
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if pool.Token != "" {
		httpReq.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool artifact connection status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out map[string]any
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (s *Server) updatePoolControllerConnection(ctx context.Context, pool config.PoolTarget, req shared.ConnectionEndpointUpdateRequest) (map[string]any, error) {
	endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/controller-connections"
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if pool.Token != "" {
		httpReq.Header.Set("X-Cqyd-Token", pool.Token)
	}
	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pool controller connection status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out map[string]any
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (s *Server) runtimeAuth() (user, pass string) {
	ctx := context.Background()
	u, _ := s.store.GetRuntimeValue(ctx, "auth_username")
	p, _ := s.store.GetRuntimeValue(ctx, "auth_password")
	if u != "" {
		user = u
	}
	if p != "" {
		pass = p
	}
	return
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	s.auth.HandleLoginPage(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"status": "ok", "role": "control"})
}

func (s *Server) handleLoginAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ru, rp := s.runtimeAuth()
	var payload struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(payload.Username)
	// 1. Try DB-backed user first
	if dbUser, err := s.store.GetUserByUsername(r.Context(), username); err == nil {
		if dbUser.Disabled {
			http.Error(w, "account disabled", http.StatusForbidden)
			return
		}
		if verifyPassword(payload.Password, dbUser.PasswordHash) {
			s.auth.SetSession(w, r, dbUser.Username)
			writeJSON(w, map[string]any{"ok": true, "username": dbUser.Username, "display_name": dbUser.DisplayName})
			return
		}
	}
	// 2. Runtime auth fallback
	if ru != "" && username == ru {
		if rp != "" && payload.Password == rp {
			s.auth.SetSession(w, r, ru)
			writeJSON(w, map[string]any{"ok": true, "username": ru})
			return
		}
		if rp == "" && payload.Password == s.cfg.AuthPassword {
			s.auth.SetSession(w, r, ru)
			writeJSON(w, map[string]any{"ok": true, "username": ru})
			return
		}
	}
	// 3. Config file auth fallback
	if username != "" && username == s.cfg.AuthUsername && payload.Password == s.cfg.AuthPassword {
		s.auth.SetSession(w, r, s.cfg.AuthUsername)
		writeJSON(w, map[string]any{"ok": true, "username": s.cfg.AuthUsername})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid username or password"})
}

func (s *Server) handleAuthRoles(w http.ResponseWriter, r *http.Request) {
	username, _ := s.auth.HandleSessionUser(r)
	sub := authz.SubjectFromSession(username)
	roles, _ := s.enforcer.GetRolesForUser(sub)
	if roles == nil {
		roles = []string{}
	}
	writeJSON(w, map[string]any{"username": username, "roles": roles, "is_super_admin": containsStr(roles, "super_admin")})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if _, ok := s.auth.HandleSessionUser(r); !ok {
		http.Redirect(w, r, "/login?next=%2Fadmin%2F", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

func (s *Server) handleAdminSummary(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	poolCount := len(s.latest)
	nodeCount := 0
	streamCount := 0
	var lastScrape time.Time
	for _, pool := range s.latest {
		nodeCount += pool.NodeCount
		streamCount += len(pool.AllSamples)
		if pool.ScrapedAt.After(lastScrape) {
			lastScrape = pool.ScrapedAt
		}
	}
	writeJSON(w, map[string]any{
		"pools":          poolCount,
		"nodes":          nodeCount,
		"metric_samples": streamCount,
		"last_scrape_at": lastScrape,
		"settings": shared.ServerAdminSettings{
			ScrapeIntervalSecs: s.settings.ScrapeIntervalSecs,
			RetentionDays:      s.settings.RetentionDays,
		},
	})
}

func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings := s.currentSettings()
		ru, _ := s.store.GetRuntimeValue(r.Context(), "auth_username")
		_, _ = s.store.GetRuntimeValue(r.Context(), "auth_password")
		if ru == "" {
			ru = s.cfg.AuthUsername
		}
		writeJSON(w, map[string]any{
			"scrape_interval_seconds":           settings.ScrapeIntervalSecs,
			"retention_days":                    settings.RetentionDays,
			"control_callback_endpoint":         settings.ControlCallbackEndpoint,
			"marketplace_endpoint":              settings.MarketplaceEndpoint,
			"marketplace_integration_token_set": strings.TrimSpace(settings.MarketplaceIntegrationToken) != "",
			"cqyd_gateway_endpoint":             settings.CQYDGatewayEndpoint,
			"listen_addr":                       s.cfg.ListenAddr,
			"auth_username":                     ru,
			"auth_password":                     "",
			"postgres_dsn":                      s.cfg.PostgresDSN,
			"clickhouse_url":                    s.cfg.ClickHouseURL,
			"clickhouse_db":                     s.cfg.ClickHouseDB,
			"clickhouse_user":                   s.cfg.ClickHouseUser,
			"admin_root":                        s.cfg.AdminRoot,
			"dashboard_root":                    s.cfg.DashboardRoot,
			"download_root":                     s.cfg.DownloadRoot,
			"data_dir":                          s.cfg.DataDir,
			"oidc_issuer":                       os.Getenv("cqyd_SERVER_OIDC_ISSUER"),
			"oidc_client_id":                    os.Getenv("cqyd_SERVER_OIDC_CLIENT_ID"),
			"oidc_redirect_uri":                 os.Getenv("cqyd_SERVER_OIDC_REDIRECT_URI"),
		})
	case http.MethodPut, http.MethodPost:
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		settings := s.currentSettings()
		if v, ok := req["scrape_interval_seconds"]; ok {
			settings.ScrapeIntervalSecs = maxInt(int(toFloat64(v)), 5)
		}
		if v, ok := req["retention_days"]; ok {
			settings.RetentionDays = maxInt(int(toFloat64(v)), 1)
		}
		if v, ok := req["control_callback_endpoint"]; ok {
			raw := strings.TrimSpace(fmt.Sprint(v))
			if raw == "" {
				settings.ControlCallbackEndpoint = ""
			} else {
				endpoint, err := validateRoutableHTTPEndpoint(raw, "control_callback_endpoint")
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				settings.ControlCallbackEndpoint = endpoint
			}
		}
		if v, ok := req["marketplace_endpoint"]; ok {
			settings.MarketplaceEndpoint = strings.TrimRight(normalizeHTTPEndpoint(fmt.Sprint(v)), "/")
		}
		if v, ok := req["marketplace_integration_token"]; ok {
			settings.MarketplaceIntegrationToken = strings.TrimSpace(fmt.Sprint(v))
		}
		if v, ok := req["cqyd_gateway_endpoint"]; ok {
			settings.CQYDGatewayEndpoint = strings.TrimRight(normalizeHTTPEndpoint(fmt.Sprint(v)), "/")
		}
		// Hot-reloadable: save to runtime table
		for k, v := range req {
			_ = s.store.SetRuntimeValue(r.Context(), k, fmt.Sprint(v))
		}
		settings, err := s.store.PutRuntimeSettings(r.Context(), settings)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.setSettings(settings)
		s.logAudit(r.Context(), "settings.update", "settings", "global", "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminEnvFile(w http.ResponseWriter, r *http.Request) {
	path := s.cfg.EnvFilePath
	if path == "" {
		writeJSON(w, map[string]any{"error": "env file path not configured, set cqyd_SERVER_ENV_FILE"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		// #nosec G304 — admin env file path is configured by operator at deploy time.
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				writeJSON(w, map[string]any{"content": "", "path": path, "exists": false})
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"content": string(data), "path": path, "exists": true})
	case http.MethodPut, http.MethodPost:
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		content, _ := req["content"].(string)
		if content == "" {
			http.Error(w, "content required", http.StatusBadRequest)
			return
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "envfile.update", "env_file", path, "{}", r)
		writeJSON(w, map[string]any{"ok": true, "path": path, "message": "env file written, restart required for changes to take effect"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminPools(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listAdminPools(w, r)
	case http.MethodPost:
		s.upsertAdminPool(w, r)
	case http.MethodDelete:
		s.deleteAdminPool(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) listAdminPools(w http.ResponseWriter, r *http.Request) {
	pools, err := s.store.ListManagedPools(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.RLock()
	var out []shared.PoolInfo
	for _, pool := range pools {
		last := s.latest[pool.ID]
		out = append(out, shared.PoolInfo{
			ID:               pool.ID,
			Name:             pool.Name,
			Endpoint:         pool.Endpoint,
			ControllerID:     pool.ControllerID,
			NodeCount:        last.NodeCount,
			LastScrapeAt:     last.ScrapedAt,
			LastScrapeStatus: last.Status,
		})
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, out)
}

func (s *Server) upsertAdminPool(w http.ResponseWriter, r *http.Request) {
	var pool shared.ManagedPool
	if err := json.NewDecoder(r.Body).Decode(&pool); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pool.Name = strings.TrimSpace(pool.Name)
	pool.Endpoint = normalizeHTTPEndpoint(pool.Endpoint)
	pool.Token = strings.TrimSpace(pool.Token)
	if pool.Name == "" || pool.Endpoint == "" || pool.Token == "" {
		http.Error(w, "name, endpoint and token are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(pool.ID) == "" {
		pool.ID = normalizeName(pool.Name, "pool")
	}
	if strings.TrimSpace(pool.ControllerID) == "" {
		pool.ControllerID = pool.ID
	}
	pool.Enabled = true
	if err := s.store.UpsertManagedPool(r.Context(), pool); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "pool.upsert", "pool", pool.ID, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) deleteAdminPool(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteManagedPool(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "pool.delete", "pool", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminPoolDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/pools/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
		http.NotFound(w, r)
		return
	}
	poolID := strings.TrimSpace(parts[0])
	switch parts[1] {
	case "connections":
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			info, err := s.fetchPoolConnections(r.Context(), poolTargetFromManaged(pool))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			writeJSON(w, map[string]any{"pool": pool, "pool_connections": info})
		case http.MethodPut, http.MethodPost:
			var req shared.ConnectionEndpointUpdateRequest
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			endpoint, err := validateRoutableHTTPEndpoint(req.Endpoint, "pool endpoint")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			pool.Endpoint = endpoint
			if err := s.store.UpsertManagedPool(r.Context(), pool); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			s.logAudit(r.Context(), "pool.endpoint.update", "pool", pool.ID, "{}", r)
			writeJSON(w, map[string]any{"ok": true, "endpoint": pool.Endpoint})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "node-connections":
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			items, err := s.fetchPoolNodeConnections(r.Context(), poolTargetFromManaged(pool))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			writeJSON(w, items)
		case http.MethodPut, http.MethodPost:
			var req shared.NodeConnectionUpdateRequest
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			out, err := s.updatePoolNodeConnection(r.Context(), poolTargetFromManaged(pool), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			s.logAudit(r.Context(), "pool.node_endpoint.update", "node", req.NodeID, "{}", r)
			writeJSON(w, out)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "artifact-connections":
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			info, err := s.fetchPoolConnections(r.Context(), poolTargetFromManaged(pool))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			writeJSON(w, info)
		case http.MethodPut, http.MethodPost:
			var req shared.ConnectionEndpointUpdateRequest
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			out, err := s.updatePoolArtifactConnection(r.Context(), poolTargetFromManaged(pool), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			s.logAudit(r.Context(), "pool.artifact_endpoint.update", "pool", pool.ID, "{}", r)
			writeJSON(w, out)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "controller-connections":
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			info, err := s.fetchPoolConnections(r.Context(), poolTargetFromManaged(pool))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			if info.Controller == nil {
				writeJSON(w, shared.ConnectionPeerStatus{ID: pool.ControllerID, Name: "主控", Status: "pending", Message: "副主控未返回主控访问入口"})
				return
			}
			writeJSON(w, info.Controller)
		case http.MethodPut, http.MethodPost:
			var req shared.ConnectionEndpointUpdateRequest
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			out, err := s.updatePoolControllerConnection(r.Context(), poolTargetFromManaged(pool), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			s.logAudit(r.Context(), "pool.controller_endpoint.update", "pool", pool.ID, "{}", r)
			writeJSON(w, out)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "nodes":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		hours := clampHours(r.URL.Query().Get("hours"), 24)
		items, err := s.fetchPoolDashboardNodes(r.Context(), poolTargetFromManaged(pool), hours)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, items)
	case "logs":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		limit := atoiSafe(strings.TrimSpace(r.URL.Query().Get("limit")))
		items, err := s.fetchPoolOperationLogs(r.Context(), poolTargetFromManaged(pool), limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, items)
	case "model-cache":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		items, err := s.fetchPoolModelCache(r.Context(), poolTargetFromManaged(pool))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, items)
	case "cache-inventory":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		inv, err := s.fetchPoolCacheInventory(r.Context(), poolTargetFromManaged(pool))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		models, _ := s.store.ListAIModelReleases(r.Context())
		templates, _ := s.store.ListAIServiceTemplates(r.Context())
		writeJSON(w, filterCacheInventoryForAssets(inv, models, templates, poolID))
	case "cache":
		if len(parts) < 3 {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodDelete && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), poolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		var req struct {
			ID     string `json:"id"`
			Ref    string `json:"ref"`
			Path   string `json:"path"`
			NodeID string `json:"node_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
		value := req.ID
		if parts[2] == "image" || parts[2] == "node-image" {
			value = req.Ref
		}
		if parts[2] == "node-model" {
			value = req.Path
		}
		out, err := s.deletePoolCacheAsset(r.Context(), poolTargetFromManaged(pool), parts[2], req.NodeID, value)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		s.logAudit(r.Context(), "pool.cache.delete", "pool", pool.ID, "{}", r)
		writeJSON(w, out)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleAdminPoolEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req shared.PoolEnrollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.PoolName = strings.TrimSpace(req.PoolName)
	if req.PoolName == "" {
		http.Error(w, "pool_name required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.PoolID) == "" {
		req.PoolID = normalizeName(req.PoolName, "pool")
	}
	if strings.TrimSpace(req.ControllerID) == "" {
		req.ControllerID = req.PoolID
	}
	// Create managed pool entry immediately (pending enrollment)
	_ = s.store.UpsertManagedPool(r.Context(), shared.ManagedPool{
		ID:           req.PoolID,
		Name:         req.PoolName,
		Endpoint:     "",
		Token:        "",
		ControllerID: req.ControllerID,
		Enabled:      true,
	})
	resp, err := s.store.CreatePoolEnrollToken(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp.EnrollURL = absoluteURL(r, resp.EnrollURL)
	writeJSON(w, resp)
}

func (s *Server) handlePoolEnroll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	var req shared.PoolEnrollRequest
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.Token) != "" {
			token = strings.TrimSpace(req.Token)
		}
	}
	if token == "" {
		http.Error(w, "token required", http.StatusBadRequest)
		return
	}
	boundEndpoint, checked, err := s.poolEnrollEndpoint(r, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	payload, err := s.store.ConsumePoolEnrollToken(r.Context(), token, boundEndpoint, s.renderPoolConfig)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err == nil {
		out["selected_endpoint"] = boundEndpoint
		out["candidates"] = checked
		writeJSON(w, out)
		return
	}
	if !json.Valid(payload) {
		http.Error(w, "invalid pool config payload", http.StatusInternalServerError)
		return
	}
	writeJSON(w, json.RawMessage(payload))
}

func (s *Server) poolEnrollEndpoint(r *http.Request, req shared.PoolEnrollRequest) (string, []shared.ConnectionEndpointCandidate, error) {
	candidates := make([]shared.ConnectionEndpointCandidate, 0, len(req.Candidates)+2)
	for _, candidate := range req.Candidates {
		if strings.TrimSpace(candidate.URL) != "" {
			candidates = append(candidates, candidate)
		}
	}
	if strings.TrimSpace(req.Endpoint) != "" {
		candidates = append(candidates, shared.ConnectionEndpointCandidate{Name: "手动填写入口", URL: req.Endpoint, Scope: classifyEndpointScope(req.Endpoint), Source: "request"})
	}
	if endpoint, err := inferredHTTPEndpoint(r, 28081); err == nil && endpoint != "" {
		candidates = append(candidates, shared.ConnectionEndpointCandidate{Name: "请求来源入口", URL: endpoint, Scope: classifyEndpointScope(endpoint), Source: "remote_addr"})
	}
	selected, checked := selectReachableEndpoint(r.Context(), s.httpClient, candidates, "/pool/health", "")
	if strings.TrimSpace(selected.URL) == "" {
		return "", checked, fmt.Errorf("unable to determine pool endpoint")
	}
	return strings.TrimRight(selected.URL, "/"), checked, nil
}

func (s *Server) handleAdminConnections(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	info := shared.ConnectionInfo{Role: "control", ListenAddr: s.cfg.ListenAddr, Candidates: localEndpointCandidates(s.cfg.ListenAddr, "主控")}
	pools, err := s.store.ListManagedPools(r.Context())
	if err == nil {
		for _, pool := range pools {
			status := shared.ConnectionPeerStatus{ID: pool.ID, Name: pool.Name, Endpoint: pool.Endpoint, Status: "unknown"}
			if strings.TrimSpace(pool.Endpoint) != "" {
				candidate := shared.ConnectionEndpointCandidate{Name: pool.Name, URL: pool.Endpoint, Scope: classifyEndpointScope(pool.Endpoint), Source: "managed_pool"}
				selected, checked := selectReachableEndpoint(r.Context(), s.httpClient, []shared.ConnectionEndpointCandidate{candidate}, "/pool/health", pool.Token)
				status.Candidates = checked
				status.SelectedEndpoint = selected.URL
				status.Reachable = selected.Reachable
				status.Status = selected.Status
				status.Message = selected.Message
			} else {
				status.Status = "pending"
				status.Message = "等待副主控注册"
			}
			info.Pools = append(info.Pools, status)
		}
	}
	writeJSON(w, info)
}

func shouldExposeLocalEndpointIP(ip net.IP) bool {
	if ip == nil || ip.To4() == nil || ip.IsLoopback() {
		return false
	}
	v4 := ip.To4()
	// Hide common container and k3s service overlay ranges from operator-facing
	// endpoint suggestions. Explicit CQYD_PUBLIC_IP entries are still shown.
	if v4[0] == 10 && (v4[1] == 42 || v4[1] == 43) {
		return false
	}
	if v4[0] == 172 && v4[1] >= 17 && v4[1] <= 31 {
		return false
	}
	return true
}

func localEndpointCandidates(listenAddr, name string) []shared.ConnectionEndpointCandidate {
	port := endpointPort(listenAddr)
	out := make([]shared.ConnectionEndpointCandidate, 0)
	add := func(label, host, source string) {
		host = strings.Trim(host, "[]")
		if strings.TrimSpace(host) == "" || isLocalHost(host) {
			return
		}
		url := "http://" + hostWithPort(host, port)
		out = append(out, shared.ConnectionEndpointCandidate{Name: label, URL: url, Scope: classifyEndpointScope(url), Source: source})
	}
	ifaces, _ := net.InterfaceAddrs()
	for _, addr := range ifaces {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if !shouldExposeLocalEndpointIP(ip) {
			continue
		}
		label := name + "入口"
		if ip.IsPrivate() {
			label = name + "私网入口"
		} else {
			label = name + "公网入口"
		}
		add(label, ip.String(), "interface")
	}
	for _, key := range []string{"CQYD_PUBLIC_IP", "cqyd_PUBLIC_IP", "CQYD_SERVER_PUBLIC_HOST", "cqyd_SERVER_PUBLIC_HOST"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			add(name+"配置公网入口", configuredHostOnly(v), key)
		}
	}
	return prioritizeConnectionCandidates(out)
}

func endpointPort(listenAddr string) int {
	_, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err == nil {
		if n := atoiSafe(port); n > 0 {
			return n
		}
	}
	if strings.HasPrefix(strings.TrimSpace(listenAddr), ":") {
		if n := atoiSafe(strings.TrimPrefix(strings.TrimSpace(listenAddr), ":")); n > 0 {
			return n
		}
	}
	return 28080
}

func configuredHostOnly(value string) string {
	if u, err := url.Parse(value); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(value, "[]")
}

func (s *Server) handleInstallPackages(w http.ResponseWriter, r *http.Request) {
	var files []map[string]any
	entries, err := os.ReadDir(s.cfg.DownloadRoot)
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, map[string]any{
			"name": entry.Name(),
			"size": info.Size(),
			"url":  "/downloads/" + entry.Name(),
		})
	}
	writeJSON(w, files)
}

func (s *Server) handleDashboardPools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	since := time.Now().UTC().Add(-time.Duration(maxInt(s.currentSettings().RetentionDays, 1)) * 24 * time.Hour)
	samples, err := s.store.LoadRecentSamples(r.Context(), since)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.RLock()
	latest := s.latest
	s.mu.RUnlock()
	writeJSON(w, buildPoolSummaries(latest, samples))
}

func (s *Server) handleDashboardPoolOverview(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/dashboard/pools/"), "/"), "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "pool id required", http.StatusBadRequest)
		return
	}
	poolID := parts[0]
	suffix := strings.Join(parts[1:], "/")
	s.mu.RLock()
	latestPool, ok := s.latest[poolID]
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	since := time.Now().UTC().Add(-time.Duration(maxInt(s.currentSettings().RetentionDays, 1)) * 24 * time.Hour)
	samples, err := s.store.LoadRecentSamples(r.Context(), since)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	filtered := make([]shared.MetricSample, 0, len(samples))
	for _, sample := range samples {
		if sample.PoolID == poolID {
			filtered = append(filtered, sample)
		}
	}
	switch {
	case suffix == "" || suffix == "nodes":
		writeJSON(w, buildControlNodeSummaries(latestPool.NodeStates, filtered))
	default:
		if strings.HasPrefix(suffix, "nodes/") {
			nodeID := strings.Trim(strings.TrimPrefix(suffix, "nodes/"), "/")
			hours := clampHours(r.URL.Query().Get("hours"), maxInt(s.currentSettings().RetentionDays*24, 24))
			resp, ok := buildNodeMetricsResponse(poolID, latestPool.PoolName, nodeID, hours, latestPool.NodeStates, filtered)
			if !ok {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, resp)
			return
		}
		http.NotFound(w, r)
	}
}

// --- Tenant handlers (Stage 5.0a) ---

func (s *Server) handleAdminTenants(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tenants, err := s.store.ListTenants(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, tenants)
	case http.MethodPost:
		var req shared.TenantCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tenant, err := s.store.CreateTenant(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "tenant.create", "tenant", tenant.ID, "{}", r)
		writeJSON(w, tenant)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminTenantByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/tenants/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "tenant id required", http.StatusBadRequest)
		return
	}
	tenantID := parts[0]
	action := strings.Join(parts[1:], "/")

	if action == "projects" || strings.HasPrefix(action, "projects") {
		s.handleAdminProjectsForTenant(w, r, tenantID)
		return
	}

	switch r.Method {
	case http.MethodGet:
		tenant, err := s.store.GetTenant(r.Context(), tenantID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, tenant)
	case http.MethodPut:
		var req shared.TenantUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tenant, err := s.store.UpdateTenant(r.Context(), tenantID, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "tenant.update", "tenant", tenantID, "{}", r)
		writeJSON(w, tenant)
	case http.MethodDelete:
		if err := s.store.DeleteTenant(r.Context(), tenantID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "tenant.delete", "tenant", tenantID, "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminProjectsForTenant(w http.ResponseWriter, r *http.Request, tenantID string) {
	switch r.Method {
	case http.MethodGet:
		projects, err := s.store.ListProjectsByTenant(r.Context(), tenantID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, projects)
	case http.MethodPost:
		var req shared.ProjectCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		project, err := s.store.CreateProject(r.Context(), tenantID, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "project.create", "project", project.ID, "{}", r)
		writeJSON(w, project)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	projects, err := s.store.ListAllProjects(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, projects)
}

func (s *Server) handleAdminProjectByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/projects/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "project id required", http.StatusBadRequest)
		return
	}
	projectID := parts[0]
	action := strings.Join(parts[1:], "/")

	if action == "members" || strings.HasPrefix(action, "members") {
		s.handleAdminProjectMembers(w, r, projectID)
		return
	}

	switch r.Method {
	case http.MethodGet:
		project, err := s.store.GetProject(r.Context(), projectID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, project)
	case http.MethodPut:
		var req shared.ProjectUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		project, err := s.store.UpdateProject(r.Context(), projectID, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "project.update", "project", projectID, "{}", r)
		writeJSON(w, project)
	case http.MethodDelete:
		if err := s.store.DeleteProject(r.Context(), projectID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "project.delete", "project", projectID, "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// --- Project member handlers (Stage 5.0b) ---

func (s *Server) handleAdminProjectMembers(w http.ResponseWriter, r *http.Request, projectID string) {
	switch r.Method {
	case http.MethodGet:
		members, err := s.store.ListProjectMembers(r.Context(), projectID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, members)
	case http.MethodPost:
		var req shared.ProjectMemberRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.UserID) == "" {
			http.Error(w, "user_id is required", http.StatusBadRequest)
			return
		}
		role := strings.TrimSpace(req.Role)
		if role == "" {
			role = "project_user"
		}
		if err := s.store.AddProjectMember(r.Context(), projectID, req.UserID, role); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "project.member.add", "project", projectID, fmt.Sprintf(`{"user_id":"%s","role":"%s"}`, req.UserID, role), r)
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
		if userID == "" {
			http.Error(w, "user_id required", http.StatusBadRequest)
			return
		}
		if err := s.store.RemoveProjectMember(r.Context(), projectID, userID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "project.member.remove", "project", projectID, fmt.Sprintf(`{"user_id":"%s"}`, userID), r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) dispatchTask(task shared.ControlTask) {
	pool, err := s.store.GetManagedPool(context.Background(), task.PoolID)
	if err != nil {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", "pool not found: "+task.PoolID)
		s.updateAIServiceTaskProgress(task, "", true)
		return
	}
	s.store.UpdateControlTaskStatus(context.Background(), task.ID, "dispatching", "")
	endpoint, endpointErr := buildPoolEndpoint(pool.Endpoint, "/api/pool/tasks", "")
	if endpointErr != nil {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", endpointErr.Error())
		s.updateAIServiceTaskProgress(task, "", true)
		return
	}
	callbackURL := s.taskCallbackURL(context.Background(), pool)
	if (task.TaskType == "ai_service_apply" || task.TaskType == "ai_service_delete") && callbackURL == "" {
		msg := "主控回调入口未配置或不可由副主控访问，请在资源池链路中配置主控回调入口"
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", msg)
		s.updateAIServiceTaskProgress(task, "", true)
		return
	}
	body, _ := json.Marshal(task)
	dispatchCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dispatchCtx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", err.Error())
		s.updateAIServiceTaskProgress(task, "", true)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cqyd-Token", pool.Token)
	if callbackURL != "" {
		req.Header.Set("X-Cqyd-Task-Callback", callbackURL)
	}
	// #nosec G704 -- pool.Endpoint is normalized by buildPoolEndpoint, which rejects unsafe schemes, userinfo, query/fragment, and path traversal before dispatch.
	resp, err := s.httpClient.Do(req)
	if err != nil {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", err.Error())
		s.updateAIServiceTaskProgress(task, "", true)
		return
	}
	defer resp.Body.Close()
	var result struct {
		Ok     bool   `json:"ok"`
		Error  string `json:"error"`
		Result string `json:"result"`
	}
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		json.Unmarshal(respBody, &result)
		errMsg := strings.TrimSpace(result.Error)
		if errMsg == "" {
			errMsg = strings.TrimSpace(string(respBody))
		}
		if errMsg == "" {
			errMsg = resp.Status
		}
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", "poold: "+errMsg)
		s.updateAIServiceTaskProgress(task, result.Result, true)
		return
	}
	json.Unmarshal(respBody, &result)
	if !result.Ok {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "failed", result.Error)
		s.updateAIServiceTaskProgress(task, result.Result, true)
		return
	}
	var progress shared.AIServiceTaskResult
	json.Unmarshal([]byte(result.Result), &progress)
	if progress.Status == "accepted" {
		s.store.UpdateControlTaskStatus(context.Background(), task.ID, "dispatched", "")
		progress.Phase = "dispatched"
		progress.Status = "dispatched"
		data, _ := json.Marshal(progress)
		s.updateAIServiceTaskProgress(task, string(data), false)
		return
	}
	s.store.UpdateControlTaskStatus(context.Background(), task.ID, "completed", result.Result)
	s.updateAIServiceTaskProgress(task, result.Result, false)
	if task.TaskType == "workload_sync" && result.Result != "" {
		var workloads []shared.Workload
		if err := json.Unmarshal([]byte(result.Result), &workloads); err == nil {
			for i := range workloads {
				if strings.TrimSpace(workloads[i].PoolID) == "" {
					workloads[i].PoolID = task.PoolID
				}
			}
			_ = s.store.ReplacePoolWorkloads(context.Background(), task.PoolID, workloads)
		}
	}
}

func (s *Server) taskCallbackURL(ctx context.Context, pool shared.ManagedPool) string {
	if endpoint := callbackURLFromEndpoint(s.currentSettings().ControlCallbackEndpoint); endpoint != "" {
		return endpoint
	}
	if strings.TrimSpace(pool.Endpoint) != "" && s.httpClient != nil {
		if info, err := s.fetchPoolConnections(ctx, poolTargetFromManaged(pool)); err == nil && info.Controller != nil {
			if endpoint := callbackURLFromEndpoint(firstNonEmpty(info.Controller.SelectedEndpoint, info.Controller.Endpoint)); endpoint != "" {
				return endpoint
			}
		}
	}
	for _, candidate := range localEndpointCandidates(s.cfg.ListenAddr, "主控") {
		if endpoint := callbackURLFromEndpoint(candidate.URL); endpoint != "" {
			return endpoint
		}
	}
	return ""
}

func callbackURLFromEndpoint(endpoint string) string {
	endpoint = strings.TrimRight(normalizeHTTPEndpoint(endpoint), "/")
	if endpoint == "" {
		return ""
	}
	u, err := url.Parse(endpoint)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" || isLocalHost(u.Hostname()) {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/pools/task-result"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func (s *Server) handlePoolTaskResult(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-Cqyd-Token"))
	if token == "" {
		http.Error(w, "token required", http.StatusUnauthorized)
		return
	}
	var body struct {
		TaskID   string `json:"task_id"`
		PoolID   string `json:"pool_id"`
		Ok       bool   `json:"ok"`
		Error    string `json:"error"`
		Result   string `json:"result"`
		Callback string `json:"callback"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.Callback != "task_done" || strings.TrimSpace(body.TaskID) == "" {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), body.PoolID)
	if err != nil || pool.Token != token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	task, err := s.store.GetControlTask(r.Context(), body.TaskID)
	if err != nil {
		http.Error(w, "task not found", http.StatusNotFound)
		return
	}
	if !body.Ok {
		s.store.UpdateControlTaskStatus(r.Context(), body.TaskID, "failed", body.Error)
		s.updateAIServiceTaskProgress(task, body.Result, true)
	} else {
		s.store.UpdateControlTaskStatus(r.Context(), body.TaskID, "completed", body.Result)
		s.updateAIServiceTaskProgress(task, body.Result, false)
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminQuotas(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		quotas, err := s.store.ListTenantQuotas(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, quotas)
	case http.MethodPost:
		var req shared.TenantQuotaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		quota, err := s.store.PutTenantQuota(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.dispatchTask(shared.ControlTask{PoolID: quota.ProjectID, TaskType: "quota_sync", ResourceType: "quota", ResourceID: quota.ID, PayloadJSON: fmt.Sprintf(`{"quota_id":"%s"}`, quota.ID)})
		s.logAudit(r.Context(), "quota.upsert", "quota", quota.ID, "{}", r)
		writeJSON(w, quota)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminQuotaByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/quotas/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "quota id required", http.StatusBadRequest)
		return
	}
	quotaID := parts[0]
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.DeleteTenantQuota(r.Context(), quotaID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "quota.delete", "quota", quotaID, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminWorkloads(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	workloads, err := s.store.ListWorkloads(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, workloads)
}

func (s *Server) handleAdminOrganizations(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListOrganizations(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		if !s.requireSuperAdmin(w, r) {
			return
		}
		var req struct {
			shared.OrganizationRequest
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		org, user, err := s.store.CreateOrganizationWithUser(r.Context(), req.OrganizationRequest, shared.UserCreateRequest{
			Username: req.Username, Password: req.Password, DisplayName: req.Name,
		})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logAudit(r.Context(), "organization.create", "organization", org.ID, "{}", r)
		s.logAudit(r.Context(), "user.create", "user", user.ID, "{}", r)
		writeJSON(w, map[string]any{"organization": org, "user": user})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAdminOrganizationByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/organizations/"), "/")
	id := strings.TrimSpace(path)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireSuperAdmin(w, r) {
		return
	}
	if err := s.store.DeleteOrganization(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "organization.delete", "organization", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminPoolGrants(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListPoolGrants(r.Context(), strings.TrimSpace(r.URL.Query().Get("organization_id")))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		if !s.requireSuperAdmin(w, r) {
			return
		}
		var req shared.PoolGrantRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		item, err := s.store.CreatePoolGrant(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logAudit(r.Context(), "pool_grant.create", "pool_grant", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAdminComputeClasses(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListComputeClasses(r.Context(), strings.TrimSpace(r.URL.Query().Get("pool_id")))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		if !s.requireSuperAdmin(w, r) {
			return
		}
		var req shared.ComputeClassRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		item, err := s.store.CreateComputeClass(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logAudit(r.Context(), "compute_class.create", "compute_class", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAdminComputeClassByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/compute-classes/"), "/")
	id := strings.TrimSpace(path)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.DeleteComputeClass(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "compute_class.delete", "compute_class", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleProjectSpaces(w http.ResponseWriter, r *http.Request) {
	userID, _ := s.auth.HandleSessionUser(r)
	isRoot := s.isSuperAdminUser(userID)
	switch r.Method {
	case http.MethodGet:
		listUserID := userID
		if isRoot {
			listUserID = ""
		}
		items, err := s.store.ListProjectSpaces(r.Context(), listUserID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.ProjectSpaceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if isRoot {
			req.OrganizationID = "org-root"
		}
		if strings.TrimSpace(req.OrganizationID) == "" {
			if user, err := s.store.GetUserByUsername(r.Context(), userID); err == nil {
				req.OrganizationID = user.OrganizationID
			}
		}
		if strings.TrimSpace(req.OrganizationID) == "" {
			http.Error(w, "organization_id is required", http.StatusBadRequest)
			return
		}
		if !isRoot {
			grants, err := s.store.ListPoolGrants(r.Context(), req.OrganizationID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			allowed := false
			for _, grant := range grants {
				if grant.PoolID == strings.TrimSpace(req.PoolID) {
					allowed = true
					break
				}
			}
			if !allowed {
				http.Error(w, "pool is not granted to organization", http.StatusForbidden)
				return
			}
		}
		item, err := s.store.CreateProjectSpace(r.Context(), userID, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "project_space.create", "project_space", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleProjectSpaceByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/project-spaces/"), "/")
	id := strings.TrimSpace(path)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	userID, _ := s.auth.HandleSessionUser(r)
	isRoot := s.isSuperAdminUser(userID)
	switch r.Method {
	case http.MethodGet:
		item, err := s.store.GetProjectSpace(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if !isRoot && item.OwnerUserID != userID {
			http.Error(w, "project space not found", http.StatusNotFound)
			return
		}
		writeJSON(w, item)
	case http.MethodDelete:
		item, err := s.store.GetProjectSpace(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if !isRoot && item.OwnerUserID != userID {
			http.Error(w, "project space not found", http.StatusNotFound)
			return
		}
		if err := s.store.DeleteProjectSpace(r.Context(), id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "project_space.delete", "project_space", id, "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminAIModelReleases(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIModelReleases(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIModelRelease
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		item, err := s.store.CreateAIModelRelease(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "ai_model_release.create", "ai_model_release", item.ID, "{}", r)
		// Pre-cache model to pool if pool_id specified
		if req.PoolID != "" {
			go s.precacheModel(r.Context(), item, req.PoolID) // #nosec G118 -- pool pre-cache task is asynchronous and must continue after response.
		}
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminAIModelReleaseByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/ai/model-releases/"), "/")
	id := strings.TrimSpace(path)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.DeleteAIModelRelease(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "ai_model_release.delete", "ai_model_release", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminAITemplateByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/ai/templates/"), "/")
	id := strings.TrimSpace(path)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.DeleteAIServiceTemplate(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "ai_template.delete", "ai_template", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminAIServiceTemplates(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIServiceTemplates(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIServiceTemplate
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		item, err := s.store.CreateAIServiceTemplate(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logAudit(r.Context(), "ai_service_template.create", "ai_service_template", item.ID, "{}", r)
		// Trigger image pull on poold if pool_id provided
		if req.PoolID != "" && req.Image != "" {
			templates, _ := s.store.ListAIServiceTemplates(r.Context())
			exists := false
			for _, t := range templates {
				if t.Image == req.Image && t.PullStatus == "ready" {
					exists = true
					break
				}
			}
			if !exists {
				go s.precacheImage(context.Background(), item.PoolID, item.Image, item.Name, item.ImageReleaseID) // #nosec G118 -- image pre-cache task is asynchronous and must continue after response.
			}
		}
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminAIGatewayServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	services, err := s.store.ListAIServiceInstances(r.Context(), strings.TrimSpace(r.URL.Query().Get("organization_id")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	organizations, err := s.store.ListOrganizations(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, buildGatewayServiceViews(services, organizations))
}

func (s *Server) handleAdminAIServices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIServiceInstances(r.Context(), strings.TrimSpace(r.URL.Query().Get("organization_id")))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIServiceInstanceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		item, err := s.store.CreateAIServiceInstance(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "ai_service_instance.create", "ai_service_instance", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminAIServiceDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/ai/services/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "service id required", http.StatusBadRequest)
		return
	}
	serviceID := parts[0]
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			item, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			writeJSON(w, item)
		case http.MethodDelete:
			service, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			if strings.TrimSpace(service.CurrentRevisionID) == "" {
				if err := s.store.UpdateAIServiceInstanceLifecycle(r.Context(), service.ID, "deleted", false); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if err := s.store.DisableAIServiceKeys(r.Context(), service.ID); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				s.logAudit(r.Context(), "ai_service_instance.delete", "ai_service_instance", service.ID, "{}", r)
				writeJSON(w, map[string]any{"ok": true, "service": service.ID, "desired_state": "deleted"})
				return
			}
			task, deleteSpec, err := s.createAIServiceDeleteTask(r.Context(), service, "delete")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			go s.dispatchTask(task) // #nosec G118 -- queued deployment task must continue after HTTP request returns.
			s.logAudit(r.Context(), "ai_service_instance.delete", "ai_service_instance", service.ID, "{}", r)
			writeJSON(w, map[string]any{"task": task, "delete_spec": deleteSpec})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}
	switch parts[1] {
	case "start":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		service, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if strings.TrimSpace(service.CurrentRevisionID) == "" {
			http.Error(w, "service has no current revision", http.StatusBadRequest)
			return
		}
		task, revision, spec, err := s.createAIServiceApplyTask(r.Context(), serviceID, service.CurrentRevisionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go s.dispatchTask(task) // #nosec G118 -- queued start task must continue after HTTP request returns.
		s.logAudit(r.Context(), "ai_service_instance.start", "ai_service_instance", serviceID, "{}", r)
		writeJSON(w, map[string]any{"task": task, "revision": revision, "deploy_spec": spec})
	case "stop":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		service, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		task, deleteSpec, err := s.createAIServiceDeleteTask(r.Context(), service, "stop")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go s.dispatchTask(task) // #nosec G118 -- queued stop task must continue after HTTP request returns.
		s.logAudit(r.Context(), "ai_service_instance.stop", "ai_service_instance", serviceID, "{}", r)
		writeJSON(w, map[string]any{"task": task, "delete_spec": deleteSpec})
	case "revisions":
		if len(parts) >= 4 && parts[3] == "deploy" {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			revisionID := strings.TrimSpace(parts[2])
			task, revision, spec, err := s.createAIServiceApplyTask(r.Context(), serviceID, revisionID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			go s.dispatchTask(task) // #nosec G118 -- queued revision deploy task must continue after HTTP request returns.
			s.logAudit(r.Context(), "ai_service_revision.deploy", "ai_service_revision", revisionID, "{}", r)
			writeJSON(w, map[string]any{"task": task, "revision": revision, "deploy_spec": spec})
			return
		}
		if len(parts) >= 4 && parts[3] == "rollback" {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			revisionID := strings.TrimSpace(parts[2])
			task, revision, spec, err := s.createAIServiceApplyTask(r.Context(), serviceID, revisionID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			go s.dispatchTask(task) // #nosec G118 -- queued rollback task must continue after HTTP request returns.
			s.logAudit(r.Context(), "ai_service_revision.rollback", "ai_service_revision", revisionID, "{}", r)
			writeJSON(w, map[string]any{"task": task, "revision": revision, "deploy_spec": spec})
			return
		}
		switch r.Method {
		case http.MethodGet:
			items, err := s.store.ListAIServiceRevisions(r.Context(), serviceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, items)
		case http.MethodPost:
			var req shared.AIServiceRevisionCreateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			service, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			template, err := s.store.GetAIServiceTemplate(r.Context(), req.TemplateID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			model, err := s.store.GetAIModelRelease(r.Context(), req.ModelReleaseID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			item, err := s.store.CreateAIServiceRevision(r.Context(), shared.AIServiceRevisionRequest{
				ServiceInstanceID: serviceID,
				TemplateID:        req.TemplateID,
				ModelReleaseID:    req.ModelReleaseID,
				Status:            "accepted",
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			compileReq, deploySpec, err := ai.BuildRevisionArtifacts(service, template, model, item.ID, req.CPURequestMilli, req.MemoryRequestMiB, req.GPUCount, req.AcceleratorType, req.NodeGroup, req.AllowMultiNode, req.RequireRoCE, req.CachePolicy, req.Command, req.Args, req.Env, req.Ports, req.WorkingDir, req.ModelMountPath, req.StartupScript, req.StartupScriptPath, req.VolumeMounts, req.NodeName, req.ImagePullPolicy)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := s.store.UpdateAIServiceRevisionPayload(r.Context(), item.ID, "compiled", compileReq, deploySpec); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			item, err = s.store.GetAIServiceRevision(r.Context(), item.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			s.logAudit(r.Context(), "ai_service_revision.create", "ai_service_revision", item.ID, "{}", r)
			writeJSON(w, item)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "verify":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := s.store.UpdateAIServiceInstanceLifecycle(r.Context(), serviceID, "verified", true); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "verified": true})
	case "keys":
		if keyID, ok := aiServiceKeyIDFromPathParts(parts); ok {
			if r.Method != http.MethodDelete {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			key, err := s.store.GetAIServiceKey(r.Context(), keyID)
			if err != nil || key.ServiceInstanceID != serviceID {
				http.Error(w, "key not found", http.StatusNotFound)
				return
			}
			if err := s.store.DisableAIServiceKey(r.Context(), keyID); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			s.logAudit(r.Context(), "ai_service_key.disable", "ai_service_key", keyID, "{}", r)
			writeJSON(w, map[string]any{"ok": true, "key": keyID, "enabled": false})
			return
		}
		switch r.Method {
		case http.MethodGet:
			items, err := s.store.ListAIServiceKeys(r.Context(), serviceID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, items)
		case http.MethodPost:
			var req shared.AIServiceKeyRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			req.ServiceInstanceID = serviceID
			item, err := s.store.CreateAIServiceKey(r.Context(), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s.logAudit(r.Context(), "ai_service_key.create", "ai_service_key", item.ID, "{}", r)
			writeJSON(w, item)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "status":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Get service & revision to find deployment namespace/name
		svc, err := s.store.GetAIServiceInstance(r.Context(), serviceID)
		if err != nil {
			writeJSON(w, map[string]any{"phase": "unknown", "message": "service not found"})
			return
		}
		if svc.CurrentRevisionID == "" {
			writeJSON(w, map[string]any{"phase": "no_revision", "message": "no revision"})
			return
		}
		// Try all revisions (newest first) to find one with a running deployment
		revs, _ := s.store.ListAIServiceRevisions(r.Context(), serviceID)
		for _, rev := range revs {
			var spec shared.AIServiceDeploySpec
			if err := json.Unmarshal([]byte(rev.DeploySpecJSON), &spec); err != nil {
				continue
			}
			ps, err := s.queryPodStatus(r.Context(), svc.PoolID, spec)
			if err != nil {
				continue
			}
			if ps["phase"] != "error" && ps["phase"] != "not_found" {
				writeJSON(w, map[string]any{"phase": ps["phase"], "message": ps["message"], "ready": ps["ready"]})
				return
			}
		}
		// Fallback
		writeJSON(w, map[string]any{"phase": "not_deployed", "message": "no running deployment found"})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleAdminAIUsage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := atoiSafe(strings.TrimSpace(r.URL.Query().Get("limit")))
		items, err := s.store.ListAIUsage(r.Context(), strings.TrimSpace(r.URL.Query().Get("organization_id")), limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if strings.TrimSpace(r.URL.Query().Get("include_inactive")) != "1" {
			active, err := s.gatewayUsageActiveSets(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			items = filterActiveGatewayUsage(items, active)
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIUsageRecordRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		item, err := s.store.RecordAIUsage(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, item)
	case http.MethodDelete:
		deleted, err := s.store.DeleteInactiveAIUsage(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "ai_usage.cleanup_inactive", "ai_usage_ledger", "", fmt.Sprintf(`{"deleted":%d}`, deleted), r)
		writeJSON(w, map[string]any{"ok": true, "deleted": deleted})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminAIOrganizationQuotas(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIOrganizationQuotas(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIOrganizationQuotaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		item, err := s.store.UpsertAIOrganizationQuota(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "ai_organization_quota.upsert", "ai_organization_quota", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAIDeploySpec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req shared.AIServiceCompileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	spec, err := ai.BuildDeploySpec(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, spec)
}

func (s *Server) handleAIDeployments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req shared.AIServiceCompileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	spec, err := ai.BuildDeploySpec(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	payload, err := json.Marshal(spec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	task, err := s.store.CreateControlTask(r.Context(), shared.ControlTaskRequest{
		PoolID:         req.PoolID,
		TaskType:       "ai_service_apply",
		ResourceType:   "ai_service",
		ResourceID:     req.ServiceInstanceID,
		PayloadJSON:    string(payload),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", req.PoolID, spec.K8sServiceName, spec.RevisionID),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	go s.dispatchTask(task) // #nosec G118 -- queued deployment task must continue after HTTP request returns.
	s.logAudit(r.Context(), "ai.deployment.create", "ai_service", spec.K8sServiceName, "{}", r)
	writeJSON(w, map[string]any{
		"task": task,
		"spec": spec,
	})
}

// handleAdminPolicies returns current Casbin policies and role bindings.
func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		users, err := s.store.ListUsers(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, users)
	case http.MethodPost:
		var req shared.UserCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		user, err := s.store.CreateUser(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "user.create", "user", user.ID, "{}", r)
		writeJSON(w, user)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminUserByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/users/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "user id required", http.StatusBadRequest)
		return
	}
	userID := parts[0]
	action := strings.Join(parts[1:], "/")
	if action == "roles" {
		s.handleAdminUserRoles(w, r, userID)
		return
	}
	switch r.Method {
	case http.MethodGet:
		user, err := s.store.GetUser(r.Context(), userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, user)
	case http.MethodPut:
		var req shared.UserUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		user, err := s.store.UpdateUser(r.Context(), userID, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "user.update", "user", userID, "{}", r)
		writeJSON(w, user)
	case http.MethodDelete:
		if err := s.store.DeleteUser(r.Context(), userID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "user.delete", "user", userID, "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminUserRoles(w http.ResponseWriter, r *http.Request, userID string) {
	switch r.Method {
	case http.MethodGet:
		bindings, err := s.store.ListUserRoleBindings(r.Context(), userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, bindings)
	case http.MethodPost:
		var req shared.UserRoleBindingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.UserID = userID
		if err := s.store.SetUserRoleBinding(r.Context(), req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.syncUserBinding(userID)
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		var req shared.UserRoleBindingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.UserID = userID
		if err := s.store.RemoveUserRoleBinding(r.Context(), req); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.syncUserBinding(userID)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		roles, err := s.store.ListRoles(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, roles)
	case http.MethodPost:
		var req shared.RoleCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		role, err := s.store.CreateRole(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "role.create", "role", role.ID, "{}", r)
		writeJSON(w, role)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminRoleByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/roles/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "role id required", http.StatusBadRequest)
		return
	}
	roleID := parts[0]
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.DeleteRole(r.Context(), roleID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "role.delete", "role", roleID, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminAuditEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	limit := 50
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		fmt.Sscanf(v, "%d", &limit)
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		fmt.Sscanf(v, "%d", &offset)
	}
	events, err := s.store.ListAuditEvents(r.Context(), limit, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, events)
}

func (s *Server) handleAdminAPIKeys(w http.ResponseWriter, r *http.Request) {
	userID, _ := s.auth.HandleSessionUser(r)
	switch r.Method {
	case http.MethodGet:
		keys, err := s.store.ListAPIKeys(r.Context(), userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, keys)
	case http.MethodPost:
		var req shared.APIKeyCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		token := "cqyd-" + randomStr(32)
		if err := s.store.StoreAPIKey(r.Context(), userID, token, req.Name); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "apikey.create", "api_key", userID, "{}", r)
		writeJSON(w, map[string]any{"token": token, "name": req.Name, "message": "Save this token - it won't be shown again"})
	case http.MethodDelete:
		keyID := strings.TrimSpace(r.URL.Query().Get("id"))
		if keyID == "" {
			http.Error(w, "id required", http.StatusBadRequest)
			return
		}
		if err := s.store.DeleteAPIKey(r.Context(), keyID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "apikey.delete", "api_key", keyID, "{}", r)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	// OIDC callback: Keycloak redirects here with ?code=xxx after user authenticates
	code := r.URL.Query().Get("code")
	if code == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"error": "missing authorization code"})
		return
	}
	// Exchange code for token at Keycloak
	oidcCfg := s.oidcConfig()
	if oidcCfg.TokenURL == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotImplemented)
		json.NewEncoder(w).Encode(map[string]any{"error": "OIDC not configured (set cqyd_SERVER_OIDC_ISSUER)"})
		return
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {oidcCfg.RedirectURI},
		"client_id":     {oidcCfg.ClientID},
		"client_secret": {oidcCfg.ClientSecret},
	}
	resp, err := s.httpClient.PostForm(oidcCfg.TokenURL, form)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]any{"error": fmt.Sprintf("token exchange failed: %v", err)})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{"error": fmt.Sprintf("token exchange failed: %s", strings.TrimSpace(string(body)))})
		return
	}
	var tokenResp struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tokenResp)
	if tokenResp.AccessToken == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{"error": "empty access token from OIDC provider"})
		return
	}
	// Fetch user info from OIDC provider
	userReq, _ := http.NewRequest("GET", oidcCfg.UserInfoURL, nil)
	userReq.Header.Set("Authorization", "Bearer "+tokenResp.AccessToken)
	userResp, err := s.httpClient.Do(userReq)
	if err != nil || userResp.StatusCode >= 300 {
		// Fall back to username from token; try to create session
		username := decodeJWTSub(tokenResp.AccessToken)
		if username == "" {
			username = "oidc-user"
		}
		s.ensureOIDCUser(username)
		s.auth.SetSession(w, r, username)
		http.Redirect(w, r, "/admin/", http.StatusFound)
		return
	}
	defer userResp.Body.Close()
	var userInfo struct {
		Sub           string `json:"sub"`
		PreferredName string `json:"preferred_username"`
		Email         string `json:"email"`
		Name          string `json:"name"`
	}
	json.NewDecoder(userResp.Body).Decode(&userInfo)
	username := userInfo.PreferredName
	if username == "" {
		username = userInfo.Sub
	}
	if username == "" {
		username = "oidc-user"
	}
	s.ensureOIDCUser(username)
	s.auth.SetSession(w, r, username)
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

type oidcConfig struct {
	TokenURL, UserInfoURL, RedirectURI, ClientID, ClientSecret string
}

func (s *Server) oidcConfig() oidcConfig {
	ctx := context.Background()
	issuer := strings.TrimRight(s.runtimeOrEnv(ctx, "cqyd_SERVER_OIDC_ISSUER"), "/")
	if issuer == "" {
		return oidcConfig{}
	}
	return oidcConfig{
		TokenURL:     issuer + "/protocol/openid-connect/token",
		UserInfoURL:  issuer + "/protocol/openid-connect/userinfo",
		RedirectURI:  s.runtimeOrEnv(ctx, "cqyd_SERVER_OIDC_REDIRECT_URI"),
		ClientID:     s.runtimeOrEnv(ctx, "cqyd_SERVER_OIDC_CLIENT_ID"),
		ClientSecret: s.runtimeOrEnv(ctx, "cqyd_SERVER_OIDC_CLIENT_SECRET"),
	}
}

func (s *Server) runtimeOrEnv(ctx context.Context, key string) string {
	if v, _ := s.store.GetRuntimeValue(ctx, key); v != "" {
		return v
	}
	return os.Getenv(key)
}

func (s *Server) handleAdminRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.logAudit(r.Context(), "server.restart", "server", "self", "{}", r)
	writeJSON(w, map[string]any{"ok": true, "message": "restarting"})
	go func() { time.Sleep(500 * time.Millisecond); os.Exit(0) }()
}

func (s *Server) ensureOIDCUser(username string) {
	_, err := s.store.GetUserByUsername(context.Background(), username)
	if err == nil {
		return
	} // already exists
	s.store.CreateUser(context.Background(), shared.UserCreateRequest{
		Username:    username,
		DisplayName: username,
	})
}

func decodeJWTSub(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct{ Sub, PreferredUsername string }
	json.Unmarshal(payload, &claims)
	if claims.PreferredUsername != "" {
		return claims.PreferredUsername
	}
	return claims.Sub
}

func (s *Server) logMarketplaceAudit(ctx context.Context, r *http.Request, action, resourceType, resourceID string, detail map[string]any) {
	event := marketplaceAuditEvent(action, resourceType, resourceID, detail)
	if ss, ok := r.Context().Value(mktSessionKey).(marketplaceSession); ok {
		event.UserID = ss.UserID
	}
	event.Role = "marketplace"
	event.SourceIP, _ = requestClientHost(r)
	event.UserAgent = r.Header.Get("User-Agent")
	_ = s.store.InsertAuditEvent(ctx, event)
}

func (s *Server) logAudit(ctx context.Context, action, resourceType, resourceID, detailJSON string, r *http.Request) {
	userID, _ := s.auth.HandleSessionUser(r)
	sourceIP, _ := requestClientHost(r)
	userAgent := r.Header.Get("User-Agent")
	_ = s.store.InsertAuditEvent(ctx, shared.AuditEvent{
		UserID: userID, Role: "", Action: action, ResourceType: resourceType, ResourceID: resourceID,
		DetailJSON: detailJSON, SourceIP: sourceIP, UserAgent: userAgent,
	})
}

func (s *Server) handleAdminPolicies(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	policies, _ := s.enforcer.GetPolicies()
	bindings, _ := s.enforcer.GetRoleBindings()
	writeJSON(w, map[string]any{
		"policies": policies,
		"bindings": bindings,
	})
}

// syncUserBinding syncs a user-role binding from the database into Casbin.
func (s *Server) syncUserBinding(userID string) {
	username := ""
	if u, err := s.store.GetUser(context.Background(), userID); err == nil {
		username = u.Username
	}
	if username == "" {
		return
	}
	sub := authz.SubjectFromSession(username)
	bindings, _ := s.store.ListUserRoleBindings(context.Background(), userID)
	// Remove all existing role bindings for this user
	current, _ := s.enforcer.GetRolesForUser(sub)
	for _, role := range current {
		s.enforcer.RemoveRoleBinding(sub, role)
	}
	// Add bindings from DB
	for _, b := range bindings {
		s.enforcer.AddRoleBinding(sub, b.RoleID)
	}
}

// authzAPI wraps a handler with both session auth and Casbin permission check.
func (s *Server) authzAPI(handler http.HandlerFunc, resource, action string) http.HandlerFunc {
	return s.auth.API(func(w http.ResponseWriter, r *http.Request) {
		username, _ := s.auth.HandleSessionUser(r)
		sub := authz.SubjectFromSession(username)
		if sub == "" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized"})
			return
		}
		allowed, err := s.enforcer.Enforce(sub, resource, action)
		if err != nil || !allowed {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]any{"error": "forbidden"})
			return
		}
		handler(w, r)
	})
}

func (s *Server) requireSuperAdmin(w http.ResponseWriter, r *http.Request) bool {
	username, _ := s.auth.HandleSessionUser(r)
	if s.isSuperAdminUser(username) {
		return true
	}
	writeErr(w, http.StatusForbidden, "forbidden")
	return false
}

func (s *Server) isSuperAdminUser(username string) bool {
	sub := authz.SubjectFromSession(username)
	if sub == "" {
		return false
	}
	allowed, err := s.enforcer.Enforce(sub, "resource:admin", "write")
	return err == nil && allowed
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"error": msg})
}

func writeMarketplaceStoreErr(w http.ResponseWriter, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if strings.Contains(strings.ToLower(msg), "not found") {
		writeErr(w, http.StatusNotFound, msg)
		return
	}
	if strings.Contains(msg, "不能为空") || strings.Contains(msg, "必须") || strings.Contains(msg, "不能") || strings.Contains(strings.ToLower(msg), "required") {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if strings.Contains(strings.ToLower(msg), "cannot") {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if strings.Contains(msg, "已存在") || strings.Contains(strings.ToLower(msg), "duplicate") || strings.Contains(strings.ToLower(msg), "already used") {
		writeErr(w, http.StatusConflict, msg)
		return
	}
	writeErr(w, http.StatusInternalServerError, msg)
}

func writeJSON(w http.ResponseWriter, v any) {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice && rv.IsNil() {
		v = reflect.MakeSlice(rv.Type(), 0, 0).Interface()
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *Server) renderPoolConfig(req shared.PoolEnrollRequest, poolToken string) ([]byte, error) {
	cfg := map[string]any{
		"listen_addr":             "0.0.0.0:28081",
		"admin_root":              "/opt/cqyd/poold/web/pool-admin",
		"dashboard_root":          "/opt/cqyd/poold/web/pool-dashboard",
		"data_dir":                "/var/lib/cqyd/poold",
		"postgres_dsn":            "host=127.0.0.1 port=45432 user=cqyd password=cqyd_pool_change_me dbname=cqyd_pool sslmode=disable",
		"pool_id":                 req.PoolID,
		"pool_name":               req.PoolName,
		"controller_id":           req.ControllerID,
		"token":                   poolToken,
		"scrape_interval_seconds": maxInt(req.ScrapeIntervalSecs, 15),
		"nodes":                   []any{},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func managedPoolsFromConfig(pools []config.PoolTarget) []shared.ManagedPool {
	out := make([]shared.ManagedPool, 0, len(pools))
	for _, pool := range pools {
		out = append(out, shared.ManagedPool{
			ID:           pool.ID,
			Name:         pool.Name,
			Endpoint:     pool.Endpoint,
			Token:        pool.Token,
			ControllerID: pool.Controller,
			Enabled:      true,
		})
	}
	return out
}

func poolTargetFromManaged(pool shared.ManagedPool) config.PoolTarget {
	return config.PoolTarget{
		ID:         pool.ID,
		Name:       pool.Name,
		Endpoint:   pool.Endpoint,
		Token:      pool.Token,
		Controller: pool.ControllerID,
	}
}

func absoluteURL(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path
}

func inferredHTTPEndpoint(r *http.Request, defaultPort int) (string, error) {
	host, err := requestClientHost(r)
	if err != nil {
		return "", err
	}
	return "http://" + hostWithPort(host, defaultPort), nil
}

func requestClientHost(r *http.Request) (string, error) {
	if trustProxyHeaders() {
		forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
		first := strings.TrimSpace(strings.Split(forwarded, ",")[0])
		if first != "" {
			return first, nil
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host, nil
	}
	if raw := strings.TrimSpace(r.RemoteAddr); raw != "" {
		return raw, nil
	}
	return "", fmt.Errorf("unable to determine client address")
}

func trustProxyHeaders() bool {
	for _, key := range []string{"CQYD_TRUST_PROXY_HEADERS", "cqyd_TRUST_PROXY_HEADERS", "cqyd_SERVER_TRUST_PROXY_HEADERS"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "1", "true", "yes", "on":
			return true
		}
	}
	return false
}

func hostWithPort(host string, port int) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s:%d", host, port)
}

func randomStr(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func listenHost(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil && h != "" {
		return h
	}
	if h := strings.TrimPrefix(addr, ":"); h != "" && addr != "" {
		return h
	}
	return "localhost"
}

func toFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		var f float64
		fmt.Sscanf(x, "%f", &f)
		return f
	default:
		return 0
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func atoiSafe(raw string) int {
	value, _ := strconv.Atoi(strings.TrimSpace(raw))
	return value
}

func normalizeName(name, fallback string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
			lastDash = false
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = fallback + "-" + time.Now().UTC().Format("20060102150405")
	}
	return out
}

func normalizeHTTPEndpoint(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	return endpoint
}

func (s *Server) normalizePoolEndpoint(endpoint string) string {
	return normalizeHTTPEndpoint(endpoint)
}

func upgradeToTLS(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	if u.Scheme != "http" {
		return endpoint
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Host
		port = ""
	}
	if port != "" {
		var n int
		if _, scanErr := fmt.Sscanf(port, "%d", &n); scanErr == nil {
			u.Host = net.JoinHostPort(host, fmt.Sprint(n+363))
		}
	}
	u.Scheme = "https"
	return u.String()
}

func (s *Server) currentSettings() shared.ServerRuntimeSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *Server) setSettings(settings shared.ServerRuntimeSettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = settings
}

func clampHours(raw string, fallback int) int {
	value := 0
	if strings.TrimSpace(raw) != "" {
		fmt.Sscanf(strings.TrimSpace(raw), "%d", &value)
	}
	if value <= 0 {
		value = fallback
	}
	if value <= 0 {
		value = 24
	}
	if value > 24*30 {
		value = 24 * 30
	}
	return value
}

func buildPoolSummaries(latest map[string]shared.PoolScrapeResponse, samples []shared.MetricSample) []shared.PoolDashboardSummary {
	byPool := map[string]*shared.PoolDashboardSummary{}
	seenLatest := map[string]map[string]bool{}
	for id, snapshot := range latest {
		byPool[id] = &shared.PoolDashboardSummary{
			ID:           id,
			Name:         snapshot.PoolName,
			NodeCount:    snapshot.NodeCount,
			Status:       snapshot.Status,
			LastScrapeAt: snapshot.ScrapedAt,
		}
		seenLatest[id] = map[string]bool{}
	}
	for _, sample := range samples {
		pool := byPool[sample.PoolID]
		if pool == nil {
			pool = &shared.PoolDashboardSummary{ID: sample.PoolID, Name: sample.PoolName}
			byPool[sample.PoolID] = pool
			seenLatest[sample.PoolID] = map[string]bool{}
		}
		pool.MetricCount++
		switch sample.MetricKey {
		case "cpu_usage_percent":
			if !seenLatest[sample.PoolID]["cpu"] {
				pool.LatestCPUUsage = sample.Value
				seenLatest[sample.PoolID]["cpu"] = true
			}
		case "memory_usage_percent":
			if !seenLatest[sample.PoolID]["mem"] {
				pool.LatestMemUsage = sample.Value
				seenLatest[sample.PoolID]["mem"] = true
			}
		case "gpu_core_usage_percent":
			if !seenLatest[sample.PoolID]["gpu"] {
				pool.LatestGPUUsage = sample.Value
				seenLatest[sample.PoolID]["gpu"] = true
			}
		}
	}
	for _, snapshot := range latest {
		pool := byPool[snapshot.PoolID]
		if pool == nil {
			continue
		}
		for _, state := range snapshot.NodeStates {
			switch {
			case state.AgentStatus == "在线":
				pool.AgentOnlineCount++
			case state.BMCStatus == "正常" && state.AgentStatus != "在线":
				pool.BMCOnlyCount++
			default:
				pool.ManualOnlyCount++
			}
		}
	}
	out := make([]shared.PoolDashboardSummary, 0, len(byPool))
	for _, pool := range byPool {
		out = append(out, *pool)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func buildControlNodeSummaries(states []shared.PoolNodeState, samples []shared.MetricSample) []shared.NodeDashboardSummary {
	return buildPoolNodeSummaries(states, samples)
}

func buildPoolNodeSummaries(states []shared.PoolNodeState, samples []shared.MetricSample) []shared.NodeDashboardSummary {
	byNode := map[string]*shared.NodeDashboardSummary{}
	seenLatest := map[string]map[string]bool{}
	for _, state := range states {
		byNode[state.NodeID] = &shared.NodeDashboardSummary{
			ID:               state.NodeID,
			Name:             state.NodeName,
			Address:          state.Address,
			Room:             state.Room,
			Rack:             state.Rack,
			Slot:             state.Slot,
			Status:           describeNodeStatus(state),
			ManualConfigured: state.ManualConfigured,
			BMCStatus:        state.BMCStatus,
			AgentStatus:      state.AgentStatus,
			LastScrapeAt:     state.LastScrapeAt,
			LastScrapeErr:    state.LastScrapeError,
		}
		seenLatest[state.NodeID] = map[string]bool{}
	}
	for _, sample := range samples {
		node := byNode[sample.NodeID]
		if node == nil {
			node = &shared.NodeDashboardSummary{ID: sample.NodeID, Name: sample.NodeName}
			byNode[sample.NodeID] = node
			seenLatest[sample.NodeID] = map[string]bool{}
		}
		node.MetricCount++
		switch sample.MetricKey {
		case "cpu_usage_percent":
			if !seenLatest[sample.NodeID]["cpu"] {
				node.LatestCPUUsage = sample.Value
				seenLatest[sample.NodeID]["cpu"] = true
			}
		case "memory_usage_percent":
			if !seenLatest[sample.NodeID]["mem"] {
				node.LatestMemUsage = sample.Value
				seenLatest[sample.NodeID]["mem"] = true
			}
		case "gpu_core_usage_percent":
			if !seenLatest[sample.NodeID]["gpu"] {
				node.LatestGPUUsage = sample.Value
				seenLatest[sample.NodeID]["gpu"] = true
			}
		}
	}
	out := make([]shared.NodeDashboardSummary, 0, len(byNode))
	for _, node := range byNode {
		out = append(out, *node)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func buildNodeMetricsResponse(poolID, poolName, nodeID string, hours int, states []shared.PoolNodeState, samples []shared.MetricSample) (shared.ControlNodeMetricsResponse, bool) {
	resp := shared.ControlNodeMetricsResponse{
		PoolID:    poolID,
		PoolName:  poolName,
		NodeID:    nodeID,
		Hours:     hours,
		Generated: time.Now().UTC(),
	}
	foundState := false
	for _, state := range states {
		if state.NodeID == nodeID {
			resp.NodeName = state.NodeName
			resp.NodeState = state
			foundState = true
			break
		}
	}
	grouped := map[string]*shared.MetricSeries{}
	for _, sample := range samples {
		if sample.NodeID != nodeID {
			continue
		}
		if resp.NodeName == "" {
			resp.NodeName = sample.NodeName
		}
		key := sample.MetricKey + "|" + sample.Scope
		series := grouped[key]
		if series == nil {
			series = &shared.MetricSeries{
				MetricKey: sample.MetricKey,
				Scope:     sample.Scope,
				Unit:      sample.Unit,
				Peak:      sample.Value,
			}
			grouped[key] = series
		}
		series.Points = append(series.Points, shared.SeriesPoint{CollectedAt: sample.CollectedAt, Value: sample.Value})
		series.Average += sample.Value
		if len(series.Points) == 1 {
			series.Latest = sample.Value
		}
		if sample.Value > series.Peak {
			series.Peak = sample.Value
		}
	}
	if resp.NodeName == "" && len(grouped) == 0 && !foundState {
		return resp, false
	}
	for _, series := range grouped {
		if len(series.Points) > 0 {
			series.Average /= float64(len(series.Points))
		}
		resp.AgentSeries = append(resp.AgentSeries, *series)
	}
	sort.Slice(resp.AgentSeries, func(i, j int) bool {
		if resp.AgentSeries[i].MetricKey == resp.AgentSeries[j].MetricKey {
			return resp.AgentSeries[i].Scope < resp.AgentSeries[j].Scope
		}
		return resp.AgentSeries[i].MetricKey < resp.AgentSeries[j].MetricKey
	})
	return resp, true
}

func describeNodeStatus(state shared.PoolNodeState) string {
	switch {
	case state.AgentStatus == "在线":
		return "Agent 在线"
	case state.AgentStatus != "" && state.AgentStatus != "在线":
		return "Agent 异常"
	case state.BMCStatus == "正常":
		return "仅 BMC"
	case state.ManualConfigured:
		return "仅手动"
	default:
		return "未配置"
	}
}

func verifyPassword(password, hash string) bool {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return false
	}
	if strings.HasPrefix(hash, "$2a$") || strings.HasPrefix(hash, "$2b$") || strings.HasPrefix(hash, "$2y$") {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	}
	return legacyMarketplaceSHA256PasswordHash(password) == hash
}

func legacyMarketplaceSHA256PasswordHash(password string) string {
	s := sha256.Sum256([]byte(password))
	return fmt.Sprintf("%x", s[:])
}

func containsStr(s []string, target string) bool {
	for _, v := range s {
		if v == target {
			return true
		}
	}
	return false
}

func fmtBytes(b int64) string {
	switch {
	case b < 1024:
		return fmt.Sprintf("%d B", b)
	case b < 1048576:
		return fmt.Sprintf("%.1f KiB", float64(b)/1024)
	case b < 1073741824:
		return fmt.Sprintf("%.1f MiB", float64(b)/1048576)
	default:
		return fmt.Sprintf("%.2f GiB", float64(b)/1073741824)
	}
}

// ---- Marketplace ----
var mktSessions = struct {
	sync.Mutex
	m map[string]marketplaceSession
}{m: make(map[string]marketplaceSession)}

type marketplaceSession struct {
	UserID   string    `json:"user_id"`
	Username string    `json:"username"`
	IsAdmin  bool      `json:"is_admin"`
	Expires  time.Time `json:"expires"`
}

type contextKey string

const mktSessionKey contextKey = "mktSession"

func (s *Server) mktSessionToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	return proto == "https"
}

func marketplaceSessionTokenHash(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return fmt.Sprintf("%x", sum[:])
}

func (s *Server) mktSetSession(w http.ResponseWriter, r *http.Request, userID, username string, isAdmin bool) error {
	token := s.mktSessionToken()
	expires := time.Now().Add(12 * time.Hour)
	ss := marketplaceSession{UserID: userID, Username: username, IsAdmin: isAdmin, Expires: expires}
	if err := s.store.CreateMarketplaceSession(r.Context(), serverdb.MarketplaceSession{TokenHash: marketplaceSessionTokenHash(token), UserID: userID, Username: username, IsAdmin: isAdmin, ExpiresAt: expires}); err != nil {
		return err
	}
	mktSessions.Lock()
	mktSessions.m[token] = ss
	mktSessions.Unlock()
	// #nosec G124 -- Secure is inferred from HTTPS/X-Forwarded-Proto so local HTTP development can still set the cookie.
	http.SetCookie(w, &http.Cookie{Name: "mkt_session", Value: token, Path: "/", HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: 43200})
	return nil
}

func (s *Server) mktGetSession(r *http.Request) (marketplaceSession, bool) {
	c, err := r.Cookie("mkt_session")
	if err != nil {
		return marketplaceSession{}, false
	}
	mktSessions.Lock()
	ss, ok := mktSessions.m[c.Value]
	if ok && !time.Now().After(ss.Expires) {
		mktSessions.Unlock()
		return ss, true
	}
	if ok {
		delete(mktSessions.m, c.Value)
	}
	mktSessions.Unlock()
	dbSession, err := s.store.GetMarketplaceSession(r.Context(), marketplaceSessionTokenHash(c.Value))
	if err != nil {
		return marketplaceSession{}, false
	}
	ss = marketplaceSession{UserID: dbSession.UserID, Username: dbSession.Username, IsAdmin: dbSession.IsAdmin, Expires: dbSession.ExpiresAt}
	mktSessions.Lock()
	mktSessions.m[c.Value] = ss
	mktSessions.Unlock()
	return ss, true
}

func (s *Server) mktClearSession(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie("mkt_session")
	if c != nil {
		mktSessions.Lock()
		delete(mktSessions.m, c.Value)
		mktSessions.Unlock()
		_ = s.store.DeleteMarketplaceSession(r.Context(), marketplaceSessionTokenHash(c.Value))
	}
	// #nosec G124 -- Secure is inferred from HTTPS/X-Forwarded-Proto so local HTTP development can still clear the cookie.
	http.SetCookie(w, &http.Cookie{Name: "mkt_session", Value: "", Path: "/", HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func (s *Server) authMktAPI(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ses, ok := s.getMarketplaceSession(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var user shared.MarketplaceUser
		ses, user, ok = s.validateMarketplaceSession(r.Context(), ses)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		_ = user
		ctx := context.WithValue(r.Context(), mktSessionKey, ses)
		fn(w, r.WithContext(ctx))
	}
}

func (s *Server) validateMarketplaceSession(ctx context.Context, ses marketplaceSession) (marketplaceSession, shared.MarketplaceUser, bool) {
	var user shared.MarketplaceUser
	if s == nil || s.store == nil {
		return ses, user, false
	}
	user, err := s.store.GetMarketplaceUser(ctx, ses.UserID)
	if err != nil {
		return ses, user, false
	}
	if err := marketplaceUserCanStartRequest(user); err != nil {
		return ses, user, false
	}
	ses.Username = user.Username
	ses.IsAdmin = user.IsAdmin
	return ses, user, true
}

func (s *Server) getMarketplaceSession(r *http.Request) (marketplaceSession, bool) {
	if ses, ok := r.Context().Value(mktSessionKey).(marketplaceSession); ok {
		return ses, true
	}
	return s.mktGetSession(r)
}

func (s *Server) authMktAdmin(fn http.HandlerFunc) http.HandlerFunc {
	return s.authMktAPI(func(w http.ResponseWriter, r *http.Request) {
		ses := r.Context().Value(mktSessionKey).(marketplaceSession)
		if !ses.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		fn(w, r)
	})
}

func (s *Server) handleMarketplaceLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	// Brute force protection: per-IP rate limit on login attempts
	clientIP, _ := requestClientHost(r)
	if ipTracker := getAuthRateTracker(); ipTracker != nil {
		// Stricter limit for auth endpoints: 10 attempts per 60s per IP
		if allowed, reason := ipTracker.AllowAndRecordIP("auth:" + clientIP); !allowed {
			writeErr(w, http.StatusTooManyRequests, reason)
			return
		}
	}
	var p struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := s.store.GetMarketplaceUserByUsername(r.Context(), strings.TrimSpace(p.Username))
	if err != nil || u.Disabled || !verifyPassword(p.Password, u.PasswordHash) {
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if err := s.mktSetSession(w, r, u.ID, u.Username, u.IsAdmin); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, marketplaceUserSessionPayload(u, true))
}

func marketplaceUserSessionPayload(u shared.MarketplaceUser, authenticated bool) map[string]any {
	return map[string]any{
		"authenticated":     authenticated,
		"user_id":           u.ID,
		"username":          u.Username,
		"display_name":      u.DisplayName,
		"is_admin":          u.IsAdmin,
		"balance":           u.Balance,
		"total_recharged":   u.TotalRecharged,
		"total_spent":       u.TotalSpent,
		"group_id":          u.GroupID,
		"group_name":        u.GroupName,
		"rate_group_id":     u.RateGroupID,
		"rate_group_name":   u.RateGroupName,
		"model_group_ids":   u.ModelGroupIDs,
		"model_group_names": u.ModelGroupNames,
	}
}

func (s *Server) handleMarketplaceRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	// Brute force protection: per-IP rate limit on registration
	clientIP, _ := requestClientHost(r)
	if ipTracker := getAuthRateTracker(); ipTracker != nil {
		if allowed, reason := ipTracker.AllowAndRecordIP(clientIP); !allowed {
			writeErr(w, http.StatusTooManyRequests, reason)
			return
		}
	}
	var p struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		InviteCode  string `json:"invite_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	settings, err := s.store.GetMarketplaceRegistrationSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := marketplaceRegistrationAllowed(settings, p.InviteCode); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	u, err := s.store.RegisterMarketplaceUser(r.Context(), p.Username, p.Password, p.DisplayName, settings, p.InviteCode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.mktSetSession(w, r, u.ID, u.Username, u.IsAdmin); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, marketplaceUserSessionPayload(u, true))
}

func (s *Server) handleMarketplaceLogout(w http.ResponseWriter, r *http.Request) {
	s.mktClearSession(w, r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleMarketplaceSession(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.mktGetSession(r)
	if !ok {
		writeJSON(w, map[string]any{"authenticated": false})
		return
	}
	_, user, ok := s.validateMarketplaceSession(r.Context(), ss)
	if !ok {
		s.mktClearSession(w, r)
		writeJSON(w, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, marketplaceUserSessionPayload(user, true))
}

func (s *Server) handleMarketplaceProfile(w http.ResponseWriter, r *http.Request) {
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		u, err := s.store.GetMarketplaceUser(r.Context(), ss.UserID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
		payload := marketplaceUserSessionPayload(u, true)
		settings, err := s.store.GetMarketplaceUserSettings(r.Context(), ss.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		payload["settings"] = settings
		writeJSON(w, payload)
	case http.MethodPut:
		var p struct {
			DisplayName *string        `json:"display_name"`
			Settings    map[string]any `json:"settings"`
		}
		var settings map[string]any
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		u, err := s.store.GetMarketplaceUser(r.Context(), ss.UserID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if p.DisplayName != nil {
			u, err = s.store.UpdateMarketplaceUserProfile(r.Context(), ss.UserID, *p.DisplayName)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if p.Settings != nil {
			settings := marketplaceNormalizeProfileSettings(p.Settings, ss.IsAdmin)
			if err := s.store.UpdateMarketplaceUserSettings(r.Context(), ss.UserID, settings); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.profile.update", "marketplace_user", ss.UserID, map[string]any{"display_name": u.DisplayName})
		payload := marketplaceUserSessionPayload(u, true)
		settings, err = s.store.GetMarketplaceUserSettings(r.Context(), ss.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		payload["settings"] = settings
		writeJSON(w, payload)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT only")
	}
}

func marketplaceNormalizeProfileSettings(in map[string]any, isAdmin bool) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"notify_type", "notification_email", "webhook_url", "webhook_secret", "bark_url", "gotify_url", "gotify_token"} {
		if v, ok := in[k]; ok {
			out[k] = strings.TrimSpace(fmt.Sprint(v))
		}
	}
	boolFields := []string{"accept_unset_model_ratio_model", "record_ip_log"}
	if isAdmin {
		boolFields = append(boolFields, "upstream_model_update_notify_enabled")
	}
	for _, k := range boolFields {
		if v, ok := in[k]; ok {
			s := strings.TrimSpace(fmt.Sprint(v))
			out[k] = v == true || strings.EqualFold(s, "true") || s == "1"
		}
	}
	if v, ok := in["quota_warning_threshold"]; ok {
		if n, err := strconv.ParseFloat(fmt.Sprint(v), 64); err == nil && n >= 0 {
			out["quota_warning_threshold"] = n
		}
	}
	if v, ok := in["gotify_priority"]; ok {
		if n, err := strconv.Atoi(fmt.Sprint(v)); err == nil {
			if n < 0 {
				n = 0
			}
			if n > 10 {
				n = 10
			}
			out["gotify_priority"] = n
		}
	}
	if strings.TrimSpace(fmt.Sprint(out["notify_type"])) == "" {
		out["notify_type"] = "email"
	}
	if _, ok := out["quota_warning_threshold"]; !ok {
		out["quota_warning_threshold"] = 0
	}
	if _, ok := out["gotify_priority"]; !ok {
		out["gotify_priority"] = 5
	}
	return out
}

func (s *Server) handleMarketplacePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "PUT only")
		return
	}
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	var p struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.ChangeMarketplacePassword(r.Context(), ss.UserID, p.OldPassword, p.NewPassword); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// Models
func (s *Server) handleMarketplaceModels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListMarketplaceModels(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		if !ss.IsAdmin {
			var userGroup shared.MarketplaceUserGroup
			user, userErr := s.store.GetMarketplaceUser(r.Context(), ss.UserID)
			if userErr != nil {
				writeErr(w, http.StatusInternalServerError, userErr.Error())
				return
			}
			userGroup, _, policyErr := s.marketplaceEffectiveUserPolicy(r.Context(), user)
			if policyErr != nil {
				writeErr(w, http.StatusInternalServerError, policyErr.Error())
				return
			}
			channels, err := s.store.ListMarketplaceChannels(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			providers, err := s.store.ListMarketplaceProviders(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			items = marketplaceUserCatalogModels(items, shared.MarketplaceKey{}, userGroup, channels, providers)
		}
		if items == nil {
			items = []shared.MarketplaceModel{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		if !ss.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		req, err := decodeMarketplaceModelCreateRequest(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		existing, err := s.store.ListMarketplaceModels(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := validateMarketplaceModelIdentity(existing, req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		item, err := s.store.CreateMarketplaceModel(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, item)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMarketplaceModelByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/models/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	if !ss.IsAdmin || r.Method != http.MethodDelete {
		writeErr(w, http.StatusForbidden, "")
		return
	}
	if err := s.store.DeleteMarketplaceModel(r.Context(), id); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleMarketplaceModelBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req marketplaceModelBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "ids required")
		return
	}
	if req.Enabled == nil && req.InputPricePer1K == nil && req.CacheWritePricePer1K == nil && req.CacheReadPricePer1K == nil && req.OutputPricePer1K == nil && req.InputCostPer1K == nil && req.CacheWriteCostPer1K == nil && req.CacheReadCostPer1K == nil && req.OutputCostPer1K == nil && req.InputPricePerMillion == nil && req.CacheWritePricePerMillion == nil && req.CacheReadPricePerMillion == nil && req.OutputPricePerMillion == nil && req.InputCostPerMillion == nil && req.CacheWriteCostPerMillion == nil && req.CacheReadCostPerMillion == nil && req.OutputCostPerMillion == nil && req.UnitPrice == nil && req.UnitCost == nil && strings.TrimSpace(req.BillingUnit) == "" && strings.TrimSpace(req.RateGroupID) == "" && strings.TrimSpace(req.VisibilityScope) == "" {
		writeErr(w, http.StatusBadRequest, "batch change required")
		return
	}
	patch := marketplaceModelBatchPatch(req)
	if err := s.store.BulkUpdateMarketplaceModels(r.Context(), req.IDs, patch); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(req.IDs)})
}

func marketplaceExportIDsFromRequest(r *http.Request) ([]string, error) {
	ids := normalizeStringList(strings.Split(r.URL.Query().Get("ids"), ","))
	if r.Method == http.MethodPost {
		var req struct {
			IDs []string `json:"ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			return nil, err
		}
		if len(req.IDs) > 0 {
			ids = normalizeStringList(req.IDs)
		}
	}
	return ids, nil
}

func (s *Server) handleMarketplaceModelExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
		return
	}
	ids, err := marketplaceExportIDsFromRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, marketplaceModelExportPayload(items, ids))
}

func (s *Server) handleMarketplaceModelMappingTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Model     string `json:"model"`
		ChannelID string `json:"channel_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	models, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	channels, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	resolved, ok := resolveMarketplaceModelMapping(req.Model, models, channels, req.ChannelID)
	if !ok {
		writeErr(w, http.StatusNotFound, "model mapping not found")
		return
	}
	writeJSON(w, resolved)
}

func (s *Server) handleMarketplaceModelImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req marketplaceModelImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	models := buildMarketplaceModelsForImport(req)
	if len(models) == 0 {
		writeErr(w, http.StatusBadRequest, "models is required")
		return
	}
	imported, err := s.store.UpsertMarketplaceModels(r.Context(), models)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"items": imported, "total": len(imported)})
}

// Keys
func (s *Server) handleMarketplaceKeys(w http.ResponseWriter, r *http.Request) {
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListMarketplaceKeys(r.Context(), ss.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceKey{}
		}
		writeJSON(w, sanitizeMarketplaceKeysForList(items))
	case http.MethodPost:
		var req shared.MarketplaceKey
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		k, err := s.store.CreateMarketplaceKeyWithOptions(r.Context(), ss.UserID, req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, k)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMarketplaceKeyByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/keys/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		ownerID := ses.UserID
		if ses.IsAdmin {
			ownerID = ""
		}
		k, err := s.store.GetMarketplaceKey(r.Context(), id, ownerID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "key not found")
			return
		}
		if !ses.IsAdmin && k.UserID != ses.UserID {
			writeErr(w, http.StatusForbidden, "cannot view another user's key")
			return
		}
		k.KeyPreview = maskMarketplaceSecret(k.KeyValue)
		s.logMarketplaceAudit(r.Context(), r, "marketplace.key.reveal", "marketplace_key", id, map[string]any{"user_id": k.UserID})
		writeJSON(w, k)
	case http.MethodPut:
		var k shared.MarketplaceKey
		if err := json.NewDecoder(r.Body).Decode(&k); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ownerID := ses.UserID
		if ses.IsAdmin {
			ownerID = ""
		}
		existing, err := s.store.GetMarketplaceKey(r.Context(), id, ownerID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "key not found")
			return
		}
		if !ses.IsAdmin && existing.UserID != ses.UserID {
			writeErr(w, http.StatusForbidden, "cannot modify another user's key")
			return
		}
		k = marketplaceKeyUpdatePayload(existing, k)
		if err := s.store.UpdateMarketplaceKey(r.Context(), k); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.key.update", "marketplace_key", id, map[string]any{"enabled": k.Enabled, "user_id": k.UserID})
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		ownerID := ses.UserID
		if ses.IsAdmin {
			ownerID = ""
		}
		if err := s.store.DeleteMarketplaceKey(r.Context(), id, ownerID); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.key.delete", "marketplace_key", id, map[string]any{"user_id": ses.UserID})
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT/DELETE only")
	}
}

// Usage
func (s *Server) handleMarketplaceRequestLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	statusCode := 0
	if v := strings.TrimSpace(r.URL.Query().Get("status_code")); v != "" {
		statusCode = atoiSafe(v)
	}
	limit := atoiSafe(r.URL.Query().Get("limit"))
	offset := atoiSafe(r.URL.Query().Get("offset"))
	var stream *bool
	if v := strings.TrimSpace(r.URL.Query().Get("stream")); v != "" {
		b := strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "yes")
		stream = &b
	}
	createdFrom, err := parseMarketplaceRequestLogTime(r.URL.Query().Get("created_from"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid created_from")
		return
	}
	createdTo, err := parseMarketplaceRequestLogTime(r.URL.Query().Get("created_to"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid created_to")
		return
	}
	userID := ses.UserID
	if ses.IsAdmin {
		userID = r.URL.Query().Get("user_id")
	}
	items, err := s.store.ListMarketplaceRequestLogs(r.Context(), shared.MarketplaceRequestLogFilter{
		UserID: userID, KeyID: r.URL.Query().Get("key_id"), Model: r.URL.Query().Get("model"), ChannelID: r.URL.Query().Get("channel_id"), RequestID: r.URL.Query().Get("request_id"), ErrorType: r.URL.Query().Get("error_type"), Stream: stream, StatusCode: statusCode, CreatedFrom: createdFrom, CreatedTo: createdTo, Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []shared.MarketplaceRequestLog{}
	}
	writeJSON(w, items)
}

func (s *Server) handleMarketplaceAuditEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	if !ses.IsAdmin {
		writeErr(w, http.StatusForbidden, "admin required")
		return
	}
	limit := atoiSafe(r.URL.Query().Get("limit"))
	offset := atoiSafe(r.URL.Query().Get("offset"))
	items, err := s.store.ListAuditEventsByRole(r.Context(), "marketplace", limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []shared.AuditEvent{}
	}
	writeJSON(w, items)
}

func (s *Server) handleMarketplaceUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	userID := ss.UserID
	if ss.IsAdmin {
		userID = r.URL.Query().Get("user_id")
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, err := s.store.ListMarketplaceUsagePaged(r.Context(), userID, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []shared.MarketplaceUsage{}
	}
	writeJSON(w, items)
}

func (s *Server) handleMarketplaceSystemSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetMarketplaceSystemSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, normalizeMarketplaceSystemSettings(settings))
	case http.MethodPut:
		var settings shared.MarketplaceSystemSettings
		if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		settings = normalizeMarketplaceSystemSettings(settings)
		if err := s.store.PutMarketplaceSystemSettings(r.Context(), settings); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		runtimeSettings := s.currentSettings()
		runtimeSettings.RetentionDays = settings.LogRetentionDays
		if saved, err := s.store.PutRuntimeSettings(r.Context(), runtimeSettings); err == nil {
			s.setSettings(saved)
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.system.update", "marketplace_system", "global", map[string]any{"platform_name": settings.PlatformName, "global_timeout_seconds": settings.GlobalTimeoutSecs, "global_retry_count": settings.GlobalRetryCount, "log_retention_days": settings.LogRetentionDays})
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT only")
	}
}

func (s *Server) handleMarketplaceRiskSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetMarketplaceRiskSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, settings)
	case http.MethodPut:
		var settings shared.MarketplaceRiskSettings
		if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.PutMarketplaceRiskSettings(r.Context(), settings); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.risk.update", "marketplace_risk", "global", map[string]any{"enabled": settings.Enabled, "failure_window_minutes": settings.FailureWindowMinutes, "max_failures_per_window": settings.MaxFailuresPerWindow, "user_request_window_minutes": settings.UserRequestWindowMinutes, "max_user_requests_per_window": settings.MaxUserRequestsPerWindow})
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT only")
	}
}

func (s *Server) handleMarketplaceSystemOptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetMarketplaceSystemSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		runtime := map[string]string{}
		for _, def := range marketplaceSystemOptionDefinitions() {
			if v, _ := s.store.GetRuntimeValue(r.Context(), def.RuntimeKey); strings.TrimSpace(v) != "" {
				runtime[def.RuntimeKey] = v
			}
		}
		writeJSON(w, map[string]any{
			"success": true,
			"message": "",
			"data":    marketplaceSystemSettingsToOptions(settings, runtime),
		})
	case http.MethodPut, http.MethodPatch:
		var req struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if r.Method == http.MethodPatch {
			pathKey := strings.TrimPrefix(r.URL.Path, "/api/marketplace/system-options/")
			if pathKey != "" && pathKey != r.URL.Path {
				if decoded, err := url.PathUnescape(pathKey); err == nil {
					req.Key = decoded
				} else {
					req.Key = pathKey
				}
			}
		}
		def, value, err := normalizeMarketplaceSystemOptionUpdate(req.Key, req.Value)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if def.Sensitive && value == "" && strings.TrimSpace(fmt.Sprint(req.Value)) == "********" {
			writeJSON(w, map[string]any{"success": true, "message": "", "key": def.Key})
			return
		}
		if err := s.store.SetRuntimeValue(r.Context(), def.RuntimeKey, value); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if def.Key == "RegisterEnabled" || def.Key == "PasswordRegisterEnabled" || def.Key == "QuotaForNewUser" {
			reg, err := s.store.GetMarketplaceRegistrationSettings(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			switch def.Key {
			case "RegisterEnabled", "PasswordRegisterEnabled":
				reg.RegisterEnabled = strings.EqualFold(value, "true")
			case "QuotaForNewUser":
				reg.DefaultBalance, _ = strconv.ParseFloat(value, 64)
			}
			if err := s.store.PutMarketplaceRegistrationSettings(r.Context(), reg); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		s.logMarketplaceAudit(r.Context(), r, "marketplace.system_option.update", "marketplace_system_option", def.Key, map[string]any{"key": def.Key, "runtime_key": def.RuntimeKey, "operator": ss.UserID})
		writeJSON(w, map[string]any{"success": true, "message": "", "key": def.Key})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT/PATCH only")
	}
}

func marketplacePublicSystemSettingsPayload(settings shared.MarketplaceSystemSettings) map[string]any {
	settings = normalizeMarketplaceSystemSettings(settings)
	return map[string]any{
		"platform_name":         settings.PlatformName,
		"logo_url":              settings.LogoURL,
		"announcement":          settings.Announcement,
		"footer_text":           settings.FooterText,
		"support_url":           settings.SupportURL,
		"home_title":            settings.HomeTitle,
		"home_subtitle":         settings.HomeSubtitle,
		"announcements":         settings.Announcements,
		"announcements_enabled": settings.AnnouncementsEnabled,
		"api_info":              settings.APIInfo,
		"api_info_enabled":      settings.APIInfoEnabled,
		"faq":                   settings.FAQ,
		"faq_enabled":           settings.FAQEnabled,
		"console_docs_url":      settings.ConsoleDocsURL,
		"changelog_url":         settings.ChangelogURL,
	}
}

func (s *Server) handleMarketplacePublicSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	settings, err := s.store.GetMarketplaceSystemSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, marketplacePublicSystemSettingsPayload(settings))
}

func (s *Server) handleMarketplaceRegistration(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetMarketplaceRegistrationSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, settings)
	case http.MethodPut:
		var settings shared.MarketplaceRegistrationSettings
		if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.PutMarketplaceRegistrationSettings(r.Context(), settings); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/PUT only")
	}
}

func (s *Server) handleMarketplaceInvites(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := atoiSafe(r.URL.Query().Get("limit"))
		offset := atoiSafe(r.URL.Query().Get("offset"))
		items, err := s.store.ListMarketplaceInviteCodesPaged(r.Context(), limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceInviteCode{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		var invite shared.MarketplaceInviteCode
		if err := json.NewDecoder(r.Body).Decode(&invite); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		created, err := s.store.CreateMarketplaceInviteCode(r.Context(), invite)
		if err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceInviteByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/invites/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "invite id required")
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceInviteCode(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "DELETE only")
	}
}

// Users (admin)
func (s *Server) handleMarketplaceUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListMarketplaceUsers(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceUser{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		var p struct {
			Username       string   `json:"username"`
			Password       string   `json:"password"`
			DisplayName    string   `json:"display_name"`
			GroupID        string   `json:"group_id"`
			RateGroupID    string   `json:"rate_group_id"`
			ModelGroupIDs  []string `json:"model_group_ids"`
			InitialBalance float64  `json:"initial_balance"`
		}
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		u, err := s.store.CreateMarketplaceUserWithOptions(r.Context(), p.Username, p.Password, p.DisplayName, p.GroupID, p.RateGroupID, normalizeStringList(p.ModelGroupIDs), p.InitialBalance)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, u)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMarketplaceUserByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/users/"), "/")
	if path == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	parts := strings.Split(path, "/")
	id := parts[0]
	if len(parts) > 1 {
		if len(parts) != 2 {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		switch parts[1] {
		case "balance":
			s.handleMarketplaceUserBalance(w, r, id)
			return
		case "balance-transactions":
			s.handleMarketplaceUserBalanceTransactions(w, r, id)
			return
		default:
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
	}
	switch r.Method {
	case http.MethodPut:
		var u shared.MarketplaceUser
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		u.ID = id
		if err := s.store.UpdateMarketplaceUser(r.Context(), u); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.user.update", "marketplace_user", id, map[string]any{"disabled": u.Disabled, "is_admin": u.IsAdmin, "group_id": u.GroupID, "rate_group_id": u.RateGroupID, "model_group_ids": u.ModelGroupIDs})
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceUser(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.user.delete", "marketplace_user", id, nil)
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "PUT/DELETE only")
	}
}

func (s *Server) handleMarketplaceRechargePlans(w http.ResponseWriter, r *http.Request) {
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListMarketplaceRechargePlans(r.Context(), ses.IsAdmin)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceRechargePlan{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		if !ses.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		var plan shared.MarketplaceRechargePlan
		if err := json.NewDecoder(r.Body).Decode(&plan); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		plan = normalizeMarketplaceRechargePlan(plan)
		created, err := s.store.CreateMarketplaceRechargePlan(r.Context(), plan)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.recharge_plan.create", "marketplace_recharge_plan", created.ID, map[string]any{"amount": created.Amount, "credit_amount": created.CreditAmount, "price": created.Price})
		writeJSON(w, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceRechargeOrders(w http.ResponseWriter, r *http.Request) {
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		userID := ""
		if !ses.IsAdmin {
			userID = ses.UserID
		}
		limit := atoiSafe(r.URL.Query().Get("limit"))
		offset := atoiSafe(r.URL.Query().Get("offset"))
		items, err := s.store.ListMarketplaceRechargeOrdersPaged(r.Context(), userID, limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceRechargeOrder{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req marketplaceRechargeOrderCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		order, err := s.store.CreateMarketplaceRechargeOrder(r.Context(), ses.UserID, req.PlanID, req.PaymentMethod)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, order)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceRechargeOrderByID(w http.ResponseWriter, r *http.Request) {
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/recharge/orders/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "confirm" {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if !ses.IsAdmin {
		writeErr(w, http.StatusForbidden, "admin required")
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	order, err := s.store.ConfirmMarketplaceRechargeOrder(r.Context(), parts[0], ses.UserID, map[string]any{"source": "admin"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.logMarketplaceAudit(r.Context(), r, "marketplace.recharge_order.confirm", "marketplace_recharge_order", order.ID, map[string]any{"user_id": order.UserID, "credit_amount": order.CreditAmount})
	writeJSON(w, order)
}

func (s *Server) handleMarketplaceRechargeCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if !s.requireMarketplaceIntegration(w, r) {
		return
	}
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	orderID, _ := req["order_id"].(string)
	if strings.TrimSpace(orderID) == "" {
		writeErr(w, http.StatusBadRequest, "order_id required")
		return
	}
	order, err := s.store.ConfirmMarketplaceRechargeOrder(r.Context(), orderID, "payment_callback", req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, order)
}

func (s *Server) handleMarketplaceRedeemCodes(w http.ResponseWriter, r *http.Request) {
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	switch r.Method {
	case http.MethodGet:
		if !ses.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		limit := atoiSafe(r.URL.Query().Get("limit"))
		offset := atoiSafe(r.URL.Query().Get("offset"))
		items, err := s.store.ListMarketplaceRedeemCodesPaged(r.Context(), limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceRedeemCode{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.MarketplaceRedeemCode
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if ses.IsAdmin && req.CreditAmount > 0 {
			created, err := s.store.CreateMarketplaceRedeemCode(r.Context(), normalizeMarketplaceRedeemCode(req))
			if err != nil {
				writeMarketplaceStoreErr(w, err)
				return
			}
			s.logMarketplaceAudit(r.Context(), r, "marketplace.redeem_code.create", "marketplace_redeem_code", created.ID, map[string]any{"credit_amount": created.CreditAmount, "max_uses": created.MaxUses})
			writeJSON(w, created)
			return
		}
		code := strings.TrimSpace(req.Code)
		if code == "" {
			writeErr(w, http.StatusBadRequest, "code required")
			return
		}
		tx, err := s.store.RedeemMarketplaceCode(r.Context(), ses.UserID, code)
		if err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, tx)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceUserBalance(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	var p struct {
		Amount      float64 `json:"amount"`
		Kind        string  `json:"kind"`
		Description string  `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	tx, err := s.store.AdjustMarketplaceUserBalance(r.Context(), id, p.Amount, p.Kind, p.Description, ss.UserID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.logMarketplaceAudit(r.Context(), r, "marketplace.user.balance_adjust", "marketplace_user", id, map[string]any{"amount": p.Amount, "kind": p.Kind, "description": p.Description})
	writeJSON(w, tx)
}

func (s *Server) handleMarketplaceUserBalanceTransactions(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			offset = parsed
		}
	}
	items, err := s.store.ListMarketplaceBalanceTransactionsPaged(r.Context(), id, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []shared.MarketplaceBalanceTransaction{}
	}
	writeJSON(w, items)
}

// Providers (admin)
func (s *Server) handleMarketplaceProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListMarketplaceProviders(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceProvider{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.MarketplaceProvider
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.BaseURL) != "" {
			if err := validateMarketplaceUpstreamBaseURL(req.BaseURL); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		item, err := s.store.CreateMarketplaceProvider(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, item)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMarketplaceProviderByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/providers/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		body, _ := json.Marshal(raw)
		var p shared.MarketplaceProvider
		if err := json.Unmarshal(body, &p); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		existing, err := s.store.GetMarketplaceProvider(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusNotFound, "provider not found")
			return
		}
		if _, ok := raw["api_key"]; !ok || strings.TrimSpace(p.APIKey) == "" {
			p.APIKey = existing.APIKey
		}
		p.ID = id
		if strings.TrimSpace(p.BaseURL) != "" {
			if err := validateMarketplaceUpstreamBaseURL(p.BaseURL); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if err := s.store.UpdateMarketplaceProvider(r.Context(), p); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceProvider(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "PUT/DELETE only")
	}
}

// Stats (admin)
func (s *Server) handleMarketplaceStats(w http.ResponseWriter, r *http.Request) {
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	userID := ""
	if !ses.IsAdmin {
		userID = ses.UserID
	}
	stats, err := s.store.GetMarketplaceScopedStats(r.Context(), userID, ses.IsAdmin)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ses.IsAdmin {
		user, userErr := s.store.GetMarketplaceUser(r.Context(), ses.UserID)
		if userErr != nil {
			writeErr(w, http.StatusInternalServerError, userErr.Error())
			return
		}
		if err := s.filterMarketplaceStatsByUserPolicy(r.Context(), stats, user); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, stats)
}

func (s *Server) filterMarketplaceStatsByUserPolicy(ctx context.Context, stats map[string]any, user shared.MarketplaceUser) error {
	group, _, policyErr := s.marketplaceEffectiveUserPolicy(ctx, user)
	if policyErr != nil {
		return policyErr
	}
	rows, ok := stats["model_health"].([]map[string]any)
	if !ok {
		return nil
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		model := strings.TrimSpace(fmt.Sprint(row["model"]))
		internal := strings.TrimSpace(fmt.Sprint(row["internal_model"]))
		resolved := marketplaceModelMappingResolution{
			RequestedModel: model,
			InternalModel:  internal,
			DisplayModel:   model,
			UpstreamModel:  internal,
		}
		if group.ID != "" && group.Enabled && len(group.ModelAllowlist) > 0 && !marketplaceModelAllowedByKey(group.ModelAllowlist, resolved) {
			continue
		}
		sanitized := make(map[string]any, len(row))
		for k, v := range row {
			sanitized[k] = v
		}
		sanitized["internal_model"] = model
		filtered = append(filtered, sanitized)
	}
	stats["model_health"] = filtered
	return nil
}

func (s *Server) handleMarketplaceRevenueStats(w http.ResponseWriter, r *http.Request) {
	// Revenue by model in last 30 days from usage records
	rows, err := s.store.QueryMarketplaceRevenueStats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, rows)
}

// Channels (admin)
func (s *Server) handleMarketplacePlaygroundRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	ss := r.Context().Value(mktSessionKey).(marketplaceSession)
	var req marketplacePlaygroundRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Prompt) == "" {
		writeErr(w, http.StatusBadRequest, "model and prompt required")
		return
	}
	key, err := s.marketplacePlaygroundKey(r.Context(), ss.UserID, req.KeyID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !key.Enabled {
		writeErr(w, http.StatusForbidden, "所选密钥已禁用")
		return
	}
	if !isMarketplaceToken(key.KeyValue) {
		writeErr(w, http.StatusInternalServerError, "模型体验密钥不可用")
		return
	}
	body := buildMarketplacePlaygroundRequestBody(req)
	started := time.Now()
	proxyReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	proxyReq.Header.Set("Content-Type", "application/json")
	proxyReq.Header.Set("Authorization", "Bearer "+key.KeyValue)
	proxyReq.RemoteAddr = r.RemoteAddr
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		proxyReq.Header.Set("X-Forwarded-For", forwarded)
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		proxyReq.Header.Set("X-Real-IP", realIP)
	}
	rec := newMarketplacePlaygroundRecorder()
	s.handleMarketplaceOpenAIProxy(rec, proxyReq)
	elapsed := time.Since(started).Milliseconds()
	raw := rec.body.Bytes()
	if rec.statusCode >= 400 {
		errorHeader := rec.Header().Clone()
		if errorHeader.Get("X-Cqyd-Upstream-Request-Id") == "" {
			errorHeader.Set("X-Cqyd-Upstream-Request-Id", proxyReq.Header.Get("X-Cqyd-Upstream-Request-Id"))
		}
		status, payload := marketplacePlaygroundErrorResponse(rec.statusCode, errorHeader, raw)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": payload})
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	usage := openAIUsageFromResponse(raw)
	content := marketplacePlaygroundContent(parsed)
	reasoning := marketplacePlaygroundReasoning(parsed)
	if content == "" && req.Stream {
		content = marketplacePlaygroundStreamContent(raw)
	}
	if reasoning == "" && req.Stream {
		reasoning = marketplacePlaygroundStreamReasoning(raw)
	}
	result := marketplacePlaygroundResult{
		Model:             req.Model,
		Content:           content,
		ReasoningContent:  reasoning,
		KeyID:             key.ID,
		KeyName:           key.Name,
		RequestID:         rec.Header().Get("X-Request-Id"),
		UpstreamRequestID: firstNonEmpty(rec.Header().Get("X-Cqyd-Upstream-Request-Id"), proxyReq.Header.Get("X-Cqyd-Upstream-Request-Id")),
		ElapsedMs:         elapsed,
		PromptTokens:      int(usage.PromptTokens),
		CompletionTokens:  int(usage.CompletionTokens),
		TotalTokens:       int(usage.PromptTokens + usage.CompletionTokens),
		Stream:            req.Stream,
		ToolTest:          req.ToolTest,
		Raw:               parsed,
	}
	usageRows, _ := s.store.ListMarketplaceUsage(r.Context(), ss.UserID)
	for _, row := range usageRows {
		if row.KeyID == key.ID && row.Model == req.Model && time.Since(row.CreatedAt) < 2*time.Minute {
			result.ChannelID = row.ChannelID
			result.ProviderID = row.ProviderID
			result.PromptTokens = row.PromptTokens
			result.CompletionTokens = row.CompletionTokens
			result.TotalTokens = row.TotalTokens
			result.TotalCost = row.TotalCost
			result.TotalRevenue = row.TotalRevenue
			result.Spend = row.TotalRevenue
			break
		}
	}
	writeJSON(w, result)
}

type marketplacePlaygroundRecorder struct {
	header     http.Header
	statusCode int
	body       bytes.Buffer
}

func newMarketplacePlaygroundRecorder() *marketplacePlaygroundRecorder {
	return &marketplacePlaygroundRecorder{header: http.Header{}, statusCode: http.StatusOK}
}

func (r *marketplacePlaygroundRecorder) Header() http.Header { return r.header }

func (r *marketplacePlaygroundRecorder) WriteHeader(code int) { r.statusCode = code }

func (r *marketplacePlaygroundRecorder) Write(p []byte) (int, error) {
	if r.statusCode == 0 {
		r.statusCode = http.StatusOK
	}
	return r.body.Write(p)
}

func (r *marketplacePlaygroundRecorder) Flush() {}

func (s *Server) marketplacePlaygroundKey(ctx context.Context, userID, keyID string) (shared.MarketplaceKey, error) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return shared.MarketplaceKey{}, fmt.Errorf("请先创建密钥并在模型体验中选择消耗密钥")
	}
	key, err := s.store.GetMarketplaceKey(ctx, keyID, userID)
	if err != nil {
		return shared.MarketplaceKey{}, fmt.Errorf("所选密钥不存在或不属于当前用户")
	}
	return key, nil
}

func localMarketplaceGatewayURL(listenAddr, path string) string {
	listenAddr = strings.TrimSpace(listenAddr)
	if strings.HasPrefix(listenAddr, "http://") || strings.HasPrefix(listenAddr, "https://") {
		return strings.TrimRight(listenAddr, "/") + path
	}
	port := endpointPort(listenAddr)
	if port <= 0 {
		port = 28080
	}
	return fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
}

func marketplacePlaygroundStreamContent(raw []byte) string {
	lines := strings.Split(string(raw), "\n")
	parts := []string{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var item map[string]any
		if json.Unmarshal([]byte(payload), &item) != nil {
			continue
		}
		choices, _ := item["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		choice, _ := choices[0].(map[string]any)
		if delta, ok := choice["delta"].(map[string]any); ok {
			if content, ok := delta["content"].(string); ok {
				parts = append(parts, content)
			}
		}
	}
	return strings.Join(parts, "")
}

func marketplacePlaygroundStreamReasoning(raw []byte) string {
	lines := strings.Split(string(raw), "\n")
	parts := []string{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var item map[string]any
		if json.Unmarshal([]byte(payload), &item) != nil {
			continue
		}
		parts = append(parts, marketplacePlaygroundReasoning(item))
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

func marketplacePlaygroundContent(parsed map[string]any) string {
	choices, _ := parsed["choices"].([]any)
	if len(choices) == 0 {
		return ""
	}
	choice, _ := choices[0].(map[string]any)
	if msg, ok := choice["message"].(map[string]any); ok {
		if content, ok := msg["content"].(string); ok {
			return content
		}
		if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
			b, _ := json.Marshal(calls)
			return string(b)
		}
	}
	if text, ok := choice["text"].(string); ok {
		return text
	}
	return ""
}

func marketplacePlaygroundReasoning(parsed map[string]any) string {
	choices, _ := parsed["choices"].([]any)
	if len(choices) == 0 {
		return ""
	}
	choice, _ := choices[0].(map[string]any)
	for _, key := range []string{"message", "delta"} {
		if msg, ok := choice[key].(map[string]any); ok {
			if text := firstStringField(msg, "reasoning_content", "reasoning", "thinking", "reasoningText"); strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
		}
	}
	if text := firstStringField(choice, "reasoning_content", "reasoning", "thinking"); strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}
	return ""
}

func firstStringField(m map[string]any, names ...string) string {
	for _, name := range names {
		if value, ok := m[name].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *Server) handleMarketplaceChannels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListMarketplaceChannels(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if list == nil {
			list = []shared.MarketplaceChannel{}
		}
		for i := range list {
			if strings.TrimSpace(list[i].ModelsJSON) != "" {
				json.Unmarshal([]byte(list[i].ModelsJSON), &list[i].Models)
			} else {
				list[i].Models = []string{}
			}
			if strings.TrimSpace(list[i].ModelMappingJSON) != "" {
				json.Unmarshal([]byte(list[i].ModelMappingJSON), &list[i].ModelMapping)
			} else {
				list[i].ModelMapping = map[string]string{}
			}
			list[i] = applyMarketplaceChannelRuntimeMetrics(list[i])
			list[i].APIKey = ""
		}
		writeJSON(w, list)
	case http.MethodPost:
		var c shared.MarketplaceChannel
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		var err error
		c, err = normalizeMarketplaceChannelPayload(c, true)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, err := s.store.CreateMissingMarketplaceModels(r.Context(), buildMarketplaceModelsFromChannelSync(c, c.Models)); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to create marketplace model assets: "+err.Error())
			return
		}
		created, err := s.store.CreateMarketplaceChannel(r.Context(), c)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.channel.create", "marketplace_channel", created.ID, marketplaceChannelAuditDetail(c))
		writeJSON(w, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceChannelByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/channels/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	if strings.HasSuffix(id, "/copy") {
		s.handleMarketplaceChannelCopy(w, r, strings.TrimSuffix(id, "/copy"))
		return
	}
	switch r.Method {
	case http.MethodPut:
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		body, _ := json.Marshal(raw)
		var c shared.MarketplaceChannel
		if err := json.Unmarshal(body, &c); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		existing, err := s.store.GetMarketplaceChannel(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusNotFound, "channel not found")
			return
		}
		if _, ok := raw["api_key"]; !ok || strings.TrimSpace(c.APIKey) == "" {
			c.APIKey = existing.APIKey
		}
		if _, ok := raw["api_keys"]; !ok || len(c.APIKeys) == 0 {
			c.APIKeys = existing.APIKeys
		}
		if _, ok := raw["api_key_states"]; !ok {
			c.APIKeyStates = existing.APIKeyStates
		}
		if strings.TrimSpace(c.APIKeyMode) == "" {
			c.APIKeyMode = existing.APIKeyMode
		}
		if strings.TrimSpace(c.HealthStatus) == "" {
			c.HealthStatus = existing.HealthStatus
		}
		c.ConsecutiveFailures = existing.ConsecutiveFailures
		c.CircuitOpenUntil = existing.CircuitOpenUntil
		c.LastError = existing.LastError
		c.LastHealthCheck = existing.LastHealthCheck
		if _, ok := raw["enabled"]; !ok {
			c.Enabled = existing.Enabled
		}
		c.ID = id
		c, err = normalizeMarketplaceChannelPayload(c, false)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, err := s.store.CreateMissingMarketplaceModels(r.Context(), buildMarketplaceModelsFromChannelSync(c, c.Models)); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to create marketplace model assets: "+err.Error())
			return
		}
		if err := s.store.UpdateMarketplaceChannel(r.Context(), c); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.channel.update", "marketplace_channel", id, marketplaceChannelAuditDetail(c))
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceChannel(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		s.logMarketplaceAudit(r.Context(), r, "marketplace.channel.delete", "marketplace_channel", id, nil)
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "PUT/DELETE only")
	}
}

func (s *Server) handleMarketplaceChannelCopy(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	cloned, err := s.store.CloneMarketplaceChannel(r.Context(), id, cloneMarketplaceChannelPayload)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	cloned.APIKey = ""
	writeJSON(w, cloned)
}

func (s *Server) handleMarketplaceChannelExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
		return
	}
	ids, err := marketplaceExportIDsFromRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	full := make([]shared.MarketplaceChannel, 0, len(list))
	for _, ch := range list {
		item, err := s.store.GetMarketplaceChannel(r.Context(), ch.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		full = append(full, item)
	}
	writeJSON(w, marketplaceChannelExportPayload(full, ids))
}

func (s *Server) handleMarketplaceChannelImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req marketplaceChannelImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channels, err := buildMarketplaceChannelsForImport(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(channels) == 0 {
		writeErr(w, http.StatusBadRequest, "channels is required")
		return
	}
	imported := make([]shared.MarketplaceChannel, 0, len(channels))
	for _, ch := range channels {
		if _, err := s.store.CreateMissingMarketplaceModels(r.Context(), buildMarketplaceModelsFromChannelSync(ch, ch.Models)); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to create marketplace model assets: "+err.Error())
			return
		}
		created, err := s.store.CreateMarketplaceChannel(r.Context(), ch)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		created.APIKey = ""
		created.APIKeys = nil
		imported = append(imported, created)
	}
	s.logMarketplaceAudit(r.Context(), r, "marketplace.channel.import", "marketplace_channel", "batch", map[string]any{"count": len(imported)})
	writeJSON(w, map[string]any{"items": imported, "total": len(imported)})
}

func (s *Server) handleMarketplaceChannelBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		IDs     []string `json:"ids"`
		Enabled *bool    `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "enabled required")
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "ids required")
		return
	}
	if err := s.store.BulkUpdateMarketplaceChannelsEnabled(r.Context(), req.IDs, *req.Enabled); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	s.logMarketplaceAudit(r.Context(), r, "marketplace.channel.batch_state", "marketplace_channel", "batch", map[string]any{"enabled": *req.Enabled, "count": len(req.IDs)})
	writeJSON(w, map[string]any{"ok": true, "count": len(req.IDs)})
}

func (s *Server) handleMarketplaceChannelBatchCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channels, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	want := map[string]bool{}
	for _, id := range req.IDs {
		want[strings.TrimSpace(id)] = true
	}
	results := []map[string]any{}
	for _, ch := range channels {
		if len(want) > 0 && !want[ch.ID] {
			continue
		}
		full, err := s.store.GetMarketplaceChannel(r.Context(), ch.ID)
		if err != nil {
			results = append(results, map[string]any{"id": ch.ID, "name": ch.Name, "reachable": false, "status": "error", "error": err.Error()})
			continue
		}
		result := s.checkMarketplaceChannel(r.Context(), full)
		results = append(results, result)
	}
	writeJSON(w, map[string]any{"results": results})
}

func (s *Server) handleMarketplaceChannelSyncModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channels, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	want := map[string]bool{}
	for _, id := range req.IDs {
		want[strings.TrimSpace(id)] = true
	}
	results := []map[string]any{}
	for _, ch := range channels {
		if len(want) > 0 && !want[ch.ID] {
			continue
		}
		full, err := s.store.GetMarketplaceChannel(r.Context(), ch.ID)
		if err != nil {
			results = append(results, map[string]any{"id": ch.ID, "ok": false, "error": err.Error()})
			continue
		}
		models, source, urlText, err := s.fetchMarketplaceChannelModels(r.Context(), full)
		if err != nil {
			results = append(results, map[string]any{"id": full.ID, "name": full.Name, "ok": false, "error": err.Error()})
			continue
		}
		full.Models = models
		if err := s.store.UpdateMarketplaceChannel(r.Context(), full); err != nil {
			results = append(results, map[string]any{"id": full.ID, "name": full.Name, "ok": false, "error": err.Error()})
			continue
		}
		createdModels, err := s.store.CreateMissingMarketplaceModels(r.Context(), buildMarketplaceModelsFromChannelSync(full, models))
		if err != nil {
			results = append(results, map[string]any{"id": full.ID, "name": full.Name, "ok": false, "error": "models synced to channel but failed to create marketplace assets: " + err.Error()})
			continue
		}
		results = append(results, map[string]any{"id": full.ID, "name": full.Name, "ok": true, "models": models, "total": len(models), "created_models": createdModels, "created_total": len(createdModels), "source": source, "url": urlText})
	}
	writeJSON(w, map[string]any{"results": results})
}

func (s *Server) checkMarketplaceChannel(ctx context.Context, ch shared.MarketplaceChannel) map[string]any {
	started := time.Now()
	result := map[string]any{"id": ch.ID, "name": ch.Name, "reachable": false, "latency_ms": int64(0), "status": "unknown"}
	if strings.TrimSpace(ch.ID) != "" && (!ch.Enabled || marketplaceChannelIsManualDisabled(ch)) {
		result["status"] = marketplaceChannelStatusManualDisabled
		result["error"] = "channel is manually disabled"
		return result
	}
	settings, err := s.store.GetMarketplaceSystemSettings(ctx)
	if err != nil {
		result["status"] = "unreachable"
		result["error"] = err.Error()
		return result
	}
	failureThreshold := marketplaceChannelFailureThreshold(settings)
	cooldown := marketplaceChannelCooldown(settings)
	if strings.TrimSpace(ch.BaseURL) == "" {
		result["status"] = "unreachable"
		result["error"] = "base_url required"
		return result
	}
	checkReq, err := buildMarketplaceChannelCheckRequest(ch)
	if err != nil {
		result["status"] = "unreachable"
		result["error"] = err.Error()
		return result
	}
	checkReq = checkReq.WithContext(ctx)
	result["url"] = checkReq.URL.String()
	resp, err := marketplaceSecureHTTPClient(10 * time.Second).Do(checkReq)
	latency := time.Since(started).Milliseconds()
	result["latency_ms"] = latency
	if err != nil {
		result["error"] = err.Error()
		result["status"] = "unreachable"
		_ = s.store.RecordMarketplaceChannelCall(ctx, ch.ID, latency, false, err.Error())
		failed := nextMarketplaceChannelFailureState(ch, err.Error(), time.Now().UTC(), failureThreshold, cooldown)
		_ = s.store.UpdateMarketplaceChannelRuntimeState(ctx, failed)
		return result
	}
	defer resp.Body.Close()
	result["reachable"] = resp.StatusCode < 500
	result["http_status"] = resp.StatusCode
	if resp.StatusCode >= 400 {
		errText := fmt.Sprintf("health check returned %d", resp.StatusCode)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			result["status"] = marketplaceChannelStatusAuthFailed
			errText = fmt.Sprintf("authentication failed with status %d", resp.StatusCode)
		} else if resp.StatusCode >= 500 {
			result["status"] = "error"
		} else {
			result["status"] = "unreachable"
		}
		result["error"] = errText
		_ = s.store.RecordMarketplaceChannelCall(ctx, ch.ID, latency, false, errText)
		failed := nextMarketplaceChannelFailureState(ch, errText, time.Now().UTC(), failureThreshold, cooldown)
		_ = s.store.UpdateMarketplaceChannelRuntimeState(ctx, failed)
		return result
	}
	result["status"] = "healthy"
	_ = s.store.RecordMarketplaceChannelCall(ctx, ch.ID, latency, true, "")
	healthy := nextMarketplaceChannelSuccessState(ch, time.Now().UTC())
	_ = s.store.UpdateMarketplaceChannelRuntimeState(ctx, healthy)
	return result
}

func (s *Server) handleMarketplaceChannelCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		ID           string `json:"id"`
		BaseURL      string `json:"base_url"`
		APIKey       string `json:"api_key"`
		ProviderType string `json:"provider_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ID != "" {
		ch, err := s.store.GetMarketplaceChannel(r.Context(), req.ID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "channel not found")
			return
		}
		if strings.TrimSpace(req.BaseURL) != "" {
			ch.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
		}
		if strings.TrimSpace(req.ProviderType) != "" {
			ch.ProviderType = strings.TrimSpace(req.ProviderType)
		}
		if strings.TrimSpace(req.APIKey) != "" {
			ch.APIKey = strings.TrimSpace(req.APIKey)
			ch.APIKeys = nil
			ch.APIKeyStates = nil
		}
		writeJSON(w, s.checkMarketplaceChannel(r.Context(), ch))
		return
	}
	ch := shared.MarketplaceChannel{BaseURL: req.BaseURL, APIKey: req.APIKey, ProviderType: req.ProviderType, Enabled: true}
	writeJSON(w, s.checkMarketplaceChannel(r.Context(), ch))
}

func (s *Server) fetchMarketplaceChannelModels(ctx context.Context, ch shared.MarketplaceChannel) ([]string, string, string, error) {
	fetchReq, err := buildMarketplaceModelsFetchRequest(ch.ProviderType, ch.BaseURL, ch.APIKey)
	if err != nil {
		return nil, "", "", err
	}
	fetchReq = fetchReq.WithContext(ctx)
	resp, err := marketplaceSecureHTTPClient(15 * time.Second).Do(fetchReq)
	if err != nil {
		if fallback := defaultMarketplaceModelsForProvider(ch.ProviderType); len(fallback) > 0 {
			return fallback, "default", fetchReq.URL.String(), nil
		}
		return nil, "", fetchReq.URL.String(), err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if fallback := defaultMarketplaceModelsForProvider(ch.ProviderType); len(fallback) > 0 {
			return fallback, "default", fetchReq.URL.String(), fmt.Errorf("provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return nil, "", fetchReq.URL.String(), fmt.Errorf("provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	models, err := parseMarketplaceFetchedModels(ch.ProviderType, resp.Body)
	if err != nil {
		return nil, "", fetchReq.URL.String(), err
	}
	return models, strings.ToLower(strings.TrimSpace(ch.ProviderType)), fetchReq.URL.String(), nil
}

func (s *Server) handleMarketplaceChannelFetchModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		ID           string `json:"id"`
		BaseURL      string `json:"base_url"`
		APIKey       string `json:"api_key"`
		ProviderType string `json:"provider_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	baseURL := strings.TrimRight(req.BaseURL, "/")
	apiKey := req.APIKey
	providerType := req.ProviderType
	if req.ID != "" {
		ch, err := s.store.GetMarketplaceChannel(r.Context(), req.ID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "channel not found")
			return
		}
		if baseURL == "" {
			baseURL = strings.TrimRight(ch.BaseURL, "/")
		}
		if strings.TrimSpace(apiKey) == "" {
			apiKey = marketplaceChannelAPIKey(ch)
		}
		if strings.TrimSpace(providerType) == "" {
			providerType = ch.ProviderType
		}
	}
	if baseURL == "" {
		writeErr(w, http.StatusBadRequest, "base_url required")
		return
	}

	fetchReq, err := buildMarketplaceModelsFetchRequest(providerType, baseURL, apiKey)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	fetchReq = fetchReq.WithContext(r.Context())
	resp, err := marketplaceSecureHTTPClient(15 * time.Second).Do(fetchReq)
	if err != nil {
		if fallback := defaultMarketplaceModelsForProvider(providerType); len(fallback) > 0 {
			writeJSON(w, map[string]any{"models": fallback, "total": len(fallback), "url": fetchReq.URL.String(), "source": "default"})
			return
		}
		writeErr(w, http.StatusBadGateway, "fetch failed: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if fallback := defaultMarketplaceModelsForProvider(providerType); len(fallback) > 0 {
			writeJSON(w, map[string]any{"models": fallback, "total": len(fallback), "url": fetchReq.URL.String(), "source": "default", "warning": fmt.Sprintf("provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))})
			return
		}
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}

	models, err := parseMarketplaceFetchedModels(providerType, resp.Body)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "parse models response: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"models": models, "total": len(models), "url": fetchReq.URL.String(), "source": strings.ToLower(strings.TrimSpace(providerType))})
}

// User Groups (admin)
func (s *Server) handleMarketplaceUserGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		items, err := s.store.ListMarketplaceUserGroups(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !ss.IsAdmin {
			user, err := s.store.GetMarketplaceUser(r.Context(), ss.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			items = marketplaceVisibleUserGroupsForUser(items, user)
		}
		if items == nil {
			items = []shared.MarketplaceUserGroup{}
		}
		writeJSON(w, items)
	case http.MethodPost:
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		if !ss.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		var g shared.MarketplaceUserGroup
		if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		created, err := s.store.CreateMarketplaceUserGroup(r.Context(), g)
		if err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceUserGroupByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/user-groups/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var g shared.MarketplaceUserGroup
		if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		g.ID = id
		if err := s.store.UpdateMarketplaceUserGroup(r.Context(), g); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceUserGroup(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "PUT/DELETE only")
	}
}

// Rate Groups
func (s *Server) handleMarketplaceRateGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		list, err := s.store.ListMarketplaceRateGroups(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !ss.IsAdmin {
			user, err := s.store.GetMarketplaceUser(r.Context(), ss.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			list = marketplaceVisibleRateGroupsForUser(list, user)
		}
		if list == nil {
			list = []shared.MarketplaceRateGroup{}
		}
		writeJSON(w, list)
	case http.MethodPost:
		ss := r.Context().Value(mktSessionKey).(marketplaceSession)
		if !ss.IsAdmin {
			writeErr(w, http.StatusForbidden, "admin required")
			return
		}
		var rg shared.MarketplaceRateGroup
		if err := json.NewDecoder(r.Body).Decode(&rg); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		created, err := s.store.CreateMarketplaceRateGroup(r.Context(), rg)
		if err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceRateGroupByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/rate-groups/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var rg shared.MarketplaceRateGroup
		if err := json.NewDecoder(r.Body).Decode(&rg); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		rg.ID = id
		if err := s.store.UpdateMarketplaceRateGroup(r.Context(), rg); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.store.DeleteMarketplaceRateGroup(r.Context(), id); err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "PUT/DELETE only")
	}
}

// Quotas (admin)
func (s *Server) handleMarketplaceQuotas(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListMarketplaceQuotas(r.Context(), "")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if list == nil {
			list = []shared.MarketplaceQuota{}
		}
		writeJSON(w, list)
	case http.MethodPost:
		var q shared.MarketplaceQuota
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		upserted, err := s.store.UpsertMarketplaceQuota(r.Context(), q)
		if err != nil {
			writeMarketplaceStoreErr(w, err)
			return
		}
		writeJSON(w, upserted)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/POST only")
	}
}

func (s *Server) handleMarketplaceQuotaByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/marketplace/quotas/"), "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "DELETE only")
		return
	}
	if err := s.store.DeleteMarketplaceQuota(r.Context(), id); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// Bills (user sees own, admin sees all)
func (s *Server) handleMarketplaceBills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ses := r.Context().Value(mktSessionKey).(marketplaceSession)
	userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
	if !ses.IsAdmin {
		userID = ses.UserID
	}
	year, _ := strconv.Atoi(r.URL.Query().Get("year"))
	month, _ := strconv.Atoi(r.URL.Query().Get("month"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	groupBy := r.URL.Query().Get("group_by")
	if r.URL.Query().Get("detail") == "1" || r.URL.Query().Get("export") == "csv" {
		items, err := s.store.ListMarketplaceBillDetailsPaged(r.Context(), userID, year, month, groupBy, limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if items == nil {
			items = []shared.MarketplaceBillDetail{}
		}
		if r.URL.Query().Get("export") == "csv" {
			csvText, err := marketplaceBillDetailsCSV(items)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", "attachment; filename=marketplace-bill-details.csv")
			_, _ = w.Write([]byte(csvText))
			return
		}
		writeJSON(w, items)
		return
	}
	bills, err := s.store.ListMarketplaceBillsPaged(r.Context(), userID, year, month, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bills == nil {
		bills = []shared.MarketplaceBill{}
	}
	writeJSON(w, bills)
}

// Model Update (admin)
func (s *Server) handleMarketplaceModelUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "PUT only")
		return
	}
	var m shared.MarketplaceModel
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var err error
	m, err = normalizeMarketplaceModelPayload(m, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := validateMarketplaceModelIdentity(existing, m); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateMarketplaceModel(r.Context(), m); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	s.logMarketplaceAudit(r.Context(), r, "marketplace.model.update", "marketplace_model", m.ID, map[string]any{"name": m.Name, "enabled": m.Enabled, "input_price_per_1k": m.InputPricePer1K, "output_price_per_1k": m.OutputPricePer1K, "unit_price": m.UnitPrice})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAdminMarketplacePublish(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAdmin(w, r) {
		return
	}
	var req struct {
		ServiceInstanceID string  `json:"service_instance_id"`
		DisplayName       string  `json:"display_name"`
		PricePer1K        float64 `json:"price_per_1k"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	svc, err := s.store.GetAIServiceInstance(r.Context(), req.ServiceInstanceID)
	if err != nil || !svc.Enabled {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if svc.DesiredState != "running" {
		writeErr(w, http.StatusBadRequest, "service not running")
		return
	}
	key, err := s.ensureMarketplaceServiceKey(r.Context(), svc.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	settings := s.currentSettings()
	payload := marketplaceCQYDPublishRequest{
		ServiceInstanceID: svc.ID,
		ModelAlias:        svc.ModelAlias,
		DisplayName:       firstNonEmpty(req.DisplayName, svc.Name, svc.ModelAlias),
		PricePer1K:        req.PricePer1K,
		CQYDGatewayURL:    settings.CQYDGatewayEndpoint,
		CQYDServiceKey:    key.KeyValue,
	}
	var result shared.MarketplaceModel
	if err := s.callMarketplaceIntegration(r.Context(), http.MethodPost, "/api/integrations/cqyd/publish", payload, &result); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleAdminMarketplacePublished(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAdmin(w, r) {
		return
	}
	var list []shared.MarketplaceModel
	if err := s.callMarketplaceIntegration(r.Context(), http.MethodGet, "/api/integrations/cqyd/published", nil, &list); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, list)
}

func (s *Server) handleAdminMarketplaceUnpublish(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAdmin(w, r) {
		return
	}
	var req struct {
		ModelID string `json:"model_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var result map[string]any
	if err := s.callMarketplaceIntegration(r.Context(), http.MethodPost, "/api/integrations/cqyd/unpublish", marketplaceCQYDUnpublishRequest{ModelID: req.ModelID}, &result); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleAdminMarketplaceStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAdmin(w, r) {
		return
	}
	settings := s.currentSettings()
	base := strings.TrimRight(strings.TrimSpace(settings.MarketplaceEndpoint), "/")
	tokenSet := strings.TrimSpace(settings.MarketplaceIntegrationToken) != ""
	gatewaySet := strings.TrimSpace(settings.CQYDGatewayEndpoint) != ""
	out := map[string]any{
		"endpoint":           base,
		"configured":         base != "" && tokenSet && gatewaySet,
		"token_set":          tokenSet,
		"gateway_endpoint":   strings.TrimSpace(settings.CQYDGatewayEndpoint),
		"gateway_configured": gatewaySet,
		"reachable":          false,
		"health_ok":          false,
		"integration_ok":     false,
		"status":             "not_configured",
		"message":            "Marketplace 地址、Integration Token 或主控网关地址未配置完整",
		"checked_at":         time.Now().UTC(),
	}
	if base == "" {
		writeJSON(w, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	healthReq, err := http.NewRequestWithContext(ctx, http.MethodGet, appendMarketplacePath(base, "/api/health"), nil)
	if err != nil {
		out["status"] = "invalid_endpoint"
		out["message"] = err.Error()
		writeJSON(w, out)
		return
	}
	healthResp, err := s.httpClient.Do(healthReq)
	if err != nil {
		out["status"] = "unreachable"
		out["message"] = err.Error()
		writeJSON(w, out)
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(healthResp.Body, 1<<16))
	healthResp.Body.Close()
	out["reachable"] = true
	if healthResp.StatusCode < 200 || healthResp.StatusCode >= 300 {
		out["status"] = "health_failed"
		out["message"] = fmt.Sprintf("health status %d: %s", healthResp.StatusCode, strings.TrimSpace(string(raw)))
		writeJSON(w, out)
		return
	}
	out["health_ok"] = true
	if !tokenSet {
		out["status"] = "token_missing"
		out["message"] = "Integration Token 未配置"
		writeJSON(w, out)
		return
	}
	var published []shared.MarketplaceModel
	if err := s.callMarketplaceIntegration(ctx, http.MethodGet, "/api/integrations/cqyd/published", nil, &published); err != nil {
		out["status"] = "integration_failed"
		out["message"] = err.Error()
		writeJSON(w, out)
		return
	}
	out["integration_ok"] = true
	if !gatewaySet {
		out["status"] = "gateway_missing"
		out["message"] = "主控网关地址未配置，无法发布运行服务"
		writeJSON(w, out)
		return
	}
	out["status"] = "connected"
	out["message"] = "Marketplace 已运行，集成接口可用"
	writeJSON(w, out)
}

func (s *Server) ensureMarketplaceServiceKey(ctx context.Context, serviceID string) (shared.AIServiceKey, error) {
	keys, err := s.store.ListAIServiceKeys(ctx, serviceID)
	if err != nil {
		return shared.AIServiceKey{}, err
	}
	for _, key := range keys {
		if key.Enabled && strings.HasPrefix(strings.TrimSpace(key.Name), "marketplace") {
			return key, nil
		}
	}
	for _, key := range keys {
		if key.Enabled {
			return key, nil
		}
	}
	return s.store.CreateAIServiceKey(ctx, shared.AIServiceKeyRequest{ServiceInstanceID: serviceID, Name: "marketplace"})
}

func (s *Server) callMarketplaceIntegration(ctx context.Context, method, path string, payload any, out any) error {
	settings := s.currentSettings()
	base := strings.TrimRight(strings.TrimSpace(settings.MarketplaceEndpoint), "/")
	token := strings.TrimSpace(settings.MarketplaceIntegrationToken)
	if base == "" {
		return fmt.Errorf("marketplace_endpoint is not configured")
	}
	if token == "" {
		return fmt.Errorf("marketplace_integration_token is not configured")
	}
	if method == http.MethodPost && path == "/api/integrations/cqyd/publish" && strings.TrimSpace(settings.CQYDGatewayEndpoint) == "" {
		return fmt.Errorf("cqyd_gateway_endpoint is not configured")
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, appendMarketplacePath(base, path), body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Cqyd-Integration-Token", token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("marketplace integration status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out == nil {
		return nil
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (s *Server) requireMarketplaceIntegration(w http.ResponseWriter, r *http.Request) bool {
	expected := strings.TrimSpace(s.cfg.MarketplaceIntegrationToken)
	if expected == "" {
		writeErr(w, http.StatusForbidden, "marketplace integration token is not configured")
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Cqyd-Integration-Token"))
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		writeErr(w, http.StatusForbidden, "invalid integration token")
		return false
	}
	return true
}

func (s *Server) handleMarketplaceCQYDPublish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if !s.requireMarketplaceIntegration(w, r) {
		return
	}
	var req marketplaceCQYDPublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ServiceInstanceID = strings.TrimSpace(req.ServiceInstanceID)
	req.ModelAlias = strings.TrimSpace(req.ModelAlias)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.CQYDGatewayURL = strings.TrimRight(strings.TrimSpace(req.CQYDGatewayURL), "/")
	req.CQYDServiceKey = strings.TrimSpace(req.CQYDServiceKey)
	if req.ServiceInstanceID == "" || req.ModelAlias == "" || req.CQYDGatewayURL == "" || req.CQYDServiceKey == "" {
		writeErr(w, http.StatusBadRequest, "service_instance_id, model_alias, cqyd_gateway_url and cqyd_service_key are required")
		return
	}
	if err := validateMarketplaceUpstreamBaseURL(req.CQYDGatewayURL); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	provider, err := s.ensureCQYDMarketplaceProvider(r.Context(), req.CQYDGatewayURL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.ensureCQYDMarketplaceChannel(r.Context(), req, provider.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	model := shared.MarketplaceModel{
		Name:              req.ModelAlias,
		DisplayName:       firstNonEmpty(req.DisplayName, req.ModelAlias),
		ProviderID:        provider.ID,
		UpstreamModelName: req.ModelAlias,
		Type:              "LLM",
		PricePer1K:        req.PricePer1K,
		InputPricePer1K:   req.PricePer1K,
		OutputPricePer1K:  req.PricePer1K,
		BillingUnit:       "token",
		CapabilityTags:    []string{"chat"},
		VisibilityScope:   "public",
		SupportsStream:    true,
		Enabled:           true,
	}
	model, err = normalizeMarketplaceModelPayload(model, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.store.UpsertMarketplaceModels(r.Context(), []shared.MarketplaceModel{model})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(items) == 0 {
		writeErr(w, http.StatusInternalServerError, "marketplace model was not saved")
		return
	}
	writeJSON(w, items[0])
}

func (s *Server) handleMarketplaceCQYDPublished(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if !s.requireMarketplaceIntegration(w, r) {
		return
	}
	list, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []shared.MarketplaceModel{}
	}
	writeJSON(w, list)
}

func (s *Server) handleMarketplaceCQYDUnpublish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "POST or DELETE only")
		return
	}
	if !s.requireMarketplaceIntegration(w, r) {
		return
	}
	var req marketplaceCQYDUnpublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && r.Method != http.MethodDelete {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ModelID = strings.TrimSpace(req.ModelID)
	if req.ModelID == "" {
		writeErr(w, http.StatusBadRequest, "model_id is required")
		return
	}
	if err := s.store.DeleteMarketplaceModel(r.Context(), req.ModelID); err != nil {
		writeMarketplaceStoreErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) ensureCQYDMarketplaceProvider(ctx context.Context, gatewayURL string) (shared.MarketplaceProvider, error) {
	providers, err := s.store.ListMarketplaceProviders(ctx)
	if err != nil {
		return shared.MarketplaceProvider{}, err
	}
	for _, p := range providers {
		if strings.EqualFold(strings.TrimSpace(p.Type), "cqyd") && strings.EqualFold(strings.TrimSpace(p.Name), "cqyd 平台") {
			p.BaseURL = gatewayURL
			p.Enabled = true
			if err := s.store.UpdateMarketplaceProvider(ctx, p); err != nil {
				return shared.MarketplaceProvider{}, err
			}
			return p, nil
		}
	}
	return s.store.CreateMarketplaceProvider(ctx, shared.MarketplaceProvider{
		Name:    "cqyd 平台",
		Type:    "cqyd",
		BaseURL: gatewayURL,
		Enabled: true,
	})
}

func (s *Server) ensureCQYDMarketplaceChannel(ctx context.Context, req marketplaceCQYDPublishRequest, providerID string) (shared.MarketplaceChannel, error) {
	name := "cqyd:" + req.ServiceInstanceID
	channels, err := s.store.ListMarketplaceChannels(ctx)
	if err != nil {
		return shared.MarketplaceChannel{}, err
	}
	for _, ch := range channels {
		if strings.EqualFold(strings.TrimSpace(ch.Name), name) {
			ch.ProviderType = "cqyd"
			ch.BaseURL = req.CQYDGatewayURL
			ch.APIKey = req.CQYDServiceKey
			ch.APIKeys = []string{req.CQYDServiceKey}
			ch.APIKeyMode = "single"
			ch.Models = []string{req.ModelAlias}
			ch.ModelMapping = map[string]string{req.ModelAlias: req.ModelAlias}
			ch.Enabled = true
			ch.Weight = maxInt(ch.Weight, 1)
			ch.Priority = maxInt(ch.Priority, 1)
			ch.HealthStatus = "unknown"
			if err := s.store.UpdateMarketplaceChannel(ctx, ch); err != nil {
				return shared.MarketplaceChannel{}, err
			}
			return ch, nil
		}
	}
	return s.store.CreateMarketplaceChannel(ctx, shared.MarketplaceChannel{
		Name:         name,
		ProviderType: "cqyd",
		BaseURL:      req.CQYDGatewayURL,
		APIKey:       req.CQYDServiceKey,
		APIKeys:      []string{req.CQYDServiceKey},
		APIKeyMode:   "single",
		Models:       []string{req.ModelAlias},
		ModelMapping: map[string]string{req.ModelAlias: req.ModelAlias},
		Tags:         []string{"cqyd", req.ServiceInstanceID, providerID},
		Remark:       "cqyd service " + req.ServiceInstanceID,
		Enabled:      true,
		Weight:       1,
		Priority:     10,
		HealthStatus: "unknown",
	})
}

// IP ban management
func (s *Server) handleMarketplaceIPBans(w http.ResponseWriter, r *http.Request) {
	tracker := getGlobalIPRateTracker()
	if tracker == nil {
		writeJSON(w, map[string]any{"banned_ips": []ipBanEntry{}, "message": "IP rate tracker not active"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		banned := tracker.BannedIPs()
		writeJSON(w, map[string]any{"banned_ips": banned, "total": len(banned)})
	case http.MethodDelete:
		ip := strings.TrimSpace(r.URL.Query().Get("ip"))
		if ip == "" {
			writeErr(w, http.StatusBadRequest, "ip query parameter required")
			return
		}
		// Unban by setting a zero-duration ban (immediate expiry)
		tracker.mu.Lock()
		delete(tracker.banned, ip)
		tracker.mu.Unlock()
		s.logMarketplaceAudit(r.Context(), r, "marketplace.ip_unban", "ip_ban", ip, nil)
		writeJSON(w, map[string]any{"ok": true, "ip": ip, "unbanned": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET/DELETE only")
	}
}
