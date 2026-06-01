package serverdb

import (
	"context"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceBillDetailContract(t *testing.T) {
	item := shared.MarketplaceBillDetail{Date: "2026-05-28", UserID: "u-1", Model: "gpt-4o", ChannelID: "ch-1", KeyID: "k-1", Requests: 1, TotalTokens: 100, TotalCost: 0.01, TotalRevenue: 0.03, Profit: 0.02}
	if item.Date == "" || item.Profit-(item.TotalRevenue-item.TotalCost) > 0.0000001 || (item.TotalRevenue-item.TotalCost)-item.Profit > 0.0000001 {
		t.Fatalf("detail contract = %#v", item)
	}
}

func TestMarketplaceBillDetailStoreMethodContract(t *testing.T) {
	var list func(*Store, context.Context, string, int, int) ([]shared.MarketplaceBillDetail, error) = (*Store).ListMarketplaceBillDetails
	if list == nil {
		t.Fatalf("store bill detail method missing")
	}
}
