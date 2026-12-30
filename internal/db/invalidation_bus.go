package db

import (
	"context"
	"sync"
	"sync/atomic"

	"9router/proxy/internal/keikey"
)

// InvalidationKind classifies a state-change broadcast between stateless
// gateway replicas sharing PostgreSQL or a distributed store.
type InvalidationKind string

const (
	InvalidateAPIKey       InvalidationKind = "apikey_revoke"
	InvalidateAllAPIKeys   InvalidationKind = "apikey_clear"
	InvalidateSettings     InvalidationKind = "table_settings"
	InvalidateConnections  InvalidationKind = "table_connections"
	InvalidateCombos       InvalidationKind = "table_combos"
	InvalidateModelAccess  InvalidationKind = "table_model_access"
	InvalidateGuardrails   InvalidationKind = "table_guardrails"
	InvalidateKV           InvalidationKind = "table_kv"
	InvalidateBlockedIPs   InvalidationKind = "blocked_ips"
	InvalidateProviderNode InvalidationKind = "provider_nodes"
)

// InvalidationEvent is a compact, secret-free cache invalidation signal
// exchanged between gateway replicas (e.g. via PostgreSQL LISTEN/NOTIFY or
// Redis/Valkey Pub/Sub). It carries only event kind and opaque resource ID.
type InvalidationEvent struct {
	Kind     InvalidationKind `json:"kind"`
	TargetID string           `json:"targetId,omitempty"`
}

// InvalidationBus decouples Repo cache coherence from any specific transport
// (single-node nil bus, in-memory test bus, PostgreSQL LISTEN/NOTIFY, or
// Redis/Valkey Pub/Sub).
type InvalidationBus interface {
	Publish(ctx context.Context, ev InvalidationEvent) error
	Subscribe(ctx context.Context, fn func(InvalidationEvent)) error
}

// ApplyRemoteInvalidation applies an invalidation signal emitted by a peer
// replica to this Repo's in-memory caches and per-table epochs immediately.
func (r *Repo) ApplyRemoteInvalidation(ev InvalidationEvent) {
	if r == nil {
		return
	}
	switch ev.Kind {
	case InvalidationKind(InvalidateAPIKey):
		if ev.TargetID != "" {
			keikey.DefaultAuthCache().InvalidateByID(ev.TargetID)
		} else {
			keikey.DefaultAuthCache().Clear()
		}
	case InvalidationKind(InvalidateAllAPIKeys):
		keikey.DefaultAuthCache().Clear()
	case InvalidationKind(InvalidateSettings):
		if r.epochs != nil {
			r.epochs.Settings.Add(1)
		}
		r.settingsRawRow.Store(nil)
		r.settingsCache.Store(nil)
		r.rawSettingsCache.Store(nil)
	case InvalidationKind(InvalidateConnections):
		if r.epochs != nil {
			r.epochs.ProviderConnections.Add(1)
		}
		r.connSnapCache.Store(nil)
	case InvalidationKind(InvalidateCombos):
		if r.epochs != nil {
			r.epochs.Combos.Add(1)
		}
		r.combosSnap.Store(nil)
	case InvalidationKind(InvalidateModelAccess):
		if r.epochs != nil {
			r.epochs.ModelAccess.Add(1)
		}
		r.modelAccessMu.Lock()
		r.modelAccessMap = nil
		r.modelAccessMu.Unlock()
	case InvalidationKind(InvalidateGuardrails):
		if r.epochs != nil {
			r.epochs.GuardrailPolicies.Add(1)
		}
	case InvalidationKind(InvalidateKV):
		if r.epochs != nil {
			r.epochs.KV.Add(1)
		}
		r.deprecationsSnap.Store(nil)
		r.aliasesSnap.Store(nil)
	case InvalidationKind(InvalidateBlockedIPs):
		r.blockedIPsMu.Lock()
		r.blockedIPs = nil
		r.blockedIPsMu.Unlock()
	case InvalidationKind(InvalidateProviderNode):
		r.providerNodesCache.Store(nil)
		r.providerLimitsCache.Store(nil)
	}
}

// AttachInvalidationBus wires a distributed invalidation bus onto this Repo so
// peer invalidations apply automatically until ctx is canceled.
func (r *Repo) AttachInvalidationBus(ctx context.Context, bus InvalidationBus) error {
	if r == nil || bus == nil {
		return nil
	}
	return bus.Subscribe(ctx, r.ApplyRemoteInvalidation)
}

// MemoryInvalidationBus is a thread-safe in-process pub/sub bus used for
// multi-replica coherence tests and embedded fan-out.
type MemoryInvalidationBus struct {
	mu   sync.RWMutex
	subs map[uint64]func(InvalidationEvent)
	seq  atomic.Uint64
}

func NewMemoryInvalidationBus() *MemoryInvalidationBus {
	return &MemoryInvalidationBus{subs: make(map[uint64]func(InvalidationEvent))}
}

func (b *MemoryInvalidationBus) Publish(_ context.Context, ev InvalidationEvent) error {
	b.mu.RLock()
	fns := make([]func(InvalidationEvent), 0, len(b.subs))
	for _, fn := range b.subs {
		fns = append(fns, fn)
	}
	b.mu.RUnlock()
	for _, fn := range fns {
		fn(ev)
	}
	return nil
}

func (b *MemoryInvalidationBus) Subscribe(ctx context.Context, fn func(InvalidationEvent)) error {
	if fn == nil {
		return nil
	}
	id := b.seq.Add(1)
	b.mu.Lock()
	b.subs[id] = fn
	b.mu.Unlock()
	if ctx != nil {
		go func() {
			<-ctx.Done()
			b.mu.Lock()
			delete(b.subs, id)
			b.mu.Unlock()
		}()
	}
	return nil
}
