package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestToneIsServedWithoutASession(t *testing.T) {
	s, _ := newServer(t)
	h := s.Handler()
	for _, hz := range toneFreqs {
		rec := raw(t, h, "/api/sync/tone/"+itoa(hz))
		if rec.Code != http.StatusOK {
			t.Fatalf("%d: %d", hz, rec.Code)
		}
		body := rec.Body.Bytes()
		if len(body) < 44 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WAVE" {
			t.Fatalf("%d: not a wav", hz)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "audio/wav") {
			t.Fatalf("%d: content type %q", hz, ct)
		}
	}
	rec := raw(t, h, "/api/sync/tone/4321")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a made-up frequency must be refused: %d", rec.Code)
	}
}

func TestToneIsLongEnoughToTime(t *testing.T) {
	// Three 45 ms clicks 150 ms apart: a little under half a second, and no longer.
	if got := len(toneWAV(1000)); got < 16000 || got > 26000 {
		t.Fatalf("tone length %d bytes", got)
	}
}

func TestBeepNeedsAPublicURLTheSpeakerCanReach(t *testing.T) {
	s, token := newServer(t)
	h := s.Handler()
	at := time.Now().Add(time.Second).UnixMilli()
	rec := postJSON(t, h, "/api/sync/beep", token, map[string]any{"id": "dlna-x", "hz": 1000, "at_ms": at})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "public_base_url") {
		t.Fatalf("beep without a reachable base URL: %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, h, "/api/sync/beep", token, map[string]any{"id": "dlna-x", "hz": 1234, "at_ms": at})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a made-up frequency must be refused: %d", rec.Code)
	}
}

func TestMeasuredLatencySurvivesAndIsSeparate(t *testing.T) {
	s, token := newServer(t)
	h := s.Handler()
	rec := putJSON(t, h, "/api/sync/offsets/dlna-x", token, map[string]any{"latency_ms": 1800})
	if rec.Code != http.StatusOK {
		t.Fatalf("latency: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Offsets map[string]int `json:"offsets"`
		Latency map[string]int `json:"latency"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Latency["dlna-x"] != 1800 || len(out.Offsets) != 0 {
		t.Fatalf("latency must not become an offset: %#v", out)
	}
	rec, body := do(t, h, "/api/sync/offsets", token)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	if lat := body["latency"].(map[string]any); lat["dlna-x"].(float64) != 1800 {
		t.Fatalf("latency did not persist: %#v", body)
	}
}

func itoa(v int) string { return strconv.Itoa(v) }

// raw sends a GET and keeps the body bytes: the tone is audio, not JSON.
func raw(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func postJSON(t *testing.T, h http.Handler, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return sendJSON(t, h, http.MethodPost, path, token, body)
}

func putJSON(t *testing.T, h http.Handler, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return sendJSON(t, h, http.MethodPut, path, token, body)
}

func sendJSON(t *testing.T, h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "trackferry")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
