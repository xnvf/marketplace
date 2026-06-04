package serverdb

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestMarketplaceHealthStatsStoreMethodContract(t *testing.T) {
	var get func(*Store, context.Context) (map[string]any, error) = (*Store).GetMarketplaceHealthStats
	if get == nil {
		t.Fatalf("store marketplace health stats method missing")
	}
}

func TestMarketplaceModelHealthUsesTwentyFourHourWindow(t *testing.T) {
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
	if !strings.Contains(fn, "INTERVAL '24 hours'") || strings.Contains(fn, "INTERVAL '6 hours'") {
		t.Fatalf("model health must use a 24h rolling window")
	}
}
