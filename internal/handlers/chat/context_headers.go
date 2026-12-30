package chat

import (
	"context"
	"net/http"
	"strconv"

	"9router/proxy/internal/middleware"
	"9router/proxy/internal/providers"
)

type contextBudget struct {
	// window is the total context the served model offers, in tokens.
	window int
	// maxOutput is the output allowance of the served model, in tokens.
	maxOutput int
	// input is the input the request carries, in tokens.
	input int
}

func (b contextBudget) maxInput() int {
	if b.maxOutput <= 0 || b.maxOutput >= b.window {
		return b.window
	}
	return b.window - b.maxOutput
}

func (b contextBudget) remainingInput() int {
	if room := b.maxInput() - b.input; room > 0 {
		return room
	}
	return 0
}

func resolveContextBudget(ctx context.Context, provider, model string, body []byte) contextBudget {
	caps := providers.GetCapabilitiesDetailForModel(provider, model)
	limit := 0
	if key := middleware.AuthenticatedApiKeyFromContext(ctx); key != nil && key.ContextLimit != nil {
		limit = *key.ContextLimit
	}
	window, _, maxOutput := contextAllowance(limit, caps.ContextWindow, caps.MaxOutput, 0)
	return contextBudget{
		window:    window,
		maxOutput: maxOutput,
		input:     middleware.EstimatePromptTokens(body),
	}
}

// injectContextHeaders writes the context budget of the request being served.
//
// The output allowance is reported whole: the headers are written before the
// upstream answers, so no output token has been produced yet.
func injectContextHeaders(w http.ResponseWriter, budget contextBudget) {
	if budget.window <= 0 {
		return
	}
	h := w.Header()
	// Pack all header value slices into one backing array and assign canonical
	// keys directly to avoid 6x MIMEHeader.Set canonicalization and slice allocs.
	var vals [6]string
	vals[0] = strconv.Itoa(budget.window)
	vals[1] = strconv.Itoa(budget.maxInput())
	vals[2] = strconv.Itoa(budget.input)
	vals[3] = strconv.Itoa(budget.remainingInput())
	h["X-9router-Context-Window"] = vals[0:1:1]
	h["X-9router-Max-Input-Tokens"] = vals[1:2:2]
	h["X-9router-Input-Tokens"] = vals[2:3:3]
	h["X-9router-Remaining-Input-Tokens"] = vals[3:4:4]
	if budget.maxOutput > 0 {
		outStr := strconv.Itoa(budget.maxOutput)
		vals[4] = outStr
		vals[5] = outStr
		h["X-9router-Max-Output-Tokens"] = vals[4:5:5]
		h["X-9router-Remaining-Output-Tokens"] = vals[5:6:6]
	}
}

func clearContextHeaders(w http.ResponseWriter) {
	if w == nil {
		return
	}
	h := w.Header()
	delete(h, "X-9router-Context-Window")
	delete(h, "X-9router-Max-Input-Tokens")
	delete(h, "X-9router-Max-Output-Tokens")
	delete(h, "X-9router-Input-Tokens")
	delete(h, "X-9router-Remaining-Input-Tokens")
	delete(h, "X-9router-Remaining-Output-Tokens")
}
