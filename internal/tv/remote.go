package tv

import (
	"errors"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"
)

// A reference contains a catalog ID or a provider key. It never carries an audio URL.
type Ref struct {
	ID     int64  `json:"id,omitempty"`
	Online string `json:"online,omitempty"`
	Title  string `json:"title,omitempty"`
	Artist string `json:"artist,omitempty"`
}

type Playback struct {
	Revision string `json:"revision"`
	Entry    string `json:"entry"`
	Current  Ref    `json:"current"`
	Index    int    `json:"index"`
	Count    int    `json:"count"`
	Position int64  `json:"position_ms"`
	Duration int64  `json:"duration_ms"`
	Phase    string `json:"phase"`
	Mode     string `json:"mode"`
	Seekable bool   `json:"seekable"`
	Volume   *int   `json:"volume,omitempty"`
	At       int64  `json:"at_ms"`
	Queue    []Ref  `json:"queue,omitempty"`
}

type Command struct {
	ID        string `json:"id"`
	Action    string `json:"action"`
	Items     []Ref  `json:"items,omitempty"`
	Index     int    `json:"index,omitempty"`
	Position  int64  `json:"position_ms,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Revision  string `json:"revision,omitempty"`
	Entry     string `json:"entry,omitempty"`
	QueueMode string `json:"queue_mode,omitempty"`
	Volume    *int   `json:"volume,omitempty"`
	Expires   int64  `json:"expires_ms"`
	StartAt   int64  `json:"start_at_ms,omitempty"` // shared future start time for synchronized outputs
}

type Result struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

type Heartbeat struct {
	Epoch    string   `json:"epoch"`
	Sequence int64    `json:"sequence"`
	Playback Playback `json:"playback"`
	Result   *Result  `json:"result,omitempty"`
}

type Update struct {
	Command        *Command `json:"command,omitempty"`
	NeedQueue      bool     `json:"need_queue"`
	ResultAccepted bool     `json:"result_accepted"`
	ResultNew      bool     `json:"-"`
}

var (
	ErrOffline       = errors.New("电视不在线，请先打开 TrackFerry TV")
	ErrMoved         = errors.New("播放列表已变化，请重试")
	ErrGroupMismatch = errors.New("同步设备不属于同一个播放组")
)

const OnlineFor = 8 * time.Second
const CommandFor = 24 * time.Second
const MaxQueue = 20000

type syncGroup struct {
	ids           []string
	queue         []Ref
	index         int
	mode          string
	ended         map[string]bool
	transitioning bool
	targetIndex   int
	arrived       map[string]bool
	// adjust is how much earlier (negative) or later (positive) each member has to be
	// started so the sound of all of them arrives together: a HomePod buffers about two
	// seconds, a hand-set offset covers the rest. It applies to every transition too, so
	// the group does not drift apart song after song.
	adjust map[string]int64
	// base is the wall clock the load was meant to start at, shared by every member
	// before their own adjust; elapsed is how much music has gone by since. Next songs
	// are scheduled at base+elapsed on every member, so one that reports its end late
	// does not push the whole group back a little further each time.
	base    int64
	elapsed int64
	lastDur int64
}

type remoteDevice struct {
	epoch      string
	previous   [4]string
	sequence   int64
	playback   Playback
	seen       time.Time
	pending    *Command
	results    [16]Result
	nextResult int
}

func (d *remoteDevice) finish(result Result) {
	d.results[d.nextResult] = result
	d.nextResult = (d.nextResult + 1) % len(d.results)
	d.pending = nil
}

func (d *remoteDevice) result(id string) Result {
	for _, result := range d.results {
		if result.ID == id {
			return result
		}
	}
	return Result{ID: id, State: "superseded"}
}

// Remote is in-memory. Reconnects can repeat a report or a command receipt, while a
// new app session can never execute commands issued to the previous session.
type Remote struct {
	mu          sync.Mutex
	states      map[string]*remoteDevice
	now         func() time.Time
	next        int64
	groups      map[string]*syncGroup
	deviceGroup map[string]string
}

func NewRemote() *Remote {
	return &Remote{states: map[string]*remoteDevice{}, now: time.Now, next: time.Now().UnixNano(), groups: map[string]*syncGroup{}, deviceGroup: map[string]string{}}
}

func (r *Remote) expire(d *remoteDevice) {
	if d.pending != nil && d.pending.Expires <= r.now().UnixMilli() {
		d.finish(Result{d.pending.ID, "failed", "电视没有及时确认"})
	}
}

func (r *Remote) detachGroupLocked(id string) {
	key := r.deviceGroup[id]
	if key == "" {
		return
	}
	if g := r.groups[key]; g != nil {
		filtered := g.ids[:0]
		for _, member := range g.ids {
			if member != id {
				filtered = append(filtered, member)
			}
		}
		g.ids = filtered
		delete(g.ended, id)
		delete(g.arrived, id)
		if len(g.ids) == 0 {
			delete(r.groups, key)
		}
	}
	delete(r.deviceGroup, id)
}

func (r *Remote) Sync(id string, h Heartbeat) Update {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.states[id]
	if d == nil {
		d = &remoteDevice{}
		r.states[id] = d
	}
	if d.epoch != h.Epoch {
		for _, old := range d.previous {
			if old == h.Epoch {
				return Update{}
			}
		}
		copy(d.previous[1:], d.previous[:])
		d.previous[0] = d.epoch
		if d.pending != nil {
			d.finish(Result{d.pending.ID, "failed", "电视已重新连接，请重试"})
		}
		r.detachGroupLocked(id)
		d.epoch, d.sequence, d.pending, d.playback = h.Epoch, 0, nil, Playback{}
	}
	r.expire(d)
	resultNew := false
	if h.Sequence > d.sequence {
		if h.Playback.Revision == d.playback.Revision && h.Playback.Queue == nil {
			h.Playback.Queue = d.playback.Queue
		}
		h.Playback.At = r.now().UnixMilli()
		d.playback, d.sequence, d.seen = h.Playback, h.Sequence, r.now()
		if key := r.deviceGroup[id]; key != "" {
			if g := r.groups[key]; g != nil && g.transitioning && h.Playback.Index == g.targetIndex {
				g.arrived[id] = true
				allArrived := true
				for _, member := range g.ids {
					memberState := r.states[member]
					if memberState != nil && r.now().Sub(memberState.seen) <= OnlineFor && !g.arrived[member] {
						allArrived = false
						break
					}
				}
				if allArrived {
					g.index, g.transitioning, g.ended, g.arrived = g.targetIndex, false, map[string]bool{}, nil
				}
			}
		}
		if h.Result != nil && d.pending != nil && h.Result.ID == d.pending.ID {
			d.finish(*h.Result)
			resultNew = true
		}
	}
	return Update{
		Command:        d.pending,
		NeedQueue:      d.playback.Count > 0 && len(d.playback.Queue) != d.playback.Count,
		ResultAccepted: h.Result != nil && d.result(h.Result.ID) == *h.Result,
		ResultNew:      resultNew,
	}
}

func (r *Remote) State(id string, includeQueue bool) (Playback, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.states[id]
	if d == nil {
		return Playback{}, false
	}
	p := d.playback
	if !includeQueue {
		p.Queue = nil
	}
	return p, r.now().Sub(d.seen) <= OnlineFor
}

// SubmitGroup accepts one command for every member under a single lock. It first
// validates the complete set, then mutates all pending-command slots together, so
// a group can never be partially accepted because one member went offline.
func (r *Remote) SubmitGroup(ids []string, c Command) ([]Result, error) {
	return r.SubmitGroupAt(ids, c, nil)
}

// SubmitGroupAt is SubmitGroup with a per-device start correction in milliseconds.
func (r *Remote) SubmitGroupAt(ids []string, c Command, adjust map[string]int64) ([]Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(ids) == 0 {
		return nil, ErrOffline
	}
	seen := make(map[string]bool, len(ids))
	devices := make([]*remoteDevice, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil, ErrOffline
		}
		seen[id] = true
		d := r.states[id]
		if d == nil || r.now().Sub(d.seen) > OnlineFor {
			return nil, ErrOffline
		}
		r.expire(d)
		if c.Revision != "" && c.Revision != d.playback.Revision || c.Entry != "" && c.Entry != d.playback.Entry {
			return nil, ErrMoved
		}
		devices = append(devices, d)
	}
	// A group load establishes one shared playback session. Subsequent group
	// controls update that session so automatic end-of-track handling can wait
	// for all active renderers and advance the queue exactly once. Do not send a
	// transport/queue command across unrelated sessions: only the first member's
	// group would otherwise be updated, leaving the other group's NAS state stale.
	if c.Action != "load" && c.Action != "volume" {
		groupKey := r.deviceGroup[ids[0]]
		for _, id := range ids[1:] {
			if r.deviceGroup[id] != groupKey {
				return nil, ErrGroupMismatch
			}
		}
	}
	if c.Action == "load" {
		key := "g" + strconv.FormatInt(r.next+1, 36)
		group := &syncGroup{ids: append([]string(nil), ids...), queue: append([]Ref(nil), c.Items...), index: c.Index, mode: c.Mode, ended: map[string]bool{}, adjust: adjust}
		if c.StartAt > 0 {
			group.base = c.StartAt
		}
		if group.mode == "" {
			group.mode = "loop"
		}
		for _, id := range ids {
			r.detachGroupLocked(id)
			r.deviceGroup[id] = key
		}
		r.groups[key] = group
	} else if len(ids) > 0 {
		if key := r.deviceGroup[ids[0]]; key != "" {
			if g := r.groups[key]; g != nil {
				switch c.Action {
				case "next":
					g.index = (g.index + 1) % max(1, len(g.queue))
				case "previous":
					g.index = (g.index - 1 + max(1, len(g.queue))) % max(1, len(g.queue))
				case "jump":
					if c.Index >= 0 && c.Index < len(g.queue) {
						g.index = c.Index
					}
				case "mode":
					g.mode = c.Mode
				case "insert":
					if len(c.Items) == 1 && len(g.queue) < MaxQueue {
						at := len(g.queue)
						if c.QueueMode == "next" && len(g.queue) > 0 {
							at = g.index + 1
						}
						if at > len(g.queue) {
							at = len(g.queue)
						}
						g.queue = append(g.queue, Ref{})
						copy(g.queue[at+1:], g.queue[at:])
						g.queue[at] = c.Items[0]
					}
				case "remove":
					if c.Index >= 0 && c.Index < len(g.queue) && c.Index != g.index {
						g.queue = append(g.queue[:c.Index], g.queue[c.Index+1:]...)
						if c.Index < g.index {
							g.index--
						}
					}
				case "stop":
					g.ended = map[string]bool{}
				}
				g.ended, g.transitioning, g.arrived = map[string]bool{}, false, nil
			}
		}
	}
	results := make([]Result, 0, len(devices))
	for i, d := range devices {
		if d.pending != nil {
			d.finish(Result{ID: d.pending.ID, State: "superseded"})
		}
		r.next++
		command := c
		if command.StartAt > 0 && adjust != nil {
			command.StartAt += adjust[ids[i]]
		}
		command.ID = strconv.FormatInt(r.next, 36)
		command.Expires = r.now().Add(CommandFor).UnixMilli()
		d.pending = &command
		results = append(results, Result{ID: command.ID, State: "pending"})
	}
	return results, nil
}

// GroupEnded coordinates automatic queue advancement for synchronized outputs.
// The first renderer to finish waits; the last active renderer schedules one
// shared jump for every member, preventing independent queue advancement/drift.
func (r *Remote) GroupEnded(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := r.deviceGroup[id]
	g := r.groups[key]
	if g == nil || len(g.queue) == 0 {
		return false
	}
	if g.transitioning {
		return true
	}
	if d := r.states[id]; d == nil || r.now().Sub(d.seen) > OnlineFor {
		return false
	}
	g.ended[id] = true
	active := make([]string, 0, len(g.ids))
	for _, member := range g.ids {
		d := r.states[member]
		if d != nil && r.now().Sub(d.seen) <= OnlineFor {
			active = append(active, member)
		}
	}
	if len(active) == 0 {
		return false
	}
	for _, member := range active {
		if !g.ended[member] {
			return true
		}
	}
	n := len(g.queue)
	next := g.index
	switch {
	case n > 1 && g.mode == "shuffle":
		next = rand.IntN(n - 1)
		if next >= g.index {
			next++
		}
	case n > 1 && g.mode != "one":
		next = (g.index + 1) % n
	}
	g.index, g.ids, g.transitioning, g.targetIndex = next, active, true, next
	g.arrived, g.ended = map[string]bool{}, map[string]bool{}
	startAt := r.now().Add(300 * time.Millisecond).UnixMilli()
	if g.base > 0 {
		// The group's own beat, not each member's report: base plus the music that has
		// gone by puts the next song at the same instant on all of them.
		for _, member := range active {
			if d := r.states[member]; d != nil && d.playback.Duration > 0 {
				g.lastDur = d.playback.Duration
				break
			}
		}
		if g.lastDur > 0 {
			g.elapsed += g.lastDur
		}
		want := g.base + g.elapsed
		if want > startAt || startAt-want <= 2000 {
			startAt = want
		} else {
			// Far behind the beat (a long stall): start now and take this as the new beat,
			// otherwise the group would stay a little late for every song after it.
			g.base = startAt - g.elapsed
		}
	}
	for _, member := range active {
		d := r.states[member]
		if d.pending != nil {
			d.finish(Result{ID: d.pending.ID, State: "superseded"})
		}
		r.next++
		c := Command{ID: strconv.FormatInt(r.next, 36), Action: "jump", Index: next, StartAt: startAt + g.adjust[member], Expires: r.now().Add(CommandFor).UnixMilli()}
		d.pending = &c
	}
	return true
}

func (r *Remote) Submit(id string, c Command) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.states[id]
	if d == nil || r.now().Sub(d.seen) > OnlineFor {
		return Result{}, ErrOffline
	}
	if c.Revision != "" && c.Revision != d.playback.Revision || c.Entry != "" && c.Entry != d.playback.Entry {
		return Result{}, ErrMoved
	}
	if c.Action != "volume" {
		r.detachGroupLocked(id)
	}
	r.next++
	c.ID, c.Expires = strconv.FormatInt(r.next, 36), r.now().Add(CommandFor).UnixMilli()
	if d.pending != nil {
		d.finish(Result{ID: d.pending.ID, State: "superseded"})
	}
	d.pending = &c
	return Result{ID: c.ID, State: "pending"}, nil
}

func (r *Remote) Status(id, command string) Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.states[id]
	if d != nil {
		r.expire(d)
		if d.pending != nil && d.pending.ID == command {
			return Result{ID: command, State: "pending"}
		}
		return d.result(command)
	}
	return Result{ID: command, State: "superseded"}
}

func (r *Remote) Cancel(id, command string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.states[id]; d != nil && d.pending != nil && d.pending.ID == command {
		d.finish(Result{ID: command, State: "superseded"})
	}
}

// Gone marks a device offline at once; its next report brings it back.
func (r *Remote) Gone(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.states[id]; d != nil {
		d.seen = time.Time{}
	}
}

func (r *Remote) Revoke(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.detachGroupLocked(id)
	delete(r.states, id)
}
