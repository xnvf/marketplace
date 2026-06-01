package control

import "testing"

func TestAIServiceKeyIDFromPathParts(t *testing.T) {
	keyID, ok := aiServiceKeyIDFromPathParts([]string{"svc-1", "keys", "svc-key-1"})
	if !ok || keyID != "svc-key-1" {
		t.Fatalf("keyID = %q, ok = %v", keyID, ok)
	}
}

func TestAIServiceKeyIDFromPathPartsRejectsCollection(t *testing.T) {
	keyID, ok := aiServiceKeyIDFromPathParts([]string{"svc-1", "keys"})
	if ok || keyID != "" {
		t.Fatalf("keyID = %q, ok = %v", keyID, ok)
	}
}
