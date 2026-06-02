package serverdb

import (
	"context"
	"strings"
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
	var listPaged func(*Store, context.Context, string, int, int, string, int, int) ([]shared.MarketplaceBillDetail, error) = (*Store).ListMarketplaceBillDetailsPaged
	var billsPaged func(*Store, context.Context, string, int, int, int, int) ([]shared.MarketplaceBill, error) = (*Store).ListMarketplaceBillsPaged
	if list == nil || billsPaged == nil {
		t.Fatalf("store bill detail method missing")
	}
	if listPaged == nil {
		t.Fatalf("store paged bill detail method missing")
	}
}

func TestMarketplaceBillDetailProfitAggregationSQL(t *testing.T) {
	query, _ := marketplaceBillDetailsSelectSQL("")
	if !strings.Contains(query, "COALESCE(SUM(u.total_revenue),0)-COALESCE(SUM(u.total_cost),0)") {
		t.Fatalf("bill detail profit should be derived from revenue-cost, query=%s", query)
	}
	if strings.Contains(query, "SUM(u.profit)") {
		t.Fatalf("bill detail profit should not trust stored profit column, query=%s", query)
	}
}

func TestMarketplaceBillDetailGroupingSQL(t *testing.T) {
	cases := []struct {
		groupBy string
		want    string
	}{
		{groupBy: "", want: "u.key_id,u.model"},
		{groupBy: "key", want: "u.key_id"},
		{groupBy: "model", want: "u.model"},
	}
	for _, tt := range cases {
		t.Run(tt.groupBy, func(t *testing.T) {
			_, groupExpr := marketplaceBillDetailsSelectSQL(tt.groupBy)
			if !strings.Contains(groupExpr, tt.want) {
				t.Fatalf("group expr for %q = %s, want contains %s", tt.groupBy, groupExpr, tt.want)
			}
		})
	}
}
