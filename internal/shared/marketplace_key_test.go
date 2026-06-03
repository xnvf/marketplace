package shared

import "testing"

func TestMarketplaceKeyMoneyQuotaContract(t *testing.T) {
	key := MarketplaceKey{MoneyQuota: 10, MoneyUsed: 3.25}
	if key.MoneyQuota != 10 || key.MoneyUsed != 3.25 {
		t.Fatalf("money quota fields not preserved: %#v", key)
	}
}
