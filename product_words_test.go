package fsttmlive_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// fsttm-live is a generic bridge between a sound system and a realtime voice model: nothing of one product in it
// (fsttm-live-generic, s-4d886427). This test fails on a product word in its code, its pages, its scripts, its
// default config and its data: Nina, nina-live, her setup, and the names of her home and of a persona. The module's
// own address (github.com/nina-ai-dev, the organisation) is not one.
//
// testdata/product-words.allow lists the lines that still have one, "path: the line", while they are moved out or
// made parameters. It is a ratchet: a new line fails, a changed line is a new line, and an entry no longer found
// fails too, so it only shrinks. It ends empty (the subject's phase C). After a line is cleaned up, take its entry
// out; -write-allow rewrites the list from the tree (its diff is reviewed: it must not grow).

var productWords = regexp.MustCompile(`(?i)nina|her setup|prana|teodor`)

var writeAllow = flag.Bool("write-allow", false, "rewrite testdata/product-words.allow from the tree")

// scanned: the files read (text) — code, pages, scripts, config, data; never a test (its cases may name anything) nor
// prose (.md: the history).
func scanned(p string) bool {
	switch filepath.Ext(p) {
	case ".go":
		return !strings.HasSuffix(p, "_test.go")
	case ".js", ".html", ".css", ".yaml", ".yml", ".sh", ".json", ".txt":
		return true
	}
	return false
}

func productLines(t *testing.T) []string {
	var out []string
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if p == filepath.Join("testdata", "product-words.allow") {
			return nil
		}
		if productWords.MatchString(strings.ReplaceAll(filepath.ToSlash(p), "nina-ai-dev", "")) {
			out = append(out, filepath.ToSlash(p)+": (its name)")
		}
		if d.IsDir() || !scanned(p) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if productWords.MatchString(strings.ReplaceAll(l, "nina-ai-dev", "")) {
				out = append(out, filepath.ToSlash(p)+": "+strings.TrimSpace(l))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNoProductWords(t *testing.T) {
	found := productLines(t)
	allowFile := filepath.Join("testdata", "product-words.allow")
	if *writeAllow {
		head := "# Lines that still name a product in fsttm-live (TestNoProductWords): a ratchet that only shrinks, empty at\n" +
			"# fsttm-live-generic's phase C. One \"path: the line\" each. Do not add to it: make the word a parameter, or move it.\n"
		if err := os.WriteFile(allowFile, []byte(head+strings.Join(found, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(allowFile)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			allowed[l]++
		}
	}
	var added []string
	for _, l := range found {
		if allowed[l] > 0 {
			allowed[l]--
			continue
		}
		added = append(added, l)
	}
	var gone []string
	for l, n := range allowed {
		for range n {
			gone = append(gone, l)
		}
	}
	sort.Strings(gone)
	for _, l := range added {
		t.Errorf("a product word: %s", l)
	}
	if len(gone) > 0 {
		t.Errorf("%s: %d entries no longer found, take them out:\n%s", allowFile, len(gone), strings.Join(gone, "\n"))
	}
	if len(added) > 0 {
		t.Log(fmt.Sprintf("%d new; make each a parameter (the host's config) or move it out of fsttm-live", len(added)))
	}
}
