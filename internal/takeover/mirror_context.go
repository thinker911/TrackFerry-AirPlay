package takeover

import "context"

// mirrorPolicyKey marks operations that are part of an explicit handoff. A handoff
// addresses its selected outputs directly; it must not also fan out to every
// HomePod enabled for legacy Xiaomi mirroring.
type mirrorPolicyKey struct{}

// WithoutMirroring prevents the synchronized speaker adapter from mirroring this
// operation to unrelated enabled HomePods. The value is carried through the
// takeover run context, including its detached cancellation context.
func WithoutMirroring(ctx context.Context) context.Context {
	return context.WithValue(ctx, mirrorPolicyKey{}, true)
}

// MirroringSuppressed reports whether ctx belongs to an explicit handoff.
func MirroringSuppressed(ctx context.Context) bool {
	suppressed, _ := ctx.Value(mirrorPolicyKey{}).(bool)
	return suppressed
}
