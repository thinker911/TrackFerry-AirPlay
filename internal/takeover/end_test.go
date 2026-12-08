package takeover

import (
	"testing"
	"time"
)

// A song is over when its own clock says so: an offset start, a pause and a resume all move
// the end, which is what keeps a speaker's repeat from being heard.
func TestTheEndFollowsTheSongsClock(t *testing.T) {
	const (
		length = 4 * time.Minute
		slack  = 1500 * time.Millisecond
	)
	cases := []struct {
		name   string
		played time.Duration
		want   time.Duration
	}{
		{"from the start", 0, length + slack},
		{"after a minute", time.Minute, 3*time.Minute + slack},
		{"started at an offset", 3900 * time.Millisecond, length - 3900*time.Millisecond + slack},
		{"paused past the end", length + time.Second, slack},
	}
	for _, c := range cases {
		if got := endAfter(length, c.played, slack); got != c.want {
			t.Fatalf("%s: end in %s, want %s", c.name, got, c.want)
		}
	}
	// A song whose length is unknown has no deadline at all; watch arms it only for length > 0.
	if got := endAfter(0, 0, slack); got != slack {
		t.Fatalf("unknown length ends in %s", got)
	}
}
