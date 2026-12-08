package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
)

// settingOffset keeps, per device, how many milliseconds later than the rest of a
// synchronized group its sound should arrive. Positive: it waits; negative: it starts
// earlier. It is stored as one JSON object so a device that is not a cast device (a
// Xiao AI speaker, say) can carry one too, and it survives restarts with the rest of
// the settings. Nothing else remembers it: it is only ever changed by hand.
const settingSyncOffset = "sync.offset"

// settingSyncLatency keeps, per device, how late its sound really arrives: the bridge has
// already pushed the audio and the speaker is still filling its buffer. It is measured,
// not preferred, so it is subtracted from the start time instead of being shown as an
// adjustment the owner made.
const settingSyncLatency = "sync.latency"

// maxOffset bounds the knob: beyond a couple of seconds it is not a fine adjustment.
const maxSyncOffset = 10000

// syncOffsets reads the whole map. A missing or broken value means "no adjustment".
func (s *Server) syncOffsets(ctx context.Context) map[string]int {
	raw, err := s.Store.Setting(ctx, settingSyncOffset)
	if err != nil || raw == "" {
		return map[string]int{}
	}
	var out map[string]int
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return map[string]int{}
	}
	for id, ms := range out {
		if ms < -maxSyncOffset || ms > maxSyncOffset {
			delete(out, id)
		}
	}
	return out
}

// syncLatencies reads the measured lateness of each device, same storage shape as offsets.
func (s *Server) syncLatencies(ctx context.Context) map[string]int {
	raw, err := s.Store.Setting(ctx, settingSyncLatency)
	if err != nil || raw == "" {
		return map[string]int{}
	}
	var out map[string]int
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return map[string]int{}
	}
	for id, ms := range out {
		if ms < 0 || ms > maxSyncOffset {
			delete(out, id)
		}
	}
	return out
}

// syncOffset is the adjustment of one device, 0 when it has none.
func (s *Server) syncOffset(ctx context.Context, id string) int { return s.syncOffsets(ctx)[id] }

// offsets answers every adjustment, for the settings page.
func (s *Server) offsets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"offsets": s.syncOffsets(r.Context()), "latency": s.syncLatencies(r.Context())})
}

// setOffset stores one device's adjustment: PUT {offset_ms}. 0 removes it.
func (s *Server) setOffset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OffsetMS  *int `json:"offset_ms"`
		LatencyMS *int `json:"latency_ms"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.OffsetMS == nil && in.LatencyMS == nil {
		writeError(w, http.StatusBadRequest, "bad_offset", "没有要改的数值")
		return
	}
	if in.OffsetMS != nil && (*in.OffsetMS < -maxSyncOffset || *in.OffsetMS > maxSyncOffset) ||
		in.LatencyMS != nil && (*in.LatencyMS < 0 || *in.LatencyMS > maxSyncOffset) {
		writeError(w, http.StatusBadRequest, "bad_offset", "延时要在 ±10000 毫秒以内")
		return
	}
	id := r.PathValue("id")
	if id == "" || len(id) > 80 {
		writeError(w, http.StatusBadRequest, "bad_device", "设备无效")
		return
	}
	ctx := r.Context()
	all := s.syncOffsets(ctx)
	if in.OffsetMS != nil {
		if *in.OffsetMS == 0 {
			delete(all, id)
		} else {
			all[id] = *in.OffsetMS
		}
		raw, err := json.Marshal(all)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if err := s.Store.SetSetting(ctx, settingSyncOffset, string(raw)); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		s.Log.Info("同步　延时", "设备", id, "毫秒", strconv.Itoa(*in.OffsetMS))
	}
	lat := s.syncLatencies(ctx)
	if in.LatencyMS != nil {
		if *in.LatencyMS == 0 {
			delete(lat, id)
		} else {
			lat[id] = *in.LatencyMS
		}
		raw, err := json.Marshal(lat)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if err := s.Store.SetSetting(ctx, settingSyncLatency, string(raw)); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		s.Log.Info("同步　实测延迟", "设备", id, "毫秒", strconv.Itoa(*in.LatencyMS))
	}
	writeJSON(w, http.StatusOK, map[string]any{"offsets": all, "latency": lat})
}

// groupAdjust says, per device, how much its start has to move so that every member of a
// synchronized group is heard at the same moment: a HomePod's sound arrives about
// airplay_latency_ms after it is told to play, so it starts that much earlier; a hand-set
// offset moves any device a little later (positive) or earlier (negative) still.
func (s *Server) groupAdjust(ctx context.Context, ids []string) map[string]int64 {
	all := s.syncOffsets(ctx)
	measured := s.syncLatencies(ctx)
	kinds := map[string]string{}
	if s.Cast != nil {
		for _, d := range s.Cast.Listing().Devices {
			kinds[d.ID] = d.Kind
		}
	}
	out := make(map[string]int64, len(ids))
	for _, id := range ids {
		ms := int64(all[id])
		if kinds[id] == "airplay" {
			// What was measured for this device wins; the configured value is the
			// starting guess for one that has never been measured.
			if v, ok := measured[id]; ok {
				ms -= int64(v)
			} else {
				ms -= int64(s.Config.AirPlayLatencyMS)
			}
		}
		if ms != 0 {
			out[id] = ms
		}
	}
	return out
}
