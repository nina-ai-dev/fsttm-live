package dialog

import (
	"regexp"
	"strings"
)

// Without a working echo canceller (the voice on a speaker the array has no reference for) the
// microphone hears the voice at the level of a person. The ears transcribe her, so what they hear
// while she speaks is compared with what she is saying (her output transcript): her own words
// are echo; words she did not say are the person barging in.

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}' ]+`)

func words(s string) []string {
	return numbers(strings.Fields(nonWord.ReplaceAllString(strings.ToLower(s), " ")))
}

// numbers puts numbers one way on both sides: she says "minus four degrees", the transcriber
// writes her echo "-4°" (2026-11-24: her weather answer, heard back as the person's, looped).
// Spelled numbers become digits ("twenty one" → "21"); the words the transcriber writes as
// symbols (minus, degrees, percent) go, on both sides. English only, for now.
func numbers(ws []string) []string {
	out := ws[:0:0]
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		if dropUnit[w] {
			continue
		}
		if t, ok := tens[w]; ok {
			if i+1 < len(ws) {
				if u, ok := units[ws[i+1]]; ok && u > 0 && u < 10 {
					out = append(out, itoa(t+u))
					i++
					continue
				}
			}
			out = append(out, itoa(t))
			continue
		}
		if u, ok := units[w]; ok {
			out = append(out, itoa(u))
			continue
		}
		out = append(out, w)
	}
	return out
}

var dropUnit = map[string]bool{"minus": true, "degrees": true, "degree": true, "percent": true}

var units = map[string]int{"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6,
	"seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13,
	"fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19}

var tens = map[string]int{"twenty": 20, "thirty": 30, "forty": 40, "fifty": 50, "sixty": 60,
	"seventy": 70, "eighty": 80, "ninety": 90}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// interrupters are words that barge in alone. Not her name: the transcriber's vocabulary bias
// puts a phantom "Nina" into her own echo.
var interrupters = map[string]bool{"stop": true, "wait": true, "quiet": true, "enough": true, "cancel": true}

// Novel returns the words of heard that are not in said: not hers, nor a slip of the transcriber on one of hers (a
// typo's tolerance, or the same sound: "flower" for her "flour"). An interrupter is hers only as she said it: "stop"
// heard is the person's unless she said "stop" (not her "step"). And an utterance that is her words rewritten (rewrites)
// has no novel words but its interrupters.
func Novel(heard, said string) []string {
	known := map[string]bool{}
	sw := words(said)
	for _, w := range sw {
		known[w] = true
	}
	joined := strings.Join(sw, "") // "goodnight" said, "good night" heard
	hw := words(heard)
	var out []string
	for _, w := range hw {
		if known[w] {
			continue
		}
		if interrupters[w] {
			out = append(out, w)
			continue
		}
		if len([]rune(w)) >= 3 && strings.Contains(joined, w) {
			continue
		}
		near := false
		for _, s := range sw {
			if slip(w, s) {
				near = true
				break
			}
		}
		if !near {
			out = append(out, w)
		}
	}
	if len(out) > 0 && rewrites(hw, sw) {
		var kept []string
		for _, w := range out {
			if interrupters[w] {
				kept = append(kept, w)
			}
		}
		return kept
	}
	return out
}

// slip: heard w is the transcriber's writing of her s: one typo off (five letters or more: four-letter words one letter
// apart are often other words, "what" heard is not her "that"), or the same sound with no more than two letters changed
// ("flower" for "flour", the emulator, 2026-12-19: her bread recipe heard back so cut her).
func slip(w, s string) bool {
	if len([]rune(w)) < 4 || len([]rune(s)) < 4 {
		return false
	}
	if editAtMost1(w, s) && len([]rune(w)) >= 5 {
		return true
	}
	return sound(w) == sound(s) && editAtMost2(w, s)
}

// sound: a word's consonants as they sound, roughly (English): the first letter kept, then vowels and the letters
// that sound as one (w, y, h) dropped, c/ck/q as k (s before e, i, y), ph as f, z as s, doubled letters once.
func sound(w string) string {
	r := []rune(w)
	var b []rune
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == 'p' && i+1 < len(r) && r[i+1] == 'h':
			c = 'f'
			i++
		case c == 'c' && i+1 < len(r) && (r[i+1] == 'e' || r[i+1] == 'i' || r[i+1] == 'y'):
			c = 's'
		case c == 'c' || c == 'q':
			c = 'k'
		case c == 'z':
			c = 's'
		}
		if i > 0 && strings.ContainsRune("aeiouwyh'", c) {
			continue
		}
		if n := len(b); n > 0 && b[n-1] == c {
			continue
		}
		b = append(b, c)
	}
	return string(b)
}

func editAtMost2(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	if d := len(ra) - len(rb); d > 2 || d < -2 {
		return false
	}
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(rb)] <= 2
}

// rewrites: heard is her reply rewritten by the transcriber, not the person: past the run of her words it begins with
// (the tail of her reply the utterance opened in), four words or more that count (not filler) and at least 3 in 5 of
// them hers, in her order. Her voice under a sound of the person's (a hum, a cough, a quiet voice) is written as a
// sentence like hers with words of the transcriber's own in it (the emulator, 2026-12-19: "…but I can bring you the
// feeling of warm light and crisp air" for her "…but I can paint a picture … warm light and crisp air", which cut her
// and was answered as the person's turn). A person speaking over her says words of their own in their own order.
func rewrites(hw, sw []string) bool {
	lead := 0
	for i := range sw {
		k := 0
		for k < len(hw) && i+k < len(sw) && (hw[k] == sw[i+k] || editAtMost1(hw[k], sw[i+k])) {
			k++
		}
		lead = max(lead, k)
	}
	if lead < 2 {
		lead = 0
	}
	count := func(ws []string) []string {
		var out []string
		for _, w := range ws {
			if !isFiller(w) {
				out = append(out, w)
			}
		}
		return out
	}
	rest, hers := count(hw[lead:]), count(sw)
	if len(rest) < 4 {
		return false
	}
	same := func(a, b string) bool {
		return a == b || slip(a, b) || (len([]rune(a)) >= 4 && (strings.HasPrefix(b, a) || strings.HasPrefix(a, b)))
	}
	// the longest run in her order (a common subsequence)
	prev := make([]int, len(hers)+1)
	for i := 1; i <= len(rest); i++ {
		cur := make([]int, len(hers)+1)
		for j := 1; j <= len(hers); j++ {
			if same(rest[i-1], hers[j-1]) {
				cur[j] = prev[j-1] + 1
			} else {
				cur[j] = max(prev[j], cur[j-1])
			}
		}
		prev = cur
	}
	return prev[len(hers)]*5 >= len(rest)*3
}

// filler words don't count towards a barge-in, nor does her name: the transcriber invents
// both in her echo ("for Nina").
var filler = map[string]bool{"nina": true, "a": true, "an": true, "the": true, "for": true, "to": true,
	"and": true, "of": true, "is": true, "it": true, "in": true, "on": true, "i": true, "you": true,
	"so": true, "uh": true, "um": true, "oh": true, "yeah": true, "that": true, "this": true, "at": true,
	// backchannels: the listener's "I follow", not a turn (live, 2026-11-25: "Mm-hm, yes" heard as
	// "Mam, yes" cut her)
	"yes": true, "yep": true, "yup": true, "mm": true, "mmm": true, "mhm": true, "mmhm": true, "hmm": true,
	"hm": true, "huh": true, "aha": true, "ah": true, "ok": true, "okay": true, "right": true, "sure": true,
	"see": true, "mam": true, "alright": true}

// isFiller: a word that says nothing of the person's: a filler above, or a hum written as letters ("m", "M M M M",
// "hmmm": the emulator, 2026-12-19, a hum over her as fifteen "M"s cut her)
func isFiller(w string) bool {
	if filler[w] {
		return true
	}
	if w == "" {
		return false
	}
	for _, r := range w {
		if r != 'm' && r != 'h' {
			return false
		}
	}
	return true
}

// BargeIn decides from the novel words: two or more that are not filler, or one interrupter.
func BargeIn(novel []string) bool {
	n := 0
	for _, w := range novel {
		if interrupters[w] {
			return true
		}
		if !isFiller(w) {
			n++
		}
	}
	return n >= 2
}

func editAtMost1(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < len(rb) {
		ra, rb = rb, ra
	}
	if len(ra)-len(rb) > 1 {
		return false
	}
	i, j, d := 0, 0, 0
	for i < len(ra) && j < len(rb) {
		if ra[i] == rb[j] {
			i++
			j++
			continue
		}
		d++
		if d > 1 {
			return false
		}
		if len(ra) == len(rb) {
			j++
		}
		i++
	}
	return d+(len(ra)-i) <= 1
}

// HeardPart is the beginning of said that fits in heard/written of its audio: what the person
// heard before the cut, for the next turn's note.
func HeardPart(said string, frac float64) string {
	w := strings.Fields(said)
	n := int(float64(len(w))*frac + 0.5)
	if n <= 0 {
		return ""
	}
	if n >= len(w) {
		return said
	}
	return strings.Join(w[:n], " ") + " …"
}

// StripEcho is what the person said in an utterance that carries her voice too: what she said
// comes through the mic in her order, so it is taken out only as runs of her words in that
// order (a typo's tolerance): a leading run of two words or more (the tail of her reply the
// utterance began in), and runs of four or more elsewhere. The person's own words stay, in
// order, even those she used too: "No, just boost it." after "…boost it, or switch it back?"
// is kept whole. Nothing taken out: the heard text as it was.
func StripEcho(heard, said string) string {
	hw, sw := words(heard), words(said)
	run := func(at int) int { // the longest run of hw from at found in sw
		best := 0
		for i := range sw {
			k := 0
			for at+k < len(hw) && i+k < len(sw) && (hw[at+k] == sw[i+k] || editAtMost1(hw[at+k], sw[i+k])) {
				k++
			}
			best = max(best, k)
		}
		return best
	}
	var kept []string
	stripped := false
	for at := 0; at < len(hw); {
		if k := run(at); (at == 0 && k >= 2) || k >= 4 {
			at += k
			stripped = true
			continue
		}
		kept = append(kept, hw[at])
		at++
	}
	if !stripped {
		return strings.TrimSpace(heard)
	}
	return strings.Join(kept, " ")
}
