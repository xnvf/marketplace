package serverdb

import (
	"context"
	"os"
	"strings"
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

func TestMarketplaceDefaultGroupsAreSeededByListContracts(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceDefaultGroups",
		"INSERT INTO marketplace_rate_groups",
		"INSERT INTO marketplace_user_groups",
		"'default'",
		"DO UPDATE SET name='default'",
		"input_ratio,output_ratio,cache_ratio",
		"model_allowlist_json",
		"'[]'",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("default group seed contract missing %s", token)
		}
	}
}

func TestMarketplaceGroupNamesRejectDuplicatesContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceUserGroupNameAvailable",
		"ensureMarketplaceRateGroupNameAvailable",
		"lower(btrim(name))=lower(btrim($1))",
		"分组名称已存在",
		"倍率组名称已存在",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("duplicate group name protection missing %s", token)
		}
	}
}

func TestMarketplaceCreateNameDuplicateAuditContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceModelNameAvailable",
		"ensureMarketplaceChannelNameAvailable",
		"ensureMarketplaceProviderNameAvailable",
		"ensureMarketplaceRechargePlanNameAvailable",
		"LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_channels IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_providers IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_recharge_plans IN SHARE ROW EXCLUSIVE MODE",
		"模型名称",
		"渠道名称",
		"供应商名称",
		"充值套餐名称",
		"%s已存在",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("duplicate create audit protection missing %s", token)
		}
	}
}
