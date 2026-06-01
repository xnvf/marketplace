package control

import "strings"

func aiServiceKeyIDFromPathParts(parts []string) (string, bool) {
	if len(parts) != 3 || strings.TrimSpace(parts[1]) != "keys" {
		return "", false
	}
	keyID := strings.TrimSpace(parts[2])
	if keyID == "" {
		return "", false
	}
	return keyID, true
}
