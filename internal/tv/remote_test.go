package tv

import (
	"errors"
	"testing"
	"time"
)

func TestRemoteOnlyExposesLivePlaybackAndRequiresAcknowledgment(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	h := Heartbeat{Epoch: "boot", Sequence: 1, Playback: Playback{Entry: "b", Revision: "list", Index: 1, Count: 2, Phase: "paused", Queue: []Ref{{ID: 1}, {ID: 2}}}}
	if _, err := m.Submit("tv", Command{Action: "play"}); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	m.Sync("tv", h)
	if _, err := m.Submit("tv", Command{Action: "seek", Entry: "stale"}); !errors.Is(err, ErrMoved) {
		t.Fatal(err)
	}
	cmd, err := m.Submit("tv", Command{Action: "play", Entry: "b"})
	if err != nil {
		t.Fatal(err)
	}
	h.Sequence++
	h.Playback.Queue = nil
	if got := m.Sync("tv", h); got.Command == nil || got.Command.ID != cmd.ID || got.NeedQueue {
		t.Fatal(got)
	}
	if p, online := m.State("tv", true); !online || p.Queue[1].ID != 2 {
		t.Fatal(p, online)
	}
	if got := m.Status("tv", cmd.ID); got.State != "pending" {
		t.Fatal(got)
	}
	h.Result = &Result{ID: cmd.ID, State: "done"}
	m.Sync("tv", h) // duplicate sequence cannot acknowledge a command
	if got := m.Status("tv", cmd.ID); got.State != "pending" {
		t.Fatal(got)
	}
	h.Sequence++
	h.Playback.Phase = "playing"
	if got := m.Sync("tv", h); !got.ResultAccepted {
		t.Fatal("TV must know its confirmation was accepted", got)
	}
	next, err := m.Submit("tv", Command{Action: "pause"})
	if err != nil {
		t.Fatal(err)
	}
	m.Cancel("tv", next.ID)
	if got := m.Status("tv", cmd.ID); got.State != "done" {
		t.Fatal(got)
	}
	if got := m.Sync("tv", h); !got.ResultAccepted {
		t.Fatal("repeated confirmation should survive another command", got)
	}
	now = now.Add(OnlineFor + time.Millisecond)
	if _, online := m.State("tv", false); online {
		t.Fatal("offline TV is still available")
	}
}

func TestRemoteExpiryReconnectAndCancellation(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	h := Heartbeat{Epoch: "old", Sequence: 1}
	m.Sync("tv", h)
	a, _ := m.Submit("tv", Command{Action: "load"})
	b, _ := m.Submit("tv", Command{Action: "load"})
	if got := m.Status("tv", a.ID); got.State != "superseded" {
		t.Fatal(got)
	}
	m.Cancel("tv", a.ID)
	if got := m.Status("tv", b.ID); got.State != "pending" {
		t.Fatal(got)
	}
	now = now.Add(CommandFor + 1)
	h.Sequence++
	h.Result = &Result{ID: b.ID, State: "done"}
	if got := m.Sync("tv", h); got.Command != nil || got.ResultAccepted {
		t.Fatal(got)
	}
	if got := m.Status("tv", b.ID); got.State != "failed" {
		t.Fatal(got)
	}
	c, _ := m.Submit("tv", Command{Action: "play"})
	m.Sync("tv", Heartbeat{Epoch: "new", Sequence: 1})
	h.Sequence++
	h.Result = &Result{ID: c.ID, State: "done"}
	m.Sync("tv", h)
	if got := m.Status("tv", c.ID); got.State != "failed" {
		t.Fatal(got)
	}
}

func TestRemoteSubmitGroupIsAtomic(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	m.Sync("one", Heartbeat{Epoch: "boot", Sequence: 1})
	if _, err := m.SubmitGroup([]string{"one", "two"}, Command{Action: "load"}); !errors.Is(err, ErrOffline) {
		t.Fatalf("expected offline group rejection, got %v", err)
	}
	if got := m.Sync("one", Heartbeat{Epoch: "boot", Sequence: 2}).Command; got != nil {
		t.Fatalf("first device received a partial group command: %#v", got)
	}
	m.Sync("two", Heartbeat{Epoch: "boot", Sequence: 1})
	results, err := m.SubmitGroup([]string{"one", "two"}, Command{Action: "load"})
	if err != nil || len(results) != 2 {
		t.Fatalf("group submit failed: results=%#v err=%v", results, err)
	}
	for i, id := range []string{"one", "two"} {
		if got := m.Sync(id, Heartbeat{Epoch: "boot", Sequence: int64(i + 3)}).Command; got == nil || got.ID != results[i].ID {
			t.Fatalf("device %s did not receive its group command: %#v", id, got)
		}
	}
}

func TestRemoteSubmitGroupRejectsDuplicateIDsWithoutMutation(t *testing.T) {
	m := NewRemote()
	m.Sync("one", Heartbeat{Epoch: "boot", Sequence: 1})
	if _, err := m.SubmitGroup([]string{"one", "one"}, Command{Action: "load"}); err == nil {
		t.Fatal("duplicate group member must be rejected")
	}
	if got := m.Sync("one", Heartbeat{Epoch: "boot", Sequence: 2}).Command; got != nil {
		t.Fatalf("duplicate group request mutated pending command: %#v", got)
	}
}

func TestRemoteSynchronizedGroupAdvancesOnlyAfterEveryMemberEnds(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	queue := []Ref{{Online: "provider:a", Title: "A"}, {Online: "provider:b", Title: "B"}}
	for _, id := range []string{"one", "two"} {
		m.Sync(id, Heartbeat{Epoch: "boot", Sequence: 1, Playback: Playback{Revision: "r-" + id, Index: 0, Count: 2, Mode: "loop", Queue: queue}})
	}
	if _, err := m.SubmitGroup([]string{"one", "two"}, Command{Action: "load", Items: queue, Index: 0, Mode: "loop"}); err != nil {
		t.Fatal(err)
	}
	if !m.GroupEnded("one") {
		t.Fatal("first group member should be held for the other renderer")
	}
	if got := m.Sync("one", Heartbeat{Epoch: "boot", Sequence: 2, Playback: Playback{Revision: "r-one", Index: 0, Count: 2, Mode: "loop", Queue: queue}}).Command; got == nil || got.Action != "load" {
		t.Fatalf("group should not advance after only one member ended: %#v", got)
	}
	if !m.GroupEnded("two") {
		t.Fatal("second group member should trigger the shared handoff")
	}
	var startAt int64
	for i, id := range []string{"one", "two"} {
		got := m.Sync(id, Heartbeat{Epoch: "boot", Sequence: int64(i + 3), Playback: Playback{Revision: "r-" + id, Index: 0, Count: 2, Mode: "loop", Queue: queue}}).Command
		if got == nil || got.Action != "jump" || got.Index != 1 {
			t.Fatalf("device %s did not receive the same next-track command: %#v", id, got)
		}
		if i == 0 {
			startAt = got.StartAt
		} else if got.StartAt != startAt {
			t.Fatalf("group members received different handoff timestamps: %d != %d", got.StartAt, startAt)
		}
	}
}

func TestRemoteRejectsTransportCommandsAcrossDifferentSyncGroups(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	for _, id := range []string{"one", "two", "three", "four"} {
		m.Sync(id, Heartbeat{Epoch: "boot", Sequence: 1})
	}
	queue := []Ref{{Online: "provider:a"}, {Online: "provider:b"}}
	first, err := m.SubmitGroup([]string{"one", "two"}, Command{Action: "load", Items: queue, Index: 0})
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.SubmitGroup([]string{"three", "four"}, Command{Action: "load", Items: queue, Index: 0})
	if err != nil {
		t.Fatal(err)
	}
	// Acknowledge both initial loads so the next sync can reveal any accidental
	// mutation caused by the rejected cross-group command.
	for _, item := range []struct {
		id      string
		command Result
	}{{"one", first[0]}, {"two", first[1]}, {"three", second[0]}, {"four", second[1]}} {
		m.Sync(item.id, Heartbeat{Epoch: "boot", Sequence: 2, Result: &Result{ID: item.command.ID, State: "done"}})
	}
	if _, err := m.SubmitGroup([]string{"one", "three"}, Command{Action: "next"}); !errors.Is(err, ErrGroupMismatch) {
		t.Fatalf("cross-group command should be rejected, got %v", err)
	}
	for _, id := range []string{"one", "two", "three", "four"} {
		if got := m.Sync(id, Heartbeat{Epoch: "boot", Sequence: 3}).Command; got != nil {
			t.Fatalf("rejected cross-group command reached %s: %#v", id, got)
		}
	}
}

func TestRemoteGroupNextSongKeepsTheGroupsOwnBeat(t *testing.T) {
	m := NewRemote()
	now := time.Now()
	m.now = func() time.Time { return now }
	queue := []Ref{{Online: "provider:a", Title: "A"}, {Online: "provider:b", Title: "B"}}
	base := now.Add(5 * time.Second)
	for _, id := range []string{"one", "two"} {
		m.Sync(id, Heartbeat{Epoch: "boot", Sequence: 1, Playback: Playback{Revision: "r-" + id, Index: 0, Count: 2, Mode: "loop", Queue: queue}})
	}
	if _, err := m.SubmitGroup([]string{"one", "two"}, Command{Action: "load", Items: queue, Index: 0, Mode: "loop", StartAt: base.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	// Both renderers report that the first song lasted three minutes, then that it ended.
	for i, id := range []string{"one", "two"} {
		m.Sync(id, Heartbeat{Epoch: "boot", Sequence: int64(i + 2), Playback: Playback{Revision: "r-" + id, Index: 0, Count: 2, Mode: "loop", Duration: 180000, Queue: queue}})
	}
	m.GroupEnded("one")
	if !m.GroupEnded("two") {
		t.Fatal("both members ended: the group should hand off")
	}
	want := base.Add(3 * time.Minute).UnixMilli()
	for i, id := range []string{"one", "two"} {
		got := m.Sync(id, Heartbeat{Epoch: "boot", Sequence: int64(i + 4), Playback: Playback{Revision: "r-" + id, Index: 0, Count: 2, Mode: "loop", Queue: queue}}).Command
		if got == nil || got.Action != "jump" {
			t.Fatalf("device %s did not get the next song: %#v", id, got)
		}
		if got.StartAt != want {
			t.Fatalf("device %s did not land on the group's own beat: %d != %d", id, got.StartAt, want)
		}
	}
}
