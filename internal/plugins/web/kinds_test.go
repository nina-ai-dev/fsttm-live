package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nina-ai-dev/fsttm-live/internal/plugin"
)

// kindsHost is a host that declares its own event kinds (plugin.Kinds), and nothing else.
type kindsHost struct {
	plugin.Host
	m map[string]plugin.Kind
}

func (h kindsHost) Kinds() map[string]plugin.Kind { return h.m }

// bareHost declares none.
type bareHost struct{ plugin.Host }

// A kind the host declares is treated as declared, beside fsttm-live's own (fsttm-live-generic phase A2: the host,
// not this plugin, names its cards' events). CONTROL: a host that declares none has fsttm-live's alone, and the
// host's kind is not shown.
func TestTheHostsDeclaredKindsAreItsPagesEvents(t *testing.T) {
	declared := kindsOf(kindsHost{m: map[string]plugin.Kind{"meteogram": {Shown: true, Sticky: true}, "turn": {Recent: true}}})
	if k := declared["meteogram"]; !k.Shown || !k.Sticky || k.Recent {
		t.Fatalf("the host's kind: %+v", k)
	}
	if k := declared["turn"]; !k.Shown || !k.Convo || !k.Recent { // its own, and what the host adds
		t.Fatalf("an own kind the host adds to: %+v", k)
	}
	bare := kindsOf(bareHost{})
	if bare["meteogram"].Shown {
		t.Fatal("CONTROL: an undeclared kind shown")
	}
	if !bare["turn"].Shown || !bare["turn"].Convo {
		t.Fatalf("CONTROL: its own kinds lost: %+v", bare["turn"])
	}
	w := &Web{kinds: declared}
	w.keep("turn", map[string]any{"text": "hello"})
	if len(w.convo) != 1 {
		t.Fatalf("the conversation: %v", w.convo)
	}
}

// The page shows the host's name (Title), escaped; none: the default of before. The token's cookie is the host's
// (Cookie); none: nina_panel, as before.
func TestThePageAndCookieAreTheHosts(t *testing.T) {
	sub := fstest.MapFS{"index.html": {Data: []byte("<title>{{title}}</title><h1>{{title}}</h1>")}}
	page := func(w *Web) string {
		rec := httptest.NewRecorder()
		w.page(rec, sub)
		b, _ := io.ReadAll(rec.Result().Body)
		return string(b)
	}
	if got := page(&Web{Title: "Ada & co"}); got != "<title>Ada &amp; co</title><h1>Ada &amp; co</h1>" {
		t.Fatalf("the host's title: %q", got)
	}
	if got := page(&Web{}); !strings.Contains(got, "<title>Nina</title>") {
		t.Fatalf("CONTROL, the default: %q", got)
	}
	// the real page has the placeholder where its name goes, and nowhere a name of its own
	real, _ := static.ReadFile("static/index.html")
	if !strings.Contains(string(real), "<title>{{title}}</title>") || strings.Contains(string(real), "Nina") {
		t.Fatal("static/index.html: its name is not the host's")
	}

	ok := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {})
	const tok = "0123456789abcdef0123"
	for _, c := range []struct{ set, want string }{{"ada_panel", "ada_panel"}, {"", "nina_panel"}} {
		w := &Web{Cookie: c.set}
		rec := httptest.NewRecorder()
		tokenOnly(tok, w.cookie(), ok).ServeHTTP(rec, httptest.NewRequest("GET", "/?token="+tok, nil))
		ck := rec.Result().Cookies()
		if len(ck) != 1 || ck[0].Name != c.want {
			t.Fatalf("cookie %q: %+v", c.set, ck)
		}
	}
}
