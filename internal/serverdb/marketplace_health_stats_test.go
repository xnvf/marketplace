package serverdb

import (
	"context"
	"testing"
)

func TestMarketplaceHealthStatsStoreMethodContract(t *testing.T) {
	var get func(*Store, context.Context) (map[string]any, error) = (*Store).GetMarketplaceHealthStats
	if get == nil {
		t.Fatalf("store marketplace health stats method missing")
	}
}
