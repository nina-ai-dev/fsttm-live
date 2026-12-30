//go:build !android && !nosherpa

package kws

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The stop words' queue never holds up the audio path: a frame given while it is full is dropped and counted, and the
// count is told at the stretch's end (Peak: stops_peak). CONTROL: the frames it has room for are not counted dropped.
func TestTheSpottersStopWordsDropWhatTheyCannotTake(t *testing.T) {
	s := newStops(&Spotter{}, "▁ST O P @STOP", map[string]bool{"STOP": true}, nil) // not running: nothing taken
	var frames, dropped, heard = -1, -1, -1
	s.Peak = func(f, d, h int) { frames, dropped, heard = f, d, h }
	for range stopsQueue + 44 {
		s.Hear(make([]byte, 640))
	}
	s.afterGap()
	if dropped != 44 || frames != 0 || heard != 0 {
		t.Fatalf("frames %d, dropped %d, heard %d: want 0, 44, 0", frames, dropped, heard)
	}
	if len(s.in) != stopsQueue {
		t.Fatalf("CONTROL: %d frames queued, want %d", len(s.in), stopsQueue)
	}
}

// A keywords file is the model's tokens with a label on each line; one without, or with none, or no spotter to run it
// on, does not load (its host says so and keeps the stop words it has).
func TestTheSpottersStopWordsNeedTheirLabels(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, body := range map[string]string{"nolabel.txt": "▁ST O P\n", "empty.txt": "# none\n\n", "bare.txt": "▁ST O P @ \n"} {
		if _, err := NewStops(&Spotter{}, write(name, body), nil); err == nil {
			t.Errorf("%s loaded", name)
		}
	}
	if _, err := NewStops(nil, write("ok.txt", "▁ST O P @STOP\n"), nil); err == nil {
		t.Error("loaded without a spotter")
	}
	if _, err := NewStops(&Spotter{}, filepath.Join(dir, "none.txt"), nil); err == nil {
		t.Error("loaded without its file")
	}
}

// model: the spotter's model folder (KWS_MODEL) and the stop words' mixtures (KWS_STOPS_MIX), both given by hand: the
// model is not in this repository and its tests' sound neither (the car's Pi, 2026-12-30: 16 kHz s16 files, a person's
// word over her reply at the Pi's echo level, her replies alone). Without them, skipped.
func model(t *testing.T) (dir, mix string) {
	dir, mix = os.Getenv("KWS_MODEL"), os.Getenv("KWS_STOPS_MIX")
	if dir == "" || mix == "" {
		t.Skip("KWS_MODEL and KWS_STOPS_MIX name no model and no mixtures")
	}
	return dir, mix
}

// stopWords: as the car's file has them, each with its own threshold (0.25), the spotter's own higher (0.35: her name's)
const stopWords = "▁ST O P #0.25 @STOP\n▁S T O P #0.25 @STOP\n▁WA IT #0.25 @WAIT\n▁W A IT #0.25 @WAIT\n▁WA I T #0.25 @WAIT\n" +
	"▁ N IN A ▁ST O P #0.25 @NINA_STOP\n▁ N I N A ▁ST O P #0.25 @NINA_STOP\n▁NE E N A ▁ST O P #0.25 @NINA_STOP\n"

// heard: the labels Stops hears in a file fed as one stretch, 20 ms a frame, the way its host gives them.
func heard(t *testing.T, s *Stops, file string) []string {
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	s.on = func(l string) { got = append(got, l) }
	for i := 0; i < len(b); i += 640 {
		s.feed(b[i:min(i+640, len(b))])
	}
	s.feed(make([]byte, 16000)) // the model looks a little ahead
	s.at = s.at.AddDate(0, 0, -1)
	s.afterGap()
	return got
}

// A STOP WORD OVER HER VOICE AT THE PI'S ECHO IS HEARD, AND HER REPLY ALONE IS NOT A STOP (from files, 2026-12-30:
// her residue -46 dBFS in the array's processed channel, the person's word normal at -40 and loud at -30, four voices).
// At threshold 0.25 the files gave 23 of 24 normal and loud, 7 of 12 quiet; this asks 20 and 6. The spotter made at 0.35 (her name's, the
// car's), the words at their own 0.25: the quiet ones show which decides. CONTROL: her reply with no such word in it,
// in two voices, nothing heard; by hand, the words' "#0.25" taken out: quiet 3 of 12, failed.
func TestTheSpotterHearsAStopWordOverHerVoice(t *testing.T) {
	dir, mix := model(t)
	kw := filepath.Join(t.TempDir(), "kw.txt")
	if err := os.WriteFile(kw, []byte(stopWords), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := New(dir, kw, 0.35)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewStops(k, kw, nil); err != nil { // the file as its host loads it
		t.Fatal(err)
	}
	s := newStops(k, strings.ReplaceAll(strings.TrimSpace(stopWords), "\n", "/"), map[string]bool{"STOP": true, "WAIT": true, "NINA_STOP": true}, nil) // fed here, not by its goroutine
	count := func(pattern string) (n, of int) {
		files, _ := filepath.Glob(filepath.Join(mix, pattern))
		for _, f := range files {
			want := strings.ToUpper(strings.Split(filepath.Base(f), "-")[1])
			want = strings.Replace(want, "NINASTOP", "NINA_STOP", 1)
			for _, l := range heard(t, s, f) {
				if l == want || want == "NINA_STOP" && l == "STOP" { // her name and "stop", heard as "stop": a stop
					n++
					break
				}
			}
		}
		return n, len(files)
	}
	n, of := count("p-*-[nl]-46.s16")
	t.Logf("normal and loud: %d of %d heard", n, of)
	if of != 24 || n < 20 {
		t.Fatalf("normal and loud: %d of %d heard, want 20 of 24 or more", n, of)
	}
	// quiet (-46, her residue's level): the words' own threshold, not the spotter's, decides (0.25: 7 of 12 from the
	// files; 0.35: 3)
	n, of = count("p-*-q-46.s16")
	t.Logf("quiet: %d of %d heard", n, of)
	if of != 12 || n < 6 {
		t.Fatalf("quiet: %d of %d heard, want 6 of 12 or more (the words' own threshold)", n, of)
	}
	for _, v := range []string{"af_heart", "bm_fable"} {
		if got := heard(t, s, filepath.Join(mix, "her-r1-"+v+"-46.s16")); len(got) != 0 {
			t.Fatalf("CONTROL: her reply alone (%s) heard as %v", v, got)
		}
	}
}

// One spotter, two streams, never decoded at once (Spotter.mu): her name's stream per utterance and the stop words'
// every frame, from two goroutines: no decode begins while another is under way (run with -race too; it cannot see
// into sherpa's C, the overlap count can: CONTROL by hand, the lock taken out of Stops.feed, overlaps). CONTROL: each
// stream still hears its own words.
func TestTheSpottersTwoStreamsShareItsModel(t *testing.T) {
	dir, mix := model(t)
	kw := filepath.Join(t.TempDir(), "kw.txt")
	if err := os.WriteFile(kw, []byte(stopWords), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := New(dir, kw, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	s := newStops(k, strings.ReplaceAll(strings.TrimSpace(stopWords), "\n", "/"), map[string]bool{"STOP": true, "WAIT": true, "NINA_STOP": true}, nil)
	b, err := os.ReadFile(filepath.Join(mix, "p-wait-af_heart-l-46.s16"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var byName []string
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 3 {
			k.Begin()
			for i := 0; i < len(b); i += 640 {
				if h := k.Feed(b[i:min(i+640, len(b))]); h != "" {
					byName = append(byName, h)
				}
			}
			if h := k.End(); h != "" {
				byName = append(byName, h)
			}
		}
	}()
	var byStops []string
	for range 3 {
		byStops = append(byStops, heard(t, s, filepath.Join(mix, "p-wait-af_heart-l-46.s16"))...)
	}
	wg.Wait()
	if n := k.overlaps.Load(); n != 0 {
		t.Fatalf("%d decodes began while another was under way", n)
	}
	if len(byStops) < 3 || len(byName) < 3 {
		t.Fatalf("CONTROL: stops' stream heard %v, the utterances' %v (want WAIT in each of 3)", byStops, byName)
	}
}
