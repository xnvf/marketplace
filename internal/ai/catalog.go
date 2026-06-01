package ai

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"marketplace/internal/shared"
)

func NormalizeModelRelease(in shared.AIModelRelease) (shared.AIModelRelease, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Version = strings.TrimSpace(in.Version)
	in.SourceURI = strings.TrimSpace(in.SourceURI)
	in.DownloadMode = strings.TrimSpace(in.DownloadMode)
	in.TransportType = strings.TrimSpace(in.TransportType)
	if in.Name == "" {
		return shared.AIModelRelease{}, fmt.Errorf("model release name is required")
	}
	if in.SourceURI == "" {
		return shared.AIModelRelease{}, fmt.Errorf("model source_uri is required")
	}
	u, err := url.Parse(in.SourceURI)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return shared.AIModelRelease{}, fmt.Errorf("model source_uri must be a valid absolute url")
	}
	if in.DownloadMode == "" {
		in.DownloadMode = "pool_cache"
	}
	in.PoolID = strings.TrimSpace(in.PoolID)
	in.ProjectSpaceID = strings.TrimSpace(in.ProjectSpaceID)
	in.Status = strings.TrimSpace(in.Status)
	if in.TransportType == "" {
		in.TransportType = "http"
	}
	if in.Status == "" {
		in.Status = "registered"
	}
	return in, nil
}

func NormalizeServiceTemplate(in shared.AIServiceTemplate) (shared.AIServiceTemplate, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.ServiceType = strings.TrimSpace(in.ServiceType)
	in.Image = strings.TrimSpace(in.Image)
	in.ImageReleaseID = strings.TrimSpace(in.ImageReleaseID)
	in.ImageDigest = strings.TrimSpace(in.ImageDigest)
	in.PoolID = strings.TrimSpace(in.PoolID)
	in.ProjectSpaceID = strings.TrimSpace(in.ProjectSpaceID)
	in.HealthPath = strings.TrimSpace(in.HealthPath)
	in.MeteringMode = strings.TrimSpace(in.MeteringMode)
	in.ModelSourceEnv = strings.TrimSpace(in.ModelSourceEnv)
	in.ModelAliasEnv = strings.TrimSpace(in.ModelAliasEnv)
	if in.Name == "" {
		return shared.AIServiceTemplate{}, fmt.Errorf("service template name is required")
	}
	if in.ServiceType == "" {
		return shared.AIServiceTemplate{}, fmt.Errorf("service template service_type is required")
	}
	if in.Image == "" {
		return shared.AIServiceTemplate{}, fmt.Errorf("service template image is required")
	}
	if digest := imageDigestFromRef(in.Image); digest != "" && in.ImageDigest == "" {
		in.ImageDigest = digest
	}
	if in.ImageReleaseID == "" {
		in.ImageReleaseID = stableImageReleaseID(in.Image, in.ImageDigest)
	}
	if in.DefaultPort <= 0 {
		in.DefaultPort = 8000
	}
	if in.HealthPath == "" {
		in.HealthPath = "/health"
	}
	if in.MeteringMode == "" {
		in.MeteringMode = "backend_usage"
	}
	return in, nil
}

func stableImageReleaseID(imageRef, digest string) string {
	key := strings.TrimSpace(digest)
	if key == "" {
		key = canonicalImageRef(imageRef)
	}
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return "image-" + hex.EncodeToString(sum[:])[:12]
}

func imageDigestFromRef(imageRef string) string {
	imageRef = strings.TrimSpace(imageRef)
	idx := strings.LastIndex(imageRef, "@")
	if idx < 0 || idx+1 >= len(imageRef) {
		return ""
	}
	digest := strings.TrimSpace(imageRef[idx+1:])
	if strings.HasPrefix(digest, "sha256:") {
		return digest
	}
	return ""
}

func canonicalImageRef(imageRef string) string {
	registry, repo, reference := normalizeImageRef(imageRef)
	if repo == "" {
		return strings.TrimSpace(imageRef)
	}
	if registry == "" {
		registry = "docker.io"
	}
	if reference == "" {
		reference = "latest"
	}
	return registry + "/" + repo + ":" + reference
}

func normalizeImageRef(imageRef string) (registry, repo, reference string) {
	imageRef = strings.TrimSpace(imageRef)
	if imageRef == "" {
		return "", "", ""
	}
	reference = "latest"
	if at := strings.LastIndex(imageRef, "@"); at > 0 {
		reference = strings.TrimSpace(imageRef[at+1:])
		imageRef = imageRef[:at]
	} else if colon := strings.LastIndex(imageRef, ":"); colon > strings.LastIndex(imageRef, "/") {
		reference = imageRef[colon+1:]
		imageRef = imageRef[:colon]
	}
	parts := strings.Split(imageRef, "/")
	if len(parts) == 1 {
		return "docker.io", "library/" + parts[0], reference
	}
	if strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost" {
		registry = parts[0]
		repo = strings.Join(parts[1:], "/")
		if registry == "index.docker.io" || registry == "registry-1.docker.io" {
			registry = "docker.io"
		}
		if registry == "docker.io" && !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
		return registry, repo, reference
	}
	return "docker.io", strings.Join(parts, "/"), reference
}

func NormalizeServiceInstance(in shared.AIServiceInstance) (shared.AIServiceInstance, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.OrganizationID = strings.TrimSpace(in.OrganizationID)
	in.PoolID = strings.TrimSpace(in.PoolID)
	in.ComputeClassID = strings.TrimSpace(in.ComputeClassID)
	in.ModelAlias = strings.TrimSpace(in.ModelAlias)
	in.DesiredState = strings.TrimSpace(in.DesiredState)
	if in.Name == "" {
		return shared.AIServiceInstance{}, fmt.Errorf("service instance name is required")
	}
	if in.OrganizationID == "" {
		return shared.AIServiceInstance{}, fmt.Errorf("organization_id is required")
	}
	if in.PoolID == "" {
		return shared.AIServiceInstance{}, fmt.Errorf("pool_id is required")
	}
	if in.ModelAlias == "" {
		return shared.AIServiceInstance{}, fmt.Errorf("model_alias is required")
	}
	if in.Replicas <= 0 {
		in.Replicas = 1
	}
	if in.DesiredState == "" {
		in.DesiredState = "running"
	}
	return in, nil
}
