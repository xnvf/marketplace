package ai

import (
	"testing"

	"marketplace/internal/shared"
)

func TestBuildRevisionArtifactsFromFormalObjects(t *testing.T) {
	instance := shared.AIServiceInstance{
		ID:             "svc-001",
		Name:           "Qwen Chat",
		OrganizationID: "org-acme",
		PoolID:         "pool-a001",
		ComputeClassID: "cc-4090",
		ModelAlias:     "qwen-chat",
		Replicas:       2,
	}
	template := shared.AIServiceTemplate{
		ID:             "tpl-001",
		Name:           "vllm-openai",
		ServiceType:    "chat",
		Image:          "registry.example/vllm-openai:latest",
		Command:        []string{"python3", "-m", "vllm.entrypoints.openai.api_server"},
		Args:           []string{"--host", "0.0.0.0", "--port", "8000"},
		Env:            map[string]string{"HF_HOME": "/models-cache"},
		DefaultPort:    8000,
		HealthPath:     "/health",
		MeteringMode:   "backend_usage",
		ModelSourceEnv: "MODEL_SOURCE",
		ModelAliasEnv:  "MODEL_NAME",
	}
	model := shared.AIModelRelease{
		ID:           "model-001",
		Name:         "Qwen 3 32B",
		SourceURI:    "https://models.example/qwen3-32b",
		DownloadMode: "pool_cache",
	}

	req, spec, err := BuildRevisionArtifacts(instance, template, model, "rev-0007", 12000, 65536, 2, "Ascend 910B", "roce-a", true, true, "prefer_node_cache", nil, nil, nil, nil, "", "", "", "", nil, "", "")
	if err != nil {
		t.Fatalf("BuildRevisionArtifacts: %v", err)
	}
	if req.ServiceInstanceID != "svc-001" {
		t.Fatalf("service instance id = %q", req.ServiceInstanceID)
	}
	if req.RevisionID != "rev-0007" {
		t.Fatalf("revision id = %q", req.RevisionID)
	}
	if req.CPURequestMilli != 12000 || req.MemoryRequestMiB != 65536 || req.GPUCount != 2 {
		t.Fatalf("unexpected resource request: %+v", req)
	}
	if spec.K8sDeploymentName != "qwen-chat-rev-0007" {
		t.Fatalf("deployment name = %q", spec.K8sDeploymentName)
	}
	if spec.AcceleratorType != "Ascend 910B" || spec.NodeGroup != "roce-a" || !spec.AllowMultiNode || !spec.RequireRoCE {
		t.Fatalf("scheduling fields were not preserved: %+v", spec)
	}
	if spec.Env["CQYD_REQUIRE_ROCE"] != "true" || spec.Env["CQYD_CACHE_POLICY"] != "prefer_node_cache" {
		t.Fatalf("scheduling env missing: %+v", spec.Env)
	}
}
