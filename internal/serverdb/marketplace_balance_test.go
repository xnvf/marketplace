package serverdb

import (
	"context"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceUserBalanceContract(t *testing.T) {
	user := shared.MarketplaceUser{ID: "u-1", Balance: 12.5, TotalRecharged: 20, TotalSpent: 7.5}
	if user.Balance != 12.5 || user.TotalRecharged != 20 || user.TotalSpent != 7.5 {
		t.Fatalf("balance fields not preserved: %#v", user)
	}

	tx := shared.MarketplaceBalanceTransaction{UserID: user.ID, Amount: -1.25, BalanceAfter: 11.25, Kind: "deduct", Description: "chat completion"}
	if tx.UserID != user.ID || tx.Kind != "deduct" || tx.BalanceAfter != 11.25 {
		t.Fatalf("transaction contract = %#v", tx)
	}
}

func TestMarketplaceBalanceStoreMethodContract(t *testing.T) {
	var adjust func(*Store, context.Context, string, float64, string, string, string) (shared.MarketplaceBalanceTransaction, error) = (*Store).AdjustMarketplaceUserBalance
	var deduct func(*Store, context.Context, string, float64, string, string) (shared.MarketplaceBalanceTransaction, error) = (*Store).DeductMarketplaceUserBalance
	var list func(*Store, context.Context, string, int) ([]shared.MarketplaceBalanceTransaction, error) = (*Store).ListMarketplaceBalanceTransactions
	var listPaged func(*Store, context.Context, string, int, int) ([]shared.MarketplaceBalanceTransaction, error) = (*Store).ListMarketplaceBalanceTransactionsPaged
	var incKeyMoney func(*Store, context.Context, string, float64) error = (*Store).IncrementMarketplaceKeyMoneyUsed
	if adjust == nil || deduct == nil || list == nil || listPaged == nil || incKeyMoney == nil {
		t.Fatalf("store balance method contract missing")
	}
}

func TestMarketplaceBalanceTotalDeltasDoNotTreatRefundAsRecharge(t *testing.T) {
	cases := []struct {
		name         string
		kind         string
		amount       float64
		wantRecharge float64
		wantSpent    float64
	}{
		{name: "manual recharge", kind: "recharge", amount: 100, wantRecharge: 100},
		{name: "admin positive adjust", kind: "admin_adjust", amount: 100, wantRecharge: 100},
		{name: "redeem credit", kind: "redeem", amount: 20, wantRecharge: 20},
		{name: "plain positive adjust", kind: "adjust", amount: 5, wantRecharge: 5},
		{name: "precharge refund", kind: "refund", amount: 0.37, wantRecharge: 0, wantSpent: -0.37},
		{name: "settlement refund", kind: "settle_refund", amount: 0.12, wantRecharge: 0, wantSpent: -0.12},
		{name: "negative adjust is spend", kind: "adjust", amount: -1.5, wantSpent: 1.5},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			recharge, spent := marketplaceBalanceTotalDeltas(tt.kind, tt.amount)
			if recharge != tt.wantRecharge || spent != tt.wantSpent {
				t.Fatalf("deltas = recharge %.4f spent %.4f, want %.4f %.4f", recharge, spent, tt.wantRecharge, tt.wantSpent)
			}
		})
	}
}
