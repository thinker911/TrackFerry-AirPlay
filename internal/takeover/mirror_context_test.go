package takeover

import (
	"context"
	"testing"
)

func TestWithoutMirroringSurvivesDetachedContext(t *testing.T) {
	ctx := WithoutMirroring(context.Background())
	if !MirroringSuppressed(ctx) {
		t.Fatal("explicit handoff must suppress legacy HomePod mirroring")
	}
	if !MirroringSuppressed(context.WithoutCancel(ctx)) {
		t.Fatal("mirror policy must survive detached cancellation context")
	}
	if MirroringSuppressed(context.Background()) {
		t.Fatal("ordinary playback must retain legacy mirroring")
	}
}
