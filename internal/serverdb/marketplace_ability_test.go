package serverdb

import (
	"context"
	"reflect"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceAbilityStoreMethodContracts(t *testing.T) {
	var syncFn func(*Store, context.Context) error = (*Store).SyncMarketplaceAbilities
	if syncFn == nil {
		t.Fatalf("store marketplace ability sync method missing")
	}
	if err := syncFn(&Store{}, context.Background()); err != nil {
		t.Fatalf("nil store ability sync should be a no-op: %v", err)
	}
}

func TestMarketplaceAbilityTagsForModel(t *testing.T) {
	tags := marketplaceAbilityTagsForModel(shared.MarketplaceModel{Type: "LLM", CapabilityTags: []string{"chat", "stream"}, SupportsVision: true, SupportsFunctionCall: true, SupportsJSONMode: true, SupportsStream: true})
	want := []string{"chat", "stream", "llm", "vision", "function_call", "json_mode"}
	if !reflect.DeepEqual(tags, want) {
		t.Fatalf("tags = %#v, want %#v", tags, want)
	}
}

func TestMarketplaceChannelServesStoreModel(t *testing.T) {
	model := shared.MarketplaceModel{Name: "gpt-4", DisplayName: "GPT 4", UpstreamModelName: "gpt-4-turbo", Aliases: []string{"chat-pro"}}
	if !marketplaceChannelServesStoreModel(`["gpt-4-turbo"]`, `{}`, model) {
		t.Fatalf("expected direct upstream model match")
	}
	if marketplaceChannelServesStoreModel(`[]`, `{"gpt-4":"upstream-real"}`, model) {
		t.Fatalf("empty channel model list should not build ability only from mapping key")
	}
	if !marketplaceChannelServesStoreModel(`["chat-pro"]`, `{}`, model) {
		t.Fatalf("expected alias match")
	}
	if !marketplaceChannelServesStoreModel(`["upstream-real"]`, `{"gpt-4":"mapped-alias","mapped-alias":"upstream-real"}`, model) {
		t.Fatalf("expected chained mapping match")
	}
	if marketplaceChannelServesStoreModel(`["claude"]`, `{}`, model) {
		t.Fatalf("unexpected unrelated model match")
	}
}

func TestListMarketplaceAbilityChannelsStoreMethodContract(t *testing.T) {
	var listFn func(*Store, context.Context, string, string) ([]shared.MarketplaceChannel, error) = (*Store).ListMarketplaceAbilityChannels
	if listFn == nil {
		t.Fatalf("store marketplace ability channel list method missing")
	}
}
