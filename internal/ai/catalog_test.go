package ai

import (
	"strings"
	"testing"

	"marketplace/internal/shared"
)

func TestNormalizeModelReleaseDefaultsAndValidation(t *testing.T) {
	model, err := NormalizeModelRelease(shared.AIModelRelease{
		Name:      "Qwen 3 32B",
		SourceURI: "https://models.example/qwen3-32b",
	})
	if err != nil {
		t.Fatalf("NormalizeModelRelease: %v", err)
	}
	if model.DownloadMode != "pool_cache" {
		t.Fatalf("download mode = %q, want pool_cache", model.DownloadMode)
	}

	if _, err := NormalizeModelRelease(shared.AIModelRelease{Name: "broken"}); err == nil {
		t.Fatal("expected source_uri validation error")
	}
}

func TestNormalizeModelReleaseAcceptsUploadedModelSource(t *testing.T) {
	model, err := NormalizeModelRelease(shared.AIModelRelease{
		Name:          "Local Qwen",
		Version:       "2026-05-22",
		SourceURI:     "upload://pool-a001/local-qwen-abc123",
		DownloadMode:  "pool_cache",
		TransportType: "multipart",
	})
	if err != nil {
		t.Fatalf("NormalizeModelRelease upload source: %v", err)
	}
	if model.TransportType != "multipart" {
		t.Fatalf("transport type = %q", model.TransportType)
	}
}

func TestNormalizeServiceTemplateDefaultsAndValidation(t *testing.T) {
	tpl, err := NormalizeServiceTemplate(shared.AIServiceTemplate{
		Name:        "vllm-openai",
		ServiceType: "chat",
		Image:       "registry.example/vllm-openai:latest",
	})
	if err != nil {
		t.Fatalf("NormalizeServiceTemplate: %v", err)
	}
	if tpl.DefaultPort != 8000 {
		t.Fatalf("default port = %d, want 8000", tpl.DefaultPort)
	}
	if tpl.HealthPath != "/health" {
		t.Fatalf("health path = %q, want /health", tpl.HealthPath)
	}
	if tpl.MeteringMode != "backend_usage" {
		t.Fatalf("metering mode = %q, want backend_usage", tpl.MeteringMode)
	}

	if _, err := NormalizeServiceTemplate(shared.AIServiceTemplate{Name: "broken"}); err == nil {
		t.Fatal("expected image validation error")
	}
}

func TestNormalizeServiceTemplateAssignsStableImageAssetID(t *testing.T) {
	first, err := NormalizeServiceTemplate(shared.AIServiceTemplate{
		Name:        "vllm-debug",
		ServiceType: "chat",
		Image:       "docker.io/vllm/vllm-openai:latest",
	})
	if err != nil {
		t.Fatalf("NormalizeServiceTemplate first: %v", err)
	}
	second, err := NormalizeServiceTemplate(shared.AIServiceTemplate{
		Name:        "vllm-prod",
		ServiceType: "chat",
		Image:       "docker.io/vllm/vllm-openai:latest",
	})
	if err != nil {
		t.Fatalf("NormalizeServiceTemplate second: %v", err)
	}
	if first.ImageReleaseID == "" || first.ImageReleaseID != second.ImageReleaseID {
		t.Fatalf("same image must get stable image asset id, got %q and %q", first.ImageReleaseID, second.ImageReleaseID)
	}
	if strings.Contains(first.ImageReleaseID, "vllm-debug") || strings.Contains(first.ImageReleaseID, "vllm-prod") {
		t.Fatalf("image asset id must not include template/deployment names: %q", first.ImageReleaseID)
	}
}

func TestNormalizeServiceTemplateExtractsDigestImageAsset(t *testing.T) {
	tpl, err := NormalizeServiceTemplate(shared.AIServiceTemplate{
		Name:        "digest-runtime",
		ServiceType: "chat",
		Image:       "registry.example/runtime@sha256:abcdef0123456789",
	})
	if err != nil {
		t.Fatalf("NormalizeServiceTemplate digest: %v", err)
	}
	if tpl.ImageDigest != "sha256:abcdef0123456789" {
		t.Fatalf("image digest = %q", tpl.ImageDigest)
	}
	if tpl.ImageReleaseID == "" {
		t.Fatal("image release id should be populated from digest image")
	}
}

func TestNormalizeServiceInstanceDefaultsAllowMissingComputeClass(t *testing.T) {
	inst, err := NormalizeServiceInstance(shared.AIServiceInstance{
		Name:           "Qwen Chat",
		OrganizationID: "org-acme",
		PoolID:         "pool-a001",
		ModelAlias:     "qwen-chat",
	})
	if err != nil {
		t.Fatalf("NormalizeServiceInstance: %v", err)
	}
	if inst.Replicas != 1 {
		t.Fatalf("replicas = %d, want 1", inst.Replicas)
	}
	if inst.DesiredState != "running" {
		t.Fatalf("desired_state = %q, want running", inst.DesiredState)
	}

	if _, err := NormalizeServiceInstance(shared.AIServiceInstance{Name: "broken"}); err == nil {
		t.Fatal("expected missing organization validation error")
	}
}
