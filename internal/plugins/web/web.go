// Package web is the panel plugin: Nina's preferences (mic, voice, the Live voice, the local
// voice, the narration knob), her state (the floor, attention) and the conversation as it
// happens, in one page: on a desktop, or a Raspberry Pi's screen in kiosk mode.
//
//	GET  /              the panel
//	GET  /api/state     {prefs, status, choices}
//	POST /api/prefs     a partial prefs object: applied and saved in the config
//	POST /api/do        {action, arg}: talk, wake, sleep, stop, mic, voice, type, say, note
//	GET  /api/events    the event stream (server-sent events), status included
//	GET  /api/conversation  the last turns and her replies (a screen starting shows the conversation so far)
//
// Her events are numbered (order.go): each "ev" on the stream has an id line, "<run>.<seq>"; /api/state says "run" and
// "through", and /api/conversation and /api/recent say them in two headers. A screen that takes the stream and then
// reads a snapshot applies the events numbered above its "through", and so shows nothing twice and loses nothing.
//
//	POST /api/screen    what a screen shows (the open card, the glyphs, the stage): kept with a revision, in /api/state's
//	                    facts.screen, and told to every screen as a "screen" event (a write from an older revision: 409)
package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"html"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

//go:embed static
var static embed.FS

type Web struct {
	// Addr: where her panel's HTTP listens (default ":8770"); "" none: her panel on gRPC alone (Grpc, a build with the
	// tag grpc), its calls answered by the same handler in process and no page, API or event stream served over HTTP
	// (a car's core: gRPC its only transport).
	Addr string `yaml:"addr"`
	// AllowOrigin: the pages of these origins may use the API from their own (Home Assistant's
	// dashboard, http://homeassistant.local:8123: its Nina card reads the state and the events and
	// sets the prefs); "" none, "*" any
	AllowOrigin []string `yaml:"allow_origin"`
	// Static: more files served, URL prefix → directory (acasa's ha-ui www/nina at /nina/: Nina's
	// own screen, her card and personas, up before Home Assistant is)
	Static map[string]string `yaml:"static"`
	// Remote: where "/" leads a page that came through a proxy (Tailscale serve: from outside, the
	// user, 2026-11-25: just Nina, /nina/shell.html); a local visit keeps this panel. "" none.
	Remote string `yaml:"remote"`
	// Home: where "/" leads every visit, a local one too (her own screen, /nina/shell.html: the dashboard at the
	// panel's address, the user, 2026-12-02); this panel is then at /panel. "" none: "/" is this panel.
	Home string `yaml:"home"`
	// Writers: who may change her (every request but a read, and her remote microphone): "local" (this device),
	// "tailnet" (the owner's private network, through Tailscale's proxy or directly), or networks (192.168.1.0/24).
	// Empty: anyone who reaches the panel, the owner's choice for a home they control (2026-11-29); set it where she
	// sits on a shared network (the roadmap's must-have, 2026-11-30).
	Writers []string `yaml:"writers"`
	// TokenFile: her panel's own token, in a file of the account she runs in (token.go): every request carries it.
	// "" none (a kiosk, the app, a home of one person).
	TokenFile string `yaml:"token_file"`
	// Cookie: the name of the cookie a page keeps the token in (default nina_panel, as before; a host names its own).
	Cookie string `yaml:"cookie"`
	// Guests: her panel guarded on the network, and its hour-long guest sessions by a QR code on her screen
	// (guest.go). Unset: as before (her token alone, if TokenFile is set).
	Guests *Guests `yaml:"guests"`
	// Title: the name the panel's page shows (its title, heading, and the voice's name in its labels). Default "Nina",
	// as before; a host names its own.
	Title string `yaml:"title"`
	// Grpc: the address her panel is also served on over gRPC (api/panel/v1/panel.proto: the same calls, the same JSON,
	// through the same checks), e.g. "127.0.0.1:8771"; "" none. Only a build with the tag grpc has it (grpc.go): a
	// build without says so in its log and serves HTTP alone (the qt-view design, step 3).
	Grpc string `yaml:"grpc"`

	// micDir: where her wake word's sound is kept around each utterance (prefs.mic_dump, a debug switch)
	micDir string

	mu     sync.Mutex
	facts  map[string]map[string]any // the last event of each sticky kind (persona), for /api/state
	recent []map[string]any          // what she did lately (recentKinds), for /api/recent: the activity card
	convo  []map[string]any          // the conversation as it passed (convoKinds), for /api/conversation
	screen map[string]any            // what her screens show, as the last write left it (/api/screen), in /api/state's facts
	host   plugin.Host               // its host while it runs: the screen's writes are told through it ("screen" events)
	scrMu  sync.Mutex                // one write of the screen at a time, its event told in the order of the revisions
	epoch  int64                     // when it started (Unix ms): the screen's revisions are this run's (a restart: anew)
	sess   *sessions                 // her remote terminals, taking turns at her floor (/api/audio)
	kinds  map[string]plugin.Kind    // every event kind it treats: its own, and its host's declared ones (Run)
	order                            // her events' numbers, and the streams they are told to (order.go)
}

// builtinKinds: fsttm-live's own lists below, as one table.
var builtinKinds = func() map[string]plugin.Kind {
	m := map[string]plugin.Kind{}
	set := func(from map[string]bool, f func(*plugin.Kind)) {
		for k, on := range from {
			if on {
				x := m[k]
				f(&x)
				m[k] = x
			}
		}
	}
	set(shown, func(k *plugin.Kind) { k.Shown = true })
	set(sticky, func(k *plugin.Kind) { k.Sticky = true })
	set(recentKinds, func(k *plugin.Kind) { k.Recent = true })
	set(convoKinds, func(k *plugin.Kind) { k.Convo = true })
	return m
}()

// kindsOf: fsttm-live's own kinds, and the host's declared ones (plugin.Kinds) beside them: a declared kind adds what
// it is declared for.
func kindsOf(h plugin.Host) map[string]plugin.Kind {
	m := maps.Clone(builtinKinds)
	if d, ok := h.(plugin.Kinds); ok {
		for k, v := range d.Kinds() {
			x := m[k]
			x.Shown, x.Sticky, x.Recent, x.Convo = x.Shown || v.Shown, x.Sticky || v.Sticky, x.Recent || v.Recent, x.Convo || v.Convo
			m[k] = x
		}
	}
	return m
}

// kind: what it does with an event of kind k (fsttm-live's own lists before Run).
func (w *Web) kind(k string) plugin.Kind {
	if w.kinds != nil {
		return w.kinds[k]
	}
	return builtinKinds[k]
}

// recentKinds are what the activity card shows: her tool calls, her mood, who is there, surprises.
var recentKinds = map[string]bool{"tool": true, "persona": true, "presence": true, "surprises": true, "ui": true}

// convoKinds are the conversation's events a screen starting shows again (nina-live docs/design/screens-presenter.md):
// the turns (the person's words, typed or said, and the notes) and her replies; 120 kept.
var convoKinds = map[string]bool{"turn": true, "stop_done": true, "reply_done": true, "explanation": true} // stop_done: the person's line (dialog.Config.StopDone)

// keep records an event for /api/conversation when it is one of the conversation's.
func (w *Web) keep(k string, e map[string]any) {
	if !w.kind(k).Convo {
		return
	}
	r := map[string]any{"at": time.Now().Unix()}
	for kk, v := range e {
		r[kk] = v
	}
	w.convo = append(w.convo, r)
	if len(w.convo) > 120 {
		w.convo = w.convo[len(w.convo)-120:]
	}
}

// conversation answers the conversation so far, oldest first.
func (w *Web) conversation(rw http.ResponseWriter, _ *http.Request) {
	w.mu.Lock()
	out := append([]map[string]any{}, w.convo...)
	w.through(rw.Header())
	w.mu.Unlock()
	writeJSON(rw, out)
}

// setScreen: a screen's write of what her screens show (at most 64 KiB of JSON), kept by writeScreen. A write that
// names the revision it was made from ("rev") and is not the last is refused (409) with the record as it is now.
func (w *Web) setScreen(rw http.ResponseWriter, r *http.Request) {
	var v map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&v); err != nil {
		jsonError(rw, err)
		return
	}
	rec, ok := w.writeScreen(v)
	if !ok {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusConflict)
		json.NewEncoder(rw).Encode(map[string]any{"error": "stale: the screen has changed since", "screen": rec})
		return
	}
	writeJSON(rw, map[string]any{"ok": true, "rev": rec["rev"]})
}

// writeScreen: what her screens show, kept once for every screen (the presenter's record, in her core: a browser and
// a head unit draw the same). A write replaces the fields it names and keeps the others (a view that tells only the
// card it opened leaves the rest); each write takes the next revision ("rev") and its time ("at"), and is told to every
// screen as a "screen" event, the whole record, through the host (each stream, HTTP or gRPC, has it). A write that
// names the revision it was made from, when that is not the last, changes nothing: the record as it is now comes back
// (false), so a screen that missed a change does not undo it. With no "rev" a write is taken (her web screens: the last
// write is the record). The revisions are this run's: "epoch" (when her panel started) tells a restart from a change.
// Her core writes it too: a host event "screen_set" with the fields it sets. A write may also name guests by key
// against the record as it is: "put" ({key: guest}) and "drop" ([key]), applied after its other fields; and its open
// card with "openWas" (the open card it saw: its openGuest applies only when the record's is still that one).
func (w *Web) writeScreen(v map[string]any) (map[string]any, bool) {
	w.scrMu.Lock()
	defer w.scrMu.Unlock()
	w.mu.Lock()
	cur, _ := w.screen["rev"].(int64)
	if base, named := v["rev"]; named {
		if b, ok := base.(float64); !ok || int64(b) != cur {
			rec := w.screen
			w.mu.Unlock()
			if rec == nil {
				rec = map[string]any{"rev": int64(0)}
			}
			return rec, false
		}
	}
	rec := make(map[string]any, len(w.screen)+len(v))
	for k, x := range w.screen {
		if k != "from" { // who wrote: that write's alone (a screen ignores its own write told back, not the next one)
			rec[k] = x
		}
	}
	was, cas := v["openWas"]
	for k, x := range v {
		switch {
		case k == "put" || k == "drop" || k == "openWas":
		case k == "openGuest" && cas && !sameOpen(w.screen["openGuest"], was): // the open card changed since this write's view: kept
		default:
			rec[k] = x
		}
	}
	putDrop(rec, v["put"], v["drop"])
	rec["rev"], rec["at"], rec["epoch"] = cur+1, time.Now().Unix(), w.epoch
	w.screen = rec
	h := w.host
	w.mu.Unlock()
	if h != nil {
		h.Log("screen", rec)
	}
	return rec, true
}

// sameOpen: the record's open card is the one a write saw (openWas; none: null or "").
func sameOpen(cur, was any) bool {
	c, _ := cur.(string)
	w, _ := was.(string)
	return c == w
}

// putDrop: a write's guests by key, against the record as it is (her core's: a tool's card put, one gone; no need to
// know the others, which a person may have changed a moment before): put sets each one named, drop takes each away
// (and the open card with it).
func putDrop(rec map[string]any, put, drop any) {
	p, _ := put.(map[string]any)
	d, _ := drop.([]any)
	if len(p) == 0 && len(d) == 0 {
		return
	}
	gs := map[string]any{}
	if cur, ok := rec["guests"].(map[string]any); ok {
		maps.Copy(gs, cur)
	}
	maps.Copy(gs, p)
	for _, k := range d {
		if s, ok := k.(string); ok {
			delete(gs, s)
			if rec["openGuest"] == s {
				rec["openGuest"] = nil
			}
		}
	}
	rec["guests"] = gs
}

// sticky are the event kinds whose last one a page loading now needs (Nina's persona).
var sticky = map[string]bool{"persona": true, "surprises": true, "settings": true,
	"whatsapp":  true, // nina-live's WhatsApp: the shown groups' recent messages (her card)
	"view":      true, // nina-live's context lines (the weather, the agenda, the timers…): her screens' domain cards
	"personas":  true, // nina-live's personas: who can be here, who is, each one's voice and temperament (her Settings)
	"narration": true} // nina-live's narration: its last chains, for its card on a page loading now

// cors lets the allowed origins' pages call the API (a preflight answered here).
func (w *Web) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" {
			for _, a := range w.AllowOrigin {
				if a == "*" || a == o {
					rw.Header().Set("Access-Control-Allow-Origin", o)
					rw.Header().Set("Vary", "Origin")
					rw.Header().Set("Access-Control-Allow-Methods", "GET, POST")
					rw.Header().Set("Access-Control-Allow-Headers", "Content-Type")
					break
				}
			}
			if r.Method == http.MethodOptions {
				rw.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(rw, r)
	})
}

func init() {
	plugin.Register("web", func(c *config.Config) (plugin.Plugin, bool, error) {
		w := &Web{Addr: ":8770", micDir: c.Expand("~/debug/mic")}
		on, err := c.Plugin("web", w)
		return w, on, err
	})
}

// shown are the events the panel draws (the rest stay in the log file).
var shown = map[string]bool{"heard": true, "interim": true, "turn": true, "stop_done": true, "reply_done": true, "barge_in": true,
	"cut": true, "echo": true, "aside": true, "asleep_ignored": true, "attention": true, "note_queued": true,
	"note_filtered": true, "tool": true, "prefs": true, "wake": true, "beckon": true, "beckon_busy": true, "sleep": true, "stop": true, "typed": true,
	"mind_error": true, "no_reply": true, "first_audio": true, "said": true, "plugin": true, "plugin_error": true,
	"persona": true, "ui": true, "surprises": true, "presence": true, "settings": true, "screen": true,
	"explanation": true, "narrator_start": true, "narrator_said": true, "narrator_cut": true, "narrator_open": true, "narrator_failed": true, // her explanation, read by her second voice
	"dictated": true, "dictation": true, // words heard for a field of a screen, and that mode's on and off (dialog/dictation.go)
	"hush": true, "continue": true, // every other sound stops while the person and she talk, and goes on after (her screens' videos)
	"kws": true, "bare_name": true, // her name heard (the wake's test, cmd/wake-cycle)
	"setup_say":   true,                       // nina-live's guided setup: her narration, said by the page's browser speech
	"photos_pick": true, "album_photos": true, // nina-live's photos: the Picker's QR, an album's photos for the slideshow
	"narration": true,                  // nina-live's narration: what her domains did and why, one chain at a time (its card)
	"confirm":   true,                  // nina-live's yes-or-no card before a held call (core/confirm.go): a tap is the person's answer
	"choices":   true,                  // nina-live's which-one card (core/which.go): several a tool found, the person's touch or words choose
	"contacts":  true, "contact": true, // nina-live's People card: a find's entries, one entry read again by its id
	"tasks": true, "notes": true, // nina-live's Agenda card's panels (docs/design/google-panels.md): her Tasks, her Keep
	"view":           true,                                                                                                  // nina-live's context lines for her screens' domain cards
	"personas":       true,                                                                                                  // nina-live's personas (her Settings: who is here today)
	"weather_series": true,                                                                                                  // nina-live's hourly forecast for her weather card's meteogram (asked for by the card)
	"stage":          true,                                                                                                  // nina-live's screen tool: what her stage shows (videos found, a playlist, an album)
	"whatsapp":       true, "wa_message": true, "wa_status": true, "wa_asked": true, "wa_error": true, "wa_throttled": true, // her WhatsApp
	// the person heard as they speak (her card: progressive recognition, the utterances split)
	"vad_start": true, "vad_end": true, "asleep_local": true, "phantom_name": true, "barge_pause": true, "echo_stripped": true,
	// what a sound test reads where the log file cannot be reached (a phone): the wake word's score, the room's level,
	// and what became of a voice over hers
	"oww_peak": true, "mic_level": true, "speak_level": true, "vad_noise": true, "barge_onset_ignored": true, "barge_resume": true, "program_barge_onset": true,
	// the stop set heard over her voice, and a pause held for the person's words
	"stops_ready": true, "stops_error": true, "stop_heard": true, "stop_word": true, "stop_word_weak": true, "stop_word_echo": true, "stop_word_idle": true,
	"stop_word_turn": true, "barge_hold": true, "late_barge": true, "stops_peak": true}

// root serves the panel's files; "/" leads to Home (any visit) or Remote (a proxied one), and /panel is the panel.
func (w *Web) root(sub fs.FS) http.HandlerFunc {
	files := http.FileServerFS(sub)
	return func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && w.Remote != "" && proxied(r):
			http.Redirect(rw, r, w.Remote, http.StatusFound)
		case r.URL.Path == "/" && w.Home != "":
			http.Redirect(rw, r, w.Home, http.StatusFound)
		case r.URL.Path == "/panel" || r.URL.Path == "/panel/" || r.URL.Path == "/" || r.URL.Path == "/index.html":
			w.page(rw, sub)
		default:
			files.ServeHTTP(rw, r)
		}
	}
}

func (w *Web) Run(ctx context.Context, h plugin.Host) error {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	mux.HandleFunc("GET /", w.root(sub))
	for prefix, dir := range w.Static {
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if strings.HasPrefix(dir, "~/") {
			home, _ := os.UserHomeDir()
			dir = filepath.Join(home, dir[2:])
		}
		// served through an os.Root: a path or a link leading out of dir is not served (a plugin's web/ installed
		// from a marketplace: a link climbing out would serve the machine's files, its secrets among them;
		// nina-lead's review, 2026-11-29)
		fsrv, err := staticFiles(prefix, dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "web: static %s: %v\n", prefix, err)
			continue
		}
		mux.Handle("GET "+prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// revalidated each time (a 304 when unchanged): her screen kept an old shell and card after
			// an update, as long as the browser's own guess said (2026-11-26)
			w.Header().Set("Cache-Control", "no-cache")
			fsrv.ServeHTTP(w, r)
		}))
	}
	w.facts = map[string]map[string]any{}
	w.kinds = kindsOf(h)
	w.mu.Lock()
	w.host, w.epoch = h, time.Now().UnixMilli()
	w.run = strconv.FormatInt(w.epoch, 36)
	w.mu.Unlock()
	evs0, cancel0 := h.Subscribe() // the sticky kinds' last events
	go func() {
		defer cancel0()
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-evs0:
				if !ok {
					return
				}
				k, _ := e["ev"].(string)
				if k == "screen_set" { // her core sets what her screens show (writeScreen)
					v := maps.Clone(e)
					delete(v, "ev")
					delete(v, "t")
					w.writeScreen(v)
					continue
				}
				w.mu.Lock()
				n := w.number() // with what it changes below, under one lock: a snapshot's "through" is exact
				if w.kind(k).Sticky {
					w.facts[k] = e
				}
				w.keep(k, e)
				if w.kind(k).Recent {
					r := map[string]any{"at": time.Now().Unix()}
					for kk, v := range e {
						r[kk] = v
					}
					w.recent = append(w.recent, r)
					if len(w.recent) > 80 {
						w.recent = w.recent[len(w.recent)-80:]
					}
				}
				if w.kind(k).Shown {
					w.tell(numbered{n, e})
				}
				w.mu.Unlock()
			}
		}
	}()
	mux.HandleFunc("GET /api/recent", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		out := append([]map[string]any{}, w.recent...)
		w.through(rw.Header())
		w.mu.Unlock()
		writeJSON(rw, out)
	})
	mux.HandleFunc("GET /api/conversation", w.conversation)
	mux.HandleFunc("GET /api/debug/mic", w.micDump)
	mux.HandleFunc("GET /api/debug/mic/{name}", w.micDump)
	mux.HandleFunc("POST /api/screen", w.setScreen)
	mux.HandleFunc("GET /api/state", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		facts := map[string]any{}
		for k, v := range w.facts {
			facts[k] = v
		}
		if w.screen != nil {
			facts["screen"] = w.screen
		}
		through, run := w.seq, w.run
		w.mu.Unlock()
		writeJSON(rw, map[string]any{"prefs": h.Prefs(), "status": h.Status(), "choices": h.Choices(), "facts": facts,
			"through": through, "run": run})
	})
	mux.HandleFunc("POST /api/prefs", func(rw http.ResponseWriter, r *http.Request) {
		var patch map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			jsonError(rw, err)
			return
		}
		// the patch is checked on a copy first: a bad one changes nothing
		apply := func(p *config.Prefs) error {
			b, _ := json.Marshal(p)
			var m map[string]json.RawMessage
			json.Unmarshal(b, &m)
			for k, v := range patch {
				if _, ok := m[k]; !ok {
					return fmt.Errorf("no preference %q", k)
				}
				m[k] = v
			}
			b, _ = json.Marshal(m)
			return json.Unmarshal(b, p)
		}
		trial := h.Prefs()
		if err := apply(&trial); err != nil {
			jsonError(rw, err)
			return
		}
		p, err := h.SetPrefs(func(p *config.Prefs) { apply(p) })
		if err != nil {
			jsonError(rw, err)
			return
		}
		writeJSON(rw, p)
	})
	mux.HandleFunc("POST /api/do", func(rw http.ResponseWriter, r *http.Request) {
		var a struct{ Action, Arg string }
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			jsonError(rw, err)
			return
		}
		if err := h.Do(a.Action, a.Arg); err != nil {
			jsonError(rw, err)
			return
		}
		writeJSON(rw, h.Status())
	})
	// /api/audio: a remote microphone and voice (her screen on a phone, the user, 2026-11-25). A
	// WebSocket: binary up is the microphone (s16le mono 16 kHz), binary down her voice (s16le mono
	// 24 kHz); text up {"mic": bool, "voice": bool}, text down {"cut": true} (drop what is held), {"hold": true, "pos": N}
	// (she is busy: wait), {"hold": false}, {"floor": bool}. Several terminals take turns (sessions.go). Through the
	// tailnet's proxy, or from an allowed origin.
	mux.HandleFunc("GET /api/audio", func(rw http.ResponseWriter, r *http.Request) {
		ra, ok := h.(interface {
			RemoteMic(bool)
			RemoteFrame([]byte)
			RemoteVoice(func([]byte))
		})
		if !ok {
			http.NotFound(rw, r)
			return
		}
		up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return w.audioOrigin(r) }}
		c, err := up.Upgrade(rw, r, nil)
		if err != nil {
			return
		}
		// one terminal among her remote ones (sessions.go): they take turns at her floor
		w.mu.Lock()
		if w.sess == nil {
			w.sess = &sessions{ra: ra, now: time.Now,
				status: func() (bool, bool) { st := h.Status(); return st.Awake, st.Hearing || st.Replying || st.Speaking },
				say:    func(t string) { time.AfterFunc(400*time.Millisecond, func() { h.Do("say", t) }) }}
			go func() { // she free again: the first waiting takes the floor
				for range time.Tick(500 * time.Millisecond) {
					w.sess.tick()
				}
			}()
		}
		ss := w.sess
		w.mu.Unlock()
		var wmu sync.Mutex
		write := func(mt int, p []byte) {
			wmu.Lock()
			defer wmu.Unlock()
			c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			c.WriteMessage(mt, p)
		}
		send := func(p []byte) {
			if p == nil {
				write(websocket.TextMessage, []byte(`{"cut":true}`))
				return
			}
			write(websocket.BinaryMessage, p)
		}
		note := func(m map[string]any) { b, _ := json.Marshal(m); write(websocket.TextMessage, b) }
		t := ss.join(send, note)
		defer func() {
			c.Close()
			ss.leave(t)
		}()
		for {
			mt, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			switch mt {
			case websocket.BinaryMessage:
				ss.frame(t, data)
			case websocket.TextMessage:
				var m struct{ Mic, Voice *bool }
				if json.Unmarshal(data, &m) != nil {
					continue
				}
				ss.want(t, m.Mic, m.Voice)
			}
		}
	})
	mux.HandleFunc("GET /api/events", func(rw http.ResponseWriter, r *http.Request) {
		fl, ok := rw.(http.Flusher)
		if !ok {
			http.Error(rw, "no streaming", http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.Header().Set("Cache-Control", "no-cache")
		evs, cancel := w.listen() // her events as numbered, in that order
		defer cancel()
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		var last plugin.Status
		send := func(kind string, v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(rw, "event: %s\ndata: %s\n\n", kind, b)
			fl.Flush()
		}
		send("status", h.Status())
		for {
			select {
			case <-r.Context().Done():
				return
			case e, ok := <-evs:
				if !ok { // it fell behind and one was not taken: the stream ends, so that none is lost unnoticed
					return
				}
				b, _ := json.Marshal(e.ev)
				fmt.Fprintf(rw, "id: %s.%d\nevent: ev\ndata: %s\n\n", w.run, e.n, b)
				fl.Flush()
			case <-tick.C:
				if s := h.Status(); s != last {
					last = s
					send("status", s)
				}
			}
		}
	})
	token := ""
	if w.TokenFile != "" {
		path := w.TokenFile
		if strings.HasPrefix(path, "~/") {
			home, _ := os.UserHomeDir()
			path = filepath.Join(home, path[2:])
		}
		t, err := readToken(path)
		if err != nil {
			return err
		}
		token = t
	}
	if w.Addr == "" { // gRPC alone: nothing listens on HTTP
		if w.Grpc == "" {
			return fmt.Errorf("web: neither addr nor grpc: her panel served nowhere")
		}
		if serveGRPC == nil {
			return fmt.Errorf("web: grpc %s alone, but gRPC is not in this build (go build -tags grpc)", w.Grpc)
		}
		if w.Guests != nil {
			return fmt.Errorf("web: guests need her panel's HTTP (addr)")
		}
	}
	var ln net.Listener
	var err error
	if w.Addr != "" {
		if ln, err = Listen(w.Addr); err != nil {
			return err
		}
	}
	var g *guests
	if w.Guests != nil {
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		if g, err = newGuests(*w.Guests, port, token != ""); err != nil {
			ln.Close()
			return err
		}
		w.guestRoutes(mux, g)
	}
	addr := ""
	if ln != nil {
		addr = ln.Addr().String()
	}
	h.Log("web", map[string]any{"addr": addr, "token": token != "", "guests": g != nil})
	if p, ok := h.(plugin.Paneled); ok { // asked inside the host's own process: the routes, none of a wire's checks
		p.SetPanel(mux)
	}
	panel := w.cors(w.guard(token, g, w.writersOnly(mux)))
	bound := map[string]any{} // where she is reached, as bound (a random port, a socket): her facts' "panel"
	if ln != nil {
		bound["web"] = Bound(ln)
	}
	var grpcDone chan error
	if w.Grpc != "" {
		if serveGRPC == nil {
			h.Log("web", map[string]any{"grpc": w.Grpc, "error": "not in this build (go build -tags grpc)"})
		} else if gln, err := Listen(w.Grpc); err != nil {
			if ln != nil {
				ln.Close()
			}
			return fmt.Errorf("grpc %s: %w", w.Grpc, err)
		} else {
			bound["grpc"] = Bound(gln)
			grpcDone = make(chan error, 1)
			go func() {
				err := serveGRPC(ctx, gln, panel, h.Log)
				if err != nil {
					h.Log("web", map[string]any{"grpc": w.Grpc, "error": err.Error()})
				}
				grpcDone <- err
			}()
		}
	}
	w.mu.Lock()
	if w.facts == nil {
		w.facts = map[string]map[string]any{}
	}
	w.facts["panel"] = bound
	w.mu.Unlock()
	if ln == nil { // gRPC alone: her panel lasts as long as its gRPC
		return <-grpcDone
	}
	srv := &http.Server{Handler: panel}
	go func() { <-ctx.Done(); srv.Close() }()
	return srv.Serve(ln)
}

// serveGRPC: her panel over gRPC on ln, every call answered by panel (the HTTP handler, its checks included) until
// ctx ends; nil in a build without the tag grpc (grpc.go sets it).
var serveGRPC func(ctx context.Context, ln net.Listener, panel http.Handler, log func(string, map[string]any)) error

// jsonError: an API's error as JSON ({"error": …}, status 400): her cards read every answer as JSON
// (a plain-text error was "Unexpected token 's'… is not valid JSON" on the bubble card, 2026-11-26).
func jsonError(rw http.ResponseWriter, err error) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(v)
}

// proxied: the request came through a proxy (Tailscale serve sets these), not straight to the port.
func proxied(r *http.Request) bool {
	return r.Header.Get("Tailscale-User-Login") != "" || r.Header.Get("X-Forwarded-For") != "" ||
		r.Header.Get("X-Forwarded-Proto") != ""
}

// audioOrigin: the remote audio's page is this panel's own (through the tailnet's proxy, or the
// same host) or an allowed origin's.
func (w *Web) audioOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" || proxied(r) {
		return true
	}
	if u, err := url.Parse(o); err == nil && u.Host == r.Host {
		return true
	}
	for _, a := range w.AllowOrigin {
		if a == "*" || a == o {
			return true
		}
	}
	return false
}

// staticFiles serves dir's files at prefix through an os.Root: a path or a link resolving out of dir is refused.
func staticFiles(prefix, dir string) (http.Handler, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return http.StripPrefix(prefix, http.FileServerFS(root.FS())), nil
}

// writersOnly refuses a change (any method but GET and HEAD, and GET /api/audio: her microphone) from a source not in
// Writers; with no Writers, it lets everything through.
func (w *Web) writersOnly(next http.Handler) http.Handler {
	if len(w.Writers) == 0 {
		return next
	}
	var nets []*net.IPNet
	local, tail := false, false
	for _, x := range w.Writers {
		switch x {
		case "local":
			local = true
		case "tailnet":
			tail = true
		default:
			if _, n, err := net.ParseCIDR(x); err == nil {
				nets = append(nets, n)
			} else if ip := net.ParseIP(x); ip != nil {
				nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(len(ip)*8, len(ip)*8)})
			}
		}
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	_, ts6, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		change := (r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions) ||
			r.URL.Path == "/api/audio"
		if !change || guestOf(r) != nil { // a guest's change is one its grant takes (guard)
			next.ServeHTTP(rw, r)
			return
		}
		ip := source(r)
		ok := ip != nil && (local && ip.IsLoopback() || tail && (cgnat.Contains(ip) || ts6.Contains(ip)))
		for _, n := range nets {
			ok = ok || ip != nil && n.Contains(ip)
		}
		if !ok {
			http.Error(rw, `{"error":"changes are not taken from this device (her panel's writers)"}`, http.StatusForbidden)
			return
		}
		next.ServeHTTP(rw, r)
	})
}

// source is who sent a request: the connection's address, or, when the connection is this device's own (a proxy
// here: Tailscale serve), the address it forwards (X-Forwarded-For's first). A client elsewhere cannot claim one.
func source(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		if f := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); f != "" {
			if fip := net.ParseIP(f); fip != nil {
				return fip
			}
		}
	}
	return ip
}

// cookie: the token's cookie name (Cookie, else nina_panel as before).
func (w *Web) cookie() string {
	if w.Cookie != "" {
		return w.Cookie
	}
	return "nina_panel"
}

// title: the name the page shows (Title, else "Nina" as before).
func (w *Web) title() string {
	if w.Title != "" {
		return w.Title
	}
	return "Nina"
}

// page serves the panel's page with its title in place of {{title}}.
func (w *Web) page(rw http.ResponseWriter, sub fs.FS) {
	b, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-cache")
	_, _ = rw.Write([]byte(strings.ReplaceAll(string(b), "{{title}}", html.EscapeString(w.title()))))
}

// micName: a kept utterance's file name (oww's writeDump), nothing else.
var micName = regexp.MustCompile(`^mic-[0-9]{8}-[0-9]{6}\.[0-9]{3}-[0-9]{3}(-hit)?\.wav$`)

// micDump: the sound her wake word heard around each utterance (prefs.mic_dump): the list of files, or one of them.
// Only to this device itself (an adb forward arrives as its own loopback), never through a proxy: it is the sound of
// her room (the controller, 2026-12-18: to see where a phone's capture cuts a name).
func (w *Web) micDump(rw http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() || r.Header.Get("X-Forwarded-For") != "" {
		http.Error(rw, `{"error":"her microphone's sound is given only to this device itself"}`, http.StatusForbidden)
		return
	}
	if name := r.PathValue("name"); name != "" {
		if !micName.MatchString(name) {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "audio/wav")
		http.ServeFile(rw, r, filepath.Join(w.micDir, name))
		return
	}
	fs, _ := filepath.Glob(filepath.Join(w.micDir, "mic-*.wav"))
	names := []string{}
	for _, f := range fs {
		names = append(names, filepath.Base(f))
	}
	sort.Strings(names)
	writeJSON(rw, map[string]any{"files": names})
}
