// Package mobile is the voice's Android bridge (gomobile bind): the app's Java side feeds the
// mic's PCM in (Mic) and plays what comes back (Speaker); her panel (127.0.0.1:8770) is what the
// app's WebView shows. A persona embedded in the app registers its own checks (Register) from its
// package's init, so the wrapper knows no persona: it is bound together with one
// (gomobile bind github.com/nina-ai-dev/fsttm-live/pkg/mobile <persona's package>).
//
// The persona's dialogue (SetPersona) is fsttm-live's own: the app's mic is its remote microphone
// (RemoteFrame, on while the app is in front: Listen), her voice its remote listener (RemoteVoice,
// streamed to Speaker.Voice), her panel the web plugin's page on 127.0.0.1:8770. The proof page
// (127.0.0.1:8771: a level meter, a 3 s echo, the persona's checks, the Go heap) stays for checking.
package mobile

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/fsttm-live/pkg/dialogue"
)

// Rate is the PCM the bridge carries: 16 kHz, mono, s16le (the dialog's).
const Rate = 16000

// Speaker is implemented in Java (AudioTracks): Play gets s16le mono PCM at Rate (the echo, one
// piece); Voice her speech as it streams, s16le mono at VoiceRate; Cut drops what Voice holds (she
// was interrupted).
type Speaker interface {
	Play(pcm []byte)
	Voice(pcm []byte)
	Cut()
}

// VoiceRate is her voice's rate (the Live model's audio).
const VoiceRate = 24000

// Persona starts the embedded persona's dialogue (its plugins started: the panel), files the app's
// files directory; the bridge runs it, feeds it the mic and plays its voice.
type Persona func(ctx context.Context, files string) (*dialogue.Dialogue, error)

var (
	persona  Persona
	dlg      *dialogue.Dialogue
	status   = "no persona"
	listenOn bool
	cancel   context.CancelFunc
)

// SetPersona registers the embedded persona (from its package's init).
func SetPersona(p Persona) {
	mu.Lock()
	defer mu.Unlock()
	persona, status = p, "not started"
}

// panelURL is the page the app opens once the persona runs: the web plugin's own panel unless the
// persona has a screen of its own (SetPanel: Nina's face, served from the plugin's static files).
var panelURL = "http://127.0.0.1:8770/"

// SetPanel sets the page the app shows once the persona runs (from its package's init).
func SetPanel(url string) {
	mu.Lock()
	defer mu.Unlock()
	panelURL = url
}

// Her setup mode (PROTOTYPE s-5621d2ba "gemini-without-paste"): a persona that starts without its keys runs its panel
// and its guided setup only (nina-live's App.SetupOnly), and the app shows that guide instead of the bare key form.
var (
	setupURL  string // the guide's page (SetSetupPanel)
	setupMode bool   // this start of the persona is its setup mode (SetupMode)
)

// SetSetupPanel sets the page the app shows while the persona runs in its setup mode (from its package's init).
func SetSetupPanel(url string) {
	mu.Lock()
	defer mu.Unlock()
	setupURL = url
}

// SetupMode is told by the persona as it starts: on, it runs for its guided setup only (no keys yet); its setup's
// restart (the app's app.restart) starts it again whole.
func SetupMode(on bool) {
	mu.Lock()
	defer mu.Unlock()
	setupMode = on
}

// startPage: this page's address with the persona in its setup mode: what is still missing of the keys typed here
// (optional ones: her place) first, then on to her setup
const startPage = "http://127.0.0.1:8771/?setup"

// panel is the page to open now: her setup's guide in her setup mode (the start page first while a key typed there is
// missing), else her panel. Called with mu held.
func panel() string {
	if setupMode && setupURL != "" {
		for _, k := range missingKeys() {
			if !k.Optional || !startPassed { // an optional one (her place) is asked once: "Next: her setup" passes it
				return startPage
			}
		}
		return setupURL
	}
	return panelURL
}

// startPassed: the person went on from the start page to her setup, leaving its optional keys empty (until the app
// restarts). Guarded by mu.
var startPassed bool

// missingKeys: the keys typed on the start page whose files are not there yet. Called with mu held.
func missingKeys() []Key {
	var out []Key
	for _, k := range keys {
		if _, err := os.Stat(filepath.Join(dir, k.Path)); err != nil {
			out = append(out, k)
		}
	}
	return out
}

// Device is implemented in Java: the device's own actions, a fixed list the app knows (radio.play
// {url, volume}, radio.stop, radio.volume {volume}: its own MediaPlayer, ducked under her voice;
// alarm.set {hour, minute, label}, timer.set {seconds, label}, alarms.show: the Clock app's
// intents). Act takes the kind and its arguments as JSON and answers JSON ({"status": …, …}).
// No action outside the list: the persona's tools name a kind, never an intent.
type Device interface {
	Act(kind, args string) string
}

var device Device

// SetDevice is called by the app with its Device, before Start.
func SetDevice(d Device) {
	mu.Lock()
	defer mu.Unlock()
	device = d
}

// Act runs one of the device's actions for the persona (Go side): its result, or an error when the
// app has no device or the action failed.
func Act(kind string, args map[string]any) (map[string]any, error) {
	mu.Lock()
	d := device
	mu.Unlock()
	if d == nil {
		return nil, fmt.Errorf("no device here")
	}
	if args == nil {
		args = map[string]any{} // JSON {} (not null: the app's parser wants an object)
	}
	b, _ := json.Marshal(args)
	var out map[string]any
	if err := json.Unmarshal([]byte(d.Act(kind, string(b))), &out); err != nil {
		return nil, fmt.Errorf("%s: the app's answer: %v", kind, err)
	}
	if s, _ := out["status"].(string); s == "error" {
		msg, _ := out["error"].(string)
		return out, fmt.Errorf("%s: %s", kind, msg)
	}
	return out, nil
}

var onStopped func(kind, what, why string)

// OnStopped is told what of the device's own stopped without the persona asking (from its start; Java can't call it).
func OnStopped(f func(kind, what, why string)) {
	mu.Lock()
	defer mu.Unlock()
	onStopped = f
}

// Stopped is called by the app when something the persona started on the device (Act) stopped and she did not ask:
// kind "radio", what its URL, why "person" (its stop button) or the failure. It returns at once. Without it she
// believes it still plays (the user, 2026-12-01: the radio stopped by its button, and she still slept after each
// reply, as while it plays).
func Stopped(kind, what, why string) {
	mu.Lock()
	f := onStopped
	mu.Unlock()
	if f != nil {
		go f(kind, what, why) // the app's UI thread: her rules' stop calls the app back
	}
}

var (
	mu      sync.Mutex
	checks  = map[string]func(dir string) string{}
	dir     string
	speaker Speaker
	srv     *http.Server
	level   struct {
		RMS, Peak float64
		Frames    int64
		At        time.Time
	}
	rec struct {
		want int
		buf  []byte
		done chan struct{}
	}
)

// Register adds a persona's check, shown as a button on the page (called from its init).
func Register(name string, fn func(dir string) string) {
	mu.Lock()
	defer mu.Unlock()
	checks[name] = fn
}

// Start serves the proof page on 127.0.0.1:8771, starts the persona, and returns the page's URL;
// files is the app's files directory, tz the device's time zone (Go on Android is in UTC unless
// told: she said "five past six" at 20:05, 2026-11-27).
func Start(files, tz string, sp Speaker) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil { // a new Activity in the same process: the persona runs on; its voice goes to the new speaker
		speaker = sp
		return "http://127.0.0.1:8771/", nil
	}
	if loc, err := time.LoadLocation(tz); err == nil && tz != "" {
		time.Local = loc
	}
	dir, speaker = files, sp
	ln, err := net.Listen("tcp", "127.0.0.1:8771")
	if err != nil {
		return "", err
	}
	m := http.NewServeMux()
	m.HandleFunc("/", page)
	m.HandleFunc("/api/level", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		l := level
		mu.Unlock()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		writeJSON(w, map[string]any{"rms": l.RMS, "peak": l.Peak, "frames": l.Frames, "live": time.Since(l.At) < time.Second,
			"heap_mb": float64(ms.HeapAlloc) / 1e6, "sys_mb": float64(ms.Sys) / 1e6, "goroutines": runtime.NumGoroutine()})
	})
	m.HandleFunc("/api/echo", echo)
	m.HandleFunc("/api/status", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		st := map[string]any{"status": status, "panel": panel(), "listening": listenOn}
		if setupMode && setupURL != "" {
			st["setup"] = setupURL // her guide, after the start page's keys
		}
		writeJSON(w, st)
	})
	m.HandleFunc("/api/checks", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		var names []string
		for n := range checks {
			names = append(names, n)
		}
		mu.Unlock()
		sort.Strings(names)
		writeJSON(w, names)
	})
	m.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fn := checks[r.URL.Query().Get("name")]
		d := dir
		mu.Unlock()
		if fn == nil {
			http.Error(w, "no such check", 404)
			return
		}
		writeJSON(w, map[string]string{"result": fn(d)})
	})
	m.HandleFunc("GET /api/keys", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		out := []map[string]any{}
		for _, k := range keys {
			_, err := os.Stat(filepath.Join(dir, k.Path))
			out = append(out, map[string]any{"name": k.Name, "label": k.Label, "optional": k.Optional, "set": err == nil})
		}
		writeJSON(w, out)
	})
	m.HandleFunc("POST /api/keys", saveKeys)
	m.HandleFunc("POST /api/onward", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		startPassed = true
		p := panel()
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"panel": p})
	})
	srv = &http.Server{Handler: m}
	go srv.Serve(ln)
	if persona != nil {
		startPersona()
	}
	return "http://127.0.0.1:8771/", nil
}

// startPersona runs the persona (again, after a failed start: a key just given). Called with mu held.
func startPersona() {
	ctx, c := context.WithCancel(context.Background())
	cancel, status, setupMode = c, "starting", false
	go run(ctx, persona, dir, speaker)
}

// Key is a credential file the persona needs, under the app's files (the user types it on the
// start page; it never leaves the device's private storage).
type Key struct {
	Name, Label, Path string
	Optional          bool
}

var keys []Key

// SetKeys registers the persona's credential files (from its package's init).
func SetKeys(k ...Key) {
	mu.Lock()
	defer mu.Unlock()
	keys = k
}

// saveKeys writes the keys given ({name: value}), 0600, then starts the persona again if it had failed.
func saveKeys(w http.ResponseWriter, r *http.Request) {
	// JSON only: a page elsewhere on the device (a form's or a fetch's text/plain, which needs no preflight) cannot
	// write her keys through 127.0.0.1; application/json from another origin needs a preflight this server never answers
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "Content-Type: application/json", http.StatusUnsupportedMediaType)
		return
	}
	var in map[string]string
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "a JSON object of keys", 400)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	saved := 0
	for _, k := range keys {
		v := strings.TrimSpace(in[k.Name])
		if v == "" {
			continue
		}
		p := filepath.Join(dir, k.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		saved++
	}
	if saved > 0 && strings.HasPrefix(status, "error") && persona != nil {
		startPersona()
	}
	writeJSON(w, map[string]any{"saved": saved, "status": status})
}

// run starts the persona's dialogue and runs it until the app stops it.
func run(ctx context.Context, p Persona, files string, sp Speaker) {
	d, err := p(ctx, files)
	mu.Lock()
	if err != nil {
		status = "error: " + err.Error()
		mu.Unlock()
		return
	}
	dlg, status = d, "running"
	on := listenOn
	mu.Unlock()
	d.RemoteVoice(func(pcm []byte) { // the current speaker (the Activity may have been made again since)
		mu.Lock()
		cur := speaker
		mu.Unlock()
		if cur == nil {
			return
		}
		if pcm == nil {
			cur.Cut()
			return
		}
		cur.Voice(pcm)
	})
	if on {
		go func() { time.Sleep(time.Second); d.RemoteMic(true) }() // once its engine runs
	}
	err = d.Run(ctx)
	mu.Lock()
	dlg = nil
	if err != nil {
		status = "error: " + err.Error()
	} else {
		status = "stopped"
	}
	mu.Unlock()
}

// Listen: the app in front (on) or not: the persona hears the mic only while it is in front.
func Listen(on bool) {
	mu.Lock()
	listenOn = on
	d := dlg
	mu.Unlock()
	if d != nil {
		d.RemoteMic(on)
	}
}

// Status is the persona's state: no persona, not started, starting, running, stopped, error: ….
func Status() string { mu.Lock(); defer mu.Unlock(); return status }

// Panel is the page the app opens once the persona runs (SetPanel's, else the web plugin's panel; in its setup mode
// its setup's page, SetSetupPanel's, after the start page while a key typed there is missing).
func Panel() string { mu.Lock(); defer mu.Unlock(); return panel() }

// Stop ends the page's server and the persona (the process ending; an Activity's end does not call it).
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		srv.Close()
		srv = nil
	}
	if cancel != nil {
		cancel()
		cancel = nil
	}
}

// Mic takes a chunk of the mic's PCM (s16le mono at Rate): its level, and the echo's recording.
func Mic(pcm []byte) {
	n := len(pcm) / 2
	if n == 0 {
		return
	}
	var sum, peak float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		sum += v * v
		peak = math.Max(peak, math.Abs(v))
	}
	mu.Lock()
	d := dlg
	if rec.want > 0 { // not while the echo records
		d = nil
	}
	mu.Unlock()
	if d != nil { // the persona hears it, in order
		d.RemoteFrame(pcm)
	}
	mu.Lock()
	defer mu.Unlock()
	level.RMS, level.Peak, level.Frames, level.At = math.Sqrt(sum/float64(n)), peak, level.Frames+int64(n), time.Now()
	if rec.want > 0 {
		rec.buf = append(rec.buf, pcm...)
		if len(rec.buf) >= rec.want {
			rec.want = 0
			close(rec.done)
		}
	}
}

// echo records 3 s from the mic and plays it back through the speaker.
func echo(w http.ResponseWriter, _ *http.Request) {
	mu.Lock()
	if rec.want > 0 {
		mu.Unlock()
		http.Error(w, "already recording", 409)
		return
	}
	rec.want, rec.buf, rec.done = 3*Rate*2, nil, make(chan struct{})
	done, sp := rec.done, speaker
	mu.Unlock()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		mu.Lock()
		rec.want = 0
		mu.Unlock()
		http.Error(w, "no mic audio (is the app in front, the mic permitted?)", 504)
		return
	}
	mu.Lock()
	pcm := rec.buf
	mu.Unlock()
	if sp != nil {
		sp.Play(pcm)
	}
	writeJSON(w, map[string]any{"played_s": float64(len(pcm)) / 2 / Rate})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, pageHTML)
}
