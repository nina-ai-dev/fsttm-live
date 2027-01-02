package adhoctest

import (
	"encoding/json"
	"flag"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// testdata/adhoc.allow: "ROW<tab>path | func | shape | expression", one site each. A ratchet: a site not in the list
// fails (move it to the rules), an entry whose site is gone fails (take it out: the list only shrinks), an entry with
// no row ("?") fails, and a "words" site under a row not starting WORDS fails. A changed expression is a new site.
// -write-allow rewrites the list from the tree, each kept site with its row and a new one with "?" (its diff is
// reviewed: it must not grow). -adhoc-json FILE writes the sites with their lines.

var (
	writeAllow = flag.Bool("write-allow", false, "rewrite testdata/adhoc.allow from the tree")
	jsonOut    = flag.String("adhoc-json", "", "write every site, with its line, to this file")
)

const allowFile = "testdata/adhoc.allow"

const allowHead = `# The ad hoc decisions standing in fsttm-live's Go (internal/adhoctest, TestAdhocRatchet): a ratchet that only shrinks.
# "ROW<tab>path | func | shape | expression", one site each, no line numbers. A new site fails the test: move the
# decision to the rules rather than list it. A site gone fails too: take its entry out. Rows: BASE (stood when
# the list was recorded), WORDS-BASE (the same, and it reads what was said), DECIDE (a decision, to move first).
# A "words" site stands only under a row starting WORDS, never under a mechanics row.
`

func TestAdhocRatchet(t *testing.T) {
	sites, err := scanTree()
	if err != nil {
		t.Fatal(err)
	}
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(sites, "", " ")
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rows := readAllow(t)
	if *writeAllow {
		var lines []string
		for _, s := range sites {
			k := s.Key()
			row := "?"
			if q := rows[k]; len(q) > 0 {
				row, rows[k] = q[0], q[1:]
			}
			lines = append(lines, row+"\t"+k)
		}
		if err := os.WriteFile(allowFile, []byte(allowHead+strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	var added, unrowed, said []string
	for _, s := range sites {
		k := s.Key()
		q := rows[k]
		if len(q) == 0 {
			added = append(added, s.Path+":"+itoa(s.Line)+": "+k)
			continue
		}
		if q[0] == "?" || q[0] == "" {
			unrowed = append(unrowed, s.Path+":"+itoa(s.Line)+": "+k)
		}
		if s.Shape == "words" && q[0] != "?" && !strings.HasPrefix(q[0], "WORDS") {
			said = append(said, s.Path+":"+itoa(s.Line)+": "+q[0]+": "+k)
		}
		rows[k] = q[1:]
	}
	var gone []string
	for k, q := range rows {
		for _, r := range q {
			gone = append(gone, r+"\t"+k)
		}
	}
	sort.Strings(gone)
	for _, l := range added {
		t.Errorf("a new ad hoc site, in no ledger row: %s", l)
	}
	for _, l := range unrowed {
		t.Errorf("a site with no ledger row (\"?\"): %s", l)
	}
	for _, l := range said {
		t.Errorf("a \"words\" site under a row that does not start WORDS (the assistant is multilingual: it is no mechanics): %s", l)
	}
	if len(gone) > 0 {
		t.Errorf("%s: %d entries no longer found, take them out (the list only shrinks):\n%s", allowFile, len(gone), strings.Join(gone, "\n"))
	}
	if len(added) > 0 {
		t.Logf("%d new: move each to the rules (a rule, a fact, a span, a mark) rather than list it", len(added))
	}
}

// readAllow: the rows of each key, in the list's order (a key may be listed more than once: one site each)
func readAllow(t *testing.T) map[string][]string {
	b, err := os.ReadFile(allowFile)
	if err != nil {
		if os.IsNotExist(err) && *writeAllow {
			return map[string][]string{}
		}
		t.Fatal(err)
	}
	rows := map[string][]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		row, k, ok := strings.Cut(l, "\t")
		if !ok {
			t.Fatalf("%s: no tab after the row: %q", allowFile, l)
		}
		rows[k] = append(rows[k], row)
	}
	return rows
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// The shapes are found where they are, and nothing else is: a planted HasPrefix on an atom is a site (the CONTROL the
// ratchet is checked with), and so is each other shape; plumbing is not.
func TestAdhocShapes(t *testing.T) {
	expect(t, `package p

import (
	"regexp"
	"strings"
	"time"
)

var words = []string{"stale", "stuffy", "close"}
var re = regexp.MustCompile("^I ")

func f(atom, line string, n int, d time.Duration) string {
	if strings.HasPrefix(atom, "x(") {
		return ""
	}
	if atom == "why" || atom == "" {
		return ""
	}
	if n > 3 || n > 1 || d > 90*time.Second {
		return ""
	}
	switch atom {
	case "begin":
	}
	line += " (on a person's word)"
	return strings.ReplaceAll(line, "ask the person", "read on") + line + ", "
}
`,
		`words []string{"stale", "stuffy", "close"}`,
		`words regexp.MustCompile("^I ")`,
		`test strings.HasPrefix(atom, "x(")`,
		`test atom == "why"`,
		`limit n > 3`,
		`limit 90 * time.Second`,
		`switch switch atom`,
		`edit line += " (on a person's word)"`,
		`words strings.ReplaceAll(line, "ask the person", "read on")`,
	)
}

// A map of bools or numbers keyed by strings is a list (three entries or more).
func TestAdhocScoreMaps(t *testing.T) {
	expect(t, `package p

var quiet = map[string]bool{"log_a": true, "log_b": true, "log_c": false}
var two = map[string]int{"a": 1, "b": 2}
var byNumber = map[int]bool{1: true, 2: true, 3: true}

func f(kind string) bool { return quiet[kind] }
`,
		`list map[string]bool{"log_a": true, "log_b": true, "log_c": false}`,
	)
}

// A switch whose cases are named constants of a string or int type is a switch.
func TestAdhocNamedCases(t *testing.T) {
	expect(t, `package p

type kind string

const (
	one kind = "x_one"
	two kind = "x_two"
)

const (
	first = iota
	second
)

func f(k kind, n int) {
	switch k {
	case one, two:
	}
	switch n {
	case second:
	}
	switch {
	case k == one:
	}
}
`,
		`switch switch k`,
		`switch switch n`,
	)
}

// A counted repeat past 1 is a limit.
func TestAdhocRepeats(t *testing.T) {
	expect(t, `package p

const tries = 3

func f(xs []int) {
	for range 4 {
	}
	for i := range tries {
		_ = i
	}
	for i := 0; i < 5; i++ {
	}
	for range 1 {
	}
	for range xs {
	}
}
`,
		`limit for range 4`,
		`limit for range tries`,
		`limit i < 5`,
	)
}

// A comparison with an untyped or unit-less named constant past 1 is a limit; an enum, a duration, 0 and 1 are not.
func TestAdhocNamedLimits(t *testing.T) {
	expect(t, `package p

import "time"

type state int

const (
	most       = 30
	least  int = 2 * 2
	single     = 1
	wait       = 5 * time.Second
)

const (
	a state = iota
	b
	c
)

func f(n int, s state, d time.Duration) bool {
	return n > most || n == least || n > single || s == c || d > wait
}
`,
		`limit 5 * time.Second`,
		`limit n > most`,
		`limit n == least`,
	)
}

// A word list or a regexp over what was said is "words"; over a name of the program's own it is not.
// CONTROL: a planted Contains on a text is named words.
func TestAdhocWords(t *testing.T) {
	expect(t, `package p

import (
	"regexp"
	"slices"
	"strings"
)

var stops = []string{"stop", "halt", "enough"}
var statuses = []string{"done", "refused", "failed"}
var yes = map[string]bool{"yes": true, "sure": true, "okay": true}
var ext = regexp.MustCompile("png$")
var card = thing{Name: "lamp", Kind: "light", Room: "hall"}

func f(text, status, path, auth, i string) bool {
	if strings.Contains(i, "on their yes") || strings.HasPrefix(auth, "Bearer ") {
		return true
	}
	if strings.Contains(text, "stop") {
		return true
	}
	low := strings.ToLower(text)
	if low == "never mind" {
		return true
	}
	for _, w := range stops {
		if strings.Contains(low, w) {
			return true
		}
	}
	return yes[low] || slices.Contains(statuses, status) || ext.MatchString(path)
}
`,
		`words []string{"stop", "halt", "enough"}`,
		`list []string{"done", "refused", "failed"}`,
		`words map[string]bool{"yes": true, "sure": true, "okay": true}`,
		`list regexp.MustCompile("png$")`,
		`list thing{Name: "lamp", Kind: "light", Room: "hall"}`,
		`words strings.Contains(i, "on their yes")`,
		`test strings.HasPrefix(auth, "Bearer ")`,
		`words strings.Contains(text, "stop")`,
		`words low == "never mind"`,
	)
}

func expect(t *testing.T, code string, want ...string) {
	t.Helper()
	x := &index{fset: token.NewFileSet()}
	f, err := parser.ParseFile(x.fset, "p.go", code, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	x.add("p.go", f, nil)
	x.collectUses()
	var got []string
	for _, s := range scanFile(x, x.files[0]) {
		got = append(got, s.Shape+" "+s.Expr)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sites:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Another repository inside this one (CI checks its dependencies out into deps/, each with its .git) is not this one's
// code: its sites are never read. The control: the same file in a folder of this repository's own is read.
func TestAdhocAnotherRepositoryInsideIsNotRead(t *testing.T) {
	root := t.TempDir()
	src := "package p\n\nfunc f(a string) bool { return a == \"why\" }\n"
	for _, f := range []string{"go.mod", "own/p.go", "deps/other/p.go", "deps/other/.git/HEAD"} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		body := src
		if f == "go.mod" {
			body = "module example.org/p\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sites, err := Scan(root, "")
	if err != nil {
		t.Fatal(err)
	}
	var own, other int
	for _, s := range sites {
		switch {
		case strings.HasPrefix(s.Path, "own/"):
			own++
		case strings.HasPrefix(s.Path, "deps/"):
			other++
		}
	}
	if own == 0 || other != 0 {
		t.Errorf("sites of its own %d (want some), of the other repository %d (want none)", own, other)
	}
}

// A switch over a reason of a declared type is a switch, even when the reason is called why and its constants read
// like words: it tells our own codes apart. The control: the same cases as untyped constants over a line are words.
func TestAdhocATypedReasonIsNoWords(t *testing.T) {
	expect(t, `package p

type reason string

const (
	reasonThinking reason = "thinking aloud"
	reasonRecord   reason = "a record"
)

const (
	stopWord = "stop now"
	waitWord = "wait a bit"
)

func f(why reason, line string) {
	switch why {
	case reasonThinking, reasonRecord:
	}
	switch line {
	case stopWord, waitWord:
	}
}
`,
		`switch switch why`,
		`words switch line`,
	)
}
