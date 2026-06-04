package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"marketplace/internal/shared"
)

func TestSelectWorkspaceOrganization(t *testing.T) {
	orgs := []shared.Organization{
		{ID: "org-root", Name: "Root", Kind: "root"},
		{ID: "org-b", Name: "Beta", Kind: "workspace"},
		{ID: "org-a", Name: "Alpha", Kind: "workspace"},
	}
	selected, workspaces := selectWorkspaceOrganization(orgs, "org-b")
	if selected == nil || selected.ID != "org-b" {
		t.Fatalf("selected = %#v", selected)
	}
	if len(workspaces) != 2 {
		t.Fatalf("workspace count = %d", len(workspaces))
	}
	if workspaces[0].ID != "org-a" {
		t.Fatalf("expected sorted workspaces, got %q first", workspaces[0].ID)
	}
}

func TestRootOrganizationIsNotDefaultWorkspaceSelector(t *testing.T) {
	if isWorkspaceOrganizationKind("root") {
		t.Fatalf("root organization should be used only through a bound root project space")
	}
}

func TestWorkspaceRuntimeStatusIncludesLatestApplyFailure(t *testing.T) {
	status := shared.AIServiceRuntimeStatus{
		Phase:   "error",
		Message: `deployment not found: deployments.apps "qwen" not found`,
	}
	task := shared.ControlTask{
		Status:       "failed",
		ErrorMessage: `k3s apply ai service: create deployment: duplicate volumeMounts mountPath "/cqyd/models/qwen"`,
	}

	out := workspaceRuntimeStatusWithLatestTask(status, task)
	if !strings.Contains(out.Message, "最近一次部署失败") {
		t.Fatalf("message missing deploy failure hint: %q", out.Message)
	}
	if !strings.Contains(out.Message, "duplicate volumeMounts") {
		t.Fatalf("message missing task error: %q", out.Message)
	}
	if strings.Contains(out.Message, `deployment not found: deployments.apps "qwen" not found；deployment not found`) {
		t.Fatalf("message duplicated not-found text: %q", out.Message)
	}
}

func TestWorkspaceRuntimeStatusWithPublicEntryUsesForwardedHost(t *testing.T) {
	status := shared.AIServiceRuntimeStatus{Ports: []shared.AIServiceRuntimePort{{
		Name:        "http",
		Public:      true,
		GatewayPath: "/v1/chat/completions",
		ProxyPath:   "/api/pool/ai/proxy",
	}}}
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:28080/api/workspace/services/svc/runtime", nil)
	req.Host = "internal.local"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "ai.example.com")

	out := workspaceRuntimeStatusWithPublicEntry(req, status)
	if got := out.Ports[0].ExternalURL; got != "https://ai.example.com/v1/chat/completions" {
		t.Fatalf("external url = %q", got)
	}
	if strings.Contains(out.Ports[0].ExternalURL, "/api/pool/ai/proxy") {
		t.Fatalf("external url must not expose pool proxy path: %#v", out.Ports[0])
	}
}

func TestSelectWorkspaceOrganizationFallback(t *testing.T) {
	orgs := []shared.Organization{
		{ID: "org-root", Name: "Root", Kind: "root"},
		{ID: "org-z", Name: "Zulu", Kind: "workspace"},
		{ID: "org-a", Name: "Alpha", Kind: "workspace"},
	}
	selected, _ := selectWorkspaceOrganization(orgs, "")
	if selected == nil || selected.ID != "org-a" {
		t.Fatalf("selected = %#v", selected)
	}
}

func TestFilterComputeClassesByPoolIDs(t *testing.T) {
	items := []shared.ComputeClass{
		{ID: "cc-1", PoolID: "pool-a"},
		{ID: "cc-2", PoolID: "pool-b"},
		{ID: "cc-3", PoolID: "pool-a"},
	}
	filtered := filterComputeClassesByPoolIDs(items, map[string]struct{}{"pool-a": {}})
	if len(filtered) != 2 {
		t.Fatalf("filtered count = %d", len(filtered))
	}
	if filtered[0].ID != "cc-1" || filtered[1].ID != "cc-3" {
		t.Fatalf("filtered = %#v", filtered)
	}
}

func TestFilterAIServiceInstancesByPoolIDsHidesDeletedServices(t *testing.T) {
	items := []shared.AIServiceInstance{
		{ID: "svc-active", PoolID: "pool-a", Enabled: true, DesiredState: "running"},
		{ID: "svc-deleted", PoolID: "pool-a", Enabled: false, DesiredState: "deleted"},
		{ID: "svc-other-pool", PoolID: "pool-b", Enabled: true, DesiredState: "running"},
	}
	filtered := filterAIServiceInstancesByPoolIDs(items, map[string]struct{}{"pool-a": {}})
	if len(filtered) != 1 || filtered[0].ID != "svc-active" {
		t.Fatalf("filtered = %#v, want only active pool-a service", filtered)
	}
}

func TestBuildWorkspaceModelSquareItemPreservesDeploymentRecipe(t *testing.T) {
	service := shared.AIServiceInstance{
		ID:                "svc-1",
		Name:              "qwen-vllm",
		PoolID:            "pool-a",
		ModelAlias:        "qwen2.5",
		CurrentRevisionID: "rev-1",
		Replicas:          2,
	}
	revision := shared.AIServiceRevision{
		ID:             "rev-1",
		TemplateID:     "tpl-vllm",
		ModelReleaseID: "model-qwen",
	}
	model := shared.AIModelRelease{Name: "qwen", Version: "v1"}
	template := shared.AIServiceTemplate{Name: "vllm", Image: "vllm/vllm-openai:latest"}
	spec := shared.AIServiceDeploySpec{
		PoolID:            "pool-a",
		ModelAlias:        "qwen2.5",
		ModelReleaseID:    "model-qwen",
		Image:             "vllm/vllm-openai:latest",
		ImageReleaseID:    "img-abc",
		Replicas:          2,
		CPURequestMilli:   47000,
		MemoryRequestMiB:  98304,
		GPUCount:          2,
		CachePolicy:       "prefer_node_cache",
		ImagePullPolicy:   "IfNotPresent",
		StartupScriptPath: "/cqyd/startup/run.sh",
		Command:           []string{"/bin/sh", "-lc"},
		Args:              []string{"python -m vllm.entrypoints.openai.api_server"},
		Env:               map[string]string{"CUDA_VISIBLE_DEVICES": "0,1"},
		Ports:             []shared.AIServicePort{{Name: "http", ContainerPort: 8000, ServicePort: 8000, Protocol: "TCP", Public: true}},
	}
	compileReq := shared.AIServiceCompileRequest{CachePolicy: "prefer_node_cache", AllowMultiNode: true}

	item := buildWorkspaceModelSquareItem("ps-a", service, revision, model, template, compileReq, spec)

	if item.PoolID != "pool-a" || item.ProjectSpaceID != "ps-a" {
		t.Fatalf("scope not preserved: %#v", item)
	}
	if item.SourceServiceInstanceID != "svc-1" || item.SourceRevisionID != "rev-1" {
		t.Fatalf("source not preserved: %#v", item)
	}
	if item.ModelReleaseID != "model-qwen" || item.TemplateID != "tpl-vllm" {
		t.Fatalf("asset ids not preserved: %#v", item)
	}
	if item.Image != "vllm/vllm-openai:latest" || item.ImageReleaseID != "img-abc" {
		t.Fatalf("image identity not preserved: %#v", item)
	}
	if item.DeploySpec.CPURequestMilli != 47000 || item.DeploySpec.GPUCount != 2 || item.DeploySpec.ImagePullPolicy != "IfNotPresent" {
		t.Fatalf("deploy spec not preserved: %#v", item.DeploySpec)
	}
	if item.CompileRequest.CachePolicy != "prefer_node_cache" || !item.CompileRequest.AllowMultiNode {
		t.Fatalf("compile request not preserved: %#v", item.CompileRequest)
	}
}

func TestWorkspaceServicePublishableToSquare(t *testing.T) {
	cases := []struct {
		name    string
		service shared.AIServiceInstance
		want    bool
	}{
		{name: "running", service: shared.AIServiceInstance{DesiredState: "running", Enabled: true, CurrentRevisionID: "rev-1"}, want: true},
		{name: "verified", service: shared.AIServiceInstance{DesiredState: "verified", Enabled: true, CurrentRevisionID: "rev-1"}, want: true},
		{name: "starting", service: shared.AIServiceInstance{DesiredState: "starting", Enabled: true, CurrentRevisionID: "rev-1"}, want: false},
		{name: "failed", service: shared.AIServiceInstance{DesiredState: "failed", Enabled: true, CurrentRevisionID: "rev-1"}, want: false},
		{name: "deleted", service: shared.AIServiceInstance{DesiredState: "deleted", Enabled: false, CurrentRevisionID: "rev-1"}, want: false},
		{name: "missing revision", service: shared.AIServiceInstance{DesiredState: "running", Enabled: true}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := workspaceServicePublishableToSquare(tc.service); got != tc.want {
				t.Fatalf("publishable = %v, want %v", got, tc.want)
			}
		})
	}
}
func TestWorkspaceProjectResourceInfoUsesProjectSpaceAndPool(t *testing.T) {
	ps := shared.ProjectSpace{ID: "ps-abc123", Name: "研发空间", PoolID: "pool-a", OwnerUserID: "alice"}
	pool := shared.ManagedPool{ID: "pool-a", Name: "资源池A", Endpoint: "http://10.0.0.8:28081"}
	info := buildWorkspaceProjectResourceInfo(ps, pool, "alice", true)
	if info.S3Endpoint != "http://10.0.0.8:9002" {
		t.Fatalf("s3 endpoint = %q", info.S3Endpoint)
	}
	if info.Bucket != "cqyd-ps-abc123" {
		t.Fatalf("bucket = %q", info.Bucket)
	}
	if info.RegistryEndpoint != "10.0.0.8:5000" {
		t.Fatalf("registry endpoint = %q", info.RegistryEndpoint)
	}
	if info.RegistryNamespace != "ps-abc123" {
		t.Fatalf("registry namespace = %q", info.RegistryNamespace)
	}
	if info.AccessKey != "alice" {
		t.Fatalf("access key = %q", info.AccessKey)
	}
	if !info.ResourcePasswordConfigured {
		t.Fatalf("resource password status was not propagated")
	}
}

func TestWorkspaceProjectResourceInfoJSONDoesNotExposeSecretHints(t *testing.T) {
	ps := shared.ProjectSpace{ID: "ps-abc123", Name: "研发空间", PoolID: "pool-a", OwnerUserID: "alice"}
	pool := shared.ManagedPool{ID: "pool-a", Name: "资源池A", Endpoint: "http://10.0.0.8:28081"}
	info := buildWorkspaceProjectResourceInfo(ps, pool, "alice", true)
	body, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal resource info: %v", err)
	}
	text := strings.ToLower(string(body))
	for _, forbidden := range []string{"secret_key", "secret_key_hint", "password"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("resource info exposed secret-like field %q in %s", forbidden, string(body))
		}
	}
}

func TestBuildWorkspaceProjectResourceInfoHandlesHTTPSPoolEndpoint(t *testing.T) {
	ps := shared.ProjectSpace{ID: "ps-prod", PoolID: "pool-prod", OwnerUserID: "bob"}
	pool := shared.ManagedPool{ID: "pool-prod", Endpoint: "https://pool.example.com:28443/"}
	info := buildWorkspaceProjectResourceInfo(ps, pool, "", false)
	if info.S3Endpoint != "https://pool.example.com:9002" {
		t.Fatalf("s3 endpoint = %q", info.S3Endpoint)
	}
	if info.RegistryEndpoint != "pool.example.com:5000" {
		t.Fatalf("registry endpoint = %q", info.RegistryEndpoint)
	}
	if info.AccessKey != "bob" {
		t.Fatalf("access key fallback = %q", info.AccessKey)
	}
}

func TestBuildWorkspaceStorageUsageSummary(t *testing.T) {
	resource := shared.WorkspaceProjectResourceInfo{
		ProjectSpaceID:    "ps-abc123",
		Bucket:            "cqyd-ps-abc123",
		RegistryNamespace: "ps-abc123",
		StorageQuotaBytes: 1000,
	}
	models := []shared.AIModelRelease{
		{ID: "model-1", ProjectSpaceID: "ps-abc123", Status: "ready"},
		{ID: "model-2", ProjectSpaceID: "ps-abc123", Status: "upload_session_created"},
	}
	templates := []shared.AIServiceTemplate{
		{ID: "tpl-1", ProjectSpaceID: "ps-abc123", PullStatus: "ready"},
		{ID: "tpl-2", ProjectSpaceID: "ps-abc123", PullStatus: "pulling:1.0 GiB"},
	}
	usage := buildWorkspaceStorageUsageSummary(resource, models, templates, shared.PoolStorageUsage{
		ModelObjectBytes:      300,
		ModelCacheBytes:       200,
		RegistryBytes:         100,
		ImageRuntimeBytes:     75,
		LogBytes:              50,
		TemporaryBytes:        25,
		UnfinishedUploadBytes: 25,
	})
	if usage.QuotaBytes != 1000 {
		t.Fatalf("quota bytes = %d", usage.QuotaBytes)
	}
	if usage.UsedBytes != 775 {
		t.Fatalf("used bytes = %d", usage.UsedBytes)
	}
	if usage.RemainingBytes != 225 {
		t.Fatalf("remaining bytes = %d", usage.RemainingBytes)
	}
	if usage.ModelStorageBytes != 525 {
		t.Fatalf("model storage bytes = %d", usage.ModelStorageBytes)
	}
	if usage.ImageStorageBytes != 175 {
		t.Fatalf("image storage bytes = %d", usage.ImageStorageBytes)
	}
	if usage.OtherStorageBytes != 75 {
		t.Fatalf("other storage bytes = %d", usage.OtherStorageBytes)
	}
	if usage.ModelAssetCount != 2 || usage.ReadyModelCount != 1 || usage.UploadingModelCount != 1 {
		t.Fatalf("unexpected model counters: %#v", usage)
	}
	if usage.ImageAssetCount != 2 || usage.ReadyImageCount != 1 || usage.PullingImageCount != 1 {
		t.Fatalf("unexpected image counters: %#v", usage)
	}
	if usage.Breakdown["model_objects"] != 300 || usage.Breakdown["unfinished_uploads"] != 25 {
		t.Fatalf("breakdown = %#v", usage.Breakdown)
	}
}

func TestBuildWorkspaceStorageUsageSummaryIncludesPoolCapacity(t *testing.T) {
	usage := buildWorkspaceStorageUsageSummary(shared.WorkspaceProjectResourceInfo{
		ProjectSpaceID:    "ps-cap",
		Bucket:            "cqyd-ps-cap",
		StorageQuotaBytes: 100,
	}, nil, nil, shared.PoolStorageUsage{
		PoolTotalBytes:     1000,
		PoolAvailableBytes: 700,
		ModelObjectBytes:   10,
	})
	if usage.PoolTotalBytes != 1000 || usage.PoolAvailableBytes != 700 {
		t.Fatalf("pool capacity not propagated: %#v", usage)
	}
}

func TestBuildWorkspaceStorageUsageSummaryZeroQuotaMeansNoRemainingCapacity(t *testing.T) {
	usage := buildWorkspaceStorageUsageSummary(shared.WorkspaceProjectResourceInfo{
		ProjectSpaceID: "ps-empty",
		Bucket:         "cqyd-ps-empty",
	}, nil, nil, shared.PoolStorageUsage{ModelObjectBytes: 10})
	if usage.QuotaBytes != 0 {
		t.Fatalf("quota bytes = %d", usage.QuotaBytes)
	}
	if usage.RemainingBytes != 0 {
		t.Fatalf("remaining bytes = %d, want 0 for unexpanded space", usage.RemainingBytes)
	}
	if usage.UsedBytes != 10 {
		t.Fatalf("used bytes = %d", usage.UsedBytes)
	}
}

func TestWorkspaceProjectResourceInfoUsesOwnerAsResourceUsername(t *testing.T) {
	ps := shared.ProjectSpace{ID: "ps-owned", Name: "客户空间", PoolID: "pool-a", OwnerUserID: "customer-a"}
	pool := shared.ManagedPool{ID: "pool-a", Name: "资源池A", Endpoint: "http://10.0.0.8:28081"}
	info := buildWorkspaceProjectResourceInfo(ps, pool, "admin", true)
	if info.AccessKey != "customer-a" {
		t.Fatalf("access key = %q, want project owner username", info.AccessKey)
	}
}

func TestFilterAIServiceTemplatesByProjectSpace(t *testing.T) {
	items := []shared.AIServiceTemplate{
		{ID: "global", PoolID: "", ProjectSpaceID: ""},
		{ID: "ps-a", PoolID: "pool-a", ProjectSpaceID: "ps-a"},
		{ID: "ps-b", PoolID: "pool-a", ProjectSpaceID: "ps-b"},
		{ID: "hidden-pool", PoolID: "pool-b", ProjectSpaceID: "ps-a"},
	}
	filtered := filterAIServiceTemplatesByProjectSpace(items, "ps-a", map[string]struct{}{"pool-a": {}})
	if len(filtered) != 2 {
		t.Fatalf("filtered count = %d, items = %#v", len(filtered), filtered)
	}
	if filtered[0].ID != "global" || filtered[1].ID != "ps-a" {
		t.Fatalf("filtered = %#v", filtered)
	}
}

func TestWorkspacePoolFromProjectSpaceVisibleSet(t *testing.T) {
	poolID, ok := workspaceProjectPoolID("pool-bound", map[string]struct{}{"pool-bound": {}})
	if !ok || poolID != "pool-bound" {
		t.Fatalf("poolID=%q ok=%v", poolID, ok)
	}
	if _, ok := workspaceProjectPoolID("pool-other", map[string]struct{}{"pool-bound": {}}); ok {
		t.Fatalf("expected invisible project pool to be rejected")
	}
}

func TestBuildWorkspaceNodeCapacitySummary(t *testing.T) {
	nodes := []shared.PoolNodeCapacity{
		{NodeName: "node-a", CPUCores: 64, MemoryGiB: 512, GPUCount: 8, GPUModel: "A800", Ready: true},
		{NodeName: "node-b", CPUCores: 96, MemoryGiB: 768, GPUCount: 0, Ready: true},
		{NodeName: "node-off", CPUCores: 128, MemoryGiB: 1024, GPUCount: 8, GPUModel: "H800", Ready: false},
	}
	s := buildWorkspaceNodeCapacitySummary(nodes)
	if s.ReadyNodeCount != 2 || s.TotalNodeCount != 3 {
		t.Fatalf("node counters = %#v", s)
	}
	if s.MaxCPUCores != 96 || s.MaxMemoryGiB != 768 || s.MaxGPUCount != 8 {
		t.Fatalf("max capacity = %#v", s)
	}
	if len(s.GPUModels) != 1 || s.GPUModels[0] != "A800" {
		t.Fatalf("gpu models = %#v", s.GPUModels)
	}
}

func TestParseWorkspaceCPUAndMemoryRequests(t *testing.T) {
	cpuMilli, memMiB := workspaceResourceRequests(4, 32)
	if cpuMilli != 4000 || memMiB != 32768 {
		t.Fatalf("cpu/mem = %d/%d", cpuMilli, memMiB)
	}
	cpuMilli, memMiB = workspaceResourceRequests(0, 0)
	if cpuMilli != 4000 || memMiB != 32768 {
		t.Fatalf("defaults = %d/%d", cpuMilli, memMiB)
	}
}

func TestWorkspaceDeploymentPreflightRejectsInvalidServicePort(t *testing.T) {
	result := buildWorkspaceDeploymentPreflight(shared.WorkspaceNodeCapacitySummary{
		Available:      true,
		ReadyNodeCount: 1,
		Nodes: []shared.PoolNodeCapacity{{
			NodeName:  "gpu-node",
			Ready:     true,
			CPUCores:  64,
			MemoryGiB: 256,
			GPUCount:  4,
		}},
	}, shared.AIServiceRevisionCreateRequest{
		CPURequestMilli:  4000,
		MemoryRequestMiB: 8192,
		GPUCount:         1,
		Ports: []shared.AIServicePort{{
			Name:          "http",
			ContainerPort: 8000,
			ServicePort:   12345000,
			Protocol:      "TCP",
			Public:        true,
		}},
	})
	if result.OK {
		t.Fatalf("expected invalid service port to be blocked: %#v", result)
	}
	if len(result.Checks) == 0 || result.Checks[len(result.Checks)-1].Key != "ports" {
		t.Fatalf("expected ports check, got %#v", result.Checks)
	}
}

func TestWorkspaceDeploymentPreflightRejectsUnschedulableGPU(t *testing.T) {
	result := buildWorkspaceDeploymentPreflight(shared.WorkspaceNodeCapacitySummary{
		Available:      true,
		ReadyNodeCount: 1,
		Nodes: []shared.PoolNodeCapacity{{
			NodeName:  "cpu-only",
			Ready:     true,
			CPUCores:  16,
			MemoryGiB: 64,
			GPUCount:  0,
		}},
	}, shared.AIServiceRevisionCreateRequest{
		CPURequestMilli:  4000,
		MemoryRequestMiB: 8192,
		GPUCount:         1,
	})
	if result.OK {
		t.Fatalf("expected preflight to reject missing GPU capacity: %#v", result)
	}
	if result.Status != "blocked" || len(result.Checks) == 0 {
		t.Fatalf("unexpected preflight result: %#v", result)
	}
}

func TestWorkspaceNodeNameMatchesPlatformAndKubernetesNames(t *testing.T) {
	node := shared.PoolNodeCapacity{
		NodeID:       "node-eed5778d5061",
		NodeName:     "node-01",
		KubeNodeName: "ububtu",
		Labels:       map[string]string{"k3s.node_name": "ububtu"},
	}
	for _, requested := range []string{"node-eed5778d5061", "node-01", "ububtu"} {
		if !workspaceNodeNameMatches(node, requested) {
			t.Fatalf("expected %q to match %#v", requested, node)
		}
	}
	if got := workspaceKubeNodeName(node); got != "ububtu" {
		t.Fatalf("kube node name = %q", got)
	}
}

func TestSupportedWorkspaceModelImportURL(t *testing.T) {
	cases := []struct {
		raw string
		ok  bool
	}{
		{"https://www.modelscope.cn/models/qwen/Qwen2.5-0.5B-Instruct", true},
		{"https://modelscope.cn/models/qwen/Qwen2.5-0.5B-Instruct", true},
		{"https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct", true},
		{"https://example.com/model.tar.gz", false},
		{"file:///models/qwen", false},
	}
	for _, tc := range cases {
		if got := isSupportedWorkspaceModelImportURL(tc.raw); got != tc.ok {
			t.Fatalf("isSupportedWorkspaceModelImportURL(%q) = %v, want %v", tc.raw, got, tc.ok)
		}
	}
}
