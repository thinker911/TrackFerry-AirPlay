package cast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// airPlayClient talks to the optional NAS-local pyatv bridge. Audio itself is streamed
// from the NAS to the speaker using RAOP; the bridge only coordinates discovery/control.
type airPlayClient struct {
	base string
	http *http.Client
}

type airPlayDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Location string `json:"location"`
}

func airPlayFinder(base string) Finder {
	return func(ctx context.Context) ([]Device, error) {
		c := newAirPlayClient(base)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/devices", nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			return nil, fmt.Errorf("AirPlay bridge: %s", strings.TrimSpace(string(b)))
		}
		var result struct {
			Devices []airPlayDevice `json:"devices"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, err
		}
		out := make([]Device, 0, len(result.Devices))
		for _, d := range result.Devices {
			if d.ID == "" {
				continue
			}
			out = append(out, Device{ID: safeID("airplay-", d.ID), Name: d.Name, Kind: AirPlay, Model: d.Model, Location: d.ID})
		}
		return out, nil
	}
}

func newAirPlayClient(base string) *airPlayClient {
	return &airPlayClient{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 8 * time.Second}}
}

// bridgeError keeps the HTTP status of a bridge rejection: 503 means "not now"
// (the speaker is asleep or unreachable) while 501 means "this speaker cannot
// do it at all", and only the latter is worth answering with a restart.
type bridgeError struct {
	Code int
	Msg  string
}

func (e *bridgeError) Error() string { return e.Msg }

func isUnsupported(err error) bool {
	var be *bridgeError
	return errors.As(err, &be) && be.Code == http.StatusNotImplemented
}

type airPlayRenderer struct {
	client    *airPlayClient
	ident     string
	transcode bool
}

func (r *airPlayRenderer) call(ctx context.Context, action string, body any, out any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	u := r.client.base + "/devices/" + url.PathEscape(r.ident) + "/" + action
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		msg := strings.TrimSpace(string(b))
		if msg == "" {
			msg = fmt.Sprintf("AirPlay bridge returned %d", resp.StatusCode)
		}
		return &bridgeError{Code: resp.StatusCode, Msg: msg}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (r *airPlayRenderer) Load(ctx context.Context, m Media, start time.Duration) error {
	return r.call(ctx, "load", map[string]any{"url": m.URL, "type": m.Type, "title": m.Title, "artist": m.Artist, "album": m.Album, "duration_ms": m.Duration.Milliseconds(), "start_ms": max(0, start.Milliseconds()), "transcode": r.transcode}, nil)
}
func (r *airPlayRenderer) Play(ctx context.Context) error            { return r.call(ctx, "play", nil, nil) }
func (r *airPlayRenderer) Pause(ctx context.Context) error           { return r.call(ctx, "pause", nil, nil) }
func (r *airPlayRenderer) Stop(ctx context.Context) error            { return r.call(ctx, "stop", nil, nil) }
func (r *airPlayRenderer) Seek(context.Context, time.Duration) error { return ErrUnsupported }
func (r *airPlayRenderer) CanSeek() bool                             { return false }

// StatusInterval checks HomePod's NAS-owned stream completion twice per second.
// The bridge reports "finished" as soon as its RAOP stream task ends, so this
// bounds normal end-of-track detection latency without increasing polling for
// DLNA or Chromecast devices.
func (r *airPlayRenderer) StatusInterval() time.Duration { return 500 * time.Millisecond }
func (r *airPlayRenderer) SetVolume(ctx context.Context, v int) error {
	return r.call(ctx, "volume", map[string]int{"value": v}, nil)
}

// ReadVolume asks the bridge what the speaker's volume is right now. The bridge keeps a
// cache so status reads stay cheap, which means only an explicit read shows a change made
// with Siri, the Home app or the speaker itself.
func (r *airPlayRenderer) ReadVolume(ctx context.Context) (int, error) {
	var s struct {
		Volume int `json:"volume"`
	}
	if err := r.call(ctx, "volume_read", nil, &s); err != nil {
		return 0, err
	}
	return s.Volume, nil
}
func (r *airPlayRenderer) Status(ctx context.Context) (Status, error) {
	var s struct {
		State    string `json:"state"`
		Position int64  `json:"position_ms"`
		Duration int64  `json:"duration_ms"`
		Volume   int    `json:"volume"`
		Error    string `json:"error"`
	}
	if err := r.call(ctx, "status", nil, &s); err != nil {
		return Status{}, err
	}
	state := s.State
	if state == "stopped" {
		state = Stopped
	}
	if state == "playing" {
		state = Playing
	}
	if state == "paused" {
		state = Paused
	}
	return Status{State: state, Position: time.Duration(s.Position) * time.Millisecond, Duration: time.Duration(s.Duration) * time.Millisecond, Volume: s.Volume, Err: s.Error}, nil
}
func (r *airPlayRenderer) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = r.call(ctx, "stop", nil, nil)
}

func airPlayOpen(base string, d Device, transcode bool) Renderer {
	return &airPlayRenderer{client: newAirPlayClient(base), ident: d.Location, transcode: transcode}
}

// parseAirPlayBase validates an optional sidecar URL without requiring the sidecar to be up.
func parseAirPlayBase(raw string) string {
	if raw == "" {
		return "http://127.0.0.1:8765"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return strings.TrimRight(raw, "/")
}
