package ai

import (
	"fmt"
	"strings"

	"marketplace/internal/shared"
)

func BuildDeploySpec(req shared.AIServiceCompileRequest) (shared.AIServiceDeploySpec, error) {
	if strings.TrimSpace(req.ServiceInstanceID) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("service_instance_id is required")
	}
	if strings.TrimSpace(req.ServiceName) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("service_name is required")
	}
	if strings.TrimSpace(req.OrganizationID) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("organization_id is required")
	}
	if strings.TrimSpace(req.PoolID) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("pool_id is required")
	}
	if strings.TrimSpace(req.RevisionID) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("revision_id is required")
	}
	if strings.TrimSpace(req.ModelAlias) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("model_alias is required")
	}
	if strings.TrimSpace(req.Template.Image) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("template image is required")
	}
	if strings.TrimSpace(req.Model.SourceURI) == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("model source_uri is required")
	}

	k8sServiceName := dnsLabel(req.ModelAlias)
	if k8sServiceName == "" {
		k8sServiceName = dnsLabel(req.ServiceName)
	}
	if k8sServiceName == "" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("service name is not a valid dns label")
	}
	revisionSuffix := dnsLabel(req.RevisionID)
	if revisionSuffix == "" {
		revisionSuffix = "rev"
	}
	namespace := "org-" + dnsLabel(req.OrganizationID)
	if namespace == "org-" {
		return shared.AIServiceDeploySpec{}, fmt.Errorf("organization_id is not a valid dns label")
	}
	replicas := req.Replicas
	if replicas <= 0 {
		replicas = 1
	}
	port := req.Template.DefaultPort
	if port <= 0 {
		port = 8000
	}
	ports := normalizeServicePorts(req, port)
	port = primaryServicePort(ports)
	healthPath := strings.TrimSpace(req.Template.HealthPath)
	if healthPath == "" {
		healthPath = "/health"
	}
	meteringMode := strings.TrimSpace(req.Template.MeteringMode)
	if meteringMode == "" {
		meteringMode = "backend_usage"
	}
	normalizedStartupScript := normalizeStartupScript(req.StartupScript)
	if err := validateStartupScript(normalizedStartupScript); err != nil {
		return shared.AIServiceDeploySpec{}, err
	}
	command, args := ensureVLLMUsesMountedModel(req.Template.Image, req.ModelAlias, req.Template.Command, req.Template.Args, req.GPUCount)
	imageReleaseID := strings.TrimSpace(req.ImageReleaseID)
	if imageReleaseID == "" {
		imageReleaseID = strings.TrimSpace(req.Template.ImageReleaseID)
	}
	imageDigest := strings.TrimSpace(req.ImageDigest)
	if imageDigest == "" {
		imageDigest = strings.TrimSpace(req.Template.ImageDigest)
	}
	if imageDigest == "" {
		imageDigest = imageDigestFromRef(req.Template.Image)
	}
	if imageReleaseID == "" {
		imageReleaseID = stableImageReleaseID(req.Template.Image, imageDigest)
	}

	env := map[string]string{}
	for k, v := range req.Template.Env {
		if strings.TrimSpace(k) != "" {
			env[k] = v
		}
	}
	env["CQYD_MODEL_SOURCE"] = req.Model.SourceURI
	env["CQYD_MODEL_ALIAS"] = req.ModelAlias
	if v := strings.TrimSpace(req.Model.ID); v != "" {
		env["CQYD_MODEL_RELEASE_ID"] = v
	}
	if imageReleaseID != "" {
		env["CQYD_IMAGE_RELEASE_ID"] = imageReleaseID
	}
	if imageDigest != "" {
		env["CQYD_IMAGE_DIGEST"] = imageDigest
	}
	env["CQYD_MODEL_DOWNLOAD_MODE"] = req.Model.DownloadMode
	env["CQYD_SERVICE_INSTANCE_ID"] = req.ServiceInstanceID
	env["CQYD_SERVICE_REVISION_ID"] = req.RevisionID
	env["CQYD_POOL_ID"] = req.PoolID
	if v := strings.TrimSpace(req.AcceleratorType); v != "" {
		env["CQYD_ACCELERATOR_TYPE"] = v
	}
	if v := strings.TrimSpace(req.NodeGroup); v != "" {
		env["CQYD_NODE_GROUP"] = v
	}
	if v := strings.TrimSpace(req.CachePolicy); v != "" {
		env["CQYD_CACHE_POLICY"] = v
	}
	if req.AllowMultiNode {
		env["CQYD_ALLOW_MULTI_NODE"] = "true"
	}
	if req.RequireRoCE {
		env["CQYD_REQUIRE_ROCE"] = "true"
	}
	if key := strings.TrimSpace(req.Template.ModelSourceEnv); key != "" {
		env[key] = req.Model.SourceURI
	}
	if key := strings.TrimSpace(req.Template.ModelAliasEnv); key != "" {
		env[key] = req.ModelAlias
	}

	labels := map[string]string{
		"cqyd.io/managed":          "true",
		"cqyd.io/service-name":     k8sServiceName,
		"cqyd.io/service-instance": req.ServiceInstanceID,
		"cqyd.io/revision":         req.RevisionID,
		"cqyd.io/model-alias":      req.ModelAlias,
		"cqyd.io/organization":     req.OrganizationID,
		"cqyd.io/service-type":     req.Template.ServiceType,
	}
	if imageReleaseID != "" {
		labels["cqyd.io/image-release"] = dnsLabel(imageReleaseID)
	}
	if v := strings.TrimSpace(req.ComputeClass); v != "" {
		labels["cqyd.io/compute-class"] = v
	}
	if v := strings.TrimSpace(req.AcceleratorType); v != "" {
		labels["cqyd.io/accelerator-type"] = dnsLabel(v)
	}
	if v := strings.TrimSpace(req.NodeGroup); v != "" {
		labels["cqyd.io/node-group"] = dnsLabel(v)
	}
	if req.AllowMultiNode {
		labels["cqyd.io/allow-multi-node"] = "true"
	}
	if req.RequireRoCE {
		labels["cqyd.io/require-roce"] = "true"
	}

	return shared.AIServiceDeploySpec{
		ServiceInstanceID: req.ServiceInstanceID,
		OrganizationID:    req.OrganizationID,
		PoolID:            req.PoolID,
		RevisionID:        req.RevisionID,
		ServiceType:       req.Template.ServiceType,
		Namespace:         namespace,
		K8sServiceName:    k8sServiceName,
		K8sDeploymentName: k8sServiceName + "-" + revisionSuffix,
		ModelAlias:        req.ModelAlias,
		ModelReleaseID:    strings.TrimSpace(req.Model.ID),
		ComputeClass:      req.ComputeClass,
		Image:             req.Template.Image,
		ImageReleaseID:    imageReleaseID,
		ImageDigest:       imageDigest,
		Command:           command,
		Args:              args,
		Env:               env,
		Port:              port,
		Ports:             ports,
		WorkingDir:        strings.TrimSpace(req.WorkingDir),
		ModelMountPath:    strings.TrimSpace(req.ModelMountPath),
		StartupScript:     normalizedStartupScript,
		StartupScriptPath: strings.TrimSpace(req.StartupScriptPath),
		VolumeMounts:      append([]shared.AIServiceVolumeMount(nil), req.VolumeMounts...),
		NodeName:          strings.TrimSpace(req.NodeName),
		ImagePullPolicy:   strings.TrimSpace(req.ImagePullPolicy),
		HealthPath:        healthPath,
		MeteringMode:      meteringMode,
		DownloadMode:      req.Model.DownloadMode,
		Replicas:          replicas,
		CPURequestMilli:   req.CPURequestMilli,
		MemoryRequestMiB:  req.MemoryRequestMiB,
		GPUCount:          req.GPUCount,
		AcceleratorType:   strings.TrimSpace(req.AcceleratorType),
		NodeGroup:         strings.TrimSpace(req.NodeGroup),
		AllowMultiNode:    req.AllowMultiNode,
		RequireRoCE:       req.RequireRoCE,
		CachePolicy:       strings.TrimSpace(req.CachePolicy),
		Labels:            labels,
	}, nil
}

func ensureVLLMUsesMountedModel(image, modelAlias string, command, args []string, gpuCount int) ([]string, []string) {
	nextCommand := append([]string(nil), command...)
	nextArgs := append([]string(nil), args...)
	joined := strings.ToLower(strings.Join(append(append([]string{}, command...), args...), " "))
	if !strings.Contains(strings.ToLower(image), "vllm") && !strings.Contains(joined, "vllm") {
		return nextCommand, nextArgs
	}
	tpArgs := vllmTensorParallelArgs(joined, gpuCount)
	if strings.Contains(joined, "--model") {
		nextArgs = appendShellArgsForVLLM(nextCommand, nextArgs, tpArgs...)
		return nextCommand, nextArgs
	}
	if len(nextCommand) >= 2 && strings.Contains(strings.Join(nextCommand, " "), "sh") && len(nextArgs) == 1 {
		nextArgs[0] = strings.TrimSpace(nextArgs[0]) + ` --model "$CQYD_MODEL_LOCAL_PATH" --served-model-name "$CQYD_MODEL_ALIAS"`
		nextArgs = appendShellArgsForVLLM(nextCommand, nextArgs, tpArgs...)
		return nextCommand, nextArgs
	}
	modelPath := "/models/" + dnsLabel(modelAlias)
	if modelPath == "/models/" {
		modelPath = "/models/model"
	}
	nextArgs = append(nextArgs, "--model", modelPath, "--served-model-name", strings.TrimSpace(modelAlias))
	nextArgs = append(nextArgs, tpArgs...)
	return nextCommand, nextArgs
}

func vllmTensorParallelArgs(joined string, gpuCount int) []string {
	if gpuCount <= 1 || strings.Contains(joined, "--tensor-parallel-size") || strings.Contains(joined, "--tp-size") {
		return nil
	}
	return []string{"--tensor-parallel-size", fmt.Sprintf("%d", gpuCount)}
}

func appendShellArgsForVLLM(command, args []string, extra ...string) []string {
	if len(extra) == 0 {
		return args
	}
	next := append([]string(nil), args...)
	if len(command) >= 2 && strings.Contains(strings.Join(command, " "), "sh") && len(next) == 1 {
		next[0] = strings.TrimSpace(next[0]) + " " + strings.Join(extra, " ")
		return next
	}
	return append(next, extra...)
}

func normalizeServicePorts(req shared.AIServiceCompileRequest, fallback int) []shared.AIServicePort {
	if fallback <= 0 {
		fallback = 8000
	}
	ports := make([]shared.AIServicePort, 0, len(req.Ports))
	seen := map[string]struct{}{}
	for i, p := range req.Ports {
		containerPort := p.ContainerPort
		if containerPort <= 0 {
			containerPort = p.ServicePort
		}
		if containerPort <= 0 {
			continue
		}
		servicePort := p.ServicePort
		if servicePort <= 0 {
			servicePort = containerPort
		}
		name := dnsLabel(p.Name)
		if name == "" {
			if i == 0 {
				name = "http"
			} else {
				name = fmt.Sprintf("port-%d", servicePort)
			}
		}
		if _, ok := seen[name]; ok {
			name = fmt.Sprintf("%s-%d", name, i+1)
		}
		seen[name] = struct{}{}
		protocol := strings.ToUpper(strings.TrimSpace(p.Protocol))
		if protocol == "" {
			protocol = "TCP"
		}
		ports = append(ports, shared.AIServicePort{
			Name:          name,
			ContainerPort: containerPort,
			ServicePort:   servicePort,
			Protocol:      protocol,
			NodePort:      p.NodePort,
			Public:        p.Public,
		})
	}
	if len(ports) == 0 {
		ports = append(ports, shared.AIServicePort{Name: "http", ContainerPort: fallback, ServicePort: fallback, Protocol: "TCP", Public: true})
	}
	return ports
}

func primaryServicePort(ports []shared.AIServicePort) int {
	for _, p := range ports {
		if p.ServicePort > 0 {
			return p.ServicePort
		}
		if p.ContainerPort > 0 {
			return p.ContainerPort
		}
	}
	return 8000
}

func normalizeStartupScript(script string) string {
	if script == "" {
		return ""
	}
	script = strings.ReplaceAll(script, "\r\n", "\n")
	script = strings.ReplaceAll(script, "\r", "\n")
	return script
}

func validateStartupScript(script string) error {
	if strings.TrimSpace(script) == "" {
		return nil
	}
	var previousCommand string
	for i, line := range strings.Split(script, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "--") && !strings.HasSuffix(strings.TrimSpace(previousCommand), "\\") {
			return fmt.Errorf("启动脚本第 %d 行以参数 %q 开头，但上一行没有使用反斜杠续行；请把命令写成单行，或在上一行末尾添加反斜杠", i+1, trimmed)
		}
		previousCommand = trimmed
	}
	return nil
}

func dnsLabel(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
			lastDash = false
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if b.Len() == 0 || lastDash {
				continue
			}
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	return out
}
