package shared

import (
	"encoding/json"
	"strings"
	"time"
)

type CollectorKind string

const (
	CollectorCPUUsage  CollectorKind = "cpu_usage"
	CollectorMemory    CollectorKind = "memory_usage"
	CollectorNvidiaGPU CollectorKind = "gpu_nvidia"
	CollectorRAPLPower CollectorKind = "rapl_power"
	CollectorCommand   CollectorKind = "command"
)

type CollectorSpec struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Kind    CollectorKind     `json:"kind"`
	Enabled bool              `json:"enabled"`
	Params  map[string]string `json:"params"`
}

type CollectorProfile struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	IntervalSeconds int             `json:"interval_seconds"`
	Enabled         bool            `json:"enabled"`
	Collectors      []CollectorSpec `json:"collectors"`
}

type ConnectionEndpointCandidate struct {
	Name           string `json:"name"`
	URL            string `json:"url"`
	Scope          string `json:"scope"`
	Source         string `json:"source,omitempty"`
	Reachable      bool   `json:"reachable"`
	Status         string `json:"status,omitempty"`
	Message        string `json:"message,omitempty"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	Selected       bool   `json:"selected,omitempty"`
}

type ConnectionInfo struct {
	Role             string                        `json:"role"`
	ListenAddr       string                        `json:"listen_addr"`
	SelectedEndpoint string                        `json:"selected_endpoint,omitempty"`
	Candidates       []ConnectionEndpointCandidate `json:"candidates"`
	Pools            []ConnectionPeerStatus        `json:"pools,omitempty"`
	Controller       *ConnectionPeerStatus         `json:"controller,omitempty"`
}

type ConnectionPeerStatus struct {
	ID               string                        `json:"id,omitempty"`
	Name             string                        `json:"name,omitempty"`
	Endpoint         string                        `json:"endpoint,omitempty"`
	SelectedEndpoint string                        `json:"selected_endpoint,omitempty"`
	Reachable        bool                          `json:"reachable"`
	Status           string                        `json:"status"`
	Message          string                        `json:"message,omitempty"`
	Candidates       []ConnectionEndpointCandidate `json:"candidates,omitempty"`
}

type NodeConnectionInfo struct {
	NodeID           string                        `json:"node_id"`
	NodeName         string                        `json:"node_name"`
	SelectedEndpoint string                        `json:"selected_endpoint,omitempty"`
	Status           string                        `json:"status"`
	Message          string                        `json:"message,omitempty"`
	Candidates       []ConnectionEndpointCandidate `json:"candidates,omitempty"`
}

type ConnectionEndpointUpdateRequest struct {
	Endpoint string `json:"endpoint"`
}

type NodeConnectionUpdateRequest struct {
	NodeID   string `json:"node_id"`
	Endpoint string `json:"endpoint"`
}

type PoolSettingsView struct {
	Settings PoolRuntimeSettings    `json:"settings"`
	Catalog  []CollectorCatalogItem `json:"catalog"`
}

type NodeInfo struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Address       string            `json:"address"`
	Token         string            `json:"token,omitempty"`
	Labels        map[string]string `json:"labels"`
	OSName        string            `json:"os_name"`
	KernelVersion string            `json:"kernel_version"`
	Arch          string            `json:"arch"`
	Profile       CollectorProfile  `json:"profile"`
	HasKVM        bool              `json:"has_kvm"`
	HasTUN        bool              `json:"has_tun"`
}

type PoolInfo struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Endpoint         string    `json:"endpoint"`
	ControllerID     string    `json:"controller_id"`
	NodeCount        int       `json:"node_count"`
	LastScrapeAt     time.Time `json:"last_scrape_at"`
	LastScrapeStatus string    `json:"last_scrape_status"`
}

type ManagedPool struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Endpoint     string    `json:"endpoint"`
	Token        string    `json:"token,omitempty"`
	ControllerID string    `json:"controller_id"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ManagedNode struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Address   string            `json:"address"`
	Token     string            `json:"token,omitempty"`
	Labels    map[string]string `json:"labels"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type MetricSample struct {
	PoolID      string            `json:"pool_id"`
	PoolName    string            `json:"pool_name"`
	NodeID      string            `json:"node_id"`
	NodeName    string            `json:"node_name"`
	SourceLayer string            `json:"source_layer,omitempty"`
	MetricKey   string            `json:"metric_key"`
	Scope       string            `json:"scope"`
	Unit        string            `json:"unit"`
	Value       float64           `json:"value"`
	Labels      map[string]string `json:"labels"`
	CollectedAt time.Time         `json:"collected_at"`
}

type AgentHealth struct {
	NodeID          string    `json:"node_id"`
	NodeName        string    `json:"node_name"`
	LastCollectedAt time.Time `json:"last_collected_at"`
	Status          string    `json:"status"`
	Error           string    `json:"error,omitempty"`
}

type PoolNodeState struct {
	NodeID           string         `json:"node_id"`
	NodeName         string         `json:"node_name"`
	Address          string         `json:"address"`
	Room             string         `json:"room,omitempty"`
	Rack             string         `json:"rack,omitempty"`
	Slot             string         `json:"slot,omitempty"`
	ManualConfigured bool           `json:"manual_configured"`
	BMCStatus        string         `json:"bmc_status,omitempty"`
	AgentStatus      string         `json:"agent_status,omitempty"`
	LastScrapeAt     time.Time      `json:"last_scrape_at"`
	LastScrapeError  string         `json:"last_scrape_error,omitempty"`
	Health           AgentHealth    `json:"health"`
	Samples          []MetricSample `json:"samples"`
}

type PoolScrapeResponse struct {
	PoolID     string          `json:"pool_id"`
	PoolName   string          `json:"pool_name"`
	ScrapedAt  time.Time       `json:"scraped_at"`
	NodeCount  int             `json:"node_count"`
	ErrorCount int             `json:"error_count"`
	NodeStates []PoolNodeState `json:"node_states"`
	AllSamples []MetricSample  `json:"all_samples"`
	Controller string          `json:"controller"`
	Status     string          `json:"status"`
}

type MetricOverview struct {
	PoolID       string    `json:"pool_id"`
	PoolName     string    `json:"pool_name"`
	NodeID       string    `json:"node_id"`
	NodeName     string    `json:"node_name"`
	MetricKey    string    `json:"metric_key"`
	Scope        string    `json:"scope"`
	Unit         string    `json:"unit"`
	LatestValue  float64   `json:"latest_value"`
	AverageValue float64   `json:"average_value"`
	PeakValue    float64   `json:"peak_value"`
	CollectedAt  time.Time `json:"collected_at"`
}

type DashboardOverviewResponse struct {
	PoolCount int              `json:"pool_count"`
	NodeCount int              `json:"node_count"`
	Rows      []MetricOverview `json:"rows"`
}

type CommandCollectorConfig struct {
	Name           string `json:"name"`
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type PoolRuntimeSettings struct {
	ScrapeIntervalSecs   int              `json:"scrape_interval_seconds"`
	RetentionDays        int              `json:"retention_days"`
	NodeArtifactEndpoint string           `json:"node_artifact_endpoint,omitempty"`
	ControllerEndpoint   string           `json:"controller_endpoint,omitempty"`
	Profile              CollectorProfile `json:"profile"`
}

type ServerRuntimeSettings struct {
	ScrapeIntervalSecs          int              `json:"scrape_interval_seconds"`
	RetentionDays               int              `json:"retention_days"`
	PoolScrapeIntervalSecs      int              `json:"pool_scrape_interval_seconds"`
	ControlCallbackEndpoint     string           `json:"control_callback_endpoint,omitempty"`
	MarketplaceEndpoint         string           `json:"marketplace_endpoint,omitempty"`
	MarketplaceIntegrationToken string           `json:"marketplace_integration_token,omitempty"`
	CQYDGatewayEndpoint         string           `json:"cqyd_gateway_endpoint,omitempty"`
	Profile                     CollectorProfile `json:"profile"`
}

type SeriesPoint struct {
	CollectedAt time.Time `json:"collected_at"`
	Value       float64   `json:"value"`
}

type MetricSeries struct {
	MetricKey string        `json:"metric_key"`
	Scope     string        `json:"scope"`
	Unit      string        `json:"unit"`
	Latest    float64       `json:"latest"`
	Average   float64       `json:"average"`
	Peak      float64       `json:"peak"`
	Points    []SeriesPoint `json:"points"`
}

type NodeDashboardSummary struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Address          string    `json:"address"`
	Room             string    `json:"room,omitempty"`
	Rack             string    `json:"rack,omitempty"`
	Slot             string    `json:"slot,omitempty"`
	Status           string    `json:"status"`
	ManualConfigured bool      `json:"manual_configured"`
	BMCStatus        string    `json:"bmc_status,omitempty"`
	AgentStatus      string    `json:"agent_status,omitempty"`
	LastScrapeAt     time.Time `json:"last_scrape_at"`
	LastScrapeErr    string    `json:"last_scrape_error"`
	MetricCount      int       `json:"metric_count"`
	LatestCPUUsage   float64   `json:"latest_cpu_usage"`
	LatestMemUsage   float64   `json:"latest_memory_usage"`
	LatestGPUUsage   float64   `json:"latest_gpu_usage"`
}

type PoolDashboardSummary struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Endpoint         string    `json:"endpoint"`
	NodeCount        int       `json:"node_count"`
	Status           string    `json:"status"`
	LastScrapeAt     time.Time `json:"last_scrape_at"`
	MetricCount      int       `json:"metric_count"`
	ManualOnlyCount  int       `json:"manual_only_count"`
	BMCOnlyCount     int       `json:"bmc_only_count"`
	AgentOnlineCount int       `json:"agent_online_count"`
	LatestCPUUsage   float64   `json:"latest_cpu_usage"`
	LatestMemUsage   float64   `json:"latest_memory_usage"`
	LatestGPUUsage   float64   `json:"latest_gpu_usage"`
}

type ServerAdminSettings struct {
	ScrapeIntervalSecs int `json:"scrape_interval_seconds"`
	RetentionDays      int `json:"retention_days"`
}

type NodeMetricsResponse struct {
	NodeID    string         `json:"node_id"`
	NodeName  string         `json:"node_name"`
	PoolID    string         `json:"pool_id,omitempty"`
	PoolName  string         `json:"pool_name,omitempty"`
	Hours     int            `json:"hours"`
	Series    []MetricSeries `json:"series"`
	Generated time.Time      `json:"generated"`
}

type ControlNodeMetricsResponse struct {
	NodeID      string         `json:"node_id"`
	NodeName    string         `json:"node_name"`
	PoolID      string         `json:"pool_id"`
	PoolName    string         `json:"pool_name"`
	Hours       int            `json:"hours"`
	NodeState   PoolNodeState  `json:"node_state"`
	AgentSeries []MetricSeries `json:"agent_series"`
	Generated   time.Time      `json:"generated"`
}

type LocalConfigState struct {
	LoadedAt time.Time `json:"loaded_at"`
	Path     string    `json:"path"`
}

type PoolEnrollRequest struct {
	PoolID             string                        `json:"pool_id"`
	PoolName           string                        `json:"pool_name"`
	ControllerID       string                        `json:"controller_id"`
	Endpoint           string                        `json:"endpoint"`
	Candidates         []ConnectionEndpointCandidate `json:"candidates,omitempty"`
	Token              string                        `json:"token,omitempty"`
	ScrapeIntervalSecs int                           `json:"scrape_interval_seconds"`
	ExpiresHours       int                           `json:"expires_hours"`
}

type PoolEnrollResponse struct {
	EnrollToken      string                        `json:"enroll_token"`
	EnrollURL        string                        `json:"enroll_url"`
	PoolID           string                        `json:"pool_id"`
	PoolName         string                        `json:"pool_name"`
	Endpoint         string                        `json:"endpoint"`
	SelectedEndpoint string                        `json:"selected_endpoint,omitempty"`
	Candidates       []ConnectionEndpointCandidate `json:"candidates,omitempty"`
}

type NodeEnrollRequest struct {
	NodeID       string            `json:"node_id"`
	NodeName     string            `json:"node_name"`
	Address      string            `json:"address"`
	Token        string            `json:"token,omitempty"`
	Labels       map[string]string `json:"labels"`
	ListenAddr   string            `json:"listen_addr"`
	ExpiresHours int               `json:"expires_hours"`
}

type NodeCustomField struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type NodeBase struct {
	ID             string            `json:"id"`
	PoolID         string            `json:"pool_id"`
	PoolName       string            `json:"pool_name"`
	Name           string            `json:"name"`
	Room           string            `json:"room"`
	Rack           string            `json:"rack"`
	Slot           string            `json:"slot"`
	Enabled        bool              `json:"enabled"`
	LifecycleState string            `json:"lifecycle_state"`
	Custom         []NodeCustomField `json:"custom_fields"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type NodeManualLayer struct {
	Configured bool              `json:"configured"`
	Fields     []NodeCustomField `json:"fields"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type NodeBMCLayer struct {
	Enabled         bool      `json:"enabled"`
	Address         string    `json:"address"`
	Port            int       `json:"port"`
	Username        string    `json:"username"`
	PasswordSet     bool      `json:"password_set"`
	Protocol        string    `json:"protocol"`
	DetectedType    string    `json:"detected_type"`
	LastProbeAt     time.Time `json:"last_probe_at"`
	LastProbeStatus string    `json:"last_probe_status"`
	LastProbeError  string    `json:"last_probe_error"`
	Vendor          string    `json:"vendor"`
	Model           string    `json:"model"`
	SerialNumber    string    `json:"serial_number"`
	PowerState      string    `json:"power_state"`
	HealthState     string    `json:"health_state"`
	SensorSummary   string    `json:"sensor_summary"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type NodeAgentLayer struct {
	Enabled          bool      `json:"enabled"`
	Enrolled         bool      `json:"enrolled"`
	ListenAddr       string    `json:"listen_addr"`
	LastReportedAddr string    `json:"last_reported_addr"`
	LastScrapeAt     time.Time `json:"last_scrape_at"`
	LastScrapeStatus string    `json:"last_scrape_status"`
	LastScrapeError  string    `json:"last_scrape_error"`
	OSName           string    `json:"os_name"`
	KernelVersion    string    `json:"kernel_version"`
	Arch             string    `json:"arch"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type NodeRecord struct {
	Base    NodeBase        `json:"base"`
	Manual  NodeManualLayer `json:"manual"`
	BMC     NodeBMCLayer    `json:"bmc"`
	Agent   NodeAgentLayer  `json:"agent"`
	Health  string          `json:"health"`
	Summary string          `json:"summary"`
}

type NodeCreateRequest struct {
	Name   string            `json:"name"`
	Room   string            `json:"room"`
	Rack   string            `json:"rack"`
	Slot   string            `json:"slot"`
	Custom []NodeCustomField `json:"custom_fields"`
}

type NodeBaseUpdateRequest struct {
	Name   string            `json:"name"`
	Room   string            `json:"room"`
	Rack   string            `json:"rack"`
	Slot   string            `json:"slot"`
	Custom []NodeCustomField `json:"custom_fields"`
}

type NodeManualUpdateRequest struct {
	Fields []NodeCustomField `json:"fields"`
}

type NodeBMCUpdateRequest struct {
	Enabled  bool   `json:"enabled"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Protocol string `json:"protocol"`
}

type NodeAgentEnrollRequest struct {
	ExpiresHours int `json:"expires_hours"`
}

type NodeAgentEnrollState struct {
	NodeID         string `json:"node_id"`
	NodeName       string `json:"node_name"`
	EnrollToken    string `json:"enroll_token"`
	InstallURL     string `json:"install_url"`
	InstallCommand string `json:"install_command"`
	UninstallURL   string `json:"uninstall_url"`
	UninstallCmd   string `json:"uninstall_command"`
}

type NodeEnrollResponse struct {
	EnrollToken    string `json:"enroll_token"`
	EnrollURL      string `json:"enroll_url"`
	InstallURL     string `json:"install_url"`
	InstallCommand string `json:"install_command"`
	NodeID         string `json:"node_id"`
	NodeName       string `json:"node_name"`
	Address        string `json:"address"`
}

// Stage 5.0a: tenant/project types

// project space types

type ProjectSpace struct {
	ID                         string    `json:"id"`
	Name                       string    `json:"name"`
	OrganizationID             string    `json:"organization_id"`
	OrganizationName           string    `json:"organization_name,omitempty"`
	PoolID                     string    `json:"pool_id"`
	OwnerUserID                string    `json:"owner_user_id"`
	StorageQuotaBytes          int64     `json:"storage_quota_bytes"`
	RegistryNamespace          string    `json:"registry_namespace"`
	ResourcePasswordConfigured bool      `json:"resource_password_configured"`
	CreatedAt                  time.Time `json:"created_at"`
	UpdatedAt                  time.Time `json:"updated_at"`
}

type ProjectSpaceRequest struct {
	Name              string `json:"name"`
	OrganizationID    string `json:"organization_id"`
	PoolID            string `json:"pool_id"`
	StorageQuotaBytes int64  `json:"storage_quota_bytes"`
}

type WorkspaceProjectResourceInfo struct {
	ProjectSpaceID             string `json:"project_space_id"`
	ProjectSpaceName           string `json:"project_space_name"`
	PoolID                     string `json:"pool_id"`
	PoolName                   string `json:"pool_name"`
	PoolEndpoint               string `json:"pool_endpoint"`
	S3Endpoint                 string `json:"s3_endpoint"`
	Bucket                     string `json:"bucket"`
	ObjectPrefix               string `json:"object_prefix"`
	RegistryEndpoint           string `json:"registry_endpoint"`
	RegistryURL                string `json:"registry_url"`
	RegistryNamespace          string `json:"registry_namespace"`
	AccessKey                  string `json:"access_key"`
	ResourcePasswordConfigured bool   `json:"resource_credential_configured"`
	StorageQuotaBytes          int64  `json:"storage_quota_bytes"`
}

type PoolNodeCapacity struct {
	NodeID       string            `json:"node_id"`
	NodeName     string            `json:"node_name"`
	KubeNodeName string            `json:"kube_node_name,omitempty"`
	Address      string            `json:"address,omitempty"`
	Ready        bool              `json:"ready"`
	CPUCores     int               `json:"cpu_cores"`
	MemoryGiB    int               `json:"memory_gib"`
	GPUCount     int               `json:"gpu_count"`
	GPUModel     string            `json:"gpu_model,omitempty"`
	GPUVendor    string            `json:"gpu_vendor,omitempty"`
	RoCE         bool              `json:"roce"`
	NodeGroup    string            `json:"node_group,omitempty"`
	CacheEnabled bool              `json:"cache_enabled"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type WorkspaceNodeCapacitySummary struct {
	TotalNodeCount int                `json:"total_node_count"`
	ReadyNodeCount int                `json:"ready_node_count"`
	MaxCPUCores    int                `json:"max_cpu_cores"`
	MaxMemoryGiB   int                `json:"max_memory_gib"`
	MaxGPUCount    int                `json:"max_gpu_count"`
	GPUModels      []string           `json:"gpu_models"`
	NodeGroups     []string           `json:"node_groups"`
	Nodes          []PoolNodeCapacity `json:"nodes"`
	Available      bool               `json:"available"`
	Error          string             `json:"error,omitempty"`
}

type WorkspaceDeploymentPreflightCheck struct {
	Key     string `json:"key"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type WorkspaceDeploymentPreflight struct {
	OK             bool                                `json:"ok"`
	Status         string                              `json:"status"`
	Checks         []WorkspaceDeploymentPreflightCheck `json:"checks"`
	CandidateNodes []PoolNodeCapacity                  `json:"candidate_nodes,omitempty"`
}

type WorkspaceStartupScript struct {
	ID                string            `json:"id"`
	ProjectSpaceID    string            `json:"project_space_id"`
	PoolID            string            `json:"pool_id"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Mode              string            `json:"mode"`
	Command           []string          `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	StartupScript     string            `json:"startup_script,omitempty"`
	StartupScriptPath string            `json:"startup_script_path,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	WorkingDir        string            `json:"working_dir,omitempty"`
	Enabled           bool              `json:"enabled"`
	CreatedAt         time.Time         `json:"created_at,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at,omitempty"`
}

type WorkspaceModelSquareItem struct {
	ID                      string                  `json:"id"`
	PoolID                  string                  `json:"pool_id"`
	ProjectSpaceID          string                  `json:"project_space_id"`
	SourceServiceInstanceID string                  `json:"source_service_instance_id"`
	SourceRevisionID        string                  `json:"source_revision_id"`
	Name                    string                  `json:"name"`
	Description             string                  `json:"description,omitempty"`
	ModelAlias              string                  `json:"model_alias"`
	ModelReleaseID          string                  `json:"model_release_id"`
	ModelName               string                  `json:"model_name"`
	ModelVersion            string                  `json:"model_version,omitempty"`
	TemplateID              string                  `json:"template_id"`
	ImageName               string                  `json:"image_name"`
	Image                   string                  `json:"image"`
	ImageReleaseID          string                  `json:"image_release_id,omitempty"`
	CompileRequest          AIServiceCompileRequest `json:"compile_request"`
	DeploySpec              AIServiceDeploySpec     `json:"deploy_spec"`
	Enabled                 bool                    `json:"enabled"`
	CreatedAt               time.Time               `json:"created_at,omitempty"`
	UpdatedAt               time.Time               `json:"updated_at,omitempty"`
}

type PoolStorageUsage struct {
	ProjectSpaceID        string           `json:"project_space_id"`
	Bucket                string           `json:"bucket"`
	RegistryNamespace     string           `json:"registry_namespace"`
	PoolTotalBytes        int64            `json:"pool_total_bytes"`
	PoolAvailableBytes    int64            `json:"pool_available_bytes"`
	ModelObjectBytes      int64            `json:"model_object_bytes"`
	ModelCacheBytes       int64            `json:"model_cache_bytes"`
	RegistryBytes         int64            `json:"registry_bytes"`
	ImageRuntimeBytes     int64            `json:"image_runtime_bytes"`
	LogBytes              int64            `json:"log_bytes"`
	TemporaryBytes        int64            `json:"temporary_bytes"`
	UnfinishedUploadBytes int64            `json:"unfinished_upload_bytes"`
	Breakdown             map[string]int64 `json:"breakdown,omitempty"`
}

type WorkspaceStorageUsage struct {
	ProjectSpaceID      string           `json:"project_space_id"`
	Bucket              string           `json:"bucket"`
	RegistryNamespace   string           `json:"registry_namespace"`
	QuotaBytes          int64            `json:"quota_bytes"`
	UsedBytes           int64            `json:"used_bytes"`
	RemainingBytes      int64            `json:"remaining_bytes"`
	QuotaExceeded       bool             `json:"quota_exceeded"`
	ModelStorageBytes   int64            `json:"model_storage_bytes"`
	ImageStorageBytes   int64            `json:"image_storage_bytes"`
	OtherStorageBytes   int64            `json:"other_storage_bytes"`
	ModelAssetCount     int              `json:"model_asset_count"`
	ReadyModelCount     int              `json:"ready_model_count"`
	UploadingModelCount int              `json:"uploading_model_count"`
	ImageAssetCount     int              `json:"image_asset_count"`
	ReadyImageCount     int              `json:"ready_image_count"`
	PullingImageCount   int              `json:"pulling_image_count"`
	Breakdown           map[string]int64 `json:"breakdown"`
	PoolUsageAvailable  bool             `json:"pool_usage_available"`
	PoolUsageError      string           `json:"pool_usage_error,omitempty"`
	PoolTotalBytes      int64            `json:"pool_total_bytes"`
	PoolAvailableBytes  int64            `json:"pool_available_bytes"`
}

type ProjectSpaceResourcePasswordRequest struct {
	Password string `json:"password"`
}

type ProjectSpaceStorageQuotaRequest struct {
	StorageQuotaBytes int64 `json:"storage_quota_bytes"`
}

type WorkspaceModelImportURLRequest struct {
	Name               string            `json:"name"`
	Version            string            `json:"version"`
	DownloadURL        string            `json:"download_url"`
	RepositoryType     string            `json:"repository_type,omitempty"`
	Revision           string            `json:"revision,omitempty"`
	Subfolder          string            `json:"subfolder,omitempty"`
	IncludePatterns    []string          `json:"include_patterns,omitempty"`
	ExcludePatterns    []string          `json:"exclude_patterns,omitempty"`
	AccessToken        string            `json:"access_token,omitempty"`
	QuickCheck         *bool             `json:"quick_check,omitempty"`
	EstimatedSizeBytes int64             `json:"estimated_size_bytes"`
	Metadata           map[string]string `json:"metadata,omitempty"`
}

type PoolProjectResourcePasswordRequest struct {
	ProjectSpaceID    string `json:"project_space_id"`
	Username          string `json:"username"`
	Password          string `json:"password"`
	Bucket            string `json:"bucket"`
	RegistryNamespace string `json:"registry_namespace"`
}

type PoolProjectResourcePasswordResponse struct {
	OK                 bool   `json:"ok"`
	ProjectSpaceID     string `json:"project_space_id"`
	RegistryConfigured bool   `json:"registry_configured"`
	MinIOConfigured    bool   `json:"minio_configured"`
	Message            string `json:"message"`
}

type Tenant struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

type Project struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

type TenantCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type TenantUpdateRequest struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
}

type ProjectCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ProjectUpdateRequest struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
}

type ProjectMember struct {
	ProjectID   string `json:"project_id"`
	UserID      string `json:"user_id"`
	Role        string `json:"role"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type ProjectMemberRequest struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

// Stage 5.1a: auth foundation types

type User struct {
	ID             string    `json:"id"`
	Username       string    `json:"username"`
	PasswordHash   string    `json:"-"`
	OIDCSub        string    `json:"oidc_sub,omitempty"`
	OrganizationID string    `json:"organization_id,omitempty"`
	DisplayName    string    `json:"display_name"`
	Disabled       bool      `json:"disabled"`
	CreatedAt      time.Time `json:"created_at"`
}

type UserCreateRequest struct {
	Username       string `json:"username"`
	Password       string `json:"password,omitempty"`
	OrganizationID string `json:"organization_id,omitempty"`
	DisplayName    string `json:"display_name"`
}

type UserUpdateRequest struct {
	DisplayName string `json:"display_name,omitempty"`
	Disabled    *bool  `json:"disabled,omitempty"`
}

type Role struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type RoleCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UserRoleBinding struct {
	UserID    string `json:"user_id"`
	RoleID    string `json:"role_id"`
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
}

type UserRoleBindingRequest struct {
	UserID    string `json:"user_id"`
	RoleID    string `json:"role_id"`
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
}

type APIKey struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	KeyHash    string     `json:"-"`
	Name       string     `json:"name"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type APIKeyCreateRequest struct {
	Name      string `json:"name"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type AuditEvent struct {
	ID           int64     `json:"id"`
	UserID       string    `json:"user_id"`
	Role         string    `json:"role"`
	Action       string    `json:"action"`
	ResourceType string    `json:"resource_type"`
	ResourceID   string    `json:"resource_id"`
	DetailJSON   string    `json:"detail_json,omitempty"`
	SourceIP     string    `json:"source_ip"`
	UserAgent    string    `json:"user_agent"`
	CreatedAt    time.Time `json:"created_at"`
}

type NodeStateLogEntry struct {
	ID         int64     `json:"id"`
	NodeID     string    `json:"node_id"`
	OldState   string    `json:"old_state"`
	NewState   string    `json:"new_state"`
	OperatorID string    `json:"operator_id"`
	Reason     string    `json:"reason"`
	CreatedAt  time.Time `json:"created_at"`
}

type OperationLog struct {
	ID             int64     `json:"id"`
	UserID         string    `json:"user_id"`
	Method         string    `json:"method"`
	Path           string    `json:"path"`
	Module         string    `json:"module"`
	StatusCode     int       `json:"status_code"`
	DurationMillis int64     `json:"duration_ms"`
	BytesWritten   int64     `json:"bytes_written"`
	SourceIP       string    `json:"source_ip"`
	UserAgent      string    `json:"user_agent"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type DiagnosticCheck struct {
	Name           string `json:"name"`
	Status         string `json:"status"`
	Message        string `json:"message,omitempty"`
	DurationMillis int64  `json:"duration_ms"`
}

type DiagnosticModule struct {
	Name    string            `json:"name"`
	Key     string            `json:"key"`
	Checks  []DiagnosticCheck `json:"checks"`
	Status  string            `json:"status"`
	Message string            `json:"message,omitempty"`
}

type DiagnosticReport struct {
	Status      string             `json:"status"`
	GeneratedAt time.Time          `json:"generated_at"`
	TotalChecks int                `json:"total_checks"`
	OKChecks    int                `json:"ok_checks"`
	WarnChecks  int                `json:"warn_checks"`
	ErrorChecks int                `json:"error_checks"`
	Modules     []DiagnosticModule `json:"modules"`
}

// Control task types (server ↔ poold dispatch)

type ControlTask struct {
	ID             string     `json:"id"`
	PoolID         string     `json:"pool_id"`
	TaskType       string     `json:"task_type"`
	ResourceType   string     `json:"resource_type"`
	ResourceID     string     `json:"resource_id"`
	PayloadJSON    string     `json:"payload_json"`
	Status         string     `json:"status"`
	DispatchCount  int        `json:"dispatch_count"`
	LastDispatchAt *time.Time `json:"last_dispatch_at,omitempty"`
	AcceptedAt     *time.Time `json:"accepted_at,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	ResultJSON     string     `json:"result_json"`
	ErrorMessage   string     `json:"error_message"`
	IdempotencyKey string     `json:"idempotency_key"`
	OperatorUserID string     `json:"operator_user_id"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type ControlTaskRequest struct {
	PoolID         string `json:"pool_id"`
	TaskType       string `json:"task_type"`
	ResourceType   string `json:"resource_type"`
	ResourceID     string `json:"resource_id"`
	PayloadJSON    string `json:"payload_json"`
	IdempotencyKey string `json:"idempotency_key"`
}

// quota + workload types

type TenantQuota struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"project_id"`
	ProjectName  string     `json:"project_name,omitempty"`
	TenantID     string     `json:"tenant_id,omitempty"`
	TenantName   string     `json:"tenant_name,omitempty"`
	MaxGPU       int        `json:"max_gpu"`
	MaxCPU       int        `json:"max_cpu"`
	MaxMemoryGiB int        `json:"max_memory_gib"`
	SyncStatus   string     `json:"sync_status"`
	SyncMessage  string     `json:"sync_message,omitempty"`
	SyncedAt     *time.Time `json:"synced_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type TenantQuotaRequest struct {
	ProjectID    string `json:"project_id"`
	MaxGPU       int    `json:"max_gpu"`
	MaxCPU       int    `json:"max_cpu"`
	MaxMemoryGiB int    `json:"max_memory_gib"`
}

type NodeNetworkAllocateRequest struct {
	SubnetID   int    `json:"subnet_id"`
	SwitchName string `json:"switch_name"`
	SwitchPort string `json:"switch_port"`
	NodeID     string `json:"node_id,omitempty"`
	IPAddress  string `json:"ip_address,omitempty"`
	VLANID     int    `json:"vlan_id,omitempty"`
}

type SwitchCredentialRequest struct {
	SwitchName  string `json:"switch_name"`
	MgmtIP      string `json:"mgmt_ip"`
	SwitchOS    string `json:"switch_os"`
	SSHUser     string `json:"ssh_user"`
	SSHPassword string `json:"ssh_password"`
	SSHPort     int    `json:"ssh_port,omitempty"`
}

type Workload struct {
	ID               string    `json:"id"`
	K8sUID           string    `json:"k8s_uid,omitempty"`
	ProjectID        string    `json:"project_id"`
	ProjectName      string    `json:"project_name,omitempty"`
	PoolID           string    `json:"pool_id,omitempty"`
	Name             string    `json:"name"`
	Namespace        string    `json:"namespace"`
	Type             string    `json:"type"`
	NodeID           string    `json:"node_id"`
	GPUCount         int       `json:"gpu_count"`
	CPURequestMilli  int       `json:"cpu_request_milli"`
	MemoryRequestMiB int       `json:"memory_request_mib"`
	Status           string    `json:"status"`
	Source           string    `json:"source"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// AI service foundation types.

type AIServicePort struct {
	Name          string `json:"name"`
	ContainerPort int    `json:"container_port"`
	ServicePort   int    `json:"service_port"`
	Protocol      string `json:"protocol"`
	NodePort      int    `json:"node_port,omitempty"`
	Public        bool   `json:"public"`
}

type AIServiceVolumeMount struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	MountPath string `json:"mount_path"`
	ReadOnly  bool   `json:"read_only"`
}

type AIServiceTemplate struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	ServiceType    string            `json:"service_type"`
	Image          string            `json:"image"`
	ImageReleaseID string            `json:"image_release_id,omitempty"`
	ImageDigest    string            `json:"image_digest,omitempty"`
	PoolID         string            `json:"pool_id,omitempty"`
	ProjectSpaceID string            `json:"project_space_id,omitempty"`
	Command        []string          `json:"command"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	DefaultPort    int               `json:"default_port"`
	HealthPath     string            `json:"health_path"`
	MeteringMode   string            `json:"metering_mode"`
	ModelSourceEnv string            `json:"model_source_env"`
	ModelAliasEnv  string            `json:"model_alias_env"`
	Enabled        bool              `json:"enabled"`
	PullStatus     string            `json:"pull_status,omitempty"`
	CreatedAt      time.Time         `json:"created_at,omitempty"`
	UpdatedAt      time.Time         `json:"updated_at,omitempty"`
}

type AIModelRelease struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Version          string    `json:"version"`
	SourceURI        string    `json:"source_uri"`
	DownloadMode     string    `json:"download_mode"`
	TransportType    string    `json:"transport_type"`
	PoolID           string    `json:"pool_id,omitempty"`
	ProjectSpaceID   string    `json:"project_space_id,omitempty"`
	Status           string    `json:"status"`
	LastError        string    `json:"last_error,omitempty"`
	DownloadProgress string    `json:"download_progress,omitempty"`
	DownloadMessage  string    `json:"download_message,omitempty"`
	DownloadSize     int64     `json:"download_size_bytes,omitempty"`
	DownloadTotal    int64     `json:"download_total_bytes,omitempty"`
	DownloadSpeed    int64     `json:"download_speed_bytes,omitempty"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}

type AIServiceCompileRequest struct {
	ServiceInstanceID string                 `json:"service_instance_id"`
	ServiceName       string                 `json:"service_name"`
	OrganizationID    string                 `json:"organization_id"`
	PoolID            string                 `json:"pool_id"`
	ComputeClass      string                 `json:"compute_class"`
	RevisionID        string                 `json:"revision_id"`
	ModelAlias        string                 `json:"model_alias"`
	ModelReleaseID    string                 `json:"model_release_id,omitempty"`
	Replicas          int                    `json:"replicas"`
	CPURequestMilli   int                    `json:"cpu_request_milli"`
	MemoryRequestMiB  int                    `json:"memory_request_mib"`
	GPUCount          int                    `json:"gpu_count"`
	AcceleratorType   string                 `json:"accelerator_type,omitempty"`
	NodeGroup         string                 `json:"node_group,omitempty"`
	AllowMultiNode    bool                   `json:"allow_multi_node"`
	RequireRoCE       bool                   `json:"require_roce"`
	CachePolicy       string                 `json:"cache_policy,omitempty"`
	Ports             []AIServicePort        `json:"ports,omitempty"`
	WorkingDir        string                 `json:"working_dir,omitempty"`
	ModelMountPath    string                 `json:"model_mount_path,omitempty"`
	StartupScript     string                 `json:"startup_script,omitempty"`
	StartupScriptPath string                 `json:"startup_script_path,omitempty"`
	VolumeMounts      []AIServiceVolumeMount `json:"volume_mounts,omitempty"`
	NodeName          string                 `json:"node_name,omitempty"`
	ImagePullPolicy   string                 `json:"image_pull_policy,omitempty"`
	ImageReleaseID    string                 `json:"image_release_id,omitempty"`
	ImageDigest       string                 `json:"image_digest,omitempty"`
	Template          AIServiceTemplate      `json:"template"`
	Model             AIModelRelease         `json:"model"`
}

type AIServiceDeploySpec struct {
	ServiceInstanceID    string                 `json:"service_instance_id"`
	OrganizationID       string                 `json:"organization_id"`
	PoolID               string                 `json:"pool_id"`
	RevisionID           string                 `json:"revision_id"`
	ServiceType          string                 `json:"service_type"`
	Namespace            string                 `json:"namespace"`
	K8sServiceName       string                 `json:"k8s_service_name"`
	K8sDeploymentName    string                 `json:"k8s_deployment_name"`
	ModelAlias           string                 `json:"model_alias"`
	ModelReleaseID       string                 `json:"model_release_id,omitempty"`
	ComputeClass         string                 `json:"compute_class"`
	Image                string                 `json:"image"`
	ImageReleaseID       string                 `json:"image_release_id,omitempty"`
	ImageDigest          string                 `json:"image_digest,omitempty"`
	Command              []string               `json:"command"`
	Args                 []string               `json:"args"`
	Env                  map[string]string      `json:"env"`
	ModelLocalPath       string                 `json:"model_local_path,omitempty"`
	ModelMountPath       string                 `json:"model_mount_path,omitempty"`
	ModelSourceURL       string                 `json:"model_source_url,omitempty"`
	ModelDownloaderImage string                 `json:"model_downloader_image,omitempty"`
	Port                 int                    `json:"port"`
	Ports                []AIServicePort        `json:"ports,omitempty"`
	WorkingDir           string                 `json:"working_dir,omitempty"`
	StartupScript        string                 `json:"startup_script,omitempty"`
	StartupScriptPath    string                 `json:"startup_script_path,omitempty"`
	VolumeMounts         []AIServiceVolumeMount `json:"volume_mounts,omitempty"`
	NodeName             string                 `json:"node_name,omitempty"`
	ImagePullPolicy      string                 `json:"image_pull_policy,omitempty"`
	HealthPath           string                 `json:"health_path"`
	MeteringMode         string                 `json:"metering_mode"`
	DownloadMode         string                 `json:"download_mode"`
	Replicas             int                    `json:"replicas"`
	CPURequestMilli      int                    `json:"cpu_request_milli"`
	MemoryRequestMiB     int                    `json:"memory_request_mib"`
	GPUCount             int                    `json:"gpu_count"`
	AcceleratorType      string                 `json:"accelerator_type,omitempty"`
	NodeGroup            string                 `json:"node_group,omitempty"`
	AllowMultiNode       bool                   `json:"allow_multi_node"`
	RequireRoCE          bool                   `json:"require_roce"`
	CachePolicy          string                 `json:"cache_policy,omitempty"`
	Labels               map[string]string      `json:"labels"`
}

type AIServiceRuntimePort struct {
	Name           string `json:"name"`
	ContainerPort  int    `json:"container_port"`
	ServicePort    int    `json:"service_port"`
	Protocol       string `json:"protocol"`
	NodePort       int    `json:"node_port,omitempty"`
	ExternalURL    string `json:"external_url,omitempty"`
	AccessMode     string `json:"access_mode,omitempty"`
	ProxyPath      string `json:"proxy_path,omitempty"`
	GatewayPath    string `json:"gateway_path,omitempty"`
	InternalTarget string `json:"internal_target,omitempty"`
	Public         bool   `json:"public"`
}

type AIServiceRuntimePod struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	NodeName        string            `json:"node_name"`
	Phase           string            `json:"phase"`
	Ready           bool              `json:"ready"`
	Message         string            `json:"message,omitempty"`
	PodIP           string            `json:"pod_ip,omitempty"`
	HostIP          string            `json:"host_ip,omitempty"`
	Containers      map[string]string `json:"containers,omitempty"`
	InitContainers  map[string]string `json:"init_containers,omitempty"`
	Events          []map[string]any  `json:"events,omitempty"`
	RestartCount    int               `json:"restart_count,omitempty"`
	LastExitCode    int               `json:"last_exit_code,omitempty"`
	LastExitReason  string            `json:"last_exit_reason,omitempty"`
	LastExitMessage string            `json:"last_exit_message,omitempty"`
	StartedAt       time.Time         `json:"started_at,omitempty"`
}

type AIServiceRuntimeCache struct {
	Status         string `json:"status"`
	Scope          string `json:"scope,omitempty"`
	Message        string `json:"message,omitempty"`
	ModelReleaseID string `json:"model_release_id,omitempty"`
	SourceURI      string `json:"source_uri,omitempty"`
	LocalPath      string `json:"local_path,omitempty"`
	NodeCachePath  string `json:"node_cache_path,omitempty"`
	Image          string `json:"image,omitempty"`
	ImageReleaseID string `json:"image_release_id,omitempty"`
	ImageDigest    string `json:"image_digest,omitempty"`
	PullPolicy     string `json:"pull_policy,omitempty"`
}

type AIServiceRuntimeStatus struct {
	Namespace      string                 `json:"namespace"`
	ServiceName    string                 `json:"service_name"`
	DeploymentName string                 `json:"deployment_name"`
	RevisionID     string                 `json:"revision_id"`
	Phase          string                 `json:"phase"`
	Ready          bool                   `json:"ready"`
	Replicas       int                    `json:"replicas"`
	Available      int                    `json:"available"`
	Message        string                 `json:"message,omitempty"`
	Ports          []AIServiceRuntimePort `json:"ports"`
	Pods           []AIServiceRuntimePod  `json:"pods"`
	ModelCache     AIServiceRuntimeCache  `json:"model_cache,omitempty"`
	ImageCache     AIServiceRuntimeCache  `json:"image_cache,omitempty"`
	DebugMethods   []string               `json:"debug_methods"`
	ExecSupported  bool                   `json:"exec_supported"`
	LogSupported   bool                   `json:"log_supported"`
}

type AIServiceDebugRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query"`
	Port    int               `json:"port"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type AIServiceDebugResponse struct {
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	DurationMS int64             `json:"duration_ms"`
}

type AIServiceExecRequest struct {
	Command []string `json:"command"`
	Timeout int      `json:"timeout_seconds,omitempty"`
}

type AIServiceExecResponse struct {
	Command    []string `json:"command"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	ExitCode   int      `json:"exit_code"`
	DurationMS int64    `json:"duration_ms"`
}

type AIServiceDeleteSpec struct {
	Namespace         string `json:"namespace"`
	K8sServiceName    string `json:"k8s_service_name"`
	K8sDeploymentName string `json:"k8s_deployment_name"`
}

type Organization struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Description string    `json:"description"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type OrganizationRequest struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

type PoolGrant struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	PoolID         string    `json:"pool_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type PoolGrantRequest struct {
	OrganizationID string `json:"organization_id"`
	PoolID         string `json:"pool_id"`
}

type ComputeClass struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	PoolID    string            `json:"pool_id"`
	GPUVendor string            `json:"gpu_vendor"`
	GPUModel  string            `json:"gpu_model"`
	Labels    map[string]string `json:"labels"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type ComputeClassRequest struct {
	Name      string            `json:"name"`
	PoolID    string            `json:"pool_id"`
	GPUVendor string            `json:"gpu_vendor"`
	GPUModel  string            `json:"gpu_model"`
	Labels    map[string]string `json:"labels"`
}

type AIServiceInstance struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	OrganizationID    string    `json:"organization_id"`
	PoolID            string    `json:"pool_id"`
	ComputeClassID    string    `json:"compute_class_id"`
	ModelAlias        string    `json:"model_alias"`
	CurrentRevisionID string    `json:"current_revision_id"`
	DesiredState      string    `json:"desired_state"`
	Replicas          int       `json:"replicas"`
	Enabled           bool      `json:"enabled"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type GatewayServiceView struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	OrganizationID    string    `json:"organization_id"`
	OrganizationName  string    `json:"organization_name"`
	ModelAlias        string    `json:"model_alias"`
	CurrentRevisionID string    `json:"current_revision_id"`
	DesiredState      string    `json:"desired_state"`
	Replicas          int       `json:"replicas"`
	Enabled           bool      `json:"enabled"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type AIServiceInstanceRequest struct {
	Name           string `json:"name"`
	OrganizationID string `json:"organization_id"`
	PoolID         string `json:"pool_id"`
	ComputeClassID string `json:"compute_class_id"`
	ModelAlias     string `json:"model_alias"`
	DesiredState   string `json:"desired_state"`
	Replicas       int    `json:"replicas"`
}

type AIServiceRevision struct {
	ID                 string    `json:"id"`
	ServiceInstanceID  string    `json:"service_instance_id"`
	TemplateID         string    `json:"template_id"`
	ModelReleaseID     string    `json:"model_release_id"`
	RevisionNumber     int       `json:"revision_number"`
	Status             string    `json:"status"`
	CompileRequestJSON string    `json:"compile_request_json"`
	DeploySpecJSON     string    `json:"deploy_spec_json"`
	CreatedAt          time.Time `json:"created_at"`
}

type AIServiceRevisionRequest struct {
	ServiceInstanceID string                  `json:"service_instance_id"`
	TemplateID        string                  `json:"template_id"`
	ModelReleaseID    string                  `json:"model_release_id"`
	Status            string                  `json:"status"`
	CompileRequest    AIServiceCompileRequest `json:"compile_request"`
	DeploySpec        AIServiceDeploySpec     `json:"deploy_spec"`
}

type AIServiceRevisionCreateRequest struct {
	TemplateID        string                 `json:"template_id"`
	ModelReleaseID    string                 `json:"model_release_id"`
	CPURequestMilli   int                    `json:"cpu_request_milli"`
	MemoryRequestMiB  int                    `json:"memory_request_mib"`
	GPUCount          int                    `json:"gpu_count"`
	AcceleratorType   string                 `json:"accelerator_type,omitempty"`
	NodeGroup         string                 `json:"node_group,omitempty"`
	AllowMultiNode    bool                   `json:"allow_multi_node"`
	RequireRoCE       bool                   `json:"require_roce"`
	CachePolicy       string                 `json:"cache_policy,omitempty"`
	Ports             []AIServicePort        `json:"ports,omitempty"`
	WorkingDir        string                 `json:"working_dir,omitempty"`
	ModelMountPath    string                 `json:"model_mount_path,omitempty"`
	StartupScript     string                 `json:"startup_script,omitempty"`
	StartupScriptPath string                 `json:"startup_script_path,omitempty"`
	VolumeMounts      []AIServiceVolumeMount `json:"volume_mounts,omitempty"`
	NodeName          string                 `json:"node_name,omitempty"`
	ImagePullPolicy   string                 `json:"image_pull_policy,omitempty"`
	Command           []string               `json:"command,omitempty"`
	Args              []string               `json:"args,omitempty"`
	Env               map[string]string      `json:"env,omitempty"`
}

type AIServiceKey struct {
	ID                string     `json:"id"`
	ServiceInstanceID string     `json:"service_instance_id"`
	Name              string     `json:"name"`
	KeyValue          string     `json:"key_value"`
	Enabled           bool       `json:"enabled"`
	LastUsedAt        *time.Time `json:"last_used_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type AIServiceKeyRequest struct {
	ServiceInstanceID string `json:"service_instance_id"`
	Name              string `json:"name"`
}

type AIUsageRecord struct {
	ID                int64     `json:"id"`
	OrganizationID    string    `json:"organization_id"`
	ServiceInstanceID string    `json:"service_instance_id"`
	ServiceKeyID      string    `json:"service_key_id"`
	UserID            string    `json:"user_id"`
	GatewayTokenID    string    `json:"gateway_token_id"`
	TargetType        string    `json:"target_type"`
	UpstreamID        string    `json:"upstream_id"`
	ModelAlias        string    `json:"model_alias"`
	PromptTokens      int64     `json:"prompt_tokens"`
	CompletionTokens  int64     `json:"completion_tokens"`
	TotalTokens       int64     `json:"total_tokens"`
	Source            string    `json:"source"`
	MeteringStatus    string    `json:"metering_status"`
	RequestedAt       time.Time `json:"requested_at"`
	CreatedAt         time.Time `json:"created_at"`
}

type AIUsageRecordRequest struct {
	OrganizationID    string    `json:"organization_id"`
	ServiceInstanceID string    `json:"service_instance_id"`
	ServiceKeyID      string    `json:"service_key_id"`
	UserID            string    `json:"user_id"`
	GatewayTokenID    string    `json:"gateway_token_id"`
	TargetType        string    `json:"target_type"`
	UpstreamID        string    `json:"upstream_id"`
	ModelAlias        string    `json:"model_alias"`
	PromptTokens      int64     `json:"prompt_tokens"`
	CompletionTokens  int64     `json:"completion_tokens"`
	TotalTokens       int64     `json:"total_tokens"`
	Source            string    `json:"source"`
	MeteringStatus    string    `json:"metering_status"`
	RequestedAt       time.Time `json:"requested_at"`
}

type AIOrganizationQuota struct {
	ID                string    `json:"id"`
	OrganizationID    string    `json:"organization_id"`
	MonthlyTokenQuota int64     `json:"monthly_token_quota"`
	Enabled           bool      `json:"enabled"`
	UsedTokens        int64     `json:"used_tokens"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type AIOrganizationQuotaRequest struct {
	OrganizationID    string `json:"organization_id"`
	MonthlyTokenQuota int64  `json:"monthly_token_quota"`
	Enabled           *bool  `json:"enabled,omitempty"`
}

type GatewayToken struct {
	ID                string     `json:"id"`
	UserID            string     `json:"user_id"`
	OrganizationID    string     `json:"organization_id"`
	Name              string     `json:"name"`
	KeyValue          string     `json:"key_value"`
	Enabled           bool       `json:"enabled"`
	MonthlyTokenQuota int64      `json:"monthly_token_quota"`
	UsedTokens        int64      `json:"used_tokens"`
	LastUsedAt        *time.Time `json:"last_used_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type GatewayTokenRequest struct {
	UserID            string `json:"user_id"`
	OrganizationID    string `json:"organization_id"`
	Name              string `json:"name"`
	MonthlyTokenQuota int64  `json:"monthly_token_quota"`
}

type GatewayUpstream struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	ProviderType string    `json:"provider_type"`
	BaseURL      string    `json:"base_url"`
	APIKey       string    `json:"api_key,omitempty"`
	Models       []string  `json:"models"`
	Enabled      bool      `json:"enabled"`
	Priority     int       `json:"priority"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type GatewayUpstreamRequest struct {
	Name         string   `json:"name"`
	ProviderType string   `json:"provider_type"`
	BaseURL      string   `json:"base_url"`
	APIKey       string   `json:"api_key"`
	Models       []string `json:"models"`
	Enabled      *bool    `json:"enabled,omitempty"`
	Priority     int      `json:"priority"`
}

type GatewayModelRoute struct {
	ID           string    `json:"id"`
	ModelPattern string    `json:"model_pattern"`
	TargetType   string    `json:"target_type"`
	TargetID     string    `json:"target_id"`
	Enabled      bool      `json:"enabled"`
	Priority     int       `json:"priority"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type GatewayModelRouteRequest struct {
	ModelPattern string `json:"model_pattern"`
	TargetType   string `json:"target_type"`
	TargetID     string `json:"target_id"`
	Enabled      *bool  `json:"enabled,omitempty"`
	Priority     int    `json:"priority"`
}

type PoolModelCacheEntry struct {
	ID             string     `json:"id"`
	PoolID         string     `json:"pool_id"`
	ModelAlias     string     `json:"model_alias"`
	ModelReleaseID string     `json:"model_release_id,omitempty"`
	SourceURI      string     `json:"source_uri"`
	DownloadMode   string     `json:"download_mode"`
	Status         string     `json:"status"`
	LocalPath      string     `json:"local_path"`
	LastError      string     `json:"last_error"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type NodeModelCacheEntry struct {
	NodeID         string    `json:"node_id"`
	NodeName       string    `json:"node_name"`
	ModelReleaseID string    `json:"model_release_id,omitempty"`
	Path           string    `json:"path"`
	SizeBytes      int64     `json:"size_bytes"`
	Status         string    `json:"status"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

type NodeCacheInventory struct {
	NodeID string                `json:"node_id"`
	Models []NodeModelCacheEntry `json:"models"`
	Images []PoolImageCacheEntry `json:"images,omitempty"`
}

type PoolImageCacheEntry struct {
	Name           string    `json:"name,omitempty"`
	ImageReleaseID string    `json:"image_release_id,omitempty"`
	ImageDigest    string    `json:"image_digest,omitempty"`
	Ref            string    `json:"ref"`
	SizeBytes      int64     `json:"size_bytes"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

type PoolCacheInventory struct {
	PoolID string                `json:"pool_id"`
	Models []PoolModelCacheEntry `json:"models"`
	Images []PoolImageCacheEntry `json:"images"`
	Nodes  []NodeCacheInventory  `json:"nodes,omitempty"`
}

type AIServiceTaskResult struct {
	Status            string `json:"status"`
	Phase             string `json:"phase"`
	ServiceInstanceID string `json:"service_instance_id,omitempty"`
	RevisionID        string `json:"revision_id,omitempty"`
	ModelAlias        string `json:"model_alias,omitempty"`
	CacheStatus       string `json:"cache_status,omitempty"`
	CachePath         string `json:"cache_path,omitempty"`
	Message           string `json:"message,omitempty"`
}

type WorkspaceContextResponse struct {
	Organizations          []Organization                `json:"organizations"`
	SelectedOrganizationID string                        `json:"selected_organization_id"`
	Organization           *Organization                 `json:"organization,omitempty"`
	PoolGrants             []PoolGrant                   `json:"pool_grants"`
	Pools                  []PoolInfo                    `json:"pools"`
	ComputeClasses         []ComputeClass                `json:"compute_classes"`
	ModelReleases          []AIModelRelease              `json:"model_releases"`
	Templates              []AIServiceTemplate           `json:"templates"`
	Services               []AIServiceInstance           `json:"services"`
	RecentUsage            []AIUsageRecord               `json:"recent_usage"`
	Quota                  *AIOrganizationQuota          `json:"quota,omitempty"`
	ProjectResource        *WorkspaceProjectResourceInfo `json:"project_resource,omitempty"`
	ProjectSpace           *ProjectSpace                 `json:"project_space,omitempty"`
	NodeCapacity           *WorkspaceNodeCapacitySummary `json:"node_capacity,omitempty"`
	StartupScripts         []WorkspaceStartupScript      `json:"startup_scripts,omitempty"`
	ModelSquareItems       []WorkspaceModelSquareItem    `json:"model_square_items,omitempty"`
}

// Marketplace types
type MarketplaceUser struct {
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	PasswordHash    string    `json:"-"`
	DisplayName     string    `json:"display_name"`
	IsAdmin         bool      `json:"is_admin"`
	Disabled        bool      `json:"disabled"`
	GroupID         string    `json:"group_id"`
	GroupName       string    `json:"group_name,omitempty"`
	RateGroupID     string    `json:"rate_group_id"`
	RateGroupName   string    `json:"rate_group_name,omitempty"`
	ModelGroupIDs   []string  `json:"model_group_ids"`
	ModelGroupNames []string  `json:"model_group_names,omitempty"`
	Balance         float64   `json:"balance"`
	TotalRecharged  float64   `json:"total_recharged"`
	TotalSpent      float64   `json:"total_spent"`
	CreatedAt       time.Time `json:"created_at"`
}

type MarketplaceRegistrationSettings struct {
	RegisterEnabled bool    `json:"register_enabled"`
	InviteRequired  bool    `json:"invite_required"`
	DefaultBalance  float64 `json:"default_balance"`
	DefaultGroupID  string  `json:"default_group_id"`
}

type MarketplaceRiskSettings struct {
	Enabled                  bool     `json:"enabled"`
	IPBlacklist              []string `json:"ip_blacklist"`
	SensitiveWords           []string `json:"sensitive_words"`
	FailureWindowMinutes     int      `json:"failure_window_minutes"`
	MaxFailuresPerWindow     int      `json:"max_failures_per_window"`
	UserRequestWindowMinutes int      `json:"user_request_window_minutes"`
	MaxUserRequestsPerWindow int      `json:"max_user_requests_per_window"`
}

type MarketplacePriceTemplate struct {
	ID              string   `json:"id"`
	Vendor          string   `json:"vendor"`
	Name            string   `json:"name"`
	Display         string   `json:"display"`
	Tags            []string `json:"tags"`
	Context         int      `json:"context"`
	InputCost       float64  `json:"input_cost"`
	CacheWriteCost  float64  `json:"cache_write_cost"`
	CacheReadCost   float64  `json:"cache_read_cost"`
	OutputCost      float64  `json:"output_cost"`
	InputPrice      float64  `json:"input_price"`
	CacheWritePrice float64  `json:"cache_write_price"`
	CacheReadPrice  float64  `json:"cache_read_price"`
	OutputPrice     float64  `json:"output_price"`
	Source          string   `json:"source"`
}

type MarketplaceContentItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
	Sort    int    `json:"sort"`
}

type MarketplaceSystemOption struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type MarketplaceSystemSettings struct {
	PlatformName         string                     `json:"platform_name"`
	LogoURL              string                     `json:"logo_url"`
	Announcement         string                     `json:"announcement"`
	FooterText           string                     `json:"footer_text"`
	SupportURL           string                     `json:"support_url"`
	HomeTitle            string                     `json:"home_title"`
	HomeSubtitle         string                     `json:"home_subtitle"`
	Announcements        []MarketplaceContentItem   `json:"announcements"`
	AnnouncementsEnabled bool                       `json:"announcements_enabled"`
	APIInfo              []MarketplaceContentItem   `json:"api_info"`
	APIInfoEnabled       bool                       `json:"api_info_enabled"`
	FAQ                  []MarketplaceContentItem   `json:"faq"`
	FAQEnabled           bool                       `json:"faq_enabled"`
	RegisterEnabled      bool                       `json:"register_enabled"`
	InviteRequired       bool                       `json:"invite_required"`
	EmailLoginEnabled    bool                       `json:"email_login_enabled"`
	OIDCEnabled          bool                       `json:"oidc_enabled"`
	DefaultBalance       float64                    `json:"default_balance"`
	DefaultGroupID       string                     `json:"default_group_id"`
	PaymentEnabled       bool                       `json:"payment_enabled"`
	PaymentProvider      string                     `json:"payment_provider"`
	PaymentNotifyURL     string                     `json:"payment_notify_url"`
	DefaultModelScope    string                     `json:"default_model_scope"`
	RouteFallback        bool                       `json:"route_fallback"`
	CrossGroupRetry      bool                       `json:"cross_group_retry"`
	DefaultRPM           int                        `json:"default_rpm"`
	DefaultTPM           int                        `json:"default_tpm"`
	ConsoleDocsURL       string                     `json:"console_docs_url"`
	ChangelogURL         string                     `json:"changelog_url"`
	GlobalTimeoutSecs    int                        `json:"global_timeout_seconds"`
	GlobalRetryCount     int                        `json:"global_retry_count"`
	ChannelCooldownSecs  int                        `json:"channel_cooldown_seconds"`
	LogRetentionDays     int                        `json:"log_retention_days"`
	PriceTemplates       []MarketplacePriceTemplate `json:"price_templates"`
}

type MarketplaceInviteCode struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	MaxUses   int       `json:"max_uses"`
	UsedCount int       `json:"used_count"`
	Enabled   bool      `json:"enabled"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type MarketplaceUserGroup struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	Description          string    `json:"description"`
	PriceRatio           float64   `json:"price_ratio"`
	ModelAllowlistJSON   string    `json:"model_allowlist_json,omitempty"`
	ModelAllowlist       []string  `json:"model_allowlist"`
	ChannelAllowlistJSON string    `json:"channel_allowlist_json,omitempty"`
	ChannelAllowlist     []string  `json:"channel_allowlist"`
	RateLimitPerMin      int       `json:"rate_limit_per_min"`
	TPM                  int64     `json:"tpm"`
	DefaultBalance       float64   `json:"default_balance"`
	Enabled              bool      `json:"enabled"`
	CreatedAt            time.Time `json:"created_at"`
}

type MarketplaceBalanceTransaction struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	Username     string    `json:"username,omitempty"`
	Amount       float64   `json:"amount"`
	BalanceAfter float64   `json:"balance_after"`
	Kind         string    `json:"kind"`
	Description  string    `json:"description"`
	OperatorID   string    `json:"operator_id,omitempty"`
	ReferenceID  string    `json:"reference_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type MarketplaceRechargePlan struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Amount       float64   `json:"amount"`
	BonusAmount  float64   `json:"bonus_amount"`
	CreditAmount float64   `json:"credit_amount"`
	Price        float64   `json:"price"`
	Currency     string    `json:"currency"`
	Status       string    `json:"status"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type MarketplaceRechargeOrder struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Username      string    `json:"username,omitempty"`
	PlanID        string    `json:"plan_id"`
	PlanName      string    `json:"plan_name"`
	Amount        float64   `json:"amount"`
	BonusAmount   float64   `json:"bonus_amount"`
	CreditAmount  float64   `json:"credit_amount"`
	PayableAmount float64   `json:"payable_amount"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
	PaymentMethod string    `json:"payment_method"`
	CallbackJSON  string    `json:"callback_json,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	PaidAt        time.Time `json:"paid_at,omitempty"`
}

type MarketplaceRedeemCode struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	CreditAmount float64   `json:"credit_amount"`
	MaxUses      int       `json:"max_uses"`
	UsedCount    int       `json:"used_count"`
	Status       string    `json:"status"`
	Enabled      bool      `json:"enabled"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type MarketplaceProvider struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	BaseURL   string    `json:"base_url"`
	APIKey    string    `json:"-"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

type MarketplaceChannelInfo struct {
	IsMultiKey           bool           `json:"is_multi_key"`
	MultiKeySize         int            `json:"multi_key_size"`
	MultiKeyMode         string         `json:"multi_key_mode"`
	MultiKeyStatusList   map[string]int `json:"multi_key_status_list,omitempty"`
	MultiKeyPollingIndex int            `json:"multi_key_polling_index"`
}

type MarketplaceChannelAPIKeyState struct {
	Index          int       `json:"index"`
	Preview        string    `json:"preview"`
	Enabled        bool      `json:"enabled"`
	FailureCount   int       `json:"failure_count"`
	DisabledReason string    `json:"disabled_reason,omitempty"`
	DisabledAt     time.Time `json:"disabled_at,omitempty"`
	LastUsedAt     time.Time `json:"last_used_at,omitempty"`
}

type MarketplaceChannelModelOption struct {
	Type             string   `json:"type"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

type MarketplaceChannel struct {
	ID                    string                                   `json:"id"`
	Name                  string                                   `json:"name"`
	ProviderType          string                                   `json:"provider_type"`
	BaseURL               string                                   `json:"base_url"`
	APIKey                string                                   `json:"-"`
	APIKeys               []string                                 `json:"-"`
	APIKeyStates          []MarketplaceChannelAPIKeyState          `json:"api_key_states,omitempty"`
	APIKeySet             bool                                     `json:"api_key_set"`
	APIKeyMode            string                                   `json:"api_key_mode,omitempty"`
	ModelsJSON            string                                   `json:"models_json"`
	Models                []string                                 `json:"models"`
	ModelOptionsJSON      string                                   `json:"model_options_json,omitempty"`
	ModelOptions          map[string]MarketplaceChannelModelOption `json:"model_options,omitempty"`
	ModelMappingJSON      string                                   `json:"model_mapping_json,omitempty"`
	ModelMapping          map[string]string                        `json:"model_mapping"`
	StatusCodeMappingJSON string                                   `json:"status_code_mapping_json,omitempty"`
	StatusCodeMapping     map[string]int                           `json:"status_code_mapping,omitempty"`
	ParamOverrideJSON     string                                   `json:"param_override_json,omitempty"`
	ParamOverride         map[string]any                           `json:"param_override,omitempty"`
	HeaderOverrideJSON    string                                   `json:"header_override_json,omitempty"`
	HeaderOverride        map[string]string                        `json:"header_override,omitempty"`
	TagsJSON              string                                   `json:"tags_json,omitempty"`
	Tags                  []string                                 `json:"tags,omitempty"`
	Remark                string                                   `json:"remark,omitempty"`
	ChannelInfo           MarketplaceChannelInfo                   `json:"channel_info"`
	Enabled               bool                                     `json:"enabled"`
	Weight                int                                      `json:"weight"`
	Priority              int                                      `json:"priority"`
	HealthStatus          string                                   `json:"health_status"`
	ConsecutiveFailures   int                                      `json:"consecutive_failures"`
	CircuitOpenUntil      time.Time                                `json:"circuit_open_until,omitempty"`
	LastError             string                                   `json:"last_error"`
	LastHealthCheck       time.Time                                `json:"last_health_check,omitempty"`
	LastLatencyMs         int64                                    `json:"last_latency_ms"`
	SuccessCount          int64                                    `json:"success_count"`
	FailureCount          int64                                    `json:"failure_count"`
	SuccessRate           float64                                  `json:"success_rate"`
	FailureRate           float64                                  `json:"failure_rate"`
	LastBalance           float64                                  `json:"last_balance"`
	LastBalanceCheckedAt  time.Time                                `json:"last_balance_checked_at,omitempty"`
	CreatedAt             time.Time                                `json:"created_at"`
	UpdatedAt             time.Time                                `json:"updated_at"`
}

func (c *MarketplaceChannel) UnmarshalJSON(data []byte) error {
	type alias MarketplaceChannel
	var raw struct {
		*alias
		APIKey       string                          `json:"api_key"`
		APIKeys      []string                        `json:"api_keys"`
		APIKeyStates []MarketplaceChannelAPIKeyState `json:"api_key_states"`
		APIKeySet    bool                            `json:"api_key_set"`
	}
	raw.alias = (*alias)(c)
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	c.APIKey = raw.APIKey
	c.APIKeys = raw.APIKeys
	c.APIKeyStates = raw.APIKeyStates
	c.APIKeySet = strings.TrimSpace(raw.APIKey) != "" || len(raw.APIKeys) > 0 || len(raw.APIKeyStates) > 0 || raw.APIKeySet
	return nil
}

type MarketplaceRateGroup struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	InputRatio  float64   `json:"input_ratio"`
	OutputRatio float64   `json:"output_ratio"`
	CacheRatio  float64   `json:"cache_ratio"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

type MarketplaceModelBatchUpdate struct {
	Enabled              *bool
	InputPricePer1K      *float64
	CacheWritePricePer1K *float64
	CacheReadPricePer1K  *float64
	OutputPricePer1K     *float64
	InputCostPer1K       *float64
	CacheWriteCostPer1K  *float64
	CacheReadCostPer1K   *float64
	OutputCostPer1K      *float64
	UnitPrice            *float64
	UnitCost             *float64
	BillingUnit          string
	RateGroupID          string
	VisibilityScope      string
}

type MarketplaceAbility struct {
	ID           string    `json:"id"`
	GroupID      string    `json:"group_id"`
	ModelName    string    `json:"model_name"`
	ChannelID    string    `json:"channel_id"`
	ProviderType string    `json:"provider_type"`
	TagsJSON     string    `json:"tags_json,omitempty"`
	Tags         []string  `json:"tags"`
	Priority     int       `json:"priority"`
	Weight       int       `json:"weight"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type MarketplaceModel struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	DisplayName          string         `json:"display_name"`
	ProviderID           string         `json:"provider_id"`
	RateGroupID          string         `json:"rate_group_id"`
	UpstreamModelName    string         `json:"upstream_model_name"`
	AliasesJSON          string         `json:"aliases_json,omitempty"`
	Aliases              []string       `json:"aliases"`
	CapabilityTagsJSON   string         `json:"capability_tags_json,omitempty"`
	CapabilityTags       []string       `json:"capability_tags"`
	InputModalitiesJSON  string         `json:"input_modalities_json,omitempty"`
	InputModalities      []string       `json:"input_modalities"`
	OutputModalitiesJSON string         `json:"output_modalities_json,omitempty"`
	OutputModalities     []string       `json:"output_modalities"`
	VisibilityScope      string         `json:"visibility_scope"`
	DefaultParamsJSON    string         `json:"default_params_json,omitempty"`
	DefaultParams        map[string]any `json:"default_params"`
	Type                 string         `json:"type"`
	ContextLength        int            `json:"context_length"`
	MaxOutputTokens      int            `json:"max_output_tokens"`
	SupportsVision       bool           `json:"supports_vision"`
	SupportsFunctionCall bool           `json:"supports_function_call"`
	SupportsJSONMode     bool           `json:"supports_json_mode"`
	SupportsStream       bool           `json:"supports_stream"`
	PricePer1K           float64        `json:"price_per_1k"`
	InputPricePer1K      float64        `json:"input_price_per_1k"`
	CacheWritePricePer1K float64        `json:"cache_write_price_per_1k"`
	CacheReadPricePer1K  float64        `json:"cache_read_price_per_1k"`
	OutputPricePer1K     float64        `json:"output_price_per_1k"`
	InputCostPer1K       float64        `json:"input_cost_per_1k"`
	CacheWriteCostPer1K  float64        `json:"cache_write_cost_per_1k"`
	CacheReadCostPer1K   float64        `json:"cache_read_cost_per_1k"`
	OutputCostPer1K      float64        `json:"output_cost_per_1k"`
	BillingUnit          string         `json:"billing_unit"`
	UnitPrice            float64        `json:"unit_price"`
	UnitCost             float64        `json:"unit_cost"`
	Enabled              bool           `json:"enabled"`
	CreatedAt            string         `json:"created_at"`
	UpdatedAt            string         `json:"updated_at"`
	Provider             string         `json:"provider,omitempty"`
	RateGroup            string         `json:"rate_group,omitempty"`
	InputRatio           float64        `json:"input_ratio,omitempty"`
	OutputRatio          float64        `json:"output_ratio,omitempty"`
	CacheRatio           float64        `json:"cache_ratio,omitempty"`
}

type MarketplaceKey struct {
	ID                 string    `json:"id"`
	UserID             string    `json:"user_id"`
	Name               string    `json:"name"`
	KeyValue           string    `json:"key_value"`
	KeyPreview         string    `json:"key_preview,omitempty"`
	Enabled            bool      `json:"enabled"`
	ModelAllowlistJSON string    `json:"model_allowlist_json,omitempty"`
	ModelAllowlist     []string  `json:"model_allowlist"`
	IPAllowlistJSON    string    `json:"ip_allowlist_json,omitempty"`
	IPAllowlist        []string  `json:"ip_allowlist"`
	TokenQuota         int64     `json:"token_quota"`
	TokenUsed          int64     `json:"token_used"`
	RateLimitPerMin    int       `json:"rate_limit_per_min"`
	MoneyQuota         float64   `json:"money_quota"`
	MoneyUsed          float64   `json:"money_used"`
	TPM                int64     `json:"tpm"`
	ExpiresAt          time.Time `json:"expires_at,omitempty"`
	LastUsedAt         time.Time `json:"last_used_at,omitempty"`
	LastUsedIP         string    `json:"last_used_ip,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

type MarketplaceUsage struct {
	ID               string    `json:"id"`
	UserID           string    `json:"user_id"`
	KeyID            string    `json:"key_id"`
	KeyName          string    `json:"key_name,omitempty"`
	Model            string    `json:"model"`
	ProviderID       string    `json:"provider_id,omitempty"`
	ChannelID        string    `json:"channel_id,omitempty"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	BillingUnit      string    `json:"billing_unit"`
	BillableUnits    float64   `json:"billable_units"`
	UnitCost         float64   `json:"unit_cost"`
	UnitRevenue      float64   `json:"unit_revenue"`
	CachedTokens     int       `json:"cached_tokens"`
	CacheWriteTokens int       `json:"cache_write_tokens"`
	InputCost        float64   `json:"input_cost"`
	OutputCost       float64   `json:"output_cost"`
	TotalCost        float64   `json:"total_cost"`
	InputRevenue     float64   `json:"input_revenue"`
	OutputRevenue    float64   `json:"output_revenue"`
	TotalRevenue     float64   `json:"total_revenue"`
	Profit           float64   `json:"profit"`
	IsCached         bool      `json:"is_cached"`
	CreatedAt        time.Time `json:"created_at"`
	Username         string    `json:"username,omitempty"`
}

type MarketplaceRequestLogFilter struct {
	UserID      string
	KeyID       string
	Model       string
	ChannelID   string
	RequestID   string
	ErrorType   string
	Stream      *bool
	StatusCode  int
	CreatedFrom time.Time
	CreatedTo   time.Time
	Limit       int
	Offset      int
}

type MarketplaceRequestLog struct {
	ID                 string    `json:"id"`
	RequestID          string    `json:"request_id"`
	UpstreamRequestID  string    `json:"upstream_request_id,omitempty"`
	UserID             string    `json:"user_id"`
	Username           string    `json:"username,omitempty"`
	KeyID              string    `json:"key_id"`
	Model              string    `json:"model"`
	ChannelID          string    `json:"channel_id"`
	ProviderID         string    `json:"provider_id"`
	ChannelName        string    `json:"channel_name,omitempty"`
	ProviderName       string    `json:"provider_name,omitempty"`
	UserGroupID        string    `json:"user_group_id,omitempty"`
	UserGroupName      string    `json:"user_group_name,omitempty"`
	ClientIP           string    `json:"client_ip,omitempty"`
	Stream             bool      `json:"stream"`
	RetryCount         int       `json:"retry_count"`
	Phase              string    `json:"phase,omitempty"`
	AttemptIndex       int       `json:"attempt_index"`
	RouteReason        string    `json:"route_reason,omitempty"`
	UpstreamStatusCode int       `json:"upstream_status_code,omitempty"`
	APIKeyIndex        int       `json:"api_key_index"`
	PrechargeStatus    string    `json:"precharge_status,omitempty"`
	SettlementStatus   string    `json:"settlement_status,omitempty"`
	StatusCode         int       `json:"status_code"`
	ElapsedMs          int64     `json:"elapsed_ms"`
	FirstTokenMs       int64     `json:"first_token_ms"`
	RequestPath        string    `json:"request_path,omitempty"`
	ReasoningEffort    string    `json:"reasoning_effort,omitempty"`
	BillingDetailJSON  string    `json:"billing_detail_json,omitempty"`
	ErrorType          string    `json:"error_type,omitempty"`
	ErrorMessage       string    `json:"error_message"`
	CreatedAt          time.Time `json:"created_at"`
}

type MarketplaceBill struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Year          int       `json:"year"`
	Month         int       `json:"month"`
	TotalRequests int       `json:"total_requests"`
	TotalTokens   int64     `json:"total_tokens"`
	TotalCost     float64   `json:"total_cost"`
	DetailJSON    string    `json:"detail_json,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Username      string    `json:"username,omitempty"`
}

type MarketplaceBillDetail struct {
	Date         string  `json:"date"`
	UserID       string  `json:"user_id"`
	Username     string  `json:"username,omitempty"`
	KeyID        string  `json:"key_id"`
	KeyName      string  `json:"key_name,omitempty"`
	Model        string  `json:"model"`
	ChannelID    string  `json:"channel_id"`
	Requests     int     `json:"requests"`
	TotalTokens  int64   `json:"total_tokens"`
	TotalCost    float64 `json:"total_cost"`
	TotalRevenue float64 `json:"total_revenue"`
	Profit       float64 `json:"profit"`
}

type MarketplaceQuota struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	ModelID    string    `json:"model_id"`
	TokenLimit int64     `json:"token_limit"`
	TokenUsed  int64     `json:"token_used"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
	ModelName  string    `json:"model_name,omitempty"`
	Username   string    `json:"username,omitempty"`
}

type MarketplaceStats struct {
	TotalUsers     int     `json:"total_users"`
	TotalModels    int     `json:"total_models"`
	TotalKeys      int     `json:"total_keys"`
	TotalChannels  int     `json:"total_channels"`
	Requests24h    int64   `json:"requests_24h"`
	Tokens24h      int64   `json:"tokens_24h"`
	Revenue24h     float64 `json:"revenue_24h"`
	RevenueMonth   float64 `json:"revenue_month"`
	ActiveUsers24h int     `json:"active_users_24h"`
}
