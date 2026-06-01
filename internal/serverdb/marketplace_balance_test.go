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
	if adjust == nil || deduct == nil || list == nil {
		t.Fatalf("store balance method contract missing")
	}
}
