package handlerutil

import "context"

// The conversation key is the identity a gateway derives for a conversation
// whose client sent no session of its own (see chat.withConversationAffinity).
// It has its own slot instead of the session slot: the session slot also
// scopes the per-model rate limiter, and a per-conversation scope there would
// let one API key multiply its budget by opening conversations.

type conversationKeyKey struct{}

// WithConversationKey returns a context carrying the derived conversation key.
func WithConversationKey(ctx context.Context, key string) context.Context {
	if key == "" || ctx == nil {
		return ctx
	}
	return context.WithValue(ctx, conversationKeyKey{}, key)
}

// GetConversationKey returns the derived conversation key, or "".
func GetConversationKey(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	key, _ := ctx.Value(conversationKeyKey{}).(string)
	return key
}

// AffinityKey is the identity prompt-cache affinity keys on: the client's
// explicit session first, then the derived conversation key.
func AffinityKey(ctx context.Context) string {
	if sid := GetSessionID(ctx); sid != "" {
		return sid
	}
	return GetConversationKey(ctx)
}
