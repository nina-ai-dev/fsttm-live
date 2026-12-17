package live

import (
	"testing"

	"google.golang.org/genai"
)

// A tool with nothing behind it now (its plugin taken away) is not declared to the session opened now; once its
// plugin is there, the next session has it.
func TestASessionDeclaresTheToolsOfferedThen(t *testing.T) {
	mail := false
	v := &Voice{Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "recall"}, {Name: "mail"}}},
		{FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "news"}}}},
		Offer: func(name string) bool { return name != "mail" && name != "news" || name == "mail" && mail }}
	names := func() (n []string) {
		for _, g := range v.config().Tools {
			for _, f := range g.FunctionDeclarations {
				n = append(n, f.Name)
			}
		}
		return n
	}
	if got := names(); len(got) != 1 || got[0] != "recall" {
		t.Fatalf("no mail plugin: %v", got)
	}
	mail = true
	if got := names(); len(got) != 2 || got[1] != "mail" {
		t.Fatalf("a mail plugin installed: the next session has its tool: %v", got)
	}
	if len(v.Tools[0].FunctionDeclarations) != 2 {
		t.Fatal("her tools themselves are left as they are")
	}
	v.Offer = nil
	if got := names(); len(got) != 3 {
		t.Fatalf("no offer: all: %v", got)
	}
}
