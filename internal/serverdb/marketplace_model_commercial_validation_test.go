package serverdb

import (
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceModelCommercialValuesRejectNegative(t *testing.T) {
	base := shared.MarketplaceModel{Name: "gpt-test", DisplayName: "GPT Test", Enabled: true}
	cases := []struct {
		name  string
		model shared.MarketplaceModel
	}{
		{name: "price per 1k", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.PricePer1K = -0.01 })},
		{name: "input price", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.InputPricePer1K = -0.01 })},
		{name: "cache write price", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.CacheWritePricePer1K = -0.01 })},
		{name: "cache read price", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.CacheReadPricePer1K = -0.01 })},
		{name: "output price", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.OutputPricePer1K = -0.01 })},
		{name: "input cost", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.InputCostPer1K = -0.01 })},
		{name: "cache write cost", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.CacheWriteCostPer1K = -0.01 })},
		{name: "cache read cost", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.CacheReadCostPer1K = -0.01 })},
		{name: "output cost", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.OutputCostPer1K = -0.01 })},
		{name: "unit price", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.UnitPrice = -0.01 })},
		{name: "unit cost", model: withMarketplaceModelFloat(base, func(m *shared.MarketplaceModel) { m.UnitCost = -0.01 })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateMarketplaceModelCommercialValues(tc.model); err == nil {
				t.Fatalf("expected negative %s to be rejected", tc.name)
			}
		})
	}
	if err := validateMarketplaceModelCommercialValues(base); err != nil {
		t.Fatalf("expected non-negative commercial values to pass: %v", err)
	}
}

func TestMarketplaceModelBatchCommercialValuesRejectNegative(t *testing.T) {
	negative := -0.01
	zero := 0.0
	cases := []struct {
		name  string
		patch shared.MarketplaceModelBatchUpdate
	}{
		{name: "input price", patch: shared.MarketplaceModelBatchUpdate{InputPricePer1K: &negative}},
		{name: "cache write price", patch: shared.MarketplaceModelBatchUpdate{CacheWritePricePer1K: &negative}},
		{name: "cache read price", patch: shared.MarketplaceModelBatchUpdate{CacheReadPricePer1K: &negative}},
		{name: "output price", patch: shared.MarketplaceModelBatchUpdate{OutputPricePer1K: &negative}},
		{name: "input cost", patch: shared.MarketplaceModelBatchUpdate{InputCostPer1K: &negative}},
		{name: "cache write cost", patch: shared.MarketplaceModelBatchUpdate{CacheWriteCostPer1K: &negative}},
		{name: "cache read cost", patch: shared.MarketplaceModelBatchUpdate{CacheReadCostPer1K: &negative}},
		{name: "output cost", patch: shared.MarketplaceModelBatchUpdate{OutputCostPer1K: &negative}},
		{name: "unit price", patch: shared.MarketplaceModelBatchUpdate{UnitPrice: &negative}},
		{name: "unit cost", patch: shared.MarketplaceModelBatchUpdate{UnitCost: &negative}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateMarketplaceModelBatchCommercialValues(tc.patch); err == nil {
				t.Fatalf("expected negative %s to be rejected", tc.name)
			}
		})
	}
	if err := validateMarketplaceModelBatchCommercialValues(shared.MarketplaceModelBatchUpdate{InputPricePer1K: &zero, UnitPrice: &zero}); err != nil {
		t.Fatalf("expected zero batch commercial values to pass: %v", err)
	}
}

func withMarketplaceModelFloat(m shared.MarketplaceModel, mutate func(*shared.MarketplaceModel)) shared.MarketplaceModel {
	mutate(&m)
	return m
}

func TestMergeMarketplaceImportedModelIgnoresLegacyCacheWriteCommercialConfig(t *testing.T) {
	existing := shared.MarketplaceModel{
		ID:                   "mktm-existing",
		Name:                 "gpt-legacy",
		DisplayName:          "GPT Legacy",
		VisibilityScope:      "private",
		BillingUnit:          "request",
		CacheWritePricePer1K: 0.01,
		CacheWriteCostPer1K:  0.02,
		Enabled:              true,
	}
	incoming := shared.MarketplaceModel{
		Name:            "gpt-legacy",
		DisplayName:     "GPT Legacy",
		VisibilityScope: "public",
		BillingUnit:     "token",
		Enabled:         true,
	}

	merged := mergeMarketplaceImportedModel(existing, incoming)
	if merged.VisibilityScope != "public" || merged.BillingUnit != "token" {
		t.Fatalf("legacy cache-write-only config should not preserve commercial visibility/billing, got scope=%q unit=%q", merged.VisibilityScope, merged.BillingUnit)
	}
	if merged.CacheWritePricePer1K != 0 || merged.CacheWriteCostPer1K != 0 {
		t.Fatalf("legacy cache-write pricing should be zeroed, got price=%f cost=%f", merged.CacheWritePricePer1K, merged.CacheWriteCostPer1K)
	}
}
