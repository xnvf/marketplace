package serverdb

import (
	"context"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceUserGroupContract(t *testing.T) {
	group := shared.MarketplaceUserGroup{ID: "grp", Name: "Pro", PriceRatio: 1.2, ModelAllowlist: []string{"gpt-4o"}, ChannelAllowlist: []string{"ch-1"}, RateLimitPerMin: 60, TPM: 100000, DefaultBalance: 10, Enabled: true}
	if group.PriceRatio != 1.2 || group.DefaultBalance != 10 || len(group.ModelAllowlist) != 1 || len(group.ChannelAllowlist) != 1 {
		t.Fatalf("group contract = %#v", group)
	}
}

func TestMarketplaceUserGroupStoreMethodContract(t *testing.T) {
	var list func(*Store, context.Context) ([]shared.MarketplaceUserGroup, error) = (*Store).ListMarketplaceUserGroups
	var create func(*Store, context.Context, shared.MarketplaceUserGroup) (shared.MarketplaceUserGroup, error) = (*Store).CreateMarketplaceUserGroup
	var update func(*Store, context.Context, shared.MarketplaceUserGroup) error = (*Store).UpdateMarketplaceUserGroup
	var get func(*Store, context.Context, string) (shared.MarketplaceUserGroup, error) = (*Store).GetMarketplaceUserGroup
	if list == nil || create == nil || update == nil || get == nil {
		t.Fatalf("store user group method contract missing")
	}
}
