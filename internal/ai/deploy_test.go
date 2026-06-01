package ai

import (
	"strings"
	"testing"

	"marketplace/internal/shared"
)

func TestBuildDeploySpecInjectsModelAndRuntime(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-001",
		ServiceName:       "Qwen Chat",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		ComputeClass:      "rtx4090",
		RevisionID:        "rev-0001",
		ModelAlias:        "qwen-chat",
		Replicas:          2,
		CPURequestMilli:   8000,
		MemoryRequestMiB:  32768,
		GPUCount:          2,
		Template: shared.AIServiceTemplate{
			ID:             "tpl-001",
			Name:           "vllm-openai",
			ServiceType:    "chat",
			Image:          "registry.example/vllm-openai:latest",
			ImageReleaseID: "image-vllm-001",
			ImageDigest:    "sha256:runtime001",
			Command:        []string{"python3", "-m", "vllm.entrypoints.openai.api_server"},
			Args:           []string{"--host", "0.0.0.0", "--port", "8000"},
			Env:            map[string]string{"HF_HOME": "/models-cache"},
			DefaultPort:    8000,
			HealthPath:     "/health",
			MeteringMode:   "backend_usage",
			ModelSourceEnv: "MODEL_SOURCE",
			ModelAliasEnv:  "MODEL_NAME",
		},
		Model: shared.AIModelRelease{
			ID:           "model-001",
			Name:         "Qwen 3 32B",
			SourceURI:    "https://models.example/qwen3-32b",
			DownloadMode: "pool_cache",
		},
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if spec.Namespace != "org-org-acme" {
		t.Fatalf("namespace = %q, want org-org-acme", spec.Namespace)
	}
	if spec.K8sServiceName != "qwen-chat" {
		t.Fatalf("service name = %q, want qwen-chat", spec.K8sServiceName)
	}
	if spec.RevisionID != "rev-0001" {
		t.Fatalf("revision = %q, want rev-0001", spec.RevisionID)
	}
	if spec.Replicas != 2 {
		t.Fatalf("replicas = %d, want 2", spec.Replicas)
	}
	if spec.Port != 8000 {
		t.Fatalf("port = %d, want 8000", spec.Port)
	}
	if spec.Env["CQYD_MODEL_SOURCE"] != "https://models.example/qwen3-32b" {
		t.Fatalf("CQYD_MODEL_SOURCE = %q", spec.Env["CQYD_MODEL_SOURCE"])
	}
	if spec.Env["MODEL_SOURCE"] != "https://models.example/qwen3-32b" {
		t.Fatalf("MODEL_SOURCE = %q", spec.Env["MODEL_SOURCE"])
	}
	if spec.Env["MODEL_NAME"] != "qwen-chat" {
		t.Fatalf("MODEL_NAME = %q, want qwen-chat", spec.Env["MODEL_NAME"])
	}
	if spec.Labels["cqyd.io/compute-class"] != "rtx4090" {
		t.Fatalf("compute class label = %q", spec.Labels["cqyd.io/compute-class"])
	}
	if spec.Labels["cqyd.io/model-alias"] != "qwen-chat" {
		t.Fatalf("model alias label = %q", spec.Labels["cqyd.io/model-alias"])
	}
	if spec.ImageReleaseID != "image-vllm-001" || spec.ImageDigest != "sha256:runtime001" {
		t.Fatalf("image asset metadata missing from deploy spec: %#v", spec)
	}
	if spec.Env["CQYD_IMAGE_RELEASE_ID"] != "image-vllm-001" || spec.Labels["cqyd.io/image-release"] != "image-vllm-001" {
		t.Fatalf("image asset metadata missing from env/labels: env=%#v labels=%#v", spec.Env, spec.Labels)
	}
}

func TestBuildDeploySpecRejectsInvalidInput(t *testing.T) {
	_, err := BuildDeploySpec(shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-001",
		ServiceName:       "broken",
		OrganizationID:    "",
		PoolID:            "pool-a001",
		ComputeClass:      "",
		RevisionID:        "rev-0001",
		ModelAlias:        "",
		Template: shared.AIServiceTemplate{
			Image: "registry.example/runtime:latest",
		},
		Model: shared.AIModelRelease{
			SourceURI: "https://models.example/broken",
		},
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func TestBuildDeploySpecIncludesRuntimeSurface(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-ops",
		ServiceName:       "Ops Service",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-ops",
		ModelAlias:        "ops-model",
		Replicas:          1,
		Template: shared.AIServiceTemplate{
			Image:       "registry.example/runtime:ops",
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model: shared.AIModelRelease{
			Name:         "Ops Model",
			SourceURI:    "s3://cqyd-ps/models/ops/",
			DownloadMode: "pool_cache",
		},
		Ports: []shared.AIServicePort{{
			Name:          "openai",
			ContainerPort: 8000,
			ServicePort:   80,
			Protocol:      "TCP",
			Public:        true,
		}, {
			Name:          "metrics",
			ContainerPort: 9090,
			ServicePort:   9090,
			Protocol:      "TCP",
		}},
		WorkingDir:        "/workspace",
		ModelMountPath:    "/mnt/models/ops",
		StartupScript:     "#!/bin/sh\npython app.py\n",
		StartupScriptPath: "/cqyd/startup/run.sh",
		NodeName:          "gpu-node-a",
		ImagePullPolicy:   "Always",
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if len(spec.Ports) != 2 || spec.Ports[0].ServicePort != 80 || spec.Ports[1].ContainerPort != 9090 {
		t.Fatalf("ports not preserved: %#v", spec.Ports)
	}
	if spec.Port != 80 {
		t.Fatalf("primary port = %d, want first service port 80", spec.Port)
	}
	if spec.WorkingDir != "/workspace" || spec.ModelMountPath != "/mnt/models/ops" {
		t.Fatalf("runtime paths not preserved: %#v", spec)
	}
	if spec.StartupScriptPath != "/cqyd/startup/run.sh" || spec.StartupScript == "" {
		t.Fatalf("startup script missing: %#v", spec)
	}
	if spec.NodeName != "gpu-node-a" || spec.ImagePullPolicy != "Always" {
		t.Fatalf("node/image policy missing: %#v", spec)
	}
}

func TestBuildDeploySpecAddsMountedModelToVLLMCommand(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-vllm",
		ServiceName:       "VLLM Service",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-vllm",
		ModelAlias:        "qwen-vllm-debug",
		Template: shared.AIServiceTemplate{
			Image:       "vllm/vllm-openai:latest",
			Command:     []string{"/bin/sh", "-lc"},
			Args:        []string{"python3 -m vllm.entrypoints.openai.api_server --host 0.0.0.0 --port 8000"},
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model: shared.AIModelRelease{
			ID:           "model-qwen",
			Name:         "Qwen",
			SourceURI:    "s3://models/qwen",
			DownloadMode: "pool_cache",
		},
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if len(spec.Args) != 1 || !strings.Contains(spec.Args[0], `--model "$CQYD_MODEL_LOCAL_PATH"`) {
		t.Fatalf("vllm args did not use mounted model: %#v", spec.Args)
	}
	if !strings.Contains(spec.Args[0], `--served-model-name "$CQYD_MODEL_ALIAS"`) {
		t.Fatalf("vllm served model name missing: %#v", spec.Args)
	}
}

func TestBuildDeploySpecAddsTensorParallelToVLLMMultiGPU(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-vllm-tp",
		ServiceName:       "VLLM TP Service",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-vllm-tp",
		ModelAlias:        "qwen3-4b",
		GPUCount:          2,
		Template: shared.AIServiceTemplate{
			Image:       "vllm/vllm-openai:latest",
			Command:     []string{"/bin/sh", "-lc"},
			Args:        []string{"python3 -m vllm.entrypoints.openai.api_server --host 0.0.0.0 --port 8000"},
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model: shared.AIModelRelease{
			ID:           "model-qwen3-4b",
			Name:         "Qwen3-4B",
			SourceURI:    "s3://models/qwen3-4b",
			DownloadMode: "pool_cache",
		},
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if len(spec.Args) != 1 || !strings.Contains(spec.Args[0], `--tensor-parallel-size 2`) {
		t.Fatalf("vllm args did not use two requested GPUs for tensor parallelism: %#v", spec.Args)
	}
	if !strings.Contains(spec.Args[0], `--model "$CQYD_MODEL_LOCAL_PATH"`) {
		t.Fatalf("vllm args did not keep mounted model injection: %#v", spec.Args)
	}
}

func TestBuildDeploySpecDoesNotDuplicateExistingTensorParallel(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-vllm-tp-explicit",
		ServiceName:       "VLLM TP Explicit",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-vllm-tp-explicit",
		ModelAlias:        "qwen3-4b",
		GPUCount:          2,
		Template: shared.AIServiceTemplate{
			Image:       "vllm/vllm-openai:latest",
			Command:     []string{"/bin/sh", "-lc"},
			Args:        []string{"python3 -m vllm.entrypoints.openai.api_server --host 0.0.0.0 --port 8000 --tensor-parallel-size 2"},
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model: shared.AIModelRelease{
			ID:           "model-qwen3-4b",
			Name:         "Qwen3-4B",
			SourceURI:    "s3://models/qwen3-4b",
			DownloadMode: "pool_cache",
		},
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if got := strings.Count(spec.Args[0], "--tensor-parallel-size"); got != 1 {
		t.Fatalf("vllm args duplicated tensor parallel flag %d times: %#v", got, spec.Args)
	}
}

func TestBuildDeploySpecNormalizesStartupScriptCRLF(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-crlf",
		ServiceName:       "Crlf Service",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-crlf",
		ModelAlias:        "crlf-model",
		Template: shared.AIServiceTemplate{
			Image:       "registry.example/runtime:ops",
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model:         shared.AIModelRelease{Name: "Crlf Model", SourceURI: "s3://cqyd-ps/models/crlf/", DownloadMode: "pool_cache"},
		StartupScript: "#!/usr/bin/bash\r\nvllm serve /models/qwen \\\r\n    --port 8000\r\n",
	}

	spec, err := BuildDeploySpec(req)
	if err != nil {
		t.Fatalf("BuildDeploySpec: %v", err)
	}
	if strings.Contains(spec.StartupScript, "\r") {
		t.Fatalf("startup script still contains CR: %q", spec.StartupScript)
	}
	if !strings.Contains(spec.StartupScript, "vllm serve /models/qwen \\\n    --port 8000") {
		t.Fatalf("startup script did not preserve shell continuation: %q", spec.StartupScript)
	}
}

func TestBuildDeploySpecRejectsBareOptionLineInStartupScript(t *testing.T) {
	req := shared.AIServiceCompileRequest{
		ServiceInstanceID: "svc-bad-script",
		ServiceName:       "Bad Script",
		OrganizationID:    "org-acme",
		PoolID:            "pool-a001",
		RevisionID:        "rev-bad-script",
		ModelAlias:        "bad-script-model",
		Template: shared.AIServiceTemplate{
			Image:       "registry.example/runtime:ops",
			DefaultPort: 8000,
			HealthPath:  "/health",
		},
		Model: shared.AIModelRelease{Name: "Bad Script Model", SourceURI: "s3://cqyd-ps/models/bad/", DownloadMode: "pool_cache"},
		StartupScript: `#!/bin/sh
vllm serve /models/qwen
--port 8000
`,
	}

	_, err := BuildDeploySpec(req)
	if err == nil || !strings.Contains(err.Error(), "启动脚本第 3 行") {
		t.Fatalf("expected startup script validation error, got %v", err)
	}
}
