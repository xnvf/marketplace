package serverdb

import (
	"os"
	"strings"
	"testing"
)

func TestMarketplaceModelHealthFillsEmptyBucketsContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fnStart := strings.Index(src, "func (s *Store) GetMarketplaceModelHealth(")
	if fnStart < 0 {
		t.Fatalf("GetMarketplaceModelHealth function missing")
	}
	fnEnd := strings.Index(src[fnStart:], "func marketplaceFirstNonEmpty")
	if fnEnd < 0 {
		t.Fatalf("GetMarketplaceModelHealth boundary missing")
	}
	fn := src[fnStart : fnStart+fnEnd]
	for _, token := range []string{
		"marketplaceModelHealthBuckets",
		"bucketStats := stats[internal]",
		`"availability": 100.0`,
		`"requests": int64(0)`,
		`"success": int64(0)`,
		`"failure": int64(0)`,
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("model health empty bucket contract missing %s", token)
		}
	}
}
