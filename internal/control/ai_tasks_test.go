package control

import (
	"testing"

	"marketplace/internal/shared"
)

func TestAIServiceTaskProgressUsesPoolResult(t *testing.T) {
	task := shared.ControlTask{
		TaskType: "ai_service_apply",
		PayloadJSON: `{
			"service_instance_id":"svc-001",
			"revision_id":"rev-001",
			"model_alias":"qwen3"
		}`,
	}
	progress, ok := aiServiceTaskProgress(task, `{"status":"applied","phase":"resource_creating","revision_id":"rev-001"}`, false)
	if !ok {
		t.Fatal("expected progress")
	}
	if progress.RevisionID != "rev-001" {
		t.Fatalf("revision id = %q", progress.RevisionID)
	}
	if progress.Phase != "resource_creating" {
		t.Fatalf("phase = %q", progress.Phase)
	}
	if progress.ServiceInstanceID != "svc-001" {
		t.Fatalf("service instance id = %q", progress.ServiceInstanceID)
	}
}

func TestAIServiceTaskProgressFallsBackToFailure(t *testing.T) {
	task := shared.ControlTask{
		TaskType: "ai_service_apply",
		PayloadJSON: `{
			"service_instance_id":"svc-002",
			"revision_id":"rev-002",
			"model_alias":"qwen3"
		}`,
	}
	progress, ok := aiServiceTaskProgress(task, "", true)
	if !ok {
		t.Fatal("expected progress")
	}
	if progress.RevisionID != "rev-002" {
		t.Fatalf("revision id = %q", progress.RevisionID)
	}
	if progress.Phase != "failed" {
		t.Fatalf("phase = %q", progress.Phase)
	}
	if progress.Status != "failed" {
		t.Fatalf("status = %q", progress.Status)
	}
}

func TestAIServiceTaskProgressDeleteUsesServiceID(t *testing.T) {
	task := shared.ControlTask{
		TaskType:     "ai_service_delete",
		ResourceType: "ai_service_stop",
		ResourceID:   "svc-003",
	}
	progress, ok := aiServiceTaskProgress(task, `{"status":"deleted"}`, false)
	if !ok {
		t.Fatal("expected progress")
	}
	if progress.ServiceInstanceID != "svc-003" {
		t.Fatalf("service instance id = %q", progress.ServiceInstanceID)
	}
	if progress.Phase != "stopped" {
		t.Fatalf("phase = %q", progress.Phase)
	}
}

func TestBuildDeleteSpecFromRevision(t *testing.T) {
	revision := shared.AIServiceRevision{
		DeploySpecJSON: `{
			"namespace":"org-acme",
			"k8s_service_name":"qwen-chat",
			"k8s_deployment_name":"qwen-chat-rev-1"
		}`,
	}
	spec, err := buildDeleteSpecFromRevision(revision)
	if err != nil {
		t.Fatalf("buildDeleteSpecFromRevision: %v", err)
	}
	if spec.Namespace != "org-acme" {
		t.Fatalf("namespace = %q", spec.Namespace)
	}
	if spec.K8sServiceName != "qwen-chat" {
		t.Fatalf("service name = %q", spec.K8sServiceName)
	}
	if spec.K8sDeploymentName != "qwen-chat-rev-1" {
		t.Fatalf("deployment name = %q", spec.K8sDeploymentName)
	}
}
