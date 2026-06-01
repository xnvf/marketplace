package control

import "testing"

func TestAIQuotaAllowsWhenNoQuotaConfigured(t *testing.T) {
	if ok := aiTokenQuotaAllows(0, 1000); !ok {
		t.Fatalf("expected no quota to allow")
	}
}

func TestAIQuotaAllowsUntilUsedReachesQuota(t *testing.T) {
	if ok := aiTokenQuotaAllows(1000, 999); !ok {
		t.Fatalf("expected quota to allow while used is below quota")
	}
	if ok := aiTokenQuotaAllows(1000, 1000); ok {
		t.Fatalf("expected quota to block when used reaches quota")
	}
}
