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

func TestMarketplaceOrphanModelsAfterChannelDelete(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "gpt-5.5", DisplayName: "GPT 5.5", UpstreamModelName: "MiniMax-M2.7", Aliases: []string{"chat-alias"}},
		{Name: "shared", UpstreamModelName: "shared"},
		{Name: "manual", UpstreamModelName: "manual"},
	}
	deleted := shared.MarketplaceChannel{ModelsJSON: `["MiniMax-M2.7","shared"]`, ModelMappingJSON: `{"gpt-5.5":"MiniMax-M2.7"}`}
	remaining := []shared.MarketplaceChannel{{ModelsJSON: `["shared"]`, ModelMappingJSON: `{}`}}

	orphaned := marketplaceOrphanedModelsAfterChannelDelete(models, deleted, remaining)
	if len(orphaned) != 1 || orphaned[0].Name != "gpt-5.5" {
		t.Fatalf("orphaned models = %#v", orphaned)
	}
}

func TestMarketplaceOrphanModelsAfterChannelUpdate(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "gpt-5.5", DisplayName: "GPT 5.5", UpstreamModelName: "MiniMax-M2.7", Aliases: []string{"chat-alias"}},
		{Name: "shared", UpstreamModelName: "shared"},
		{Name: "kept", UpstreamModelName: "kept"},
	}
	before := shared.MarketplaceChannel{ModelsJSON: `["MiniMax-M2.7","shared","kept"]`, ModelMappingJSON: `{"gpt-5.5":"MiniMax-M2.7"}`}
	after := shared.MarketplaceChannel{ModelsJSON: `["shared","kept"]`, ModelMappingJSON: `{}`}
	remaining := []shared.MarketplaceChannel{{ModelsJSON: `["shared"]`, ModelMappingJSON: `{}`}}

	orphaned := marketplaceOrphanedModelsAfterChannelUpdate(models, before, after, remaining)
	if len(orphaned) != 1 || orphaned[0].Name != "gpt-5.5" {
		t.Fatalf("orphaned models = %#v", orphaned)
	}
}

func TestMarketplaceModelReferenceCleanup(t *testing.T) {
	model := shared.MarketplaceModel{Name: "gpt-5.5", DisplayName: "GPT 5.5", UpstreamModelName: "MiniMax-M2.7", Aliases: []string{"chat-alias"}}
	refs := marketplaceModelReferenceNames(model)
	for _, want := range []string{"gpt-5.5", "GPT 5.5", "MiniMax-M2.7", "chat-alias"} {
		if !stringListContainsFold(refs, want) {
			t.Fatalf("refs missing %s: %#v", want, refs)
		}
	}
	cleaned := marketplaceCleanStringAllowlist([]string{"gpt-5.5", "keep", "minimax-m2.7", "CHAT-ALIAS"}, refs)
	if len(cleaned) != 1 || cleaned[0] != "keep" {
		t.Fatalf("cleaned allowlist = %#v", cleaned)
	}
}

func TestMarketplaceStartupRepairSelectsOnlyChannelImportedOrphans(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "stale-api", CapabilityTags: []string{"api", "openai"}, Enabled: true},
		{Name: "manual", Enabled: true},
		{Name: "provider-backed", ProviderID: "mktp-openai", CapabilityTags: []string{"api"}, Enabled: true},
		{Name: "served", CapabilityTags: []string{"api"}, Enabled: true},
	}
	channels := []shared.MarketplaceChannel{{ModelsJSON: `["served"]`}}
	orphaned := marketplaceRepairableOrphanModels(models, channels)
	if len(orphaned) != 1 || orphaned[0].Name != "stale-api" {
		t.Fatalf("repairable orphan models = %#v", orphaned)
	}
}

func TestListMarketplaceAbilityChannelsStoreMethodContract(t *testing.T) {
	var listFn func(*Store, context.Context, string, string) ([]shared.MarketplaceChannel, error) = (*Store).ListMarketplaceAbilityChannels
	if listFn == nil {
		t.Fatalf("store marketplace ability channel list method missing")
	}
}
