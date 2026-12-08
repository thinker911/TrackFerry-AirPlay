package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The tones used to measure a group: one frequency per device, so a recording can tell
// which click came from where even when two of them overlap or arrive out of order.
var toneFreqs = []int{1000, 1600, 2500, 3500}

const (
	toneRate  = 22050
	toneClick = 45 * time.Millisecond
	toneGap   = 150 * time.Millisecond
	toneCount = 3
	toneLimit = 4 // as many frequencies as a phone microphone can separate in one room
)

// toneCache keeps the few waveforms, which never change.
var toneCache sync.Map // hz -> []byte

// toneWAV is a few short clicks at hz: an attack the recording can time, nothing more.
func toneWAV(hz int) []byte {
	if v, ok := toneCache.Load(hz); ok {
		return v.([]byte)
	}
	n := func(d time.Duration) int { return int(d.Seconds() * toneRate) }
	click, gap := n(toneClick), n(toneGap)
	samples := make([]int16, 0, toneCount*click+(toneCount-1)*gap)
	// A 4 ms fade at both ends keeps the click from splattering across the spectrum, which
	// is what lets four of them be separated later.
	fade := n(4 * time.Millisecond)
	for i := 0; i < toneCount; i++ {
		for j := 0; j < click; j++ {
			amp := 0.6
			if j < fade {
				amp *= float64(j) / float64(fade)
			} else if j > click-fade {
				amp *= float64(click-j) / float64(fade)
			}
			samples = append(samples, int16(amp*32767*math.Sin(2*math.Pi*float64(hz)*float64(j)/toneRate)))
		}
		if i < toneCount-1 {
			samples = append(samples, make([]int16, gap)...)
		}
	}
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(36+len(samples)*2))
	buf.WriteString("WAVEfmt ")
	binary.Write(&buf, binary.LittleEndian, uint32(16))
	binary.Write(&buf, binary.LittleEndian, uint16(1))
	binary.Write(&buf, binary.LittleEndian, uint16(1))
	binary.Write(&buf, binary.LittleEndian, uint32(toneRate))
	binary.Write(&buf, binary.LittleEndian, uint32(toneRate*2))
	binary.Write(&buf, binary.LittleEndian, uint16(2))
	binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	binary.Write(&buf, binary.LittleEndian, uint32(len(samples)*2))
	for _, s := range samples {
		binary.Write(&buf, binary.LittleEndian, s)
	}
	out := buf.Bytes()
	toneCache.Store(hz, out)
	return out
}

// tone serves a click track to the speaker itself, which fetches it without credentials:
// the URL carries only a frequency and no state, so there is nothing to guess there.
func (s *Server) tone(w http.ResponseWriter, r *http.Request) {
	hz, err := strconv.Atoi(strings.TrimSuffix(r.PathValue("hz"), ".wav"))
	if err != nil || !knownTone(hz) {
		writeError(w, http.StatusBadRequest, "bad_tone", "测音频率无效")
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, "tone.wav", time.Time{}, bytes.NewReader(toneWAV(hz)))
}

func knownTone(hz int) bool {
	for _, want := range toneFreqs {
		if hz == want {
			return true
		}
	}
	return false
}

// beep plays one device's tone at the given wall-clock instant, so several devices can be
// started together and the recording can tell how far apart their sound actually is.
func (s *Server) beep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string `json:"id"`
		Hz   int    `json:"hz"`
		AtMS int64  `json:"at_ms"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.ID == "" || len(in.ID) > 80 {
		writeError(w, http.StatusBadRequest, "bad_device", "设备无效")
		return
	}
	if !knownTone(in.Hz) {
		writeError(w, http.StatusBadRequest, "bad_tone", "测音频率无效")
		return
	}
	at := time.Now()
	if in.AtMS > 0 {
		at = time.UnixMilli(in.AtMS)
	}
	if time.Until(at) > 8*time.Second {
		writeError(w, http.StatusBadRequest, "bad_time", "测音时间太远")
		return
	}
	base := strings.TrimRight(s.Config.PublicBaseURL, "/")
	if base == "" {
		writeError(w, http.StatusConflict, "no_url", "没有配置 public_base_url，音箱取不到测音")
		return
	}
	url := base + "/api/sync/tone/" + strconv.Itoa(in.Hz)
	if err := s.playTone(r, in.ID, url, at); err != nil {
		writeError(w, http.StatusConflict, "beep_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// playTone starts the click track on one device at at: a cast device is told to load it,
// a Xiao AI speaker gets it pushed the way a song is.
func (s *Server) playTone(r *http.Request, id, url string, at time.Time) error {
	wait := func(lead time.Duration) {
		if d := time.Until(at.Add(-lead)); d > 0 {
			time.Sleep(d)
		}
	}
	if s.Cast != nil {
		for _, d := range s.Cast.Listing().Devices {
			if d.ID == id {
				go func() {
					wait(120 * time.Millisecond)
					if err := s.Cast.PlayURL(context.Background(), id, url); err != nil {
						s.Log.Warn("测音　投放失败", "设备", id, "错误", err)
					}
				}()
				return nil
			}
		}
	}
	if s.Engine == nil || s.Store == nil {
		return errors.New("这台设备不支持测音")
	}
	dev, err := s.Store.Device(r.Context(), id)
	if err != nil {
		return errors.New("找不到这台设备")
	}
	go func() {
		wait(120 * time.Millisecond)
		if err := s.Engine.PlayTone(context.Background(), dev, url); err != nil {
			s.Log.Warn("测音　推送失败", "设备", id, "错误", err)
		}
	}()
	return nil
}
