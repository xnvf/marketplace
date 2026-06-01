package serverdb

import "testing"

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
