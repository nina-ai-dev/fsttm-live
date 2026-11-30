// vad-bench runs the endpointer over recordings with each confirming detector and counts what would have reached
// her: utterances started (her turn, the music ducked, the transcriber) and those held back as noise. The user,
// 2026-11-30: "Nina reacting strongly on keyboard typing ... TEN or Silero: experiment with those models offline".
//
//	vad-bench -silero models/vad/silero_vad.onnx -ten models/vad/ten-vad.onnx manifest.tsv
//
// manifest.tsv: CLASS<TAB>path.wav per line (16 kHz mono 16-bit); a class named speech* counts as speech (a start
// is a hit), any other as noise (a start is a false trigger).
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/audio"
	"github.com/nina-ai-dev/fsttm-live/internal/vad"
)

type clip struct{ class, path string }

type tally struct {
	clips, hit     int
	secs           float64
	starts, noises int
	lat            []time.Duration
}

func main() {
	silero := flag.String("silero", "", "Silero VAD model")
	ten := flag.String("ten", "", "TEN VAD model")
	th := flag.Float64("threshold", 0.5, "the neural detectors' speech probability")
	minSpeech := flag.Float64("min-speech", 0.1, "seconds of speech before a neural detector says so")
	minLevel := flag.Float64("min-level", -60, "dBFS: quieter voiced frames are not a voice (as on Pascal)")
	verbose := flag.Bool("v", false, "per clip")
	flag.Parse()
	clips := readManifest(flag.Arg(0))
	variants := []string{"webrtc", "pitch"}
	if *silero != "" {
		variants = append(variants, "silero", "silero-ort")
	}
	if *ten != "" {
		variants = append(variants, "ten")
	}
	res := map[string]map[string]*tally{}
	for _, v := range variants {
		res[v] = map[string]*tally{}
	}
	for _, c := range clips {
		pcm, err := readWav(c.path)
		if err != nil {
			fmt.Fprintln(os.Stderr, c.path, err)
			continue
		}
		for _, v := range variants {
			var confirm func([]byte) bool
			var n vad.Detector
			switch v {
			case "pitch":
				confirm = pitchConfirm()
			case "silero", "ten":
				m := *silero
				if v == "ten" {
					m = *ten
				}
				n, err = vad.New(vad.Config{Kind: v, Model: m, Threshold: float32(*th), MinSpeech: float32(*minSpeech)})
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				confirm = n.Frame
			case "silero-ort": // the Android build's: Silero in the ONNX runtime directly
				n, err = vad.NewSilero(vad.Config{Model: *silero, Threshold: float32(*th), MinSpeech: float32(*minSpeech)})
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				confirm = n.Frame
			}
			starts, noises, lat := run(pcm, confirm, *minLevel)
			if n != nil {
				n.Close()
			}
			t := res[v][c.class]
			if t == nil {
				t = &tally{}
				res[v][c.class] = t
			}
			t.clips++
			t.secs += float64(len(pcm)) / 32000
			t.starts += starts
			t.noises += noises
			if starts > 0 {
				t.hit++
			}
			t.lat = append(t.lat, lat...)
			if *verbose {
				fmt.Printf("%-7s %-10s %-40s starts %d noise %d\n", v, c.class, c.path, starts, noises)
			}
		}
	}
	var classes []string
	for k := range res["webrtc"] {
		classes = append(classes, k)
	}
	sort.Strings(classes)
	fmt.Printf("\n%-8s %-12s %6s %8s %10s %10s %12s %s\n", "detector", "class", "clips", "minutes", "starts", "/minute", "clips hit", "confirm latency p50/p90")
	for _, c := range classes {
		for _, v := range variants {
			t := res[v][c]
			mins := t.secs / 60
			l := ""
			if len(t.lat) > 0 && v != "webrtc" {
				sort.Slice(t.lat, func(i, j int) bool { return t.lat[i] < t.lat[j] })
				l = fmt.Sprintf("%v / %v", t.lat[len(t.lat)/2], t.lat[len(t.lat)*9/10])
			}
			fmt.Printf("%-8s %-12s %6d %8.1f %10d %10.1f %7d/%-4d %s\n", v, c, t.clips, mins, t.starts, float64(t.starts)/mins, t.hit, t.clips, l)
		}
	}
}

// run feeds the clip (then a second of silence, to end its last utterance) through Pascal's endpointer settings.
func run(pcm []byte, confirm func([]byte) bool, minLevel float64) (starts, noises int, lat []time.Duration) {
	ep := &audio.Endpointer{Mode: 3, On: 6, Hang: 700 * time.Millisecond, PreRoll: 500 * time.Millisecond,
		MaxUtt: 30 * time.Second, MinLevel: minLevel, Confirm: confirm}
	in := make(chan audio.Frame, 64)
	out := make(chan audio.Event, 1024)
	done := make(chan struct{})
	go func() {
		for e := range out {
			switch e.Kind {
			case audio.Start:
				starts++
				lat = append(lat, e.ConfirmAt)
			case audio.Noise:
				noises++
			}
		}
		close(done)
	}()
	go func() {
		const fb = 640
		for i := 0; i+fb <= len(pcm); i += fb {
			in <- audio.Frame{PCM: pcm[i : i+fb]}
		}
		for i := 0; i < 50; i++ {
			in <- audio.Frame{PCM: make([]byte, fb)}
		}
		close(in)
	}()
	_ = ep.Run(in, out)
	close(out)
	<-done
	return
}

// pitchConfirm: a voice's pitch (audio.Pitch) in 3 of the last 10 frames.
func pitchConfirm() func([]byte) bool {
	p := audio.NewPitch()
	var hist []bool
	return func(pcm []byte) bool {
		hist = append(hist, p.Frame(pcm))
		if len(hist) > 10 {
			hist = hist[1:]
		}
		n := 0
		for _, h := range hist {
			if h {
				n++
			}
		}
		return n >= 3
	}
}

func readManifest(path string) []clip {
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer f.Close()
	var cs []clip
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.SplitN(strings.TrimSpace(sc.Text()), "\t", 2)
		if len(parts) == 2 && !strings.HasPrefix(parts[0], "#") {
			cs = append(cs, clip{parts[0], parts[1]})
		}
	}
	return cs
}

// readWav: a 16 kHz mono 16-bit WAV's samples.
func readWav(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, fmt.Errorf("not a WAV")
	}
	var rate uint32
	var ch, bits uint16
	for i := 12; i+8 <= len(b); {
		id, n := string(b[i:i+4]), int(binary.LittleEndian.Uint32(b[i+4:i+8]))
		body := b[i+8 : min(len(b), i+8+n)]
		switch id {
		case "fmt ":
			ch, rate, bits = binary.LittleEndian.Uint16(body[2:4]), binary.LittleEndian.Uint32(body[4:8]), binary.LittleEndian.Uint16(body[14:16])
		case "data":
			if rate != 16000 || ch != 1 || bits != 16 {
				return nil, fmt.Errorf("%d Hz, %d channels, %d bits: 16 kHz mono 16-bit only", rate, ch, bits)
			}
			return body, nil
		}
		i += 8 + n + n%2
	}
	return nil, fmt.Errorf("no data chunk")
}
