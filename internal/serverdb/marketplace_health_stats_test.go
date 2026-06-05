package serverdb

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMarketplaceHealthStatsStoreMethodContract(t *testing.T) {
	var get func(*Store, context.Context) (map[string]any, error) = (*Store).GetMarketplaceHealthStats
	if get == nil {
		t.Fatalf("store marketplace health stats method missing")
	}
}

func TestMarketplaceModelHealthUsesCompactThreeHourWindow(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fnStart := strings.Index(src, "func (s *Store) GetMarketplaceModelHealth(")
	if fnStart < 0 {
		t.Fatalf("GetMarketplaceModelHealth function missing")
	}
	fn := src[fnStart:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{"INTERVAL '3 hours'", "% 10", "marketplaceModelHealthBuckets(time.Now().UTC(), 18, 10*time.Minute)"} {
		if !strings.Contains(fn, token) {
			t.Fatalf("model health compact window contract missing %s", token)
		}
	}
	if strings.Contains(fn, "INTERVAL '24 hours'") || strings.Contains(fn, "INTERVAL '6 hours'") {
		t.Fatalf("model health must not use oversized rolling windows")
	}
}

func TestStoreCompactPermanentRetentionIsNoop(t *testing.T) {
	store := &Store{}
	if err := store.Compact(context.Background(), 0); err != nil {
		t.Fatalf("zero retention should keep metrics permanently: %v", err)
	}
	if err := store.Compact(context.Background(), -time.Hour); err != nil {
		t.Fatalf("negative retention should keep metrics permanently: %v", err)
	}
}

func TestStoreCompactOnlyTouchesRuntimeMetricSamples(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fnStart := strings.Index(src, "func (s *Store) Compact(")
	if fnStart < 0 {
		t.Fatalf("Compact function missing")
	}
	fn := src[fnStart:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	if !strings.Contains(fn, "metric_samples") {
		t.Fatalf("Compact should only clean runtime metric samples")
	}
	for _, forbidden := range []string{"marketplace_request_logs", "marketplace_usage", "marketplace_balance_transactions", "marketplace_recharge_orders", "marketplace_bills"} {
		if strings.Contains(fn, forbidden) {
			t.Fatalf("Compact must not delete commercial data table %s", forbidden)
		}
	}
}
