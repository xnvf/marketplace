package control

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"marketplace/internal/ai"
	"marketplace/internal/shared"
)

func selectWorkspaceOrganization(orgs []shared.Organization, requestedID string) (*shared.Organization, []shared.Organization) {
	requestedID = strings.TrimSpace(requestedID)
	workspaces := make([]shared.Organization, 0, len(orgs))
	for _, org := range orgs {
		if isWorkspaceOrganizationKind(org.Kind) {
			workspaces = append(workspaces, org)
		}
	}
	sort.Slice(workspaces, func(i, j int) bool { return workspaces[i].Name < workspaces[j].Name })
	if len(workspaces) == 0 {
		return nil, workspaces
	}
	if requestedID != "" {
		for i := range workspaces {
			if workspaces[i].ID == requestedID {
				return &workspaces[i], workspaces
			}
		}
	}
	return &workspaces[0], workspaces
}

func isWorkspaceOrganizationKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "workspace", "level1":
		return true
	default:
		return false
	}
}

func visiblePoolIDSet(grants []shared.PoolGrant) map[string]struct{} {
	set := make(map[string]struct{}, len(grants))
	for _, grant := range grants {
		if strings.TrimSpace(grant.PoolID) != "" {
			set[grant.PoolID] = struct{}{}
		}
	}
	return set
}

func filterComputeClassesByPoolIDs(items []shared.ComputeClass, visible map[string]struct{}) []shared.ComputeClass {
	if len(visible) == 0 {
		return nil
	}
	out := make([]shared.ComputeClass, 0, len(items))
	for _, item := range items {
		if _, ok := visible[item.PoolID]; ok {
			out = append(out, item)
		}
	}
	return out
}

func filterAIServiceInstancesByPoolIDs(items []shared.AIServiceInstance, visible map[string]struct{}) []shared.AIServiceInstance {
	if len(visible) == 0 {
		return nil
	}
	out := make([]shared.AIServiceInstance, 0, len(items))
	for _, item := range items {
		if !item.Enabled || strings.EqualFold(strings.TrimSpace(item.DesiredState), "deleted") {
			continue
		}
		if _, ok := visible[item.PoolID]; ok {
			out = append(out, item)
		}
	}
	return out
}

func buildWorkspaceProjectResourceInfo(ps shared.ProjectSpace, pool shared.ManagedPool, username string, passwordConfigured bool) shared.WorkspaceProjectResourceInfo {
	projectSpaceID := strings.TrimSpace(ps.ID)
	poolEndpoint := strings.TrimRight(strings.TrimSpace(pool.Endpoint), "/")
	accessKey := strings.TrimSpace(ps.OwnerUserID)
	if accessKey == "" {
		accessKey = strings.TrimSpace(username)
	}
	registryNamespace := strings.TrimSpace(ps.RegistryNamespace)
	if registryNamespace == "" {
		registryNamespace = projectSpaceID
	}
	return shared.WorkspaceProjectResourceInfo{
		ProjectSpaceID:             projectSpaceID,
		ProjectSpaceName:           strings.TrimSpace(ps.Name),
		PoolID:                     strings.TrimSpace(pool.ID),
		PoolName:                   strings.TrimSpace(pool.Name),
		PoolEndpoint:               poolEndpoint,
		S3Endpoint:                 inferPoolHostPort(poolEndpoint, 9002, true),
		Bucket:                     "cqyd-" + projectSpaceID,
		ObjectPrefix:               "models/",
		RegistryEndpoint:           inferPoolHostPort(poolEndpoint, 5000, false),
		RegistryURL:                inferPoolHostPort(poolEndpoint, 5000, true),
		RegistryNamespace:          registryNamespace,
		AccessKey:                  accessKey,
		ResourcePasswordConfigured: passwordConfigured,
		StorageQuotaBytes:          ps.StorageQuotaBytes,
	}
}

func inferPoolHostPort(endpoint string, port int, includeScheme bool) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := u.Hostname()
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	hostPort := fmt.Sprintf("%s:%d", host, port)
	if !includeScheme {
		return hostPort
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + hostPort
}

func buildWorkspaceStorageUsageSummary(resource shared.WorkspaceProjectResourceInfo, models []shared.AIModelRelease, templates []shared.AIServiceTemplate, poolUsage shared.PoolStorageUsage) shared.WorkspaceStorageUsage {
	breakdown := map[string]int64{
		"model_objects":      poolUsage.ModelObjectBytes,
		"model_cache":        poolUsage.ModelCacheBytes,
		"registry":           poolUsage.RegistryBytes,
		"image_runtime":      poolUsage.ImageRuntimeBytes,
		"logs":               poolUsage.LogBytes,
		"temporary":          poolUsage.TemporaryBytes,
		"unfinished_uploads": poolUsage.UnfinishedUploadBytes,
	}
	for key, value := range poolUsage.Breakdown {
		breakdown[key] = value
	}
	var used int64
	for _, value := range breakdown {
		if value > 0 {
			used += value
		}
	}
	projectSpaceID := strings.TrimSpace(resource.ProjectSpaceID)
	usage := shared.WorkspaceStorageUsage{
		ProjectSpaceID:     projectSpaceID,
		Bucket:             firstNonEmpty(poolUsage.Bucket, resource.Bucket),
		RegistryNamespace:  firstNonEmpty(poolUsage.RegistryNamespace, resource.RegistryNamespace),
		QuotaBytes:         resource.StorageQuotaBytes,
		UsedBytes:          used,
		ModelStorageBytes:  positiveSum(poolUsage.ModelObjectBytes, poolUsage.ModelCacheBytes, poolUsage.UnfinishedUploadBytes),
		ImageStorageBytes:  positiveSum(poolUsage.RegistryBytes, poolUsage.ImageRuntimeBytes),
		OtherStorageBytes:  positiveSum(poolUsage.LogBytes, poolUsage.TemporaryBytes),
		Breakdown:          breakdown,
		PoolUsageAvailable: true,
		PoolTotalBytes:     poolUsage.PoolTotalBytes,
		PoolAvailableBytes: poolUsage.PoolAvailableBytes,
	}
	if usage.QuotaBytes > 0 {
		usage.RemainingBytes = usage.QuotaBytes - usage.UsedBytes
		if usage.RemainingBytes < 0 {
			usage.RemainingBytes = 0
		}
		usage.QuotaExceeded = usage.UsedBytes > usage.QuotaBytes
	} else {
		usage.RemainingBytes = 0
	}
	for _, model := range models {
		if projectSpaceID != "" && strings.TrimSpace(model.ProjectSpaceID) != "" && model.ProjectSpaceID != projectSpaceID {
			continue
		}
		usage.ModelAssetCount++
		switch strings.ToLower(strings.TrimSpace(model.Status)) {
		case "ready":
			usage.ReadyModelCount++
		case "upload_session_created", "uploading", "import_testing", "downloading", "pending", "checking":
			usage.UploadingModelCount++
		}
	}
	for _, template := range templates {
		if projectSpaceID != "" && strings.TrimSpace(template.ProjectSpaceID) != "" && template.ProjectSpaceID != projectSpaceID {
			continue
		}
		usage.ImageAssetCount++
		switch status := strings.ToLower(strings.TrimSpace(template.PullStatus)); {
		case status == "ready":
			usage.ReadyImageCount++
		case strings.HasPrefix(status, "pulling:") || status == "starting" || status == "pending":
			usage.PullingImageCount++
		}
	}
	return usage
}

func positiveSum(values ...int64) int64 {
	var out int64
	for _, value := range values {
		if value > 0 {
			out += value
		}
	}
	return out
}

func workspaceResourceRequests(cpuCores, memoryGiB int) (int, int) {
	if cpuCores <= 0 {
		cpuCores = 4
	}
	if memoryGiB <= 0 {
		memoryGiB = 32
	}
	return cpuCores * 1000, memoryGiB * 1024
}

func buildWorkspaceNodeCapacitySummary(nodes []shared.PoolNodeCapacity) shared.WorkspaceNodeCapacitySummary {
	out := shared.WorkspaceNodeCapacitySummary{TotalNodeCount: len(nodes), Nodes: nodes, GPUModels: []string{}, NodeGroups: []string{}, Available: true}
	gpuSeen := map[string]struct{}{}
	groupSeen := map[string]struct{}{}
	for _, n := range nodes {
		if !n.Ready {
			continue
		}
		out.ReadyNodeCount++
		if n.CPUCores > out.MaxCPUCores {
			out.MaxCPUCores = n.CPUCores
		}
		if n.MemoryGiB > out.MaxMemoryGiB {
			out.MaxMemoryGiB = n.MemoryGiB
		}
		if n.GPUCount > out.MaxGPUCount {
			out.MaxGPUCount = n.GPUCount
		}
		if strings.TrimSpace(n.GPUModel) != "" {
			if _, ok := gpuSeen[n.GPUModel]; !ok {
				gpuSeen[n.GPUModel] = struct{}{}
				out.GPUModels = append(out.GPUModels, n.GPUModel)
			}
		}
		if strings.TrimSpace(n.NodeGroup) != "" {
			if _, ok := groupSeen[n.NodeGroup]; !ok {
				groupSeen[n.NodeGroup] = struct{}{}
				out.NodeGroups = append(out.NodeGroups, n.NodeGroup)
			}
		}
	}
	sort.Strings(out.GPUModels)
	sort.Strings(out.NodeGroups)
	return out
}

func buildWorkspaceDeploymentPreflight(capacity shared.WorkspaceNodeCapacitySummary, req shared.AIServiceRevisionCreateRequest) shared.WorkspaceDeploymentPreflight {
	checks := make([]shared.WorkspaceDeploymentPreflightCheck, 0, 4)
	add := func(key, status, message string) {
		checks = append(checks, shared.WorkspaceDeploymentPreflightCheck{Key: key, Status: status, Message: message})
	}
	if err := validateWorkspaceDeploymentPorts(req.Ports); err != nil {
		add("ports", "blocked", err.Error())
		return shared.WorkspaceDeploymentPreflight{OK: false, Status: "blocked", Checks: checks}
	}
	if !capacity.Available {
		msg := strings.TrimSpace(capacity.Error)
		if msg == "" {
			msg = "资源池节点容量不可用"
		}
		add("capacity_available", "blocked", msg)
		return shared.WorkspaceDeploymentPreflight{OK: false, Status: "blocked", Checks: checks}
	}
	if capacity.ReadyNodeCount == 0 {
		add("ready_nodes", "blocked", "绑定资源池没有 Ready 节点")
		return shared.WorkspaceDeploymentPreflight{OK: false, Status: "blocked", Checks: checks}
	}
	cpuCores := (req.CPURequestMilli + 999) / 1000
	if cpuCores <= 0 {
		cpuCores = 4
	}
	memoryGiB := (req.MemoryRequestMiB + 1023) / 1024
	if memoryGiB <= 0 {
		memoryGiB = 32
	}
	gpuCount := req.GPUCount
	if gpuCount < 0 {
		gpuCount = 0
	}
	add("requested_resources", "ok", fmt.Sprintf("请求 %d 核 / %d GiB / %d 卡", cpuCores, memoryGiB, gpuCount))
	candidates := make([]shared.PoolNodeCapacity, 0, len(capacity.Nodes))
	for _, node := range capacity.Nodes {
		if workspaceNodeMatchesDeployment(node, cpuCores, memoryGiB, gpuCount, req) {
			candidates = append(candidates, node)
		}
	}
	if len(candidates) == 0 {
		add("placement", "blocked", "没有节点同时满足 Ready、CPU、内存、GPU、节点组和互联约束")
		return shared.WorkspaceDeploymentPreflight{OK: false, Status: "blocked", Checks: checks, CandidateNodes: candidates}
	}
	add("placement", "ok", fmt.Sprintf("%d 个节点满足部署约束", len(candidates)))
	return shared.WorkspaceDeploymentPreflight{OK: true, Status: "ok", Checks: checks, CandidateNodes: candidates}
}

func validateWorkspaceDeploymentPorts(ports []shared.AIServicePort) error {
	seenNames := map[string]struct{}{}
	seenNodePorts := map[int]struct{}{}
	for _, port := range ports {
		name := strings.TrimSpace(port.Name)
		if name == "" {
			name = "http"
		}
		if _, ok := seenNames[name]; ok {
			return fmt.Errorf("端口名称重复: %s", name)
		}
		seenNames[name] = struct{}{}
		if port.ContainerPort <= 0 || port.ContainerPort > 65535 {
			return fmt.Errorf("容器端口 %d 不合法，范围必须是 1-65535", port.ContainerPort)
		}
		servicePort := port.ServicePort
		if servicePort <= 0 {
			servicePort = port.ContainerPort
		}
		if servicePort <= 0 || servicePort > 65535 {
			return fmt.Errorf("服务端口 %d 不合法，范围必须是 1-65535；外部访问端口请填写 NodePort", port.ServicePort)
		}
		if port.NodePort != 0 {
			if port.NodePort < 30000 || port.NodePort > 32767 {
				return fmt.Errorf("外部 NodePort %d 不合法，范围必须是 30000-32767", port.NodePort)
			}
			if _, ok := seenNodePorts[port.NodePort]; ok {
				return fmt.Errorf("外部 NodePort 重复: %d", port.NodePort)
			}
			seenNodePorts[port.NodePort] = struct{}{}
		}
	}
	return nil
}

func workspaceNodeMatchesDeployment(node shared.PoolNodeCapacity, cpuCores, memoryGiB, gpuCount int, req shared.AIServiceRevisionCreateRequest) bool {
	if !node.Ready {
		return false
	}
	if requested := strings.TrimSpace(req.NodeName); requested != "" && !workspaceNodeNameMatches(node, requested) {
		return false
	}
	if requested := strings.TrimSpace(req.NodeGroup); requested != "" && !strings.EqualFold(requested, node.NodeGroup) {
		return false
	}
	if req.RequireRoCE && !node.RoCE {
		return false
	}
	if cpuCores > 0 && node.CPUCores > 0 && node.CPUCores < cpuCores {
		return false
	}
	if memoryGiB > 0 && node.MemoryGiB > 0 && node.MemoryGiB < memoryGiB {
		return false
	}
	if gpuCount > 0 {
		if node.GPUCount < gpuCount {
			return false
		}
		if requested := strings.TrimSpace(req.AcceleratorType); requested != "" && !strings.EqualFold(requested, node.GPUModel) {
			return false
		}
	}
	return true
}

func workspaceNodeNameMatches(node shared.PoolNodeCapacity, requested string) bool {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return true
	}
	for _, candidate := range []string{node.NodeName, node.NodeID, node.KubeNodeName} {
		if strings.EqualFold(requested, strings.TrimSpace(candidate)) {
			return true
		}
	}
	if node.Labels != nil {
		for _, key := range []string{"k3s.node_name", "k3s.node_id", "k3s.kubernetes.io/hostname", "cqyd.io/node-name", "cqyd.io/node-id"} {
			if strings.EqualFold(requested, strings.TrimSpace(node.Labels[key])) {
				return true
			}
		}
	}
	return false
}

func workspaceKubeNodeName(node shared.PoolNodeCapacity) string {
	for _, candidate := range []string{node.KubeNodeName, node.Labels["k3s.node_name"], node.Labels["k3s.kubernetes.io/hostname"], node.NodeName, node.NodeID} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func filterAIModelReleasesByProjectSpace(items []shared.AIModelRelease, projectSpaceID string, visible map[string]struct{}) []shared.AIModelRelease {
	projectSpaceID = strings.TrimSpace(projectSpaceID)
	out := make([]shared.AIModelRelease, 0, len(items))
	for _, item := range items {
		if projectSpaceID != "" && strings.TrimSpace(item.ProjectSpaceID) != "" && item.ProjectSpaceID != projectSpaceID {
			continue
		}
		if len(visible) > 0 && strings.TrimSpace(item.PoolID) != "" {
			if _, ok := visible[item.PoolID]; !ok {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

func filterAIServiceTemplatesByProjectSpace(items []shared.AIServiceTemplate, projectSpaceID string, visible map[string]struct{}) []shared.AIServiceTemplate {
	projectSpaceID = strings.TrimSpace(projectSpaceID)
	out := make([]shared.AIServiceTemplate, 0, len(items))
	for _, item := range items {
		if projectSpaceID != "" && strings.TrimSpace(item.ProjectSpaceID) != "" && item.ProjectSpaceID != projectSpaceID {
			continue
		}
		if len(visible) > 0 && strings.TrimSpace(item.PoolID) != "" {
			if _, ok := visible[item.PoolID]; !ok {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

func workspaceProjectPoolID(poolID string, visible map[string]struct{}) (string, bool) {
	poolID = strings.TrimSpace(poolID)
	if poolID == "" {
		return "", false
	}
	if len(visible) == 0 {
		return poolID, true
	}
	_, ok := visible[poolID]
	return poolID, ok
}

func workspaceTemplateVisible(template shared.AIServiceTemplate, projectSpaceID string, visible map[string]struct{}) bool {
	projectSpaceID = strings.TrimSpace(projectSpaceID)
	if projectSpaceID != "" && strings.TrimSpace(template.ProjectSpaceID) != "" && template.ProjectSpaceID != projectSpaceID {
		return false
	}
	if len(visible) > 0 && strings.TrimSpace(template.PoolID) != "" {
		_, ok := visible[template.PoolID]
		return ok
	}
	return true
}

func workspaceModelVisible(model shared.AIModelRelease, projectSpaceID string, visible map[string]struct{}) bool {
	projectSpaceID = strings.TrimSpace(projectSpaceID)
	if projectSpaceID != "" && strings.TrimSpace(model.ProjectSpaceID) != "" && model.ProjectSpaceID != projectSpaceID {
		return false
	}
	if len(visible) > 0 && strings.TrimSpace(model.PoolID) != "" {
		_, ok := visible[model.PoolID]
		return ok
	}
	return true
}

func workspaceTemplateDeployable(template shared.AIServiceTemplate, projectSpaceID string, visible map[string]struct{}) bool {
	if workspaceTemplateVisible(template, projectSpaceID, visible) {
		return true
	}
	if len(visible) > 0 && strings.TrimSpace(template.PoolID) != "" {
		_, ok := visible[template.PoolID]
		return ok
	}
	return false
}

func workspaceModelDeployable(model shared.AIModelRelease, projectSpaceID string, visible map[string]struct{}) bool {
	if workspaceModelVisible(model, projectSpaceID, visible) {
		return true
	}
	if len(visible) > 0 && strings.TrimSpace(model.PoolID) != "" {
		_, ok := visible[model.PoolID]
		return ok
	}
	return false
}

func buildWorkspaceModelSquareItem(projectSpaceID string, service shared.AIServiceInstance, revision shared.AIServiceRevision, model shared.AIModelRelease, template shared.AIServiceTemplate, compileReq shared.AIServiceCompileRequest, spec shared.AIServiceDeploySpec) shared.WorkspaceModelSquareItem {
	poolID := strings.TrimSpace(spec.PoolID)
	if poolID == "" {
		poolID = strings.TrimSpace(service.PoolID)
	}
	modelReleaseID := firstNonEmpty(strings.TrimSpace(spec.ModelReleaseID), strings.TrimSpace(revision.ModelReleaseID))
	templateID := strings.TrimSpace(revision.TemplateID)
	image := firstNonEmpty(strings.TrimSpace(spec.Image), strings.TrimSpace(template.Image))
	imageReleaseID := firstNonEmpty(strings.TrimSpace(spec.ImageReleaseID), strings.TrimSpace(template.ImageReleaseID))
	modelAlias := firstNonEmpty(strings.TrimSpace(spec.ModelAlias), strings.TrimSpace(service.ModelAlias))
	return shared.WorkspaceModelSquareItem{
		PoolID:                  poolID,
		ProjectSpaceID:          strings.TrimSpace(projectSpaceID),
		SourceServiceInstanceID: strings.TrimSpace(service.ID),
		SourceRevisionID:        strings.TrimSpace(revision.ID),
		Name:                    strings.TrimSpace(service.Name),
		ModelAlias:              modelAlias,
		ModelReleaseID:          modelReleaseID,
		ModelName:               strings.TrimSpace(model.Name),
		ModelVersion:            strings.TrimSpace(model.Version),
		TemplateID:              templateID,
		ImageName:               strings.TrimSpace(template.Name),
		Image:                   image,
		ImageReleaseID:          imageReleaseID,
		CompileRequest:          compileReq,
		DeploySpec:              spec,
	}
}

func workspaceServicePublishableToSquare(service shared.AIServiceInstance) bool {
	if !service.Enabled || strings.TrimSpace(service.CurrentRevisionID) == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(service.DesiredState)) {
	case "running", "verified":
		return true
	default:
		return false
	}
}

func isSupportedWorkspaceModelImportURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(strings.Trim(u.Path, "/"))
	if host == "modelscope.cn" || host == "www.modelscope.cn" {
		return strings.HasPrefix(path, "models/")
	}
	if host == "huggingface.co" || strings.HasSuffix(host, ".huggingface.co") {
		return path != "" && !strings.HasPrefix(path, "api/")
	}
	return false
}

func (s *Server) workspaceScope(ctx context.Context, requestedID, projectSpaceID, username string, isRoot bool) (*shared.Organization, []shared.Organization, []shared.PoolGrant, map[string]struct{}, error) {
	orgs, err := s.store.ListOrganizations(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if projectSpaceID = strings.TrimSpace(projectSpaceID); projectSpaceID != "" {
		ps, err := s.store.GetProjectSpace(ctx, projectSpaceID)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("project space not found")
		}
		if !isRoot && ps.OwnerUserID != strings.TrimSpace(username) {
			return nil, nil, nil, nil, fmt.Errorf("project space not found")
		}
		if strings.TrimSpace(ps.OrganizationID) == "" || strings.TrimSpace(ps.PoolID) == "" {
			return nil, nil, nil, nil, fmt.Errorf("project space is missing organization or pool binding")
		}
		workspaces := make([]shared.Organization, 0, len(orgs))
		var selected *shared.Organization
		for i := range orgs {
			workspaces = append(workspaces, orgs[i])
			if orgs[i].ID == ps.OrganizationID {
				selected = &orgs[i]
			}
		}
		if selected == nil {
			return nil, workspaces, nil, nil, fmt.Errorf("project organization not found")
		}
		grants, err := s.store.ListPoolGrants(ctx, selected.ID)
		if err != nil {
			return nil, workspaces, nil, nil, err
		}
		visible := map[string]struct{}{ps.PoolID: {}}
		scopedGrants := make([]shared.PoolGrant, 0, 1)
		for _, grant := range grants {
			if grant.PoolID == ps.PoolID {
				scopedGrants = append(scopedGrants, grant)
			}
		}
		if len(scopedGrants) == 0 {
			scopedGrants = append(scopedGrants, shared.PoolGrant{OrganizationID: selected.ID, PoolID: ps.PoolID})
		}
		return selected, workspaces, scopedGrants, visible, nil
	}
	selected, workspaces := selectWorkspaceOrganization(orgs, requestedID)
	if selected == nil {
		return nil, workspaces, nil, nil, fmt.Errorf("no workspace organization found")
	}
	grants, err := s.store.ListPoolGrants(ctx, selected.ID)
	if err != nil {
		return nil, workspaces, nil, nil, err
	}
	return selected, workspaces, grants, visiblePoolIDSet(grants), nil
}

func (s *Server) workspacePoolInfos(ctx context.Context, visible map[string]struct{}) ([]shared.PoolInfo, error) {
	managed, err := s.store.ListManagedPools(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	latest := s.latest
	s.mu.RUnlock()
	out := make([]shared.PoolInfo, 0, len(visible))
	for _, pool := range managed {
		if _, ok := visible[pool.ID]; !ok {
			continue
		}
		last := latest[pool.ID]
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
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Server) workspaceScopedService(ctx context.Context, organizationID string, visible map[string]struct{}, serviceID string) (shared.AIServiceInstance, error) {
	service, err := s.store.GetAIServiceInstance(ctx, serviceID)
	if err != nil {
		return shared.AIServiceInstance{}, err
	}
	if service.OrganizationID != strings.TrimSpace(organizationID) {
		return shared.AIServiceInstance{}, sql.ErrNoRows
	}
	if len(visible) > 0 {
		if _, ok := visible[service.PoolID]; !ok {
			return shared.AIServiceInstance{}, sql.ErrNoRows
		}
	}
	return service, nil
}

func (s *Server) handleWorkspaceContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	selected, workspaces, grants, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), r.URL.Query().Get("project_space_id"), username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pools, err := s.workspacePoolInfos(r.Context(), visible)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	classes, err := s.store.ListComputeClasses(r.Context(), "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	models, err := s.store.ListAIModelReleases(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	templates, err := s.store.ListAIServiceTemplates(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	services, err := s.store.ListAIServiceInstances(r.Context(), selected.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	services = filterAIServiceInstancesByPoolIDs(services, visible)
	usage, err := s.store.ListAIUsage(r.Context(), selected.ID, 50)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var quota *shared.AIOrganizationQuota
	if item, err := s.store.GetAIOrganizationQuota(r.Context(), selected.ID); err == nil {
		quota = &item
	} else if err != sql.ErrNoRows {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	var projectResource *shared.WorkspaceProjectResourceInfo
	var projectSpace *shared.ProjectSpace
	var nodeCapacity *shared.WorkspaceNodeCapacitySummary
	var startupScripts []shared.WorkspaceStartupScript
	var modelSquareItems []shared.WorkspaceModelSquareItem
	if projectSpaceID != "" {
		ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
		if err != nil {
			http.Error(w, "project space not found", http.StatusBadRequest)
			return
		}
		pool, err := s.store.GetManagedPool(r.Context(), ps.PoolID)
		if err != nil {
			http.Error(w, "project pool not found: "+err.Error(), http.StatusBadRequest)
			return
		}
		info := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
		projectResource = &info
		projectSpace = &ps
		if nodes, capErr := s.fetchPoolNodeCapacity(r.Context(), pool); capErr == nil {
			summary := buildWorkspaceNodeCapacitySummary(nodes)
			nodeCapacity = &summary
		} else {
			summary := shared.WorkspaceNodeCapacitySummary{Available: false, Error: capErr.Error(), GPUModels: []string{}, NodeGroups: []string{}, Nodes: []shared.PoolNodeCapacity{}}
			nodeCapacity = &summary
		}
		models = filterAIModelReleasesByProjectSpace(models, projectSpaceID, visible)
		templates = filterAIServiceTemplatesByProjectSpace(templates, projectSpaceID, visible)
		startupScripts, err = s.store.ListWorkspaceStartupScripts(r.Context(), ps.ID, ps.PoolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		modelSquareItems, err = s.store.ListWorkspaceModelSquareItems(r.Context(), ps.PoolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		models = filterAIModelReleasesByProjectSpace(models, "", visible)
		templates = filterAIServiceTemplatesByProjectSpace(templates, "", visible)
	}
	writeJSON(w, shared.WorkspaceContextResponse{
		Organizations:          workspaces,
		SelectedOrganizationID: selected.ID,
		Organization:           selected,
		PoolGrants:             grants,
		Pools:                  pools,
		ComputeClasses:         filterComputeClassesByPoolIDs(classes, visible),
		ModelReleases:          models,
		Templates:              templates,
		Services:               services,
		RecentUsage:            usage,
		Quota:                  quota,
		ProjectResource:        projectResource,
		ProjectSpace:           projectSpace,
		NodeCapacity:           nodeCapacity,
		StartupScripts:         startupScripts,
		ModelSquareItems:       modelSquareItems,
	})
}

func (s *Server) handleWorkspaceResourcePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusNotFound)
		return
	}
	if !s.isSuperAdminUser(username) && ps.OwnerUserID != strings.TrimSpace(username) {
		http.Error(w, "project space not found", http.StatusNotFound)
		return
	}
	var req shared.ProjectSpaceResourcePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.SetProjectSpaceResourcePassword(r.Context(), projectSpaceID, req.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	poolSync := shared.PoolProjectResourcePasswordResponse{OK: false, ProjectSpaceID: projectSpaceID}
	if strings.TrimSpace(ps.PoolID) != "" {
		if pool, err := s.store.GetManagedPool(r.Context(), ps.PoolID); err == nil {
			resource := buildWorkspaceProjectResourceInfo(ps, pool, username, true)
			poolSync, err = s.syncProjectResourcePasswordToPool(r.Context(), pool, resource, req.Password)
			if err != nil {
				poolSync.Message = err.Error()
			}
		} else {
			poolSync.Message = "project pool not found: " + err.Error()
		}
	} else {
		poolSync.Message = "project space pool is empty"
	}
	s.logAudit(r.Context(), "workspace.project_space.resource_password.reset", "project_space", projectSpaceID, "{}", r)
	writeJSON(w, map[string]any{"ok": true, "project_space_id": projectSpaceID, "resource_credential_configured": true, "pool_sync": poolSync})
}

func (s *Server) handleWorkspaceStorageQuota(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusNotFound)
		return
	}
	if !s.isSuperAdminUser(username) && ps.OwnerUserID != strings.TrimSpace(username) {
		http.Error(w, "project space not found", http.StatusNotFound)
		return
	}
	var req shared.ProjectSpaceStorageQuotaRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(ps.PoolID) == "" {
		http.Error(w, "project space pool is empty", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), ps.PoolID)
	if err != nil {
		http.Error(w, "project pool not found: "+err.Error(), http.StatusBadRequest)
		return
	}
	resource := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
	templates, err := s.store.ListAIServiceTemplates(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	templates = filterAIServiceTemplatesByProjectSpace(templates, projectSpaceID, map[string]struct{}{ps.PoolID: {}})
	poolUsage, poolErr := s.fetchPoolStorageUsage(r.Context(), pool, resource, templates)
	if poolErr != nil {
		http.Error(w, "query pool storage capacity: "+poolErr.Error(), http.StatusBadGateway)
		return
	}
	currentUsage := buildWorkspaceStorageUsageSummary(resource, nil, templates, poolUsage)
	if req.StorageQuotaBytes > 0 && poolUsage.PoolAvailableBytes > 0 && req.StorageQuotaBytes > currentUsage.UsedBytes+poolUsage.PoolAvailableBytes {
		http.Error(w, fmt.Sprintf("storage quota exceeds resource pool available capacity: requested %d, available for expansion %d", req.StorageQuotaBytes, currentUsage.UsedBytes+poolUsage.PoolAvailableBytes), http.StatusBadRequest)
		return
	}
	updated, err := s.store.UpdateProjectSpaceStorageQuota(r.Context(), projectSpaceID, req.StorageQuotaBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.logAudit(r.Context(), "workspace.project_space.storage_quota.update", "project_space", projectSpaceID, "{}", r)
	writeJSON(w, updated)
}

func (s *Server) syncProjectResourcePasswordToPool(ctx context.Context, pool shared.ManagedPool, resource shared.WorkspaceProjectResourceInfo, password string) (shared.PoolProjectResourcePasswordResponse, error) {
	remote := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/project-resource-password"
	payload := shared.PoolProjectResourcePasswordRequest{
		ProjectSpaceID:    resource.ProjectSpaceID,
		Username:          resource.AccessKey,
		Password:          password,
		Bucket:            resource.Bucket,
		RegistryNamespace: resource.RegistryNamespace,
	}
	// #nosec G117 — payload.Password is sent only to trusted managed pool endpoints, never logged or audited.
	body, err := json.Marshal(payload)
	if err != nil {
		return shared.PoolProjectResourcePasswordResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, remote, strings.NewReader(string(body)))
	if err != nil {
		return shared.PoolProjectResourcePasswordResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return shared.PoolProjectResourcePasswordResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return shared.PoolProjectResourcePasswordResponse{}, fmt.Errorf("pool resource password status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out shared.PoolProjectResourcePasswordResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return shared.PoolProjectResourcePasswordResponse{}, err
	}
	return out, nil
}

func (s *Server) handleWorkspaceModelUploadSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	poolID := strings.TrimSpace(ps.PoolID)
	if _, ok := visible[poolID]; !ok || poolID == "" {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), poolID)
	if err != nil {
		http.Error(w, "pool not found: "+err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		Name               string `json:"name"`
		Version            string `json:"version"`
		EstimatedSizeBytes int64  `json:"estimated_size_bytes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = "uploaded"
	}
	modelIDHint := "model-" + randomStr(6)
	resource := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
	if resource.StorageQuotaBytes <= 0 {
		http.Error(w, "project space storage quota is 0; expand storage before creating model upload sessions", http.StatusBadRequest)
		return
	}
	if req.EstimatedSizeBytes > 0 {
		models, err := s.store.ListAIModelReleases(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		models = filterAIModelReleasesByProjectSpace(models, projectSpaceID, visible)
		templates, err := s.store.ListAIServiceTemplates(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		templates = filterAIServiceTemplatesByProjectSpace(templates, projectSpaceID, visible)
		poolUsage, poolErr := s.fetchPoolStorageUsage(r.Context(), pool, resource, templates)
		if poolErr != nil {
			http.Error(w, "check storage quota: "+poolErr.Error(), http.StatusBadGateway)
			return
		}
		usage := buildWorkspaceStorageUsageSummary(resource, models, templates, poolUsage)
		if usage.UsedBytes+req.EstimatedSizeBytes > usage.QuotaBytes {
			http.Error(w, fmt.Sprintf("project space storage quota exceeded: used %d + estimated %d > quota %d", usage.UsedBytes, req.EstimatedSizeBytes, usage.QuotaBytes), http.StatusBadRequest)
			return
		}
	}
	objectPrefix := fmt.Sprintf("models/%s/%s/", modelIDHint, normalizeName(version, "version"))
	sourceURI := fmt.Sprintf("s3://%s/%s", resource.Bucket, objectPrefix)
	item, err := s.store.CreateAIModelRelease(r.Context(), shared.AIModelRelease{
		Name:           name,
		Version:        version,
		SourceURI:      sourceURI,
		DownloadMode:   "pool_cache",
		TransportType:  "s3",
		PoolID:         poolID,
		ProjectSpaceID: projectSpaceID,
		Status:         "upload_session_created",
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	objectPrefix = fmt.Sprintf("models/%s/%s/", item.ID, normalizeName(version, "version"))
	sourceURI = fmt.Sprintf("s3://%s/%s", resource.Bucket, objectPrefix)
	if sourceURI != item.SourceURI {
		if updated, updateErr := s.store.UpdateAIModelReleaseLocation(r.Context(), item.ID, sourceURI, item.Status); updateErr == nil {
			item = updated
		} else {
			item.SourceURI = sourceURI
		}
	}
	restUploadURL := strings.TrimRight(normalizeHTTPEndpoint(pool.Endpoint), "/") + "/pool/upload-model"
	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	token, err := signPoolUploadToken(pool.Token, map[string]any{
		"pool_id":          poolID,
		"project_space_id": projectSpaceID,
		"model_release_id": item.ID,
		"model_alias":      name,
		"source_uri":       sourceURI,
		"exp":              expiresAt.Unix(),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	awsCLI := fmt.Sprintf("aws --endpoint-url %s s3 sync /path/to/model s3://%s/%s", resource.S3Endpoint, resource.Bucket, objectPrefix)
	pythonBoto3 := fmt.Sprintf("import pathlib\nimport boto3\nfrom botocore.client import Config\n\nendpoint = %q\nbucket = %q\nprefix = %q\n\ns3 = boto3.client(\n    's3',\n    endpoint_url=endpoint,\n    aws_access_key_id=%q,\n    aws_secret_access_key='<项目空间资源访问密码>',\n    config=Config(signature_version='s3v4'),\n)\n\nbase = pathlib.Path('/path/to/model')\nfor path in base.rglob('*'):\n    if path.is_file():\n        key = prefix + path.relative_to(base).as_posix()\n        s3.upload_file(str(path), bucket, key)\n", resource.S3Endpoint, resource.Bucket, objectPrefix, resource.AccessKey)
	curlUpload := fmt.Sprintf("MODEL_DIR=/path/to/model\ncmd=(curl -X POST %s \\\n  -H 'X-Cqyd-Upload-Token: %s' \\\n  -F 'model_release_id=%s' \\\n  -F 'model_alias=%s' \\\n  -F 'source_uri=%s')\nwhile IFS= read -r -d '' file; do\n  rel=${file#\"$MODEL_DIR/\"}\n  cmd+=(-F \"file:${rel}=@${file}\")\ndone < <(find \"$MODEL_DIR\" -type f -print0)\n\"${cmd[@]}\"", restUploadURL, token, shellQuoteValue(item.ID), shellQuoteValue(name), shellQuoteValue(sourceURI))
	curlDownload := fmt.Sprintf("curl -X POST %s \\\n  -H 'X-Cqyd-Upload-Token: %s' \\\n  -H 'Content-Type: application/json' \\\n  -d '{\"model_release_id\":\"%s\",\"model_alias\":\"%s\",\"source_uri\":\"%s\",\"download_url\":\"https://www.modelscope.cn/models/qwen/Qwen2.5-0.5B-Instruct\"}'", restUploadURL, token, jsonStringValue(item.ID), jsonStringValue(name), jsonStringValue(sourceURI))
	modelScope := fmt.Sprintf("curl -X POST %s \\\n  -H 'X-Cqyd-Upload-Token: %s' \\\n  -H 'Content-Type: application/json' \\\n  -d '{\"model_release_id\":\"%s\",\"model_alias\":\"%s\",\"source_uri\":\"%s\",\"download_url\":\"https://www.modelscope.cn/models/<namespace>/<model>\",\"quick_check\":true}'", restUploadURL, token, jsonStringValue(item.ID), jsonStringValue(name), jsonStringValue(sourceURI))
	huggingFace := fmt.Sprintf("curl -X POST %s \\\n  -H 'X-Cqyd-Upload-Token: %s' \\\n  -H 'Content-Type: application/json' \\\n  -d '{\"model_release_id\":\"%s\",\"model_alias\":\"%s\",\"source_uri\":\"%s\",\"download_url\":\"https://huggingface.co/<namespace>/<model>\",\"quick_check\":true}'", restUploadURL, token, jsonStringValue(item.ID), jsonStringValue(name), jsonStringValue(sourceURI))
	s.logAudit(r.Context(), "workspace.ai_model_release.upload_session", "ai_model_release", item.ID, "{}", r)
	writeJSON(w, map[string]any{
		"model":                          item,
		"model_id":                       item.ID,
		"source_uri":                     sourceURI,
		"pool_id":                        poolID,
		"pool_endpoint":                  resource.PoolEndpoint,
		"s3_endpoint":                    resource.S3Endpoint,
		"bucket":                         resource.Bucket,
		"object_prefix":                  objectPrefix,
		"access_key":                     resource.AccessKey,
		"resource_credential_configured": resource.ResourcePasswordConfigured,
		"registry_namespace":             resource.RegistryNamespace,
		"rest_upload_url":                restUploadURL,
		"upload_url":                     restUploadURL,
		"upload_token":                   token,
		"expires_at":                     expiresAt,
		"examples": map[string]any{
			"aws_cli":                awsCLI,
			"python_boto3":           pythonBoto3,
			"curl_rest_upload":       curlUpload,
			"curl_rest_download_url": curlDownload,
			"download_modelscope":    modelScope,
			"download_huggingface":   huggingFace,
		},
		"curl":          curlUpload,
		"curl_upload":   curlUpload,
		"curl_download": curlDownload,
		"python_upload": pythonBoto3,
	})
}

func (s *Server) handleWorkspaceModelImportURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	poolID := strings.TrimSpace(ps.PoolID)
	if _, ok := visible[poolID]; !ok || poolID == "" {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), poolID)
	if err != nil {
		http.Error(w, "pool not found: "+err.Error(), http.StatusBadRequest)
		return
	}
	var req shared.WorkspaceModelImportURLRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = "imported"
	}
	downloadURL := strings.TrimSpace(req.DownloadURL)
	if !isSupportedWorkspaceModelImportURL(downloadURL) {
		http.Error(w, "download_url only supports ModelScope or HuggingFace model pages; use S3/SDK for other sources", http.StatusBadRequest)
		return
	}
	resource := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
	if resource.StorageQuotaBytes <= 0 {
		http.Error(w, "project space storage quota is 0; expand storage before importing models", http.StatusBadRequest)
		return
	}
	modelIDHint := "model-" + randomStr(6)
	objectPrefix := fmt.Sprintf("models/%s/%s/", modelIDHint, normalizeName(version, "version"))
	internalS3Path := fmt.Sprintf("s3://%s/%s", resource.Bucket, objectPrefix)
	item, err := s.store.CreateAIModelRelease(r.Context(), shared.AIModelRelease{
		Name:           name,
		Version:        version,
		SourceURI:      downloadURL,
		DownloadMode:   "pool_cache",
		TransportType:  "model_repository",
		PoolID:         poolID,
		ProjectSpaceID: projectSpaceID,
		Status:         "downloading",
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	objectPrefix = fmt.Sprintf("models/%s/%s/", item.ID, normalizeName(version, "version"))
	internalS3Path = fmt.Sprintf("s3://%s/%s", resource.Bucket, objectPrefix)
	// Store internal S3 path separately, keep source_uri as the original download URL
	go s.runWorkspaceModelImportURL(item.ID, pool, poolID, name, internalS3Path, req) // #nosec G118 -- workspace import must continue after the HTTP request returns.
	s.logAudit(r.Context(), "workspace.ai_model_release.import_url", "ai_model_release", item.ID, "{}", r)
	writeJSON(w, map[string]any{"model": item, "download_url": downloadURL, "status": "downloading"})
}

func (s *Server) runWorkspaceModelImportURL(modelID string, pool shared.ManagedPool, poolID, name, sourceURI string, importReq shared.WorkspaceModelImportURLRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()
	uploadURL := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/upload-model"
	expiresAt := time.Now().UTC().Add(24 * time.Hour)
	token, err := signPoolUploadToken(pool.Token, map[string]any{
		"pool_id":          poolID,
		"model_release_id": modelID,
		"model_alias":      name,
		"source_uri":       sourceURI,
		"exp":              expiresAt.Unix(),
	})
	if err != nil {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", err.Error())
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"model_release_id": modelID,
		"model_alias":      name,
		"source_uri":       sourceURI,
		"download_url":     strings.TrimSpace(importReq.DownloadURL),
		"repository_type":  strings.TrimSpace(importReq.RepositoryType),
		"revision":         strings.TrimSpace(importReq.Revision),
		"subfolder":        strings.TrimSpace(importReq.Subfolder),
		"include_patterns": importReq.IncludePatterns,
		"exclude_patterns": importReq.ExcludePatterns,
		"access_token":     strings.TrimSpace(importReq.AccessToken),
		"quick_check":      importReq.QuickCheck == nil || *importReq.QuickCheck,
		"metadata":         importReq.Metadata,
	})
	poolReq, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, strings.NewReader(string(payload)))
	if err != nil {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", err.Error())
		return
	}
	poolReq.Header.Set("Content-Type", "application/json")
	poolReq.Header.Set("X-Cqyd-Upload-Token", token)
	resp, err := s.longPollClient.Do(poolReq)
	if err != nil {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", "pool import request failed: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", fmt.Sprintf("pool import status %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	// Download is now async on poold; poll progress
	s.store.UpdateAIModelReleaseDownloadMessage(context.Background(), modelID, "downloading", "等待副主控下载...")
	s.pollModelProgress(context.Background(), modelID, name, pool)
}

func (s *Server) pollModelProgress(ctx context.Context, modelID, alias string, pool shared.ManagedPool) {
	progURL := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/model-progress?alias=" + url.QueryEscape(alias)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, progURL, nil)
		if err != nil {
			_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", "progress endpoint invalid: "+err.Error())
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
			_ = s.store.UpdateAIModelReleaseDownloadMessage(context.Background(), modelID, "completed", "")
			return
		}
		if prog.Status == "failed" {
			_ = s.store.UpdateAIModelReleaseStatusError(context.Background(), modelID, "failed", prog.Message)
			return
		}
		s.store.UpdateAIModelReleaseDownloadMessage(context.Background(), modelID, prog.Phase, prog.Message)
		s.store.UpdateAIModelReleaseDownloadBytes(context.Background(), modelID, prog.Downloaded)
		s.store.UpdateAIModelReleaseDownloadTotalSpeed(context.Background(), modelID, prog.Total, prog.Speed)
	}
}

func signPoolUploadToken(secret string, claims map[string]any) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("pool upload token secret is empty")
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(encoded))
	return encoded + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func shellQuoteValue(value string) string {
	return strings.ReplaceAll(value, "'", "'\\''")
}

func jsonStringValue(value string) string {
	raw, _ := json.Marshal(value)
	return strings.Trim(string(raw), "\"")
}

func (s *Server) handleWorkspaceRegistryInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	if _, ok := visible[ps.PoolID]; !ok || strings.TrimSpace(ps.PoolID) == "" {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), ps.PoolID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resource := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
	authConfigured := false
	remote := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/registry-info"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, remote, nil)
	if err == nil {
		req.Header.Set("X-Cqyd-Token", pool.Token)
		if resp, callErr := s.httpClient.Do(req); callErr == nil {
			defer resp.Body.Close()
			var info map[string]any
			_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info)
			if value, ok := info["registry_auth_enabled"].(bool); ok {
				authConfigured = value
			}
		}
	}
	authMessage := "Docker Registry 已启用认证；用户名为登录账号，密码为项目空间资源访问密码。"
	if !authConfigured {
		authMessage = "当前副主控 registry 服务未确认启用认证；仍按项目空间 namespace 生成 push 地址，需在副主控一键部署中启用 htpasswd 认证。"
	}
	exampleImage := resource.RegistryEndpoint + "/" + resource.RegistryNamespace + "/model-runtime:tag"
	registerURL := workspaceURL("/api/workspace/images", r.URL.Query().Get("organization_id"), projectSpaceID)
	registerPayload := map[string]any{
		"name":         "model-runtime",
		"service_type": "inference",
		"image":        exampleImage,
		"default_port": 8000,
		"health_path":  "/health",
	}
	registerCurlPayload, _ := json.Marshal(registerPayload)
	writeJSON(w, map[string]any{
		"pool_id":                        ps.PoolID,
		"project_space_id":               ps.ID,
		"registry_url":                   resource.RegistryURL,
		"registry_endpoint":              resource.RegistryEndpoint,
		"namespace":                      resource.RegistryNamespace,
		"registry_namespace":             resource.RegistryNamespace,
		"username":                       resource.AccessKey,
		"resource_credential_configured": resource.ResourcePasswordConfigured,
		"auth_configured":                authConfigured,
		"auth_message":                   authMessage,
		"example_image":                  exampleImage,
		"register_url":                   registerURL,
		"register_payload":               registerPayload,
		"register_curl":                  fmt.Sprintf("curl -X POST %s -H 'Content-Type: application/json' -d '%s'", registerURL, string(registerCurlPayload)),
		"pull_through_note":              "Docker Pull 模式登记外部镜像；Docker Push 模式推送到项目空间绑定资源池的副主控 registry。",
	})
}

func workspaceURL(path, organizationID, projectSpaceID string) string {
	q := url.Values{}
	if strings.TrimSpace(organizationID) != "" {
		q.Set("organization_id", strings.TrimSpace(organizationID))
	}
	if strings.TrimSpace(projectSpaceID) != "" {
		q.Set("project_space_id", strings.TrimSpace(projectSpaceID))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func inferPoolRegistryURL(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Hostname() != "" {
		return "http://" + u.Hostname() + ":5000"
	}
	return ""
}

func (s *Server) handleWorkspaceStorageUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	if _, ok := visible[ps.PoolID]; !ok || strings.TrimSpace(ps.PoolID) == "" {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), ps.PoolID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resource := buildWorkspaceProjectResourceInfo(ps, pool, username, ps.ResourcePasswordConfigured)
	models, err := s.store.ListAIModelReleases(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	models = filterAIModelReleasesByProjectSpace(models, projectSpaceID, visible)
	templates, err := s.store.ListAIServiceTemplates(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	templates = filterAIServiceTemplatesByProjectSpace(templates, projectSpaceID, visible)
	poolUsage, poolErr := s.fetchPoolStorageUsage(r.Context(), pool, resource, templates)
	usage := buildWorkspaceStorageUsageSummary(resource, models, templates, poolUsage)
	if poolErr != nil {
		usage.PoolUsageAvailable = false
		usage.PoolUsageError = poolErr.Error()
	}
	writeJSON(w, usage)
}

func (s *Server) handleWorkspaceDeploymentPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	poolID, ok := workspaceProjectPoolID(ps.PoolID, visible)
	if !ok {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	pool, err := s.store.GetManagedPool(r.Context(), poolID)
	if err != nil {
		http.Error(w, "project pool not found: "+err.Error(), http.StatusBadRequest)
		return
	}
	var req shared.AIServiceRevisionCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var summary shared.WorkspaceNodeCapacitySummary
	if nodes, capErr := s.fetchPoolNodeCapacity(r.Context(), pool); capErr == nil {
		summary = buildWorkspaceNodeCapacitySummary(nodes)
	} else {
		summary = shared.WorkspaceNodeCapacitySummary{Available: false, Error: capErr.Error(), GPUModels: []string{}, NodeGroups: []string{}, Nodes: []shared.PoolNodeCapacity{}}
	}
	writeJSON(w, buildWorkspaceDeploymentPreflight(summary, req))
}

func (s *Server) fetchPoolStorageUsage(ctx context.Context, pool shared.ManagedPool, resource shared.WorkspaceProjectResourceInfo, templates []shared.AIServiceTemplate) (shared.PoolStorageUsage, error) {
	remote := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/storage-usage"
	u, err := url.Parse(remote)
	if err != nil {
		return shared.PoolStorageUsage{}, err
	}
	q := u.Query()
	q.Set("project_space_id", resource.ProjectSpaceID)
	q.Set("bucket", resource.Bucket)
	q.Set("registry_namespace", resource.RegistryNamespace)
	seenImages := map[string]struct{}{}
	for _, template := range templates {
		image := strings.TrimSpace(template.Image)
		if image == "" {
			continue
		}
		if _, ok := seenImages[image]; ok {
			continue
		}
		seenImages[image] = struct{}{}
		q.Add("image", image)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return shared.PoolStorageUsage{}, err
	}
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return shared.PoolStorageUsage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return shared.PoolStorageUsage{}, fmt.Errorf("pool storage usage status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var usage shared.PoolStorageUsage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&usage); err != nil {
		return shared.PoolStorageUsage{}, err
	}
	return usage, nil
}

func (s *Server) handleWorkspaceModelReleaseDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspace/model-releases/"), "/")
	if id == "" {
		http.Error(w, "model id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	model, err := s.store.GetAIModelRelease(r.Context(), id)
	if err != nil || !workspaceModelVisible(model, projectSpaceID, visible) || strings.TrimSpace(model.ProjectSpaceID) != projectSpaceID {
		http.Error(w, "model release not found", http.StatusNotFound)
		return
	}
	if err := s.store.DeleteAIModelRelease(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "workspace.ai_model_release.delete", "ai_model_release", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleWorkspaceImages(w http.ResponseWriter, r *http.Request) {
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
	if err != nil {
		http.Error(w, "project space not found", http.StatusBadRequest)
		return
	}
	if _, ok := visible[strings.TrimSpace(ps.PoolID)]; !ok || strings.TrimSpace(ps.PoolID) == "" {
		http.Error(w, "project space pool is not visible", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIServiceTemplates(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, filterAIServiceTemplatesByProjectSpace(items, projectSpaceID, visible))
	case http.MethodPost:
		var req shared.AIServiceTemplate
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.PoolID = ps.PoolID
		req.ProjectSpaceID = projectSpaceID
		if strings.TrimSpace(req.ServiceType) == "" {
			req.ServiceType = "inference"
		}
		item, err := s.store.CreateAIServiceTemplate(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "workspace.ai_service_template.create", "ai_service_template", item.ID, "{}", r)
		// Trigger image pull on poold (ignore if already exists elsewhere)
		if req.Image != "" {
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

func (s *Server) handleWorkspaceImageDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspace/images/"), "/")
	if id == "" {
		http.Error(w, "image id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		http.Error(w, "project_space_id is required", http.StatusBadRequest)
		return
	}
	_, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	template, err := s.store.GetAIServiceTemplate(r.Context(), id)
	if err != nil || !workspaceTemplateVisible(template, projectSpaceID, visible) || strings.TrimSpace(template.ProjectSpaceID) != projectSpaceID {
		http.Error(w, "image not found", http.StatusNotFound)
		return
	}
	if err := s.store.DeleteAIServiceTemplate(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "workspace.ai_service_template.delete", "ai_service_template", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) workspaceProjectForRequest(ctx context.Context, r *http.Request) (shared.ProjectSpace, map[string]struct{}, error) {
	username, _ := s.auth.HandleSessionUser(r)
	projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
	if projectSpaceID == "" {
		return shared.ProjectSpace{}, nil, fmt.Errorf("project_space_id is required")
	}
	_, _, _, visible, err := s.workspaceScope(ctx, r.URL.Query().Get("organization_id"), projectSpaceID, username, s.isSuperAdminUser(username))
	if err != nil {
		return shared.ProjectSpace{}, nil, err
	}
	ps, err := s.store.GetProjectSpace(ctx, projectSpaceID)
	if err != nil {
		return shared.ProjectSpace{}, nil, fmt.Errorf("project space not found")
	}
	if _, ok := workspaceProjectPoolID(ps.PoolID, visible); !ok {
		return shared.ProjectSpace{}, nil, fmt.Errorf("project space pool is not visible")
	}
	return ps, visible, nil
}

func (s *Server) handleWorkspaceStartupScripts(w http.ResponseWriter, r *http.Request) {
	ps, _, err := s.workspaceProjectForRequest(r.Context(), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListWorkspaceStartupScripts(r.Context(), ps.ID, ps.PoolID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.WorkspaceStartupScript
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.ProjectSpaceID = ps.ID
		req.PoolID = ps.PoolID
		item, err := s.store.CreateWorkspaceStartupScript(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "workspace.startup_script.create", "workspace_startup_script", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWorkspaceStartupScriptDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspace/startup-scripts/"), "/")
	if id == "" {
		http.Error(w, "startup script id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ps, _, err := s.workspaceProjectForRequest(r.Context(), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.DisableWorkspaceStartupScript(r.Context(), id, ps.ID); err != nil {
		if err == sql.ErrNoRows {
			http.Error(w, "startup script not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "workspace.startup_script.delete", "workspace_startup_script", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleWorkspaceModelSquare(w http.ResponseWriter, r *http.Request) {
	ps, _, err := s.workspaceProjectForRequest(r.Context(), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	items, err := s.store.ListWorkspaceModelSquareItems(r.Context(), ps.PoolID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, items)
}

func (s *Server) handleWorkspaceModelSquareDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspace/model-square/"), "/")
	if id == "" {
		http.Error(w, "model square item id required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ps, _, err := s.workspaceProjectForRequest(r.Context(), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.DisableWorkspaceModelSquareItem(r.Context(), id, ps.ID); err != nil {
		if err == sql.ErrNoRows {
			http.Error(w, "model square item not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.logAudit(r.Context(), "workspace.model_square.delete", "workspace_model_square_item", id, "{}", r)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) fetchPoolNodeCapacity(ctx context.Context, pool shared.ManagedPool) ([]shared.PoolNodeCapacity, error) {
	remote := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/node-capacity"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remote, nil)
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
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("pool node capacity status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []shared.PoolNodeCapacity
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) resolveWorkspaceKubeNodeName(ctx context.Context, poolID, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", nil
	}
	pool, err := s.store.GetManagedPool(ctx, poolID)
	if err != nil {
		return "", err
	}
	nodes, err := s.fetchPoolNodeCapacity(ctx, pool)
	if err != nil {
		return "", err
	}
	for _, node := range nodes {
		if workspaceNodeNameMatches(node, requested) {
			if kubeName := workspaceKubeNodeName(node); kubeName != "" {
				return kubeName, nil
			}
			return requested, nil
		}
	}
	return "", fmt.Errorf("node %q is not a managed compute node in pool %s", requested, poolID)
}

func (s *Server) handleWorkspaceServices(w http.ResponseWriter, r *http.Request) {
	username, _ := s.auth.HandleSessionUser(r)
	selected, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), r.URL.Query().Get("project_space_id"), username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListAIServiceInstances(r.Context(), selected.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = filterAIServiceInstancesByPoolIDs(items, visible)
		writeJSON(w, items)
	case http.MethodPost:
		var req shared.AIServiceInstanceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.OrganizationID = selected.ID
		if projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id")); projectSpaceID != "" {
			ps, err := s.store.GetProjectSpace(r.Context(), projectSpaceID)
			if err != nil {
				http.Error(w, "project space not found", http.StatusBadRequest)
				return
			}
			poolID, ok := workspaceProjectPoolID(ps.PoolID, visible)
			if !ok {
				http.Error(w, "project space pool is not visible", http.StatusBadRequest)
				return
			}
			req.PoolID = poolID
		} else if _, ok := visible[strings.TrimSpace(req.PoolID)]; !ok {
			http.Error(w, "pool is not visible to workspace", http.StatusBadRequest)
			return
		}
		item, err := s.store.CreateAIServiceInstance(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logAudit(r.Context(), "workspace.ai_service_instance.create", "ai_service_instance", item.ID, "{}", r)
		writeJSON(w, item)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) workspaceServiceDeploySpec(ctx context.Context, service shared.AIServiceInstance) (shared.AIServiceRevision, shared.AIServiceDeploySpec, error) {
	if strings.TrimSpace(service.CurrentRevisionID) == "" {
		return shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, fmt.Errorf("service has no current revision")
	}
	revision, err := s.store.GetAIServiceRevision(ctx, service.CurrentRevisionID)
	if err != nil {
		return shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, fmt.Errorf("current revision not found")
	}
	var spec shared.AIServiceDeploySpec
	if err := json.Unmarshal([]byte(revision.DeploySpecJSON), &spec); err != nil {
		return shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, fmt.Errorf("current revision deploy spec is invalid")
	}
	if strings.TrimSpace(spec.PoolID) == "" {
		spec.PoolID = service.PoolID
	}
	return revision, spec, nil
}

func (s *Server) callPoolAIJSON(ctx context.Context, poolID, path, rawQuery string, payload any, out any) error {
	pool, err := s.store.GetManagedPool(ctx, poolID)
	if err != nil {
		return err
	}
	endpoint, err := buildPoolEndpoint(pool.Endpoint, path, rawQuery)
	if err != nil {
		return err
	}
	// #nosec G117 — payload.Password is sent only to trusted managed pool endpoints, never logged or audited.
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cqyd-Token", pool.Token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("poold %s status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

func (s *Server) callPoolAIRuntime(ctx context.Context, service shared.AIServiceInstance, spec shared.AIServiceDeploySpec) (shared.AIServiceRuntimeStatus, error) {
	var status shared.AIServiceRuntimeStatus
	err := s.callPoolAIJSON(ctx, service.PoolID, "/pool/ai/runtime", "", map[string]any{"deploy_spec": spec}, &status)
	if err != nil {
		return status, err
	}
	latest, taskErr := s.store.GetLatestControlTaskForService(ctx, service.ID)
	if taskErr == nil {
		status = workspaceRuntimeStatusWithLatestTask(status, latest)
	} else if !errors.Is(taskErr, sql.ErrNoRows) {
		status.Message = strings.TrimSpace(status.Message)
	}
	return status, nil
}

func workspaceRuntimeStatusWithPublicEntry(r *http.Request, status shared.AIServiceRuntimeStatus) shared.AIServiceRuntimeStatus {
	if r == nil {
		return status
	}
	base := requestExternalBaseURL(r)
	if base == "" {
		return status
	}
	for i := range status.Ports {
		port := &status.Ports[i]
		if !port.Public {
			continue
		}
		path := strings.TrimSpace(port.GatewayPath)
		if path == "" {
			path = "/v1/chat/completions"
		}
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		port.ExternalURL = strings.TrimRight(base, "/") + path
	}
	return status
}

func requestExternalBaseURL(r *http.Request) string {
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if proto == "" {
		proto = strings.TrimSpace(r.Header.Get("X-Forwarded-Scheme"))
	}
	if proto == "" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	if i := strings.Index(proto, ","); i >= 0 {
		proto = strings.TrimSpace(proto[:i])
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if i := strings.Index(host, ","); i >= 0 {
		host = strings.TrimSpace(host[:i])
	}
	if host == "" {
		return ""
	}
	return strings.ToLower(proto) + "://" + host
}

func workspaceRuntimeStatusWithLatestTask(status shared.AIServiceRuntimeStatus, task shared.ControlTask) shared.AIServiceRuntimeStatus {
	if strings.TrimSpace(task.Status) == "dispatched" {
		if strings.ToLower(strings.TrimSpace(status.Phase)) == "error" || strings.ToLower(strings.TrimSpace(status.Phase)) == "unknown" || strings.TrimSpace(status.Phase) == "" {
			status.Phase = "dispatched"
			if strings.TrimSpace(status.Message) == "" || strings.Contains(strings.ToLower(status.Message), "deployment not found") {
				status.Message = "任务已下发至资源池，正在准备模型缓存和节点调度"
			}
		}
		return status
	}
	if strings.TrimSpace(task.Status) != "failed" || strings.TrimSpace(task.ErrorMessage) == "" {
		return status
	}
	message := strings.TrimSpace(status.Message)
	errorMessage := strings.TrimSpace(task.ErrorMessage)
	phase := strings.ToLower(strings.TrimSpace(status.Phase))
	if phase != "error" && phase != "failed" {
		return status
	}
	if strings.Contains(message, errorMessage) {
		return status
	}
	if message == "" || strings.Contains(strings.ToLower(message), "deployment not found") {
		status.Message = "Deployment 未创建或已被删除；最近一次部署失败: " + errorMessage
		return status
	}
	status.Message = message + "；最近一次部署失败: " + errorMessage
	return status
}

func (s *Server) callPoolAILogs(ctx context.Context, service shared.AIServiceInstance, spec shared.AIServiceDeploySpec, tail int) (string, error) {
	var resp struct {
		Logs string `json:"logs"`
	}
	err := s.callPoolAIJSON(ctx, service.PoolID, "/pool/ai/logs", fmt.Sprintf("tail=%d", tail), map[string]any{"deploy_spec": spec}, &resp)
	return resp.Logs, err
}

func (s *Server) callPoolAIExec(ctx context.Context, service shared.AIServiceInstance, spec shared.AIServiceDeploySpec, req shared.AIServiceExecRequest) (shared.AIServiceExecResponse, error) {
	var resp shared.AIServiceExecResponse
	payload := map[string]any{"deploy_spec": spec, "command": req.Command, "timeout_seconds": req.Timeout}
	err := s.callPoolAIJSON(ctx, service.PoolID, "/pool/ai/exec", "", payload, &resp)
	return resp, err
}

func (s *Server) callPoolAIDebug(r *http.Request, service shared.AIServiceInstance, spec shared.AIServiceDeploySpec, debug shared.AIServiceDebugRequest) (shared.AIServiceDebugResponse, error) {
	method := strings.ToUpper(strings.TrimSpace(debug.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return shared.AIServiceDebugResponse{}, fmt.Errorf("unsupported debug method: %s", method)
	}
	port := debug.Port
	if port <= 0 {
		port = spec.Port
	}
	if port <= 0 {
		port = 8000
	}
	pool, err := s.store.GetManagedPool(r.Context(), service.PoolID)
	if err != nil {
		return shared.AIServiceDebugResponse{}, err
	}
	endpoint, err := buildPoolEndpoint(pool.Endpoint, "/api/pool/ai/proxy", strings.TrimPrefix(debug.Query, "?"))
	if err != nil {
		return shared.AIServiceDebugResponse{}, err
	}
	started := time.Now()
	req, err := http.NewRequestWithContext(r.Context(), method, endpoint, strings.NewReader(debug.Body))
	if err != nil {
		return shared.AIServiceDebugResponse{}, err
	}
	for key, value := range debug.Headers {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		switch strings.ToLower(key) {
		case "authorization", "host", "content-length", "connection", "x-cqyd-token":
			continue
		}
		req.Header.Set(key, value)
	}
	req.Header.Set("X-Cqyd-Token", pool.Token)
	req.Header.Set("X-Cqyd-AI-Method", method)
	req.Header.Set("X-Cqyd-AI-Namespace", spec.Namespace)
	req.Header.Set("X-Cqyd-AI-Service", spec.K8sServiceName)
	req.Header.Set("X-Cqyd-AI-Port", fmt.Sprintf("%d", port))
	req.Header.Set("X-Cqyd-AI-Path", debug.Path)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return shared.AIServiceDebugResponse{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	headers := map[string]string{}
	for key, values := range resp.Header {
		if len(values) > 0 {
			headers[key] = values[0]
		}
	}
	return shared.AIServiceDebugResponse{StatusCode: resp.StatusCode, Headers: headers, Body: string(body), DurationMS: time.Since(started).Milliseconds()}, nil
}

func (s *Server) handleWorkspaceServiceDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspace/services/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		http.Error(w, "service id required", http.StatusBadRequest)
		return
	}
	username, _ := s.auth.HandleSessionUser(r)
	selected, _, _, visible, err := s.workspaceScope(r.Context(), r.URL.Query().Get("organization_id"), r.URL.Query().Get("project_space_id"), username, s.isSuperAdminUser(username))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	serviceID := parts[0]
	service, err := s.workspaceScopedService(r.Context(), selected.ID, visible, serviceID)
	if err != nil {
		http.Error(w, "service not found in workspace", http.StatusNotFound)
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, service)
		case http.MethodDelete:
			if strings.TrimSpace(service.CurrentRevisionID) == "" {
				if err := s.store.UpdateAIServiceInstanceLifecycle(r.Context(), service.ID, "deleted", false); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if err := s.store.DisableAIServiceKeys(r.Context(), service.ID); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeJSON(w, map[string]any{"ok": true, "service": service.ID, "desired_state": "deleted"})
				return
			}
			task, deleteSpec, err := s.createAIServiceDeleteTask(r.Context(), service, "delete")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			go s.dispatchTask(task) // #nosec G118 -- queued delete task must continue after HTTP request returns.
			writeJSON(w, map[string]any{"task": task, "delete_spec": deleteSpec})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		return
	}
	switch parts[1] {
	case "start":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
		writeJSON(w, map[string]any{"task": task, "revision": revision, "deploy_spec": spec})
	case "stop":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		task, deleteSpec, err := s.createAIServiceDeleteTask(r.Context(), service, "stop")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go s.dispatchTask(task) // #nosec G118 -- queued stop task must continue after HTTP request returns.
		writeJSON(w, map[string]any{"task": task, "delete_spec": deleteSpec})
	case "publish-template":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !workspaceServicePublishableToSquare(service) {
			http.Error(w, "only running or verified services can be published to model square", http.StatusBadRequest)
			return
		}
		projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
		if projectSpaceID == "" {
			http.Error(w, "project_space_id is required", http.StatusBadRequest)
			return
		}
		revision, spec, err := s.workspaceServiceDeploySpec(r.Context(), service)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var compileReq shared.AIServiceCompileRequest
		_ = json.Unmarshal([]byte(revision.CompileRequestJSON), &compileReq)
		model, err := s.store.GetAIModelRelease(r.Context(), revision.ModelReleaseID)
		if err != nil {
			http.Error(w, "model release not found", http.StatusBadRequest)
			return
		}
		template, err := s.store.GetAIServiceTemplate(r.Context(), revision.TemplateID)
		if err != nil {
			http.Error(w, "image template not found", http.StatusBadRequest)
			return
		}
		if !workspaceModelVisible(model, projectSpaceID, visible) || !workspaceTemplateVisible(template, projectSpaceID, visible) {
			http.Error(w, "deployment assets are not visible to project space", http.StatusBadRequest)
			return
		}
		item := buildWorkspaceModelSquareItem(projectSpaceID, service, revision, model, template, compileReq, spec)
		if item, err = s.store.CreateWorkspaceModelSquareItem(r.Context(), item); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.logAudit(r.Context(), "workspace.model_square.publish", "workspace_model_square_item", item.ID, fmt.Sprintf(`{"service_instance_id":"%s","revision_id":"%s"}`, serviceID, revision.ID), r)
		writeJSON(w, map[string]any{"ok": true, "published": true, "item": item})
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
	case "runtime":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		_, spec, err := s.workspaceServiceDeploySpec(r.Context(), service)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		status, err := s.callPoolAIRuntime(r.Context(), service, spec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, workspaceRuntimeStatusWithPublicEntry(r, status))
	case "logs":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		_, spec, err := s.workspaceServiceDeploySpec(r.Context(), service)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tail := atoiSafe(r.URL.Query().Get("tail"))
		logs, err := s.callPoolAILogs(r.Context(), service, spec, tail)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		s.logAudit(r.Context(), "workspace.ai_service.logs", "ai_service_instance", serviceID, "{}", r)
		writeJSON(w, map[string]any{"logs": logs})
	case "debug-http":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req shared.AIServiceDebugRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, spec, err := s.workspaceServiceDeploySpec(r.Context(), service)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := s.callPoolAIDebug(r, service, spec, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		s.logAudit(r.Context(), "workspace.ai_service.debug_http", "ai_service_instance", serviceID, fmt.Sprintf(`{"method":"%s","path":"%s"}`, req.Method, req.Path), r)
		writeJSON(w, resp)
	case "exec":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req shared.AIServiceExecRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, spec, err := s.workspaceServiceDeploySpec(r.Context(), service)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := s.callPoolAIExec(r.Context(), service, spec, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		s.logAudit(r.Context(), "workspace.ai_service.exec", "ai_service_instance", serviceID, fmt.Sprintf(`{"command":%q}`, strings.Join(req.Command, " ")), r)
		writeJSON(w, resp)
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
			if err := validateWorkspaceDeploymentPorts(req.Ports); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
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
			projectSpaceID := strings.TrimSpace(r.URL.Query().Get("project_space_id"))
			if !workspaceTemplateDeployable(template, projectSpaceID, visible) {
				http.Error(w, "template is not visible to project space", http.StatusBadRequest)
				return
			}
			if !workspaceModelDeployable(model, projectSpaceID, visible) {
				http.Error(w, "model is not visible to project space", http.StatusBadRequest)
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
			if strings.TrimSpace(req.NodeName) != "" {
				kubeNodeName, err := s.resolveWorkspaceKubeNodeName(r.Context(), service.PoolID, req.NodeName)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				req.NodeName = kubeNodeName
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
			writeJSON(w, item)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "keys":
		if keyID, ok := aiServiceKeyIDFromPathParts(parts); ok {
			if r.Method != http.MethodDelete {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			key, err := s.store.GetAIServiceKey(r.Context(), keyID)
			if err != nil || key.ServiceInstanceID != serviceID {
				http.Error(w, "key not found in workspace service", http.StatusNotFound)
				return
			}
			if err := s.store.DisableAIServiceKey(r.Context(), keyID); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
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
			writeJSON(w, item)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	default:
		http.NotFound(w, r)
	}
}
