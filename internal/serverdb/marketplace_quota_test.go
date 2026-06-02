package serverdb

import (
	"strings"
	"testing"
)

func TestMarketplaceQuotaAllows(t *testing.T) {
	if !marketplaceQuotaAllows(100, 90, true, 10) {
		t.Fatalf("quota should allow exact remaining tokens")
	}
	if marketplaceQuotaAllows(100, 90, true, 11) {
		t.Fatalf("quota should block overspend before upstream dispatch")
	}
	if marketplaceQuotaAllows(100, 0, false, 1) {
		t.Fatalf("disabled quota should block")
	}
	if !marketplaceQuotaAllows(0, 999, true, 1000) {
		t.Fatalf("zero limit should mean unlimited when quota is enabled")
	}
}

func TestMarketplaceQuotaDeductConditionTreatsZeroLimitAsUnlimited(t *testing.T) {
	condition := marketplaceQuotaDeductConditionSQL()
	if !containsAll(condition, "token_limit<=0", "token_used+$1<=token_limit", "enabled=true") {
		t.Fatalf("deduct condition does not match quota semantics: %s", condition)
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
