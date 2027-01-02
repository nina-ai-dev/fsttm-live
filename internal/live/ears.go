// Package live holds the two Gemini Live sessions: the ears (a transcription session under
// our endpointing) and the voice (a native-audio session fed text turns).
package live

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/genai"
)

// NewClient reads the AI Studio key from a file (never from a config) and opens a v1beta
// client, the version the Live API needs.
func NewClient(ctx context.Context, keyFile string) (*genai.Client, error) {
	b, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(string(b))
	if key == "" { // not genai's: it would look for one in the environment
		return nil, fmt.Errorf("the Gemini key's file is empty: %s", keyFile)
	}
	return genai.NewClient(ctx, &genai.ClientConfig{APIKey: key,
		Backend: genai.BackendGeminiAPI, HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta"}})
}

// client is a session's client: made now by open, else the one held.
func client(ctx context.Context, held *genai.Client, open func(context.Context) (*genai.Client, error)) (*genai.Client, error) {
	if open != nil {
		return open(ctx)
	}
	return held, nil
}

// Heard is the ears' text for one utterance (Seq, given at Begin). Interim texts come while
// it is spoken; Final once after its end; Late if more text came after the final.
type Heard struct {
	Seq   int
	Text  string
	Final bool
	Late  bool
	// Interim, on the final: the last interim text, when the final differs (the log's)
	Interim string
	// First, on a final that carries the words of earlier utterances too (ears_continued): the first of them. 0: its own alone
	First int
	// Refused, on an empty final: the transcriber answered instead of transcribing (Refusal): someone
	// spoke, the words are not known
	Refused bool
}

// Ears is gemini-3.5-transcribe-live in manual activity: we send activityStart, the
// utterance's audio and activityEnd. The model only sends interim transcripts, accumulated
// over the whole session without separators, so the ears cut each utterance's part out of it
// and decide when it is final: after the end, at sentence punctuation that held for Settle,
// or at FinalWait with whatever there is.
type Ears struct {
	Client    *genai.Client
	Open      func(context.Context) (*genai.Client, error) // instead of Client: for each session, so that a new key is used
	Model     string
	Vocab     []string
	Languages []string // the person's languages (BCP-47): the transcription is held to them; empty: it detects
	Settle    time.Duration
	FinalWait time.Duration
	MaxAge    time.Duration // reconnect between utterances after this (sessions last 10 min)
	Out       chan<- Heard
	Log       func(string, map[string]any)

	vmu  sync.Mutex // Vocab, changed while she runs (SetVocab)
	cmds chan earsCmd
	dial func(ctx context.Context, gen int, texts chan<- earsText) (earsSession, error) // a test's; else connect
}

// earsSession is what the ears use of a live session (genai.Session; a test's fake).
type earsSession interface {
	SendRealtimeInput(genai.LiveRealtimeInput) error
	Close() error
}

type earsCmd struct {
	kind int // 0 begin, 1 audio, 2 end
	seq  int
	pcm  []byte
}

type earsText struct {
	gen     int
	text    string
	interim bool // InterimInputTranscription (else InputTranscription)
	err     error
}

// rawText is one transcript as the model sent it, for the ears_raw log: ms after the utterance's start, i interim
// (else final), its text. What the ears made of an utterance can only be judged against these (the maintainer,
// 2026-12-05: of three sentences, only the last reached her).
type rawText struct {
	Ms int64  `json:"ms"`
	I  bool   `json:"i,omitempty"`
	T  string `json:"t"`
}

func (e *Ears) Begin(seq int)    { e.cmds <- earsCmd{kind: 0, seq: seq} }
func (e *Ears) Audio(pcm []byte) { e.cmds <- earsCmd{kind: 1, pcm: pcm} }
func (e *Ears) End()             { e.cmds <- earsCmd{kind: 2} }

// Close ends the session (the mic is off); the next utterance opens a new one.
func (e *Ears) Close() { e.cmds <- earsCmd{kind: 3} }

// SetVocab: the customVocabulary of her next sessions, the open one closed (the next utterance opens one with it).
// Another persona's name in place of hers (the maintainer, 2026-12-07: with Elio there, "hello Elio" was written
// "Nina", and other words turned into it: the vocabulary still said Nina).
func (e *Ears) SetVocab(v []string) {
	e.vmu.Lock()
	e.Vocab = append([]string(nil), v...)
	e.vmu.Unlock()
	if e.cmds != nil {
		e.Close()
	}
}

func (e *Ears) vocab() []string {
	e.vmu.Lock()
	defer e.vmu.Unlock()
	return e.Vocab
}

// SetLanguages: the person's languages of her next sessions, the open one closed (as SetVocab).
func (e *Ears) SetLanguages(l []string) {
	e.vmu.Lock()
	e.Languages = append([]string(nil), l...)
	e.vmu.Unlock()
	if e.cmds != nil {
		e.Close()
	}
}

func (e *Ears) languages() []string {
	e.vmu.Lock()
	defer e.vmu.Unlock()
	return e.Languages
}

func (e *Ears) Start(ctx context.Context) {
	e.cmds = make(chan earsCmd, 1024)
	go e.loop(ctx)
}

func (e *Ears) connect(ctx context.Context, gen int, texts chan<- earsText) (earsSession, error) {
	cfg := &genai.LiveConnectConfig{
		ResponseModalities:      []genai.Modality{genai.ModalityText},
		InputAudioTranscription: &genai.AudioTranscriptionConfig{CustomVocabulary: e.vocab(), LanguageCodes: e.languages()},
		RealtimeInputConfig: &genai.RealtimeInputConfig{
			AutomaticActivityDetection: &genai.AutomaticActivityDetection{Disabled: true}},
	}
	t := time.Now()
	c, err := client(ctx, e.Client, e.Open)
	if err != nil {
		return nil, err
	}
	s, err := c.Live.Connect(ctx, e.Model, cfg)
	if err != nil {
		return nil, err
	}
	e.Log("ears_connected", map[string]any{"ms": time.Since(t).Milliseconds(), "model": e.Model})
	go func() {
		for {
			m, err := s.Receive()
			if err != nil {
				texts <- earsText{gen: gen, err: err}
				return
			}
			if m.GoAway != nil {
				e.Log("ears_go_away", map[string]any{"left": m.GoAway.TimeLeft.String()})
			}
			sc := m.ServerContent
			if sc == nil {
				continue
			}
			for i, tr := range []*genai.Transcription{sc.InterimInputTranscription, sc.InputTranscription} {
				if tr != nil && tr.Text != "" {
					texts <- earsText{gen: gen, text: tr.Text, interim: i == 0}
				}
			}
		}
	}()
	return s, nil
}

// VocabEcho tells a transcript that is only the custom vocabulary read back ("Nina, Prana, lab,
// bedroom, …"): the model's answer to noise or speech it can't make out. Three or more entries
// and nothing else but "and" and punctuation; or vocabulary in quotes, one entry is enough ("'Nina'": the hint read
// back, the Pixel 2026-12-10, an interim before a false wake).
func VocabEcho(s string, vocab []string) bool {
	if quotedVocab(s, vocab) {
		return true
	}
	rest := " " + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' {
			return unicode.ToLower(r)
		}
		return ' '
	}, s) + " "
	n := 0
	for _, v := range vocab { // longest first would matter only for nested entries
		w := " " + strings.ToLower(v) + " "
		for strings.Contains(rest, w) {
			rest = strings.Replace(rest, w, " ", 1)
			n++
		}
	}
	return n >= 3 && strings.Trim(strings.ReplaceAll(rest, " and ", " "), " ") == ""
}

// quotes: the marks a transcriber puts around words it reads back
const quotes = "'\"‘’“”«»"

// quotedVocab: the whole text in quotes, and inside them vocabulary entries only ("'Nina'", "“Nina.”")
func quotedVocab(s string, vocab []string) bool {
	t := strings.TrimRight(strings.TrimSpace(s), ".!?,;: ")
	r := []rune(t)
	if len(r) < 3 || !strings.ContainsRune(quotes, r[0]) || !strings.ContainsRune(quotes, r[len(r)-1]) {
		return false
	}
	in := " " + strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToLower(c)
		}
		return ' '
	}, string(r[1:len(r)-1])) + " "
	n := 0
	for _, v := range vocab {
		w := " " + strings.ToLower(strings.TrimSpace(v)) + " "
		for w != "  " && strings.Contains(in, w) {
			in = strings.Replace(in, w, " ", 1)
			n++
		}
	}
	return n >= 1 && strings.TrimSpace(in) == ""
}

// Refusal tells a transcript that is the transcriber answering instead of transcribing ("I'm just a
// language model and can't help with that.": 2026-11-26, "Nina, show me the album Nina's gallery."
// twice, no interim before it): not the person's words. Short, and a model's stock refusal.
func Refusal(s string) bool {
	l := strings.ToLower(strings.ReplaceAll(s, "’", "'"))
	if len(l) > 160 {
		return false
	}
	for _, p := range []string{"i'm just a language model", "i am just a language model", "i'm only a language model",
		"as a language model", "as an ai language model", "i'm an ai language model", "i'm a text-based ai",
		"i can't help with that, as i'm only", "i'm not able to help with that, as i'm only"} {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// Cut is the utterance's part of the session's text (full), its text at the utterance's start
// being base. The transcriber accumulated a session's utterances (base, then the new words after
// it), revising the end of what it had written now and then; since 2026-11-26 it begins each
// utterance anew: full shares at most a few letters with base ("Next video." after "Nina, what
// time is it?": "N"), and cut there had lost the first letters ("ext video."). fresh: anew.
func Cut(full, base string) (s string, fresh bool) {
	if strings.HasPrefix(full, base) {
		// base's last word continued without a space ("Nina" then "Nina, why did you play jazz?"): a fresh transcript
		// whose first words are the last utterance's, not that text with more after it (the Pixel, 2026-12-05: heard
		// ", why didn't you play chess?" after a bare "Nina")
		if rest := full[len(base):]; rest != "" && base != "" && !unicode.IsSpace(rune(rest[0])) {
			if r, _ := utf8.DecodeLastRuneInString(base); unicode.IsLetter(r) || unicode.IsDigit(r) {
				return strings.TrimSpace(full), true
			}
		}
		return strings.TrimSpace(full[len(base):]), false
	}
	n := 0
	for n < len(full) && n < len(base) && full[n] == base[n] {
		n++
	}
	if len(base)-n > 2 { // not a revision of base's last letters (its "?" rewritten "."): a new text ("Cancel the
		// timer." after "Cancel the alarm.": 11 letters shared, then other words)
		return strings.TrimSpace(full), true
	}
	return strings.TrimSpace(strings.TrimLeft(full[n:], " .,?!")), false // the revised end's punctuation is not the new words'
}

func (e *Ears) loop(ctx context.Context) {
	texts := make(chan earsText, 256)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var (
		sess       earsSession
		gen        int
		born       time.Time
		full, base string // the session's accumulated text; its length at this utterance's start
		seq        = -1
		open       bool // between Begin and End
		ended      time.Time
		changed    time.Time
		final      string
		finalSent  bool
		lastSeg    string
		lastEcho   string
		refused    bool // the utterance's text so far is a refusal
		freshMode  bool // this session's transcriber begins each utterance anew: its text is all of it
		raw        []rawText
		began      time.Time
		carried    string // what the person said before a pause this utterance continues (begun again before its final)
		first      int    // the first of the utterances it continues (Heard.First); 0: none
		wrote      bool   // the transcriber wrote since this utterance began (its own words: not the last one's late text)
		whole      bool   // this utterance had its transcript (InputTranscription, not only interim ones)
		owed       bool   // the utterance before had none: its late one may still come, after this one's Begin
	)
	logRaw := func(kind string) { // the utterance's transcripts as the model sent them, once
		if len(raw) > 0 {
			e.Log(kind, map[string]any{"seq": seq, "texts": raw, "final": final})
			raw = nil
		}
	}
	seg := func() string {
		var s string
		if freshMode {
			s = strings.TrimSpace(full)
		} else {
			var fresh bool
			if s, fresh = Cut(full, base); fresh {
				freshMode = true // anew: anew for the rest of this utterance (base kept: the next one cuts at full)
			} else if s == "" && wrote && full == base {
				// written in this utterance, and all of it the session's text before it: a transcriber beginning anew
				// wrote the last words again, said again (the car's Pi, 2026-12-30: "Stop." three times, the last two
				// heard as nothing). An accumulating one that goes on past base is cut as ever.
				s = strings.TrimSpace(full)
			}
		}
		refused = Refusal(s)
		if VocabEcho(s, e.vocab()) || refused {
			if s != lastEcho {
				lastEcho = s
				e.Log(map[bool]string{true: "vocab_echo", false: "ears_refusal"}[VocabEcho(s, e.vocab())], map[string]any{"text": s})
			}
			if carried == "" {
				return ""
			}
			s = ""
		}
		if carried != "" {
			s = strings.TrimSpace(carried + " " + s)
		}
		return s
	}
	ensure := func() bool {
		if sess != nil && time.Since(born) < e.MaxAge {
			return true
		}
		if sess != nil {
			sess.Close()
		}
		gen++
		dial := e.dial
		if dial == nil {
			dial = e.connect
		}
		s, err := dial(ctx, gen, texts)
		if err != nil {
			e.Log("ears_error", map[string]any{"err": err.Error()})
			sess = nil
			return false
		}
		sess, born, full, base, freshMode = s, time.Now(), "", "", false
		return true
	}
	emitFinal := func() {
		final, finalSent = seg(), true
		h := Heard{Seq: seq, Text: final, Final: true, Refused: final == "" && refused, First: first}
		if final != lastSeg {
			h.Interim = lastSeg
		}
		if final == "" && lastSeg != "" {
			// the transcriber took back what it had written (its accumulated text shrank or was
			// rewritten): what it heard while the person spoke stands
			final = lastSeg
			h.Text = final
			tail := func(s string) string { return s[max(0, len(s)-120):] }
			e.Log("final_from_interim", map[string]any{"seq": seq, "text": final,
				"base_len": len(base), "full_len": len(full), "base_tail": tail(base), "full_tail": tail(full)})
		}
		logRaw("ears_raw")
		e.Out <- h
	}
	for {
		// the tick is for an utterance that has ended and waits for its final, and wakes her for nothing else
		var due <-chan time.Time
		if !finalSent && seq >= 0 && !ended.IsZero() && !open {
			due = tick.C
		}
		select {
		case <-ctx.Done():
			if sess != nil {
				sess.Close()
			}
			return
		case c := <-e.cmds:
			switch c.kind {
			case 0:
				if open && !finalSent {
					emitFinal()
				}
				// speech again before the last utterance's final: the person paused between sentences (the VAD
				// ends an utterance at a pause of 100–300 ms, the final waits for its sentence to hold still), so
				// this one continues it and carries its words. Its own final had never been sent: of a story's
				// five sentences only the last reached her (2026-12-05, ears_raw). Not across a new session.
				if !open && !finalSent && seq >= 0 && sess != nil && time.Since(born) < e.MaxAge {
					carried = seg()
					if first == 0 {
						first = seq
					}
					e.Log("ears_continued", map[string]any{"from": seq, "seq": c.seq, "carried": carried})
					seq, open, lastSeg, base, refused, freshMode, wrote = c.seq, true, "", full, false, false, false
					owed, whole = !whole, false
					ended, changed = time.Time{}, time.Now()
					sess.SendRealtimeInput(genai.LiveRealtimeInput{ActivityStart: &genai.ActivityStart{}})
					continue
				}
				if !open && !finalSent && seq >= 0 {
					emitFinal() // its session is ending: what it heard is final now
				}
				if !ensure() {
					seq, open, finalSent = c.seq, false, true
					e.Out <- Heard{Seq: c.seq, Final: true} // nothing will be heard
					continue
				}
				// fresh mode is the utterance's, not the session's: once on for good, an accumulating
				// transcriber's later utterances each carried all the session's text before them (the
				// Fire 7, 2026-11-28: "Practically nothing… | Practically nothing… Maybe tomorrow…")
				logRaw("ears_raw_late") // the last utterance's transcripts after its final
				seq, open, finalSent, lastSeg, base, refused, freshMode, wrote = c.seq, true, false, "", full, false, false, false
				owed, whole = !whole, false
				began, carried, first = time.Now(), "", 0
				ended, changed = time.Time{}, time.Now()
				sess.SendRealtimeInput(genai.LiveRealtimeInput{ActivityStart: &genai.ActivityStart{}})
			case 1:
				if open && sess != nil {
					sess.SendRealtimeInput(genai.LiveRealtimeInput{Audio: &genai.Blob{Data: c.pcm, MIMEType: "audio/pcm;rate=16000"}})
				}
			case 2:
				if open && sess != nil {
					sess.SendRealtimeInput(genai.LiveRealtimeInput{ActivityEnd: &genai.ActivityEnd{}})
				}
				open, ended = false, time.Now()
			case 3:
				if open && !finalSent {
					emitFinal()
				}
				if sess != nil {
					gen++ // its receiver's error is not news
					sess.Close()
					sess = nil
					e.Log("ears_session_closed", nil)
				}
				open = false
			}
		case t := <-texts:
			if t.gen != gen {
				continue
			}
			if t.err != nil {
				e.Log("ears_closed", map[string]any{"err": t.err.Error(), "age_s": time.Since(born).Seconds()})
				sess = nil
				if !finalSent && seq >= 0 {
					emitFinal()
				}
				continue
			}
			raw = append(raw, rawText{Ms: time.Since(began).Milliseconds(), I: t.interim, T: t.text})
			if owed && t.text == base {
				// the last utterance's own transcript, late (ears_raw_late, the car's Pi: 22 of 102 came after their
				// final, none yet after the next Begin): its words, not this one's
				owed = false
				continue
			}
			owed = owed && t.interim // its late transcript comes once, as InputTranscription
			full, wrote = t.text, true
			whole = whole || !t.interim
			s := seg()
			if s == lastSeg {
				continue
			}
			lastSeg, changed = s, time.Now()
			switch {
			case !finalSent:
				e.Out <- Heard{Seq: seq, Text: s}
			case s != final:
				final = s
				e.Out <- Heard{Seq: seq, Text: s, Final: true, Late: true, First: first}
			}
		case <-due:
			s := seg()
			// a sentence that ended and held still; text from before our end may lack its tail
			settled := s != "" && strings.ContainsAny(s[len(s)-1:], ".?!") && time.Since(changed) >= e.Settle &&
				(changed.After(ended) || time.Since(ended) >= 2*e.Settle)
			if settled || time.Since(ended) >= e.FinalWait {
				emitFinal()
			}
		}
	}
}
