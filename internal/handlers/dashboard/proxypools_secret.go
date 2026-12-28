package dashboard

import (
	"net/url"
	"strings"
)

// hiddenURLPassword stands in for a proxy password. It is what url.Redacted
// writes.
const hiddenURLPassword = "xxxxx"

func hideURLPassword(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	return u.Redacted()
}

// restoreURLPassword puts the stored password back into a URL that came back
// with the placeholder. The scheme, user and host must be unchanged: otherwise a
// dashboard session could learn the password by pointing the pool at its own
// server.
func restoreURLPassword(submitted, stored string) string {
	next, err := url.Parse(submitted)
	if err != nil || next.User == nil {
		return submitted
	}
	if password, _ := next.User.Password(); password != hiddenURLPassword {
		return submitted
	}
	current, err := url.Parse(stored)
	if err != nil || current.User == nil || current.Scheme != next.Scheme ||
		current.Host != next.Host || current.User.Username() != next.User.Username() {
		return submitted
	}
	next.User = current.User
	return next.String()
}

// hidePoolPassword removes the password from every field of a pool that can
// carry it. A failed probe may have copied the URL into lastError.
func hidePoolPassword(pool map[string]any) {
	hide := func(raw string) string {
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if password, _ := u.User.Password(); password != "" {
				if msg, ok := pool["lastError"].(string); ok {
					pool["lastError"] = strings.ReplaceAll(msg, password, hiddenURLPassword)
				}
			}
		}
		return hideURLPassword(raw)
	}
	if raw, ok := pool["proxyUrl"].(string); ok {
		pool["proxyUrl"] = hide(raw)
	}
	if urls, ok := pool["urls"].([]any); ok {
		for i := range urls {
			if raw, ok := urls[i].(string); ok {
				urls[i] = hide(raw)
			}
		}
	}
}

// restorePoolPassword completes a pool from a backup that was taken without
// passwords.
func restorePoolPassword(pool, live map[string]any) {
	var stored []string
	if raw, ok := live["proxyUrl"].(string); ok {
		stored = append(stored, raw)
	}
	if urls, ok := live["urls"].([]any); ok {
		for _, item := range urls {
			if raw, ok := item.(string); ok {
				stored = append(stored, raw)
			}
		}
	}
	restore := func(raw string) string {
		for _, candidate := range stored {
			if restored := restoreURLPassword(raw, candidate); restored != raw {
				return restored
			}
		}
		return raw
	}
	if raw, ok := pool["proxyUrl"].(string); ok {
		pool["proxyUrl"] = restore(raw)
	}
	if urls, ok := pool["urls"].([]any); ok {
		for i := range urls {
			if raw, ok := urls[i].(string); ok {
				urls[i] = restore(raw)
			}
		}
	}
}
