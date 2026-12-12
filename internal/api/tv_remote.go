package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"trackferry/internal/store"
	"trackferry/internal/tv"
)

type tvDeviceKey struct{}

// Snapshots carry track IDs; larger catalogs still fit beneath this separate body limit.
func tvJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, 400, "bad_json", "电视播放数据无效或过大")
		return false
	}
	return true
}

func (s *Server) tvSync(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(tvDeviceKey{}).(string)
	var h tv.Heartbeat
	if !tvJSON(w, r, &h) {
		return
	}
	p := h.Playback
	if len(h.Epoch) == 0 || len(h.Epoch) > 80 || h.Sequence < 1 || len(p.Revision) > 80 || len(p.Entry) > 150 ||
		p.Position < 0 || p.Duration < 0 || p.Count < 0 || p.Count > tv.MaxQueue || p.Index < 0 || (p.Count > 0 && p.Index >= p.Count) ||
		(p.Queue != nil && len(p.Queue) != p.Count) || !slices.Contains([]string{"idle", "paused", "buffering", "playing", "ended", "error"}, p.Phase) ||
		!validTVRefs(p.Queue) || !validTVRefs([]tv.Ref{p.Current}) ||
		(h.Result != nil && (len(h.Result.ID) > 30 || len(h.Result.Message) > 400 || !slices.Contains([]string{"done", "failed"}, h.Result.State))) {
		writeError(w, 400, "bad_report", "电视播放状态无效")
		return
	}
	update := s.Remote.Sync(id, h)
	if update.ResultNew {
		s.Log.Info("电视　操作回报", "指令", h.Result.ID, "结果", h.Result.State, "播放", p.Phase, "队列长度", p.Count)
	}
	writeJSON(w, 200, update)
}

func validTVRefs(refs []tv.Ref) bool {
	for _, x := range refs {
		if x.ID < 0 || len(x.Online) > 200 || len(x.Title) > 400 || len(x.Artist) > 400 {
			return false
		}
	}
	return true
}

type tvOutput struct {
	store.TVDevice
	Kind     string      `json:"kind,omitempty"` // dlna | chromecast | airplay; "" for a TrackFerry TV
	Online   bool        `json:"online"`
	Playback tv.Playback `json:"playback"`
}

func (s *Server) tvOutputs(w http.ResponseWriter, r *http.Request) {
	var devs []store.TVDevice
	var prompt *tv.PairPrompt
	if s.TV != nil {
		var err error
		if devs, err = s.Store.TVs(r.Context()); err != nil {
			tvError(w, err)
			return
		}
		prompt = s.TV.Prompt()
	}
	out := make([]tvOutput, 0, len(devs))
	for _, d := range devs {
		p, online := s.Remote.State(d.ID, false)
		out = append(out, tvOutput{TVDevice: d, Online: online, Playback: p})
	}
	if s.Cast != nil {
		for _, d := range s.Cast.On() {
			p, online := s.Remote.State(d.ID, false)
			out = append(out, tvOutput{TVDevice: store.TVDevice{ID: d.ID, Name: d.Name}, Kind: d.Kind, Online: online, Playback: p})
		}
	}
	writeJSON(w, 200, map[string]any{"devices": out, "now_ms": time.Now().UnixMilli(), "pairing": prompt})
}

// tvVolume answers with a speaker's real volume, read from the device instead of from a
// heartbeat: opening the volume panel must show what the speaker is at right now, even
// when the change was made with Siri or on the speaker itself.
func (s *Server) tvVolume(w http.ResponseWriter, r *http.Request) {
	if s.Cast == nil {
		writeError(w, http.StatusNotFound, "no_cast", "这个版本没有投放功能")
		return
	}
	v, err := s.Cast.Volume(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "no_volume", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"volume": v})
}

func (s *Server) tvSnapshot(w http.ResponseWriter, r *http.Request) {
	p, ok := s.Remote.State(r.PathValue("id"), true)
	if !ok {
		writeError(w, 409, "offline", tv.ErrOffline.Error())
		return
	}
	rows := s.tvMetadata(p.Queue)
	writeJSON(w, 200, map[string]any{"playback": p, "items": rows})
}

func (s *Server) tvMetadata(refs []tv.Ref) []tvTrack {
	rows := make([]tvTrack, 0, len(refs))
	for _, ref := range refs {
		if t, ok := s.Library.Track(ref.ID); ok && ref.ID > 0 {
			rows = append(rows, tvTrackFrom(t))
			continue
		}
		rows = append(rows, tvTrack{ID: ref.ID, Online: ref.Online, Title: ref.Title, Artist: ref.Artist})
	}
	return rows
}

type tvCommandRequest struct {
	tv.Command
	Source   string  `json:"source"`
	SourceID string  `json:"source_id"`
	Name     string  `json:"name"`
	TrackID  int64   `json:"track_id"`
	Picks    []int64 `json:"track_ids"`
}

func (s *Server) tvCommand(w http.ResponseWriter, r *http.Request) {
	var req tvCommandRequest
	if !tvJSON(w, r, &req) {
		return
	}
	c := req.Command
	if len(c.Items) > tv.MaxQueue || !validTVRefs(c.Items) || c.Position < 0 || c.Position > 24*60*60*1000 || c.StartAt != 0 ||
		len(c.Revision) > 80 || len(c.Entry) > 150 || !slices.Contains([]string{"", "loop", "shuffle", "one"}, c.Mode) ||
		!slices.Contains([]string{"play", "pause", "stop", "next", "previous", "seek", "jump", "mode", "remove", "load", "insert", "volume"}, c.Action) ||
		c.Action == "volume" && (c.Volume == nil || *c.Volume < 0 || *c.Volume > 100) {
		writeError(w, 400, "bad_command", "播放指令无效")
		return
	}
	if req.Source != "" {
		if c.Action != "load" || len(c.Items) != 0 {
			writeError(w, 400, "bad_command", "每次只发送一个队列")
			return
		}
		_, ids, ok := s.collect(w, r, req.Source, req.SourceID, req.Name, req.Picks)
		if !ok {
			return
		}
		if req.TrackID != 0 {
			c.Index = slices.Index(ids, req.TrackID)
		}
		if len(ids) > tv.MaxQueue {
			writeError(w, 400, "large_queue", "队列超过电视支持的长度")
			return
		}
		for _, id := range ids {
			c.Items = append(c.Items, tv.Ref{ID: id})
		}
	}
	if req.Source == "" && c.Action == "load" && len(c.Items) == 1 && c.Index == 0 { // a song alone goes on as anywhere else
		for _, id := range s.withRandom(c.Items[0].ID)[1:] {
			c.Items = append(c.Items, tv.Ref{ID: id})
		}
	}
	if c.Action == "load" || c.Action == "insert" {
		if len(c.Items) == 0 || c.Action == "load" && (c.Index < 0 || c.Index >= len(c.Items)) || c.Action == "insert" && (len(c.Items) != 1 || c.QueueMode != "next" && c.QueueMode != "last") {
			writeError(w, 409, "bad_queue", "没有可播放的队列，或选中的曲目已移走")
			return
		}
		for _, song := range c.Items {
			if song.ID > 0 {
				if _, ok := s.Library.Track(song.ID); !ok {
					writeError(w, 404, "no_track", "队列中有曲目已离开曲库")
					return
				}
			} else if !strings.Contains(song.Online, ":") {
				writeError(w, 400, "bad_track", "队列中有无法识别的曲目")
				return
			}
		}
	}
	id := r.PathValue("id")
	result, err := s.Remote.Submit(id, c)
	if errors.Is(err, tv.ErrOffline) || errors.Is(err, tv.ErrMoved) {
		writeError(w, 409, "tv_unavailable", err.Error())
		return
	}
	s.Log.Info("电视　接收操作", "指令", result.ID, "动作", c.Action, "曲目数", len(c.Items))
	writeJSON(w, 202, result)
}

// initialSyncLead is reserved for the first multi-device handoff only. Five seconds
// leaves room for HomePod RAOP buffering and device preparation without the old
// eight-second fixed wait. Later queue transitions never use this lead time.
const initialSyncLead = 5 * time.Second

// syncStart returns a NAS-authoritative future timestamp for groups that contain
// only Xiaomi speakers (and therefore do not submit a TV group command).
// lead_ms asks for a shorter lead when a group is being moved again just to pick up a
// new delay, where the five seconds a cold start needs would only be dead air.
func (s *Server) syncStart(w http.ResponseWriter, r *http.Request) {
	lead := initialSyncLead
	if raw := r.URL.Query().Get("lead_ms"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 1200 && ms <= 20000 {
			lead = time.Duration(ms) * time.Millisecond
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"start_at_ms": time.Now().Add(lead).UnixMilli()})
}

// tvGroupCommand sends one command to several outputs with a shared future start
// timestamp. It is best-effort synchronization, not a hardware clock-sync protocol.

func tvGroupStartAt(action string, requested int64, now time.Time) int64 {
	if action != "load" {
		return 0
	}
	if requested > 0 {
		return requested
	}
	return now.Add(initialSyncLead).UnixMilli()
}

func (s *Server) tvGroupCommand(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
		tv.Command
	}
	if !tvJSON(w, r, &req) {
		return
	}
	c := req.Command
	// A revision belongs to one output, so a group command cannot reuse one
	// device's revision/entry token across the other outputs.
	c.Revision, c.Entry = "", ""
	nowMS := time.Now().UnixMilli()
	if len(req.IDs) < 1 || len(req.IDs) > 16 || len(c.Items) > tv.MaxQueue || !validTVRefs(c.Items) ||
		c.Position < 0 || c.Position > 24*60*60*1000 || c.StartAt != 0 && (c.StartAt < nowMS+1000 || c.StartAt > nowMS+20000) ||
		!slices.Contains([]string{"", "loop", "shuffle", "one"}, c.Mode) ||
		!slices.Contains([]string{"play", "pause", "stop", "next", "previous", "seek", "jump", "mode", "remove", "load", "insert", "volume"}, c.Action) ||
		c.Action == "volume" && (c.Volume == nil || *c.Volume < 0 || *c.Volume > 100) {
		writeError(w, 400, "bad_group_command", "同步播放指令无效")
		return
	}
	seen := make(map[string]bool, len(req.IDs))
	for _, id := range req.IDs {
		if id == "" || len(id) > 80 || seen[id] {
			writeError(w, 400, "bad_group_devices", "同步设备列表无效")
			return
		}
		seen[id] = true
	}
	if c.Action == "load" || c.Action == "insert" {
		if len(c.Items) == 0 || c.Action == "load" && (c.Index < 0 || c.Index >= len(c.Items)) ||
			c.Action == "insert" && (len(c.Items) != 1 || c.QueueMode != "next" && c.QueueMode != "last") {
			writeError(w, 409, "bad_queue", "没有可播放的队列，或选中的曲目已移走")
			return
		}
		for _, song := range c.Items {
			if song.ID > 0 {
				if _, ok := s.Library.Track(song.ID); !ok {
					writeError(w, 404, "no_track", "队列中有曲目已离开曲库")
					return
				}
			} else if !strings.Contains(song.Online, ":") {
				writeError(w, 400, "bad_track", "队列中有无法识别的曲目")
				return
			}
		}
	}
	// The long lead time is only for the initial group load, when every
	// renderer must resolve and prepare its media URL. Queue transitions
	// (next/previous, including A -> B) must not inherit that initial delay:
	// send them immediately and let each renderer advance its already-loaded queue.
	// A synchronized group always starts a song at its beginning: two renderers that are
	// each told to jump to 12.4 s land in different places, and the difference is what the
	// group then plays out of step for the whole song.
	if c.Action == "load" {
		c.Position = 0
	}
	c.StartAt = tvGroupStartAt(c.Action, c.StartAt, time.Now())
	type accepted struct {
		DeviceID string    `json:"device_id"`
		Command  tv.Result `json:"command"`
	}
	results, err := s.Remote.SubmitGroupAt(req.IDs, c, s.groupAdjust(r.Context(), req.IDs))
	if err != nil {
		writeError(w, http.StatusConflict, "group_submit", "同步设备状态发生变化，没有设备收到本次指令；请刷新设备状态后重试")
		return
	}
	out := make([]accepted, 0, len(req.IDs))
	for i, id := range req.IDs {
		out = append(out, accepted{DeviceID: id, Command: results[i]})
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"commands": out, "start_at_ms": c.StartAt})
}

func (s *Server) tvCommandStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Remote.Status(r.PathValue("id"), r.PathValue("command")))
}

func (s *Server) tvCommandCancel(w http.ResponseWriter, r *http.Request) {
	s.Remote.Cancel(r.PathValue("id"), r.PathValue("command"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) tvResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []tv.Ref `json:"items"`
	}
	if !tvJSON(w, r, &req) {
		return
	}
	if len(req.Items) > tv.MaxQueue || !validTVRefs(req.Items) {
		writeError(w, 400, "bad_queue", "队列无效")
		return
	}
	writeJSON(w, 200, map[string]any{"tracks": s.tvMetadata(req.Items)})
}

func (s *Server) tvPending(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(tvDeviceKey{}).(string)
	result := s.Remote.Status(id, r.URL.Query().Get("command"))
	writeJSON(w, 200, map[string]bool{"pending": result.State == "pending"})
}
