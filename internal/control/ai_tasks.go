package control

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"marketplace/internal/shared"
)

func (s *Server) updateAIServiceTaskProgress(task shared.ControlTask, resultJSON string, failed bool) {
	progress, ok := aiServiceTaskProgress(task, resultJSON, failed)
	if !ok {
		return
	}
	switch task.TaskType {
	case "ai_service_apply":
		if strings.TrimSpace(progress.RevisionID) != "" {
			_ = s.store.UpdateAIServiceRevisionStatus(context.Background(), progress.RevisionID, progress.Phase)
		}
		if strings.TrimSpace(progress.ServiceInstanceID) != "" {
			// Don't change state for testing services
			svc, _ := s.store.GetAIServiceInstance(context.Background(), progress.ServiceInstanceID)
			if svc.DesiredState == "testing" {
				return
			}
		state := "running"
		if failed {
			state = "failed"
		} else if progress.Phase == "dispatched" || progress.Status == "dispatched" {
			state = "starting"
		}
			_ = s.store.UpdateAIServiceInstanceLifecycle(context.Background(), progress.ServiceInstanceID, state, true)
		}
	case "ai_service_delete":
		if strings.TrimSpace(progress.ServiceInstanceID) == "" {
			return
		}
		if failed {
			_ = s.store.UpdateAIServiceInstanceLifecycle(context.Background(), progress.ServiceInstanceID, "failed", true)
			return
		}
		switch task.ResourceType {
		case "ai_service_delete":
			_ = s.store.UpdateAIServiceInstanceLifecycle(context.Background(), progress.ServiceInstanceID, "deleted", false)
			_ = s.store.DisableAIServiceKeys(context.Background(), progress.ServiceInstanceID)
		default:
			_ = s.store.UpdateAIServiceInstanceLifecycle(context.Background(), progress.ServiceInstanceID, "stopped", true)
		}
	}
}

func buildDeleteSpecFromRevision(revision shared.AIServiceRevision) (shared.AIServiceDeleteSpec, error) {
	var spec shared.AIServiceDeploySpec
	if err := json.Unmarshal([]byte(revision.DeploySpecJSON), &spec); err != nil {
		return shared.AIServiceDeleteSpec{}, fmt.Errorf("revision deploy spec is invalid: %w", err)
	}
	if strings.TrimSpace(spec.Namespace) == "" || strings.TrimSpace(spec.K8sServiceName) == "" || strings.TrimSpace(spec.K8sDeploymentName) == "" {
		return shared.AIServiceDeleteSpec{}, fmt.Errorf("revision deploy spec is incomplete")
	}
	return shared.AIServiceDeleteSpec{
		Namespace:         spec.Namespace,
		K8sServiceName:    spec.K8sServiceName,
		K8sDeploymentName: spec.K8sDeploymentName,
	}, nil
}

func aiServiceTaskProgress(task shared.ControlTask, resultJSON string, failed bool) (shared.AIServiceTaskResult, bool) {
	if task.TaskType != "ai_service_apply" && task.TaskType != "ai_service_delete" {
		return shared.AIServiceTaskResult{}, false
	}
	var result shared.AIServiceTaskResult
	if strings.TrimSpace(resultJSON) != "" {
		_ = json.Unmarshal([]byte(resultJSON), &result)
	}
	switch task.TaskType {
	case "ai_service_apply":
		var spec shared.AIServiceDeploySpec
		if strings.TrimSpace(task.PayloadJSON) != "" {
			_ = json.Unmarshal([]byte(task.PayloadJSON), &spec)
		}
		if strings.TrimSpace(result.ServiceInstanceID) == "" {
			result.ServiceInstanceID = spec.ServiceInstanceID
		}
		if strings.TrimSpace(result.RevisionID) == "" {
			result.RevisionID = spec.RevisionID
		}
		if strings.TrimSpace(result.ModelAlias) == "" {
			result.ModelAlias = spec.ModelAlias
		}
	case "ai_service_delete":
		if strings.TrimSpace(result.ServiceInstanceID) == "" {
			result.ServiceInstanceID = strings.TrimSpace(task.ResourceID)
		}
	}
	if failed {
		result.Status = "failed"
		result.Phase = "failed"
	}
	if strings.TrimSpace(result.Phase) == "" {
		switch task.TaskType {
		case "ai_service_apply":
			switch strings.TrimSpace(result.Status) {
			case "applied":
				result.Phase = "resource_creating"
			case "":
				result.Phase = "unknown"
			default:
				result.Phase = result.Status
			}
		case "ai_service_delete":
			switch task.ResourceType {
			case "ai_service_delete":
				result.Phase = "deleted"
			default:
				result.Phase = "stopped"
			}
		}
	}
	return result, true
}

func (s *Server) createAIServiceApplyTask(ctx context.Context, serviceID, revisionID string) (shared.ControlTask, shared.AIServiceRevision, shared.AIServiceDeploySpec, error) {
	revision, err := s.store.GetAIServiceRevision(ctx, revisionID)
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	if revision.ServiceInstanceID != serviceID {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, fmt.Errorf("revision does not belong to service")
	}
	var spec shared.AIServiceDeploySpec
	if err := json.Unmarshal([]byte(revision.DeploySpecJSON), &spec); err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, fmt.Errorf("revision deploy spec is invalid")
	}
	if err := validateWorkspaceDeploymentPorts(spec.Ports); err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	payload, err := json.Marshal(spec)
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	task, err := s.store.CreateControlTask(ctx, shared.ControlTaskRequest{
		PoolID:         spec.PoolID,
		TaskType:       "ai_service_apply",
		ResourceType:   "ai_service",
		ResourceID:     serviceID,
		PayloadJSON:    string(payload),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", spec.PoolID, spec.K8sServiceName, spec.RevisionID),
	})
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	if err := s.store.SetAIServiceCurrentRevision(ctx, serviceID, revisionID); err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	if err := s.store.UpdateAIServiceRevisionStatus(ctx, revisionID, "dispatched"); err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	if err := s.store.UpdateAIServiceInstanceLifecycle(ctx, serviceID, "starting", true); err != nil {
		return shared.ControlTask{}, shared.AIServiceRevision{}, shared.AIServiceDeploySpec{}, err
	}
	return task, revision, spec, nil
}

func (s *Server) createAIServiceDeleteTask(ctx context.Context, service shared.AIServiceInstance, action string) (shared.ControlTask, shared.AIServiceDeleteSpec, error) {
	if strings.TrimSpace(service.CurrentRevisionID) == "" {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, fmt.Errorf("service has no current revision")
	}
	revision, err := s.store.GetAIServiceRevision(ctx, service.CurrentRevisionID)
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, err
	}
	spec, err := buildDeleteSpecFromRevision(revision)
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, err
	}
	payload, err := json.Marshal(spec)
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, err
	}
	resourceType := "ai_service_stop"
	desiredState := "stopping"
	if action == "delete" {
		resourceType = "ai_service_delete"
		desiredState = "deleting"
	}
	task, err := s.store.CreateControlTask(ctx, shared.ControlTaskRequest{
		PoolID:         service.PoolID,
		TaskType:       "ai_service_delete",
		ResourceType:   resourceType,
		ResourceID:     service.ID,
		PayloadJSON:    string(payload),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", service.PoolID, resourceType, service.ID),
	})
	if err != nil {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, err
	}
	if err := s.store.UpdateAIServiceInstanceLifecycle(ctx, service.ID, desiredState, service.Enabled); err != nil {
		return shared.ControlTask{}, shared.AIServiceDeleteSpec{}, err
	}
	return task, spec, nil
}
