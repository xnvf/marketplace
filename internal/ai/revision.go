package ai

import "marketplace/internal/shared"

func BuildRevisionArtifacts(instance shared.AIServiceInstance, template shared.AIServiceTemplate, model shared.AIModelRelease, revisionID string, cpuRequestMilli, memoryRequestMiB, gpuCount int, acceleratorType, nodeGroup string, allowMultiNode, requireRoCE bool, cachePolicy string, command []string, args []string, env map[string]string, ports []shared.AIServicePort, workingDir, modelMountPath, startupScript, startupScriptPath string, volumeMounts []shared.AIServiceVolumeMount, nodeName, imagePullPolicy string) (shared.AIServiceCompileRequest, shared.AIServiceDeploySpec, error) {
	// Override template parameters with user-provided values
	if len(command) > 0 {
		template.Command = command
	}
	if len(args) > 0 {
		template.Args = args
	}
	if len(env) > 0 {
		merged := map[string]string{}
		for k, v := range template.Env {
			merged[k] = v
		}
		for k, v := range env {
			merged[k] = v
		}
		template.Env = merged
	}
	compileReq := shared.AIServiceCompileRequest{
		ServiceInstanceID: instance.ID,
		ServiceName:       instance.Name,
		OrganizationID:    instance.OrganizationID,
		PoolID:            instance.PoolID,
		ComputeClass:      instance.ComputeClassID,
		RevisionID:        revisionID,
		ModelAlias:        instance.ModelAlias,
		Replicas:          instance.Replicas,
		CPURequestMilli:   cpuRequestMilli,
		MemoryRequestMiB:  memoryRequestMiB,
		GPUCount:          gpuCount,
		AcceleratorType:   acceleratorType,
		NodeGroup:         nodeGroup,
		AllowMultiNode:    allowMultiNode,
		RequireRoCE:       requireRoCE,
		CachePolicy:       cachePolicy,
		Ports:             ports,
		WorkingDir:        workingDir,
		ModelMountPath:    modelMountPath,
		StartupScript:     startupScript,
		StartupScriptPath: startupScriptPath,
		VolumeMounts:      volumeMounts,
		NodeName:          nodeName,
		ImagePullPolicy:   imagePullPolicy,
		Template:          template,
		Model:             model,
	}
	spec, err := BuildDeploySpec(compileReq)
	if err != nil {
		return shared.AIServiceCompileRequest{}, shared.AIServiceDeploySpec{}, err
	}
	return compileReq, spec, nil
}
