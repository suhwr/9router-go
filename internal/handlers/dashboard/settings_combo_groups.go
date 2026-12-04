package dashboard

import (
	"fmt"
	"strings"
)

var reservedComboGroupSlugs = map[string]bool{
	"all":       true,
	"ungrouped": true,
	"new":       true,
}

// applyComboGroupsUpdate normalizes comboGroups and comboUngroupedOrder in place
// before writing settings, guaranteeing unique non-reserved URL slugs and
// single-group membership per combo name.
func applyComboGroupsUpdate(updates map[string]any) {
	normalizeComboGroupList(updates)
	normalizeComboUngroupedOrder(updates)
}

func normalizeComboGroupList(updates map[string]any) {
	raw, ok := updates["comboGroups"]
	if !ok || raw == nil {
		return
	}
	items, ok := raw.([]any)
	if !ok {
		delete(updates, "comboGroups")
		return
	}

	seenSlugs := make(map[string]bool, len(items))
	seenCombos := make(map[string]bool)
	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		rawSlug, _ := m["slug"].(string)
		slug := sanitizeComboGroupSlug(rawSlug)
		if slug == "" {
			slug = sanitizeComboGroupSlug(name)
		}
		if slug == "" || reservedComboGroupSlugs[slug] {
			slug = "group"
		}
		baseSlug := slug
		for suffix := 2; seenSlugs[slug] || reservedComboGroupSlugs[slug]; suffix++ {
			slug = fmt.Sprintf("%s-%d", baseSlug, suffix)
		}
		seenSlugs[slug] = true

		desc, _ := m["description"].(string)
		desc = strings.TrimSpace(desc)

		var comboNames []string
		if rawNames, ok := m["comboNames"].([]any); ok {
			comboNames = make([]string, 0, len(rawNames))
			for _, rn := range rawNames {
				cn, ok := rn.(string)
				if !ok {
					continue
				}
				cn = strings.TrimSpace(cn)
				if cn == "" || seenCombos[cn] {
					continue
				}
				seenCombos[cn] = true
				comboNames = append(comboNames, cn)
			}
		}

		entry := map[string]any{
			"slug":       slug,
			"name":       name,
			"comboNames": comboNames,
		}
		if desc != "" {
			entry["description"] = desc
		}
		out = append(out, entry)
	}

	updates["comboGroups"] = out
}

func normalizeComboUngroupedOrder(updates map[string]any) {
	raw, ok := updates["comboUngroupedOrder"]
	if !ok || raw == nil {
		return
	}
	items, ok := raw.([]any)
	if !ok {
		delete(updates, "comboUngroupedOrder")
		return
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		cn, ok := item.(string)
		if !ok {
			continue
		}
		cn = strings.TrimSpace(cn)
		if cn == "" || seen[cn] {
			continue
		}
		seen[cn] = true
		out = append(out, cn)
	}
	updates["comboUngroupedOrder"] = out
}

func sanitizeComboGroupSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	lastDash := true
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
