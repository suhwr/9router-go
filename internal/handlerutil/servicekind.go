package handlerutil

import "context"

type serviceKindContextKey struct{}

var serviceKindKeyVal = serviceKindContextKey{}

// WithServiceKind returns a copy of ctx annotated with the service kind (e.g. "image", "video", "tts", "stt", "embedding", "webSearch", "webFetch").
func WithServiceKind(ctx context.Context, kind string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, serviceKindKeyVal, kind)
}

// GetServiceKind returns the service kind stored in ctx, or empty string if unset.
func GetServiceKind(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(serviceKindKeyVal).(string)
	return v
}

type comboNameContextKey struct{}

var comboNameKeyVal = comboNameContextKey{}

// WithComboName records the combo that served a request on ctx so downstream
// lanes can attribute usage rows and the live topology to it.
func WithComboName(ctx context.Context, combo string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, comboNameKeyVal, combo)
}

// GetComboName returns the combo stored in ctx, or empty string if unset.
func GetComboName(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(comboNameKeyVal).(string)
	return v
}
