package handlers

import (
	json "encoding/json/v2"
	"strings"
)

// usageComboFromMeta reads the combo name recorded in usageHistory.meta.
// Empty means the row was served by a direct model, not a combo.
func usageComboFromMeta(meta string) string {
	meta = strings.TrimSpace(meta)
	if meta == "" {
		return ""
	}
	var parsed struct {
		Combo string `json:"combo"`
	}
	if err := json.Unmarshal([]byte(meta), &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Combo)
}
