package cast

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestAirPlayRendererUsesBridgeAndReportsNoSeek(t *testing.T) {
	var pathMu sync.Mutex
	var gotPath string
	var offsets []float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathMu.Lock()
		gotPath = r.URL.Path
		pathMu.Unlock()
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s", r.Method)
		}
		switch r.URL.Path {
		case "/devices/homepod-id/load":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["url"] != "http://nas/song.mp3" {
				t.Fatalf("load URL = %#v", body["url"])
			}
			if body["type"] != "audio/mpeg" || body["duration_ms"] != float64(9000) {
				t.Fatalf("load media hints = %#v", body)
			}
			pathMu.Lock()
			offsets = append(offsets, body["start_ms"].(float64))
			pathMu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/devices/homepod-id/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"playing","position_ms":1200,"duration_ms":9000,"volume":42}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	r := &airPlayRenderer{client: newAirPlayClient(server.URL), ident: "homepod-id"}
	if err := r.Load(context.Background(), Media{URL: "http://nas/song.mp3", Type: "audio/mpeg", Duration: 9 * time.Second}, 0); err != nil {
		t.Fatal(err)
	}
	pathMu.Lock()
	path := gotPath
	pathMu.Unlock()
	if path != "/devices/homepod-id/load" {
		t.Fatalf("path = %s", path)
	}
	if r.CanSeek() {
		t.Fatal("HomePod RAOP must not advertise seeking")
	}
	if got := r.StatusInterval(); got != 500*time.Millisecond {
		t.Fatalf("HomePod status interval = %s, want 500ms", got)
	}
	if err := r.Seek(context.Background(), time.Second); err != ErrUnsupported {
		t.Fatalf("Seek error = %v, want ErrUnsupported", err)
	}
	if err := r.Load(context.Background(), Media{URL: "http://nas/song.mp3", Type: "audio/mpeg", Duration: 9 * time.Second}, 2500*time.Millisecond); err != nil {
		t.Fatalf("offset Load error = %v", err)
	}
	pathMu.Lock()
	gotOffsets := append([]float64(nil), offsets...)
	pathMu.Unlock()
	if len(gotOffsets) != 2 || gotOffsets[0] != 0 || gotOffsets[1] != 2500 {
		t.Fatalf("load offsets = %#v", gotOffsets)
	}
	status, err := r.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != Playing || status.Position != 1200*time.Millisecond || status.Duration != 9*time.Second || status.Volume != 42 {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestManagerMirrorsXiaomiURLOnlyToEnabledHomePods(t *testing.T) {
	var mu sync.Mutex
	var loaded []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/devices/homepod-id/load" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		loaded = append(loaded, body["url"].(string))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	m := &Manager{AirPlayURL: server.URL, on: map[string]Device{
		"airplay-homepod": {ID: "airplay-homepod", Name: "HomePod", Kind: AirPlay, Location: "homepod-id"},
		"dlna-speaker":    {ID: "dlna-speaker", Name: "DLNA", Kind: DLNA, Location: "http://speaker/desc.xml"},
	}}
	if err := m.MirrorURL(context.Background(), "http://nas/stream/track.mp3"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(loaded) != 1 || loaded[0] != "http://nas/stream/track.mp3" {
		t.Fatalf("mirrored URLs = %#v", loaded)
	}
}

func TestManagerNewerMirrorURLWinsWhenLoadsOverlap(t *testing.T) {
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	var loaded []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/devices/homepod-id/load" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		url := body["url"].(string)
		mu.Lock()
		loaded = append(loaded, url)
		mu.Unlock()
		if url == "http://nas/old.mp3" {
			close(firstEntered)
			<-releaseFirst
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	m := &Manager{AirPlayURL: server.URL, on: map[string]Device{
		"airplay-homepod": {ID: "airplay-homepod", Name: "HomePod", Kind: AirPlay, Location: "homepod-id"},
	}}
	oldDone := make(chan error, 1)
	go func() { oldDone <- m.MirrorURL(context.Background(), "http://nas/old.mp3") }()
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("first mirror load did not reach the bridge")
	}

	newDone := make(chan error, 1)
	go func() { newDone <- m.MirrorURL(context.Background(), "http://nas/new.mp3") }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		generation := m.mirrorGeneration
		m.mu.Unlock()
		if generation >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("new mirror request did not register")
		}
		time.Sleep(time.Millisecond)
	}
	close(releaseFirst)

	if err := <-oldDone; err != nil {
		t.Fatal(err)
	}
	if err := <-newDone; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(loaded) != 2 || loaded[0] != "http://nas/old.mp3" || loaded[1] != "http://nas/new.mp3" {
		t.Fatalf("mirror order = %#v, want old then latest new URL", loaded)
	}
}
