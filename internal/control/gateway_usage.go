package control

import (
	"context"
	"strings"

	"marketplace/internal/shared"
)

type gatewayUsageActiveSets struct {
	GatewayTokens map[string]struct{}
	ServiceKeys   map[string]struct{}
	Upstreams     map[string]struct{}
	Services      map[string]struct{}
}

func filterActiveGatewayUsage(records []shared.AIUsageRecord, active gatewayUsageActiveSets) []shared.AIUsageRecord {
	out := make([]shared.AIUsageRecord, 0, len(records))
	for _, r := range records {
		if id := strings.TrimSpace(r.GatewayTokenID); id != "" {
			if _, ok := active.GatewayTokens[id]; !ok {
				continue
			}
		}
		if id := strings.TrimSpace(r.ServiceKeyID); id != "" {
			if _, ok := active.ServiceKeys[id]; !ok {
				continue
			}
		}
		if id := strings.TrimSpace(r.UpstreamID); id != "" {
			if _, ok := active.Upstreams[id]; !ok {
				continue
			}
		}
		if id := strings.TrimSpace(r.ServiceInstanceID); id != "" {
			if _, ok := active.Services[id]; !ok {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (s *Server) gatewayUsageActiveSets(ctx context.Context) (gatewayUsageActiveSets, error) {
	sets := gatewayUsageActiveSets{GatewayTokens: map[string]struct{}{}, ServiceKeys: map[string]struct{}{}, Upstreams: map[string]struct{}{}, Services: map[string]struct{}{}}
	tokens, err := s.store.ListGatewayTokens(ctx, "")
	if err != nil {
		return sets, err
	}
	for _, token := range tokens {
		if token.Enabled {
			sets.GatewayTokens[token.ID] = struct{}{}
		}
	}
	keys, err := s.store.ListAIServiceKeys(ctx, "")
	if err != nil {
		return sets, err
	}
	for _, key := range keys {
		if key.Enabled {
			sets.ServiceKeys[key.ID] = struct{}{}
		}
	}
	upstreams, err := s.store.ListGatewayUpstreams(ctx)
	if err != nil {
		return sets, err
	}
	for _, upstream := range upstreams {
		if upstream.Enabled {
			sets.Upstreams[upstream.ID] = struct{}{}
		}
	}
	services, err := s.store.ListAIServiceInstances(ctx, "")
	if err != nil {
		return sets, err
	}
	for _, service := range services {
		if service.Enabled && strings.TrimSpace(service.DesiredState) != "deleted" {
			sets.Services[service.ID] = struct{}{}
		}
	}
	return sets, nil
}
