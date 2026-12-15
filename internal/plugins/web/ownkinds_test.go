package web

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// logged matches a kind given to a logging call (Log("turn", …), Ev("wake", …)).
var logged = regexp.MustCompile(`\b(?:Log|Ev|log|ev|Emit|emit|send)\(\s*"([a-z_]+)"`)

// Every kind in this plugin's own lists is one fsttm-live itself logs: a host's kind (a card of its own) is declared by
// the host (plugin.Kinds), never named here (fsttm-live-generic). The kinds named here today that only a host logs are
// in testdata/host-kinds.allow, a ratchet: a kind added to it fails, and an entry no longer needed fails too, so it
// only shrinks (empty at the subject's phase C). Card kinds are ordinary words ("confirm", "tasks"): this check, not
// the product-word one, guards them.
func TestWebKindsAreItsOwn(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	emitted := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range logged.FindAllStringSubmatch(string(b), -1) {
			emitted[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("testdata", "host-kinds.allow"))
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			allowed[l] = true
		}
	}
	var hosts, stale []string
	for k := range builtinKinds {
		if !emitted[k] && !allowed[k] {
			hosts = append(hosts, k)
		}
	}
	for k := range allowed {
		if _, ours := builtinKinds[k]; !ours || emitted[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(hosts)
	sort.Strings(stale)
	if len(hosts) > 0 {
		t.Errorf("kinds only a host logs, named in this plugin's lists: %v (the host declares them: DeclareKinds)", hosts)
	}
	if len(stale) > 0 {
		t.Errorf("testdata/host-kinds.allow: no longer needed, take them out: %v", stale)
	}
}
