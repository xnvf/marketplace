package shared

import (
	"encoding/json"
	"testing"
)

func TestCollectorCatalog(t *testing.T) {
	catalog := CollectorCatalog()
	if len(catalog) < 4 {
		t.Fatalf("expected >= 4 catalog items, got %d", len(catalog))
	}
	kinds := map[CollectorKind]bool{}
	for _, item := range catalog {
		if item.ID == "" {
			t.Error("catalog item has empty ID")
		}
		if item.Kind == "" {
			t.Errorf("catalog item %s has empty Kind", item.ID)
		}
		if _, exists := kinds[item.Kind]; exists {
			t.Errorf("duplicate catalog kind: %s", item.Kind)
		}
		kinds[item.Kind] = true
	}
	if !kinds[CollectorCPUUsage] {
		t.Error("cpu_usage collector missing")
	}
	if !kinds[CollectorMemory] {
		t.Error("memory_usage collector missing")
	}
	if catalog[4].Kind != CollectorCommand {
		t.Error("command collector should be at index 4")
	}
	if !catalog[4].AllowMultiple {
		t.Error("command collector should allow multiple")
	}
}

func TestDefaultCollectorProfile(t *testing.T) {
	p := DefaultCollectorProfile("", "", "", 0)
	if p.ID != "default-linux" {
		t.Errorf("expected default-linux id, got %s", p.ID)
	}
	if p.IntervalSeconds != 15 {
		t.Errorf("expected 15s interval, got %d", p.IntervalSeconds)
	}
	if !p.Enabled {
		t.Error("profile should be enabled")
	}
	if len(p.Collectors) == 0 {
		t.Fatal("profile should have collectors")
	}
	for _, c := range p.Collectors {
		if !c.Enabled {
			t.Errorf("collector %s should be enabled by default", c.ID)
		}
	}
}

func TestNormalizeCollectorProfile(t *testing.T) {
	empty := CollectorProfile{}
	normalized := NormalizeCollectorProfile(empty, "test")
	if normalized.ID != "default-linux" {
		t.Errorf("empty id should become default-linux, got %s", normalized.ID)
	}
	if normalized.IntervalSeconds != 15 {
		t.Errorf("zero interval should become 15, got %d", normalized.IntervalSeconds)
	}
	if normalized.Collectors == nil {
		t.Error("nil collectors should become empty slice")
	}
}

func TestNodeBaseJSONRoundTrip(t *testing.T) {
	node := NodeBase{
		ID:             "node-abc123",
		PoolID:         "pool-1",
		PoolName:       "pool-one",
		Name:           "gpu-node-01",
		Room:           "DC1",
		Rack:           "A3",
		Slot:           "12",
		Enabled:        true,
		LifecycleState: "录入",
		Custom:         []NodeCustomField{{Key: "os", Value: "ubuntu"}},
	}
	data, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded NodeBase
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ID != node.ID {
		t.Errorf("ID: %s != %s", decoded.ID, node.ID)
	}
	if decoded.LifecycleState != "录入" {
		t.Errorf("LifecycleState: %s", decoded.LifecycleState)
	}
	if decoded.Custom[0].Key != "os" {
		t.Errorf("custom key: %s", decoded.Custom[0].Key)
	}
}

func TestNodeRecordJSON(t *testing.T) {
	record := NodeRecord{
		Base: NodeBase{ID: "n1", Name: "test", LifecycleState: "带外探测"},
		Health: "带外正常",
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !json.Valid(data) {
		t.Error("invalid JSON output")
	}
}

func TestMetricSampleJSON(t *testing.T) {
	sample := MetricSample{
		NodeID:      "n1",
		MetricKey:   "cpu_usage_percent",
		Scope:       "cpu0",
		Unit:        "percent",
		Value:       45.2,
		Labels:      map[string]string{"host": "gpu-01"},
		SourceLayer: "agent",
	}
	data, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded MetricSample
	json.Unmarshal(data, &decoded)
	if decoded.MetricKey != "cpu_usage_percent" {
		t.Errorf("metric key: %s", decoded.MetricKey)
	}
}

func TestRequestTypesJSON(t *testing.T) {
	tests := []any{
		TenantCreateRequest{Name: "t1", Description: "d"},
		ProjectCreateRequest{Name: "p1"},
		UserCreateRequest{Username: "u", Password: "p", DisplayName: "U"},
		RoleCreateRequest{Name: "admin"},
		NodeNetworkAllocateRequest{SubnetID: 1, SwitchName: "sw1", SwitchPort: "Gi0/5"},
		SwitchCredentialRequest{SwitchName: "sw1", MgmtIP: "10.0.0.1", SwitchOS: "ios", SSHUser: "admin", SSHPassword: "pass"},
	}
	for _, v := range tests {
		data, err := json.Marshal(v)
		if err != nil {
			t.Errorf("marshal %T: %v", v, err)
		}
		if !json.Valid(data) {
			t.Errorf("invalid JSON for %T", v)
		}
	}
}
