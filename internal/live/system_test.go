package live

import "testing"

// Another persona's system prompt (persona-plugin s-76e348cd): the session is let go between turns and opened anew,
// its handle dropped (a resumed one keeps its first instructions). CONTROL: the same prompt again changes nothing.
func TestSetSystemOpensANewSession(t *testing.T) {
	v := &Voice{System: "nina", handle: "h1"}
	v.SetSystem("solenne")
	if v.System != "solenne" || v.handle != "" || !v.goAway {
		t.Fatalf("%q %q %v", v.System, v.handle, v.goAway)
	}
	v.goAway, v.handle = false, "h2"
	v.SetSystem("solenne")
	if v.goAway || v.handle != "h2" {
		t.Fatal("CONTROL: the same prompt replaced the session")
	}
}
