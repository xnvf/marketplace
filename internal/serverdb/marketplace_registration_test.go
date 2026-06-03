package serverdb

import (
	"context"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceRegistrationContract(t *testing.T) {
	settings := shared.MarketplaceRegistrationSettings{RegisterEnabled: true, InviteRequired: true, DefaultBalance: 5, DefaultGroupID: "grp-basic"}
	if !settings.RegisterEnabled || !settings.InviteRequired || settings.DefaultBalance != 5 || settings.DefaultGroupID == "" {
		t.Fatalf("settings contract = %#v", settings)
	}
	invite := shared.MarketplaceInviteCode{Code: "INVITE-1", MaxUses: 1, UsedCount: 0, Enabled: true}
	if invite.Code == "" || !invite.Enabled {
		t.Fatalf("invite contract = %#v", invite)
	}
}

func TestMarketplaceRegistrationStoreMethodContract(t *testing.T) {
	var getSettings func(*Store, context.Context) (shared.MarketplaceRegistrationSettings, error) = (*Store).GetMarketplaceRegistrationSettings
	var putSettings func(*Store, context.Context, shared.MarketplaceRegistrationSettings) error = (*Store).PutMarketplaceRegistrationSettings
	var createInvite func(*Store, context.Context, shared.MarketplaceInviteCode) (shared.MarketplaceInviteCode, error) = (*Store).CreateMarketplaceInviteCode
	var useInvite func(*Store, context.Context, string) (shared.MarketplaceInviteCode, error) = (*Store).UseMarketplaceInviteCode
	var deleteInvite func(*Store, context.Context, string) error = (*Store).DeleteMarketplaceInviteCode
	if getSettings == nil || putSettings == nil || createInvite == nil || useInvite == nil || deleteInvite == nil {
		t.Fatalf("registration store contract missing")
	}
}
