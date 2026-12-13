package chat

import (
	"context"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/handlerutil"
)

// Conversation affinity keeps every turn of one conversation on the combo
// member and the account that served it, so the upstream's prompt cache for
// the conversation's prefix is read back instead of rebuilt on another
// member. A prefix cache lives with one upstream model (and usually one
// account): rotating a conversation's turns across members pays the full
// prompt again on every switch.
//
// The identity is the explicit session the client sent (header or Claude
// metadata) and, absent one, conversationFingerprint. The derived identity
// rides its own context slot rather than the session slot: the session slot
// also scopes the per-model rate limiter, and a per-conversation scope there
// would let one key multiply its budget by opening conversations.

type affinityConversationKey struct{}

// conversationAffinityOn reports whether the operator left conversation
// affinity on (the default). A request with no settings row keeps it on.
func (h *ChatHandler) conversationAffinityOn(ctx context.Context) bool {
	settings := h.settingsForRequest(ctx)
	return settings == nil || settings.ConversationAffinity
}

// withConversationAffinity derives the conversation identity once per request
// when the client sent no session of its own.
func (h *ChatHandler) withConversationAffinity(ctx context.Context, body []byte) context.Context {
	if ctx == nil || handlerutil.GetSessionID(ctx) != "" || !h.conversationAffinityOn(ctx) {
		return ctx
	}
	if fp := conversationFingerprint(body); fp != "" {
		return context.WithValue(ctx, affinityConversationKey{}, "conv:"+fp)
	}
	return ctx
}

// affinitySessionID is the identity session affinity keys on: the client's
// explicit session first, then the derived conversation identity.
func affinitySessionID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sid := handlerutil.GetSessionID(ctx); sid != "" {
		return sid
	}
	key, _ := ctx.Value(affinityConversationKey{}).(string)
	return key
}

// conversationKeyFor reuses the fingerprint withConversationAffinity derived
// from the client's original body, and computes it only when none was stored.
// The entry body is also the steadier source: later stages may rewrite the
// body this combo loop sees.
func conversationKeyFor(ctx context.Context, body []byte) string {
	if ctx != nil {
		if key, _ := ctx.Value(affinityConversationKey{}).(string); key != "" {
			return strings.TrimPrefix(key, "conv:")
		}
	}
	return conversationFingerprint(body)
}

// comboPinStrategies are the strategies that reorder members per request.
// Priority strategies (fallback, cascade, capacity) already start every
// request on the same member, and the operator's priority wins there.
var comboPinStrategies = map[string]bool{
	"round-robin":   true,
	"roundrobin":    true,
	"sticky":        true,
	"random":        true,
	"strict-random": true,
	"least-used":    true,
	"lkgp":          true,
	"pace":          true,
}

type comboPinRef struct {
	combo string
	key   string
}

type comboPinCtxKey struct{}

// orderComboForConversation is the member order for one combo request. A
// conversation-bound provider keeps its own per-conversation seat rotation;
// with affinity on, a rotating strategy runs on the combo-wide state (so new
// conversations still spread) and the conversation's pinned member leads.
func (h *ChatHandler) orderComboForConversation(ctx context.Context, strategy string, comboModels []string, comboName string, stickyLimit int, body []byte, comboOwn []string) (context.Context, []string) {
	newTurn := detectNewTurn(body)
	convKey := conversationKeyFor(ctx, body)
	if convKey == "" || !comboPinStrategies[strategy] || comboBindsConversations(comboModels) || !h.conversationAffinityOn(ctx) {
		return ctx, h.applyComboStrategyForConversation(ctx, strategy, comboModels, comboName, stickyLimit, newTurn, convKey, comboOwn)
	}
	pinKey := affinitySessionID(ctx)
	if pinKey == "" {
		pinKey = convKey
	}
	order := h.applyComboStrategyForConversation(ctx, strategy, comboModels, comboName, stickyLimit, newTurn, "", comboOwn)
	order = h.comboPins().lead(comboName, pinKey, order)
	return context.WithValue(ctx, comboPinCtxKey{}, comboPinRef{combo: comboName, key: pinKey}), order
}

// noteComboServed pins the conversation to the member that just served it.
// After a failover that is the new member, so the next turn stays where the
// prefix is now cached instead of bouncing back and paying for it twice.
func (h *ChatHandler) noteComboServed(ctx context.Context, entry string) {
	if ctx == nil || entry == "" {
		return
	}
	if ref, ok := ctx.Value(comboPinCtxKey{}).(comboPinRef); ok {
		h.comboPins().pin(ref.combo, ref.key, entry)
	}
}

const (
	comboPinMaxConversations = 8192
	comboPinTTL              = 6 * time.Hour
)

type comboPin struct {
	entry string
	at    time.Time
}

// comboPinStore maps (combo, conversation) to the member serving it. It is
// bounded and forgets idle conversations, so a long-running gateway on small
// hardware does not grow it without limit.
type comboPinStore struct {
	mu   sync.Mutex
	pins map[string]comboPin
}

// comboPinStores holds one store per handler, like memberHealthStores.
var comboPinStores sync.Map // *ChatHandler -> *comboPinStore

func (h *ChatHandler) comboPins() *comboPinStore {
	if v, ok := comboPinStores.Load(h); ok {
		return v.(*comboPinStore)
	}
	v, _ := comboPinStores.LoadOrStore(h, &comboPinStore{pins: map[string]comboPin{}})
	return v.(*comboPinStore)
}

func comboPinKey(combo, key string) string { return combo + "\x00" + key }

// lead moves the pinned member to the front when it is still in order.
func (s *comboPinStore) lead(combo, key string, order []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := comboPinKey(combo, key)
	p, ok := s.pins[k]
	if !ok {
		return order
	}
	if time.Since(p.at) > comboPinTTL {
		delete(s.pins, k)
		return order
	}
	at := -1
	for i, m := range order {
		if m == p.entry {
			at = i
			break
		}
	}
	if at <= 0 {
		return order
	}
	out := make([]string, 0, len(order))
	out = append(out, p.entry)
	out = append(out, order[:at]...)
	return append(out, order[at+1:]...)
}

func (s *comboPinStore) pin(combo, key, entry string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pins) >= comboPinMaxConversations {
		s.pruneLocked()
	}
	s.pins[comboPinKey(combo, key)] = comboPin{entry: entry, at: time.Now()}
}

// pruneLocked drops idle pins, then the oldest half when every pin is fresh.
func (s *comboPinStore) pruneLocked() {
	now := time.Now()
	for k, p := range s.pins {
		if now.Sub(p.at) > comboPinTTL {
			delete(s.pins, k)
		}
	}
	if len(s.pins) < comboPinMaxConversations {
		return
	}
	var cutoff time.Time
	for _, p := range s.pins {
		if cutoff.IsZero() || p.at.After(cutoff) {
			cutoff = p.at
		}
	}
	// Midpoint between the oldest and newest pin keeps roughly the newer half.
	var oldest time.Time
	for _, p := range s.pins {
		if oldest.IsZero() || p.at.Before(oldest) {
			oldest = p.at
		}
	}
	mid := oldest.Add(cutoff.Sub(oldest) / 2)
	for k, p := range s.pins {
		if p.at.Before(mid) {
			delete(s.pins, k)
		}
	}
}
