package control

import (
	"testing"

	"marketplace/internal/shared"
)

func TestFilterActiveGatewayUsage(t *testing.T) {
	records := []shared.AIUsageRecord{
		{ID: 1, GatewayTokenID: "gw-live", TargetType: "upstream", UpstreamID: "up-live"},
		{ID: 2, GatewayTokenID: "gw-deleted", TargetType: "upstream", UpstreamID: "up-live"},
		{ID: 3, ServiceKeyID: "svc-key-live", TargetType: "internal_service", ServiceInstanceID: "svc-live"},
		{ID: 4, ServiceKeyID: "svc-key-live", TargetType: "internal_service", ServiceInstanceID: "svc-deleted"},
	}
	filtered := filterActiveGatewayUsage(records, gatewayUsageActiveSets{
		GatewayTokens: map[string]struct{}{"gw-live": {}},
		ServiceKeys:   map[string]struct{}{"svc-key-live": {}},
		Upstreams:     map[string]struct{}{"up-live": {}},
		Services:      map[string]struct{}{"svc-live": {}},
	})
	if len(filtered) != 2 || filtered[0].ID != 1 || filtered[1].ID != 3 {
		t.Fatalf("filtered = %#v", filtered)
	}
}
