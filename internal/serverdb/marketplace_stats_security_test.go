package serverdb

import (
	"os"
	"strings"
	"testing"
)

func TestMarketplaceScopedStatsChannelStatsAreAdminOnly(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	fn := extractFunctionForStatsSecurityTest(string(body), "func (s *Store) GetMarketplaceScopedStats(")
	if fn == "" {
		t.Fatal("GetMarketplaceScopedStats missing")
	}
	for _, marker := range []string{`stats["channel_health"]`, `stats["top_channels_24h"]`} {
		if !markerInsideIsAdminBlock(fn, marker) {
			t.Fatalf("%s must only be populated for admin-scoped stats", marker)
		}
	}
}

func extractFunctionForStatsSecurityTest(src, signature string) string {
	start := strings.Index(src, signature)
	if start < 0 {
		return ""
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	return fn
}

func markerInsideIsAdminBlock(fn, marker string) bool {
	pos := strings.Index(fn, marker)
	if pos < 0 {
		return false
	}
	start := strings.LastIndex(fn[:pos], "if isAdmin {")
	if start < 0 {
		return false
	}
	depth := 0
	for _, r := range fn[start:pos] {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return depth > 0
}
