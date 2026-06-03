package serverdb

import (
	"context"
	"strings"
	"testing"
	"time"

	"marketplace/internal/shared"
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

func TestMarketplaceQuotaReservationStoreMethodContract(t *testing.T) {
	var reserve func(*Store, context.Context, string, string, int) (bool, error) = (*Store).ReserveMarketplaceQuota
	var release func(*Store, context.Context, string, string, int) error = (*Store).ReleaseMarketplaceQuotaReservation
	var settle func(*Store, context.Context, string, string, int, int) (bool, error) = (*Store).SettleMarketplaceQuotaReservation
	if reserve == nil || release == nil || settle == nil {
		t.Fatalf("store quota reservation method contract missing")
	}
	_ = shared.MarketplaceQuota{}
}

func TestMarketplaceQuotaDeltaConditions(t *testing.T) {
	positive := marketplaceQuotaPositiveDeltaConditionSQL()
	if !containsAll(positive, "enabled=true", "token_limit<=0", "token_used+$1<=token_limit") {
		t.Fatalf("positive delta condition does not protect quota: %s", positive)
	}
	negative := marketplaceQuotaReleaseExpressionSQL()
	if !containsAll(negative, "GREATEST", "token_used-$1", "0") {
		t.Fatalf("release expression can underflow quota usage: %s", negative)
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

func TestMarketplaceRateLimitStoreMethodContract(t *testing.T) {
	var reserve func(*Store, context.Context, string, int, time.Time) (bool, error) = (*Store).ReserveMarketplaceRateLimit
	var cleanup func(*Store, context.Context, time.Time) error = (*Store).CleanupMarketplaceRateWindows
	if reserve == nil || cleanup == nil {
		t.Fatalf("store rate limit method contract missing")
	}
	if got := MarketplaceRateWindowScope(" key ", " mktk-1 "); got != "key:mktk-1" {
		t.Fatalf("scope = %q", got)
	}
	if got := MarketplaceRateWindowScope("", "mktk-1"); got != "" {
		t.Fatalf("empty kind scope = %q", got)
	}
}

func TestMarketplaceRateWindowStartTruncatesToMinute(t *testing.T) {
	now := time.Date(2026, 6, 3, 9, 8, 7, 654321000, time.FixedZone("CST", 8*3600))
	got := marketplaceRateWindowStart(now)
	want := time.Date(2026, 6, 3, 1, 8, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("window = %s, want %s", got, want)
	}
}
