// Package config is the voice's one file: the machine's settings (sound, models, dialog), the
// person's preferences (mic, voice, narration level: changed at run time by any plugin and
// written back here), and one block per plugin (web, gpio, …: each enabled or not, each with
// its own settings). Writing the preferences back keeps the rest of the file as it is, its
// comments included.
package config

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed default.yaml
var Default []byte

type Config struct {
	Key     string `yaml:"key"`     // the AI Studio key's file (never the key itself)
	Charter string `yaml:"charter"` // the voice session's system instruction file
	Models  struct {
		Ears string `yaml:"ears"`
		Mind string `yaml:"mind"` // a Live model, or a text mind (no voice, the SITL): openrouter:MODEL, google:MODEL[,FALLBACK…]
		// MindKey: the text mind's key file (openrouter: KEY or OPENROUTER_API_KEY=…; default ~/.config/nina/openrouter.env)
		MindKey string `yaml:"mind_key"`
		// MindURL: the text mind's chat completions endpoint, when it is not its provider's own: any OpenAI-compatible
		// server (a local model; a test's fake). "" the provider's (openrouter, google)
		MindURL string `yaml:"mind_url"`
		// MindEffort: the text mind's reasoning_effort (low, medium, high), sent only when set: a reasoning model of the
		// stand (gpt-oss) thinks less; "" sends none, as before
		MindEffort string `yaml:"mind_effort"`
		// Vocab: no longer sent (the maintainer, 2026-12-10: the transcriber's hint was the bug: a phone woke to "Hey
		// Teodor", written "Nina", its one hint word). Read only to say at her start that it is not used
		Vocab []string `yaml:"vocab"`
		// NameHints: the transcriber hinted with the names of the persona running at that moment, nothing else (off:
		// no customVocabulary at all, the default); a fallback, only where her entry test shows a persona's own name
		// is not written without it
		NameHints bool `yaml:"name_hints"`
	} `yaml:"models"`
	Audio struct {
		Device   string `yaml:"device"`   // capture: ALSA device or pulse:SOURCE
		Channels int    `yaml:"channels"` // 6: the ReSpeaker's firmware
		Speech   int    `yaml:"speech"`   // the channel kept
		Ref      int    `yaml:"ref"`      // echo reference channel, -1 none
		Out      string `yaml:"out"`      // playback: aplay -D, or pulse:SINK; empty: default
		// EchoCancel: her echo canceller's arguments (PulseAudio's module-echo-cancel: source_master, sink_master,
		// source_name, sink_name, aec_*). Set, she loads it herself while she holds the floor and keeps it while
		// awake; asleep it is unloaded and she hears source_master, raw (her wake word without echo cancellation),
		// and plays to sink_master. Device and Out are then not used. The user, 2026-12-08 (a Pi 4's PipeWire ran
		// its canceller all day). EchoModule: another module than module-echo-cancel
		EchoCancel string        `yaml:"echo_cancel"`
		EchoModule string        `yaml:"echo_module"`
		Level      float64       `yaml:"level"` // her speech out, dBFS RMS, at a 1 m bubble (scripts/calib); 0: as recorded
		Barge      float64       `yaml:"barge"` // dB: a voice this close to the echo reference is the person's: she ducks at once (0: 12; -1 off)
		VADMode    int           `yaml:"vad_mode"`
		BargeLevel float64       `yaml:"barge_level"` // dBFS: with no reference channel, a voice this loud over hers is the person's (0: off)
		MinLevel   float64       `yaml:"min_level"`   // dBFS: quieter voiced frames are not a voice in the room (0: off; audio.Endpointer)
		Hang       time.Duration `yaml:"hang"`
		// PreRoll: the sound kept from before an utterance opens, given to the transcriber with it (0: 500ms). The
		// phone's 1.5s: words before the detector opened were lost (the Pixel, 2026-12-05)
		PreRoll time.Duration `yaml:"pre_roll"`
		MaxUtt  time.Duration `yaml:"max_utterance"`
		// Confirm: a neural voice detector (Silero or TEN VAD, sherpa-onnx) that must hear a voice in an utterance
		// before it starts: a keyboard's clicks never take the floor, duck the music or reach the transcriber (the
		// user, 2026-11-30). Model empty: off. Shadow: it only judges (vad_end's confirmed), every utterance starts.
		Confirm struct {
			Model     string  `yaml:"model"`
			Kind      string  `yaml:"kind"`       // silero | ten (empty: from the model's name)
			Threshold float32 `yaml:"threshold"`  // speech probability (0: 0.5)
			MinSpeech float32 `yaml:"min_speech"` // seconds (0: 0.1)
			Shadow    bool    `yaml:"shadow"`
			// Pref: the person's choice (prefs.noise_filter, her settings; as the wake word's dialog.wake.pref): offered
			// where the detector loads (the phone; not the old 32-bit tablet, no ONNX runtime), switched at once
			Pref bool `yaml:"pref"`
		} `yaml:"confirm"`
	} `yaml:"audio"`
	Dialog struct {
		FollowUp time.Duration `yaml:"follow_up"`
		AwakeFor time.Duration `yaml:"awake_for"`
		// HushedAwakeFor: while a sound is hushed for her exchange, asleep after this long without a turn (default 30s)
		HushedAwakeFor time.Duration `yaml:"hushed_awake_for"`
		StartAsleep    bool          `yaml:"start_asleep"`
		// ReplyTimeout: her turn is given up (the floor released, "no reply") when nothing of her reply came this long
		// after it was sent (0: 10s). A local model of the SITL stand needs longer than a cloud one
		ReplyTimeout time.Duration `yaml:"reply_timeout"`
		NoteGap      time.Duration `yaml:"note_gap"`
		// DictationSilence: dictation (the action "dictate") goes off by itself after this long with nothing heard (0: 8s)
		DictationSilence time.Duration `yaml:"dictation_silence"`
		// ReplySilence: a reply whose sound began and whose mind then sends nothing more is ended as cut after this long
		// with nothing new and nothing left to hear (0: 8s; negative: never)
		ReplySilence time.Duration `yaml:"reply_silence"`
		MindLinger   time.Duration `yaml:"mind_linger"` // asleep, her session stays open this long (0: 10 min; a wake soon after needs no new one)
		// StopDone: a bare stop word that cut her voice is the stop button by voice: no turn, nothing said
		// (dialog.Config.StopDone; off: the word is her turn, as a persona that answers "Okay." wants)
		StopDone bool `yaml:"stop_done"`
		// Names: the names that wake the voice (each, and with hey, hi, hello before it), the first the one a bare name
		// is taken to have said, and the transcriber's name hints (models.name_hints). Empty: the defaults of before
		// (fsttm-live-generic phase A; a host states its own).
		Names []string `yaml:"names"`
		// Words: the lines the engine tells the voice model (words.go); empty fields keep DefaultWords.
		Words Words `yaml:"words"`
		// Languages: the languages the person speaks here (BCP-47), what the transcriber is held to when prefs.language
		// is empty; empty too: the device's own (its locale)
		Languages []string `yaml:"languages"`
		Wake      struct {
			Mode         string  `yaml:"mode"`   // cloud | shadow | local
			Engine       string  `yaml:"engine"` // kws (sherpa-onnx's keyword spotter, per utterance) | oww (openWakeWord, continuous)
			Model        string  `yaml:"model"`  // kws: the model's folder; oww: the folder of melspectrogram.onnx and embedding_model.onnx
			Keywords     string  `yaml:"keywords"`
			Word         string  `yaml:"word"` // oww: the wake word's model (.onnx)
			KWS          string  `yaml:"kws"`  // oww: sherpa's spotter alongside (its model's folder; keywords, kws_threshold): her name before a sentence
			KWSThreshold float32 `yaml:"kws_threshold"`
			Label        string  `yaml:"label"` // oww: its keyword's name in the log (NINA)
			Threshold    float32 `yaml:"threshold"`
			// Pref: the wake word is the person's choice (prefs.wake_word, her settings; the user, 2026-11-30: the phone's
			// is optional, a tablet may not run it): on, this mode (local) once its spotter loads, asleep at the start
			// and after asleep_after; off, mode as above. Empty: mode alone
			Pref        string        `yaml:"pref"`
			AsleepAfter time.Duration `yaml:"asleep_after"`
			// Stops: an interrupter set heard on the device over her voice (oww engine; its model folder), whether her
			// wake word is on or not: while her voice plays or is paused, a word of it ends her voice at once and is the
			// person's turn (Say) unless the transcript holds more
			Stops struct {
				Words []struct {
					Model string `yaml:"model"` // the word's openWakeWord classifier (.onnx)
					Say   string `yaml:"say"`   // the person's turn it means ("Stop.")
				} `yaml:"words"`
				Name      bool    `yaml:"name"`      // her wake word too (wake.word): the turn her name
				Threshold float32 `yaml:"threshold"` // 0: 0.5
				// Keywords: words heard by sherpa's spotter (wake.kws, the one her name is heard with: a stream of its
				// own on its model), every frame while her voice plays or is paused: a file of the model's tokens, one
				// keyword a line with its @LABEL (#threshold of its own allowed; else kws_threshold's). Say: the turn a
				// label means ("HOLD": "Hold on, please."); one not in it, its words ("STOP": "Stop."). Empty: none, as
				// before.
				Keywords string            `yaml:"keywords"`
				Say      map[string]string `yaml:"say"`
			} `yaml:"stops"`
		} `yaml:"wake"`
	} `yaml:"dialog"`
	Prefs   Prefs                `yaml:"prefs"`
	Plugins map[string]yaml.Node `yaml:"plugins"`

	path string
	doc  yaml.Node
	mu   sync.Mutex
}

// Prefs are what the person changes while the voice runs, from any plugin.
type Prefs struct {
	Mic       bool   `yaml:"mic" json:"mic"`               // the voice listens
	Voice     bool   `yaml:"voice" json:"voice"`           // the voice's sound (off: replies only shown)
	VoiceName string `yaml:"voice_name" json:"voice_name"` // the Live voice ("" the model's)
	Local     string `yaml:"local" json:"local"`           // "" the Live audio; rhvoice, paradee: a local voice speaks her transcript
	RHVoice   string `yaml:"rhvoice" json:"rhvoice"`       // its profile
	Paradee   string `yaml:"paradee" json:"paradee"`       // the Paradee socket's voice (a desktop's local voice)
	Narration string `yaml:"narration" json:"narration"`   // the lowest NOTE level spoken: info, important, urgent, off
	WakeWord  bool   `yaml:"wake_word" json:"wake_word"`   // her name heard on this device (dialog.wake.pref): asleep until "Nina"; at her next start
	// Language: the person's language (BCP-47, en-US), what the transcriber hears them in; empty: dialog.languages,
	// else the device's own (its locale)
	Language string `yaml:"language,omitempty" json:"language"`
	// NoiseFilter: extraneous noises (typing, clicks) filtered before they take the floor (audio.confirm.pref); at once
	NoiseFilter bool `yaml:"noise_filter" json:"noise_filter"`
	// MicDump: a debug switch: what her wake word hears around each utterance (the utterance and the 3 s before it) kept
	// as a WAV in ~/debug/mic, the last 20 (the controller, 2026-12-18: to see where a phone's capture cuts a name)
	// MicFront: the phone app's mic in front while she sleeps: "" (and "plain") the plain mic until she wakes, as behind
	// other apps; "call" the call's always (the device's echo canceller and noise suppressor). The controller,
	// 2026-12-18, a phone: in front with the call's mic bare names scored 0.000 (7 of 8 woke at best), behind and
	// locked with the plain one 8 of 8 at 0.99; plain the default, "call" the opt-out. The app reads it at its next mic
	// change (going behind and back).
	MicFront string  `yaml:"mic_front,omitempty" json:"mic_front"`
	MicDump  bool    `yaml:"mic_dump,omitempty" json:"mic_dump"`
	Bubble   float64 `yaml:"bubble" json:"bubble"` // the one sound knob: metres her voice (and the music) carries; 1 is audio.level
	// the distance calibration: comfortable points [metres, dB over the minimum] and the slope
	// fitted to them (dB per doubling of the distance; 0: 6, the free field's)
	BubbleSlope  float64      `yaml:"bubble_slope" json:"bubble_slope"`
	BubblePoints [][2]float64 `yaml:"bubble_points,flow,omitempty" json:"bubble_points"`
	BubbleOffset float64      `yaml:"bubble_offset,omitempty" json:"bubble_offset"` // dB at 1 m over the minimum, fitted with the slope
}

// Load reads path; a missing file is created from the default.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, Default, 0o644); err != nil {
			return nil, err
		}
		b = Default
	} else if err != nil {
		return nil, err
	}
	c := &Config{path: path}
	// the default first, the file over it: a key the file lacks keeps its default
	if err := yaml.Unmarshal(Default, c); err != nil {
		return nil, fmt.Errorf("default config: %w", err)
	}
	c.Plugins = nil
	if err := yaml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := yaml.Unmarshal(b, &c.doc); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Path() string { return c.path }

// Expand resolves ~/ and a path relative to the config file's directory.
func (c *Config) Expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, p[2:])
	}
	if p != "" && !filepath.IsAbs(p) && c.path != "" {
		return filepath.Join(filepath.Dir(c.path), p)
	}
	return p
}

// Plugin decodes a plugin's block into v and reports whether it is enabled.
func (c *Config) Plugin(name string, v any) (bool, error) {
	return block(c.Plugins, "plugins", name, v)
}

func block(m map[string]yaml.Node, section, name string, v any) (bool, error) {
	n, ok := m[name]
	if !ok {
		return false, nil
	}
	var on struct {
		Enabled bool `yaml:"enabled"`
	}
	if err := n.Decode(&on); err != nil {
		return false, fmt.Errorf("%s.%s: %w", section, name, err)
	}
	if v != nil {
		if err := n.Decode(v); err != nil {
			return false, fmt.Errorf("%s.%s: %w", section, name, err)
		}
	}
	return on.Enabled, nil
}

// SavePrefs writes p into the file's prefs block, the rest of the file untouched.
func (c *Config) SavePrefs(p Prefs) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Prefs = p
	var pn yaml.Node
	if err := pn.Encode(p); err != nil {
		return err
	}
	root := &c.doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: not a mapping", c.path)
	}
	found := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "prefs" {
			old := root.Content[i+1]
			mergePrefs(old, &pn)
			found = true
		}
	}
	if !found {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "prefs"}, &pn)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&c.doc); err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

// mergePrefs sets the old block's values from the new one, keeping its keys' comments.
func mergePrefs(old, nw *yaml.Node) {
	if old.Kind != yaml.MappingNode {
		*old = *nw
		return
	}
	for j := 0; j+1 < len(nw.Content); j += 2 {
		k, v := nw.Content[j], nw.Content[j+1]
		set := false
		for i := 0; i+1 < len(old.Content); i += 2 {
			if old.Content[i].Value == k.Value {
				v.HeadComment, v.LineComment, v.FootComment = old.Content[i+1].HeadComment, old.Content[i+1].LineComment, old.Content[i+1].FootComment
				old.Content[i+1] = v
				set = true
			}
		}
		if !set {
			old.Content = append(old.Content, k, v)
		}
	}
}
