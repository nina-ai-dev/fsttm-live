// Package mobile is the voice's Android bridge (gomobile bind): the app's Java side feeds the
// mic's PCM in (Mic) and plays what comes back (Speaker); her panel (127.0.0.1:8770) is what the
// app's WebView shows. A persona embedded in the app registers its own checks (Register) from its
// package's init, so the wrapper knows no persona: it is bound together with one
// (gomobile bind github.com/nina-ai-dev/fsttm-live/pkg/mobile <persona's package>).
//
// The persona's dialogue (SetPersona) is fsttm-live's own: the app's mic is its remote microphone
// (RemoteFrame, on while the app is in front: Listen), her voice its remote listener (RemoteVoice,
// streamed to Speaker.Voice), her panel the web plugin's page on 127.0.0.1:8770. The app opens her own pages only
// (the maintainer, 2026-12-05): her setup's guide in her setup mode, else her panel. The plain start page and the
// developer page (127.0.0.1:8771: keys typed, a level meter, an echo, checks) are gone; her place for the weather is a
// step of her own setup.
package mobile

import (
	"context"
	"encoding/json"
	"fmt"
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
	// Hush: the app's own sound (its radio) paused while the person and she talk (dialogue.Husher: her name heard, or
	// awake, words meant for her), remembered; Continue: only what was paused resumes, only if nothing stopped or
	// changed it since. Idempotent.
	Hush()
	Continue()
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
// and its guided setup only (nina-live's App.SetupOnly), and the app shows that guide.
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

// panel is the page to open now: her setup's guide in her setup mode, else her panel. Called with mu held.
func panel() string {
	if setupMode && setupURL != "" {
		return setupURL
	}
	return panelURL
}

// SetupMode is told by the persona as it starts: on, it runs for its guided setup only (no keys yet); its setup's
// restart (the app's app.restart) starts it again whole.
func SetupMode(on bool) {
	mu.Lock()
	defer mu.Unlock()
	setupMode = on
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
	switch kind { // what plays, for the mic's level (radio leak) and the duck
	case "radio.play":
		radioOn.Store(out["status"] != "error")
		if u, _ := out["usage"].(string); u != "" {
			radioUsage.Store(u)
		}
	case "radio.stop":
		radioOn.Store(false)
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
	if kind == "radio" {
		radioOn.Store(false)
	}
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
	started bool // Start ran in this process (a new Activity: the persona runs on)
)

// Register adds a persona's check (called from its init). The page that showed them is gone; they are kept for a
// developer item of her own settings.
func Register(name string, fn func(dir string) string) {
	mu.Lock()
	defer mu.Unlock()
	checks[name] = fn
}

// Start starts the persona and returns "" (the page the app opens is Panel's, once Status is running); files is the
// app's files directory, tz the device's time zone (Go on Android is in UTC unless told: she said "five past six" at
// 20:05, 2026-11-27). No page of its own is served.
func Start(files, tz string, sp Speaker) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if started { // a new Activity in the same process: the persona runs on; its voice goes to the new speaker
		speaker = sp
		return "", nil
	}
	if loc, err := time.LoadLocation(tz); err == nil && tz != "" {
		time.Local = loc
	}
	dir, speaker, started = files, sp, true
	if persona != nil {
		startPersona()
	}
	return "", nil
}

// startPersona runs the persona (again, after a failed start: a key just given). Called with mu held.
func startPersona() {
	ctx, c := context.WithCancel(context.Background())
	cancel, status, setupMode = c, "starting", false
	go run(ctx, persona, dir, speaker)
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
	d.OnHush(appHusher{}) // the app's radio stops while the person and she talk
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
// its setup's page, SetSetupPanel's).
func Panel() string { mu.Lock(); defer mu.Unlock(); return panel() }

// Stop ends the persona (the process ending; an Activity's end does not call it).
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	started = false
	if cancel != nil {
		cancel()
		cancel = nil
	}
}

// Mic takes a chunk of the mic's PCM (s16le mono at Rate): the persona hears it, in order.
// WakeMic is the plain microphone's audio for her wake word alone (dialogue.WakeFrame), from a second recording
// beside Mic's echo-cancelled one; its level is logged every two seconds (wake_mic: rms_db, max_db its loudest
// frame, speaking, radio: what her name must be heard over).
func WakeMic(pcm []byte) {
	if len(pcm) < 2 {
		return
	}
	mu.Lock()
	d := dlg
	mu.Unlock()
	if d == nil {
		return
	}
	d.WakeFrame(pcm)
	wakeLevel(d, pcm)
}

func Mic(pcm []byte) {
	if len(pcm) < 2 {
		return
	}
	mu.Lock()
	d := dlg
	mu.Unlock()
	if d != nil {
		d.RemoteFrame(pcm)
		micLevel(d, pcm)
	}
}
