package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// guestRig: her panel's routes behind the guard, as Run puts them (writers: this device only), and its guests on a
// clock of the test's. Its requests come from the network unless asked from this device.
type guestRig struct {
	srv   *httptest.Server
	g     *guests
	now   time.Time
	asked []string // her actions that reached her
}

const rigToken = "an-invented-panel-token-0123456789"

func newGuestRig(t *testing.T, cfg Guests) *guestRig { // her token set; this device open only by cfg.Open
	r := &guestRig{now: time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC)}
	w := &Web{Writers: []string{"local"}}
	g, err := newGuests(cfg, "8770", true)
	if err != nil {
		t.Fatal(err)
	}
	g.now = func() time.Time { return r.now }
	r.g = g
	mux := http.NewServeMux()
	ok := func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"ok":true}`) }
	mux.HandleFunc("GET /", ok)
	mux.HandleFunc("GET /api/conversation", ok)
	mux.HandleFunc("GET /api/debug/mic", ok)
	mux.HandleFunc("GET /metis/", ok)
	mux.HandleFunc("GET /api/audio", ok)
	mux.HandleFunc("POST /api/prefs", ok)
	mux.HandleFunc("POST /api/do", func(rw http.ResponseWriter, q *http.Request) {
		var a struct{ Action string }
		json.NewDecoder(q.Body).Decode(&a) // the body as the guard left it
		r.asked = append(r.asked, a.Action)
		ok(rw, q)
	})
	w.guestRoutes(mux, g)
	r.srv = httptest.NewServer(w.guard(rigToken, g, w.writersOnly(mux)))
	t.Cleanup(r.srv.Close)
	return r
}

// a phone: its own cookies, its requests from the network (192.168.1.50, as a proxy here forwards it)
func phone() *http.Client {
	j, _ := cookiejar.New(nil)
	return &http.Client{Jar: j, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (r *guestRig) do(t *testing.T, c *http.Client, method, path, body string, from string, hdr ...string) (int, string) {
	t.Helper()
	q, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	if from != "" {
		q.Header.Set("X-Forwarded-For", from)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		q.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := c.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusSeeOther {
		return res.StatusCode, res.Header.Get("Location")
	}
	return res.StatusCode, string(b)
}

const lan = "192.168.1.50"

// mintFor: the owner (her token) asks for a ticket: its ID, its address.
func (r *guestRig) mintFor(t *testing.T, grant string) (string, string) {
	t.Helper()
	code, b := r.do(t, phone(), "POST", guestPath, grant, "", "Authorization", "Bearer "+rigToken) // her screen asks, on this device
	var m struct{ Ticket, URL, QR string }
	if json.Unmarshal([]byte(b), &m); code != 200 || m.Ticket == "" || !strings.HasPrefix(m.QR, "data:image/png;base64,") {
		t.Fatalf("a ticket: %d %s", code, b)
	}
	return m.Ticket, m.URL
}

// Her panel on the network with guests: nothing without her token or a session; a scan of the QR code is a session
// of its own for an hour, which reads her page and conversation, speaks (her microphone) and types, and nothing else
// (her settings, a plugin's call, her microphone's recordings, her surprises, another ticket). CONTROLs: her own
// screen (this device) and her token pass as before; a session past its hour, and one of a revoked ticket, are
// refused.
func TestAGuestScansTheQRAndTalksForAnHour(t *testing.T) {
	r := newGuestRig(t, Guests{Base: "http://192.168.1.20:8770", Open: []string{"local"}, Deny: []string{"/metis/"}})
	stranger := phone()
	for _, p := range []string{"/", "/api/conversation", "/api/guest"} {
		if code, _ := r.do(t, stranger, "GET", p, "", lan); code != http.StatusUnauthorized {
			t.Errorf("a stranger on the network read %s: %d", p, code)
		}
	}
	if code, b := r.do(t, stranger, "GET", "/", "", lan, "Accept", "text/html"); !strings.Contains(b, "scan the QR code") {
		t.Errorf("a stranger's page says why: %d %s", code, b)
	}
	if code, _ := r.do(t, stranger, "POST", guestPath, "{}", lan); code != http.StatusUnauthorized {
		t.Errorf("a stranger minted a ticket: %d", code)
	}
	// CONTROLs: her own screen (this device, open here), and her token from the network
	if code, _ := r.do(t, stranger, "GET", "/api/conversation", "", ""); code != 200 {
		t.Errorf("CONTROL: her own screen refused: %d", code)
	}
	if code, _ := r.do(t, stranger, "GET", "/api/conversation", "", lan, "Authorization", "Bearer "+rigToken); code != 200 {
		t.Errorf("CONTROL: her token refused: %d", code)
	}

	id, u := r.mintFor(t, `{}`)
	if u != "http://192.168.1.20:8770/g/"+id {
		t.Errorf("its address: %s", u)
	}
	a, b := phone(), phone()
	if code, loc := r.do(t, a, "GET", "/g/"+id, "", lan); code != http.StatusSeeOther || loc != "/" {
		t.Fatalf("a scan: %d %s", code, loc)
	}
	if code, _ := r.do(t, b, "GET", "/g/"+id, "", lan); code != http.StatusSeeOther {
		t.Fatalf("a second person's scan: %d", code)
	}
	if n := len(r.g.sessions); n != 2 {
		t.Errorf("each scan a session of its own: %d", n)
	}
	for _, p := range []string{"/", "/api/conversation", "/api/audio"} {
		if code, _ := r.do(t, a, "GET", p, "", lan); code != 200 {
			t.Errorf("a guest's %s: %d", p, code)
		}
	}
	if code, _ := r.do(t, a, "POST", "/api/do", `{"action":"type","arg":"hello Nina"}`, lan); code != 200 || len(r.asked) != 1 || r.asked[0] != "type" {
		t.Errorf("a guest's words: %d %v", code, r.asked)
	}
	for _, x := range []struct{ method, path, body string }{
		{"POST", "/api/do", `{"action":"plugin_call","arg":"{}"}`},
		{"POST", "/api/prefs", `{}`},
		{"GET", "/api/debug/mic", ""},
		{"GET", "/metis/surprises/", ""},
		{"POST", guestPath, `{}`},
		{"DELETE", guestPath + "?ticket=" + id, ""},
	} {
		if code, _ := r.do(t, a, x.method, x.path, x.body, lan); code != http.StatusForbidden {
			t.Errorf("a guest's %s %s %s: %d", x.method, x.path, x.body, code)
		}
	}
	if len(r.asked) != 1 {
		t.Errorf("a refused action reached her: %v", r.asked)
	}
	if code, body := r.do(t, a, "GET", guestPath, "", lan); code != 200 || !strings.Contains(body, `"scope":"panel"`) {
		t.Errorf("its own session read back: %d %s", code, body)
	}
	r.now = r.now.Add(59 * time.Minute)
	if code, _ := r.do(t, a, "GET", "/api/conversation", "", lan); code != 200 {
		t.Errorf("within its hour: %d", code)
	}
	r.now = r.now.Add(2 * time.Minute)
	if code, _ := r.do(t, a, "GET", "/api/conversation", "", lan); code != http.StatusUnauthorized {
		t.Errorf("CONTROL: past its hour: %d", code)
	}
	if code, _ := r.do(t, phone(), "GET", "/g/"+id, "", lan); code != http.StatusGone {
		t.Errorf("CONTROL: a scan of a ticket past its ten minutes: %d", code)
	}
}

// The same for another page (the mapper's route on a phone): a grant of its own paths, no voice, no actions, one
// scan, its claims read back by its page; revoked (a closure, a new revision), its session ends.
func TestAMapperTicketIsBoundToItsRoute(t *testing.T) {
	r := newGuestRig(t, Guests{Base: "http://192.168.1.20:8770"})
	id, _ := r.mintFor(t, `{"scope":"mapper","landing":"/plugins/mapper/phone.html","paths":["/plugins/mapper/"],"actions":[],
		"voice":false,"uses":1,"claims":{"start":"s1","end":"s9","revision":3}}`)
	p := phone()
	if code, loc := r.do(t, p, "GET", "/g/"+id, "", lan); code != http.StatusSeeOther || loc != "/plugins/mapper/phone.html" {
		t.Fatalf("its scan: %d %s", code, loc)
	}
	if code, b := r.do(t, p, "GET", guestPath, "", lan); code != 200 || !strings.Contains(b, `"claims":{"end":"s9","revision":3,"start":"s1"}`) ||
		!strings.Contains(b, `"scope":"mapper"`) {
		t.Errorf("its claims: %d %s", code, b)
	}
	if code, _ := r.do(t, p, "GET", "/plugins/mapper/phone.html", "", lan); code != 200 {
		t.Errorf("its page: %d", code)
	}
	for _, x := range []struct{ method, path, body string }{
		{"GET", "/api/conversation", ""}, {"GET", "/api/audio", ""}, {"POST", "/api/do", `{"action":"type"}`},
	} {
		if code, _ := r.do(t, p, x.method, x.path, x.body, lan); code != http.StatusForbidden {
			t.Errorf("CONTROL: beyond its grant %s %s: %d", x.method, x.path, code)
		}
	}
	if code, _ := r.do(t, phone(), "GET", "/g/"+id, "", lan); code != http.StatusGone {
		t.Errorf("CONTROL: a second scan of a one-scan ticket: %d", code)
	}
	if code, _ := r.do(t, phone(), "DELETE", guestPath+"?ticket="+id, "", "", "Authorization", "Bearer "+rigToken); code != 200 {
		t.Errorf("revoked: %d", code)
	}
	if code, _ := r.do(t, p, "GET", "/plugins/mapper/phone.html", "", lan); code != http.StatusUnauthorized {
		t.Errorf("CONTROL: a revoked ticket's session: %d", code)
	}
}

// A phone that scans on an open network (the Wi-Fi named in Open) is its guest for the hour: its page reads its own
// claims, and it reaches its grant alone. CONTROLs: the same network without a session is open as before; once the
// session ends, the phone is any device of that network again.
func TestAGuestOnAnOpenNetworkIsItsSession(t *testing.T) {
	r := newGuestRig(t, Guests{Base: "http://192.168.1.20:8770", Open: []string{"192.168.1.0/24"}})
	if code, _ := r.do(t, phone(), "GET", "/api/conversation", "", lan); code != 200 {
		t.Fatalf("CONTROL: the open network without a session: %d", code)
	}
	id, _ := r.mintFor(t, `{"scope":"mapper","landing":"/plugins/mapper/phone.html","paths":["/plugins/mapper/"],"actions":[],
		"voice":false,"uses":1,"claims":{"route":"r1"}}`)
	p := phone()
	if code, loc := r.do(t, p, "GET", "/g/"+id, "", lan); code != http.StatusSeeOther || loc != "/plugins/mapper/phone.html" {
		t.Fatalf("its scan: %d %s", code, loc)
	}
	if code, b := r.do(t, p, "GET", guestPath, "", lan); code != 200 || !strings.Contains(b, `"claims":{"route":"r1"}`) {
		t.Errorf("its claims on the open network: %d %s", code, b)
	}
	if code, _ := r.do(t, p, "GET", "/plugins/mapper/phone.html", "", lan); code != 200 {
		t.Errorf("its page: %d", code)
	}
	if code, _ := r.do(t, p, "GET", "/api/conversation", "", lan); code != http.StatusForbidden {
		t.Errorf("beyond its grant on the open network: %d", code)
	}
	r.now = r.now.Add(61 * time.Minute)
	if code, _ := r.do(t, p, "GET", "/api/conversation", "", lan); code != 200 {
		t.Errorf("CONTROL: its session ended, the open network as any device: %d", code)
	}
}

// A ticket's address is never this device's loopback: the address the asker reached the panel at, else this
// device's network address with the panel's port.
func TestATicketsAddressIsNeverLoopback(t *testing.T) {
	g, _ := newGuests(Guests{}, "8770", false)
	q := httptest.NewRequest("POST", "http://192.168.1.20:8770/api/guest", nil)
	if b, err := g.base(q); err != nil || b != "http://192.168.1.20:8770" {
		t.Errorf("the asker's address: %s %v", b, err)
	}
	for _, host := range []string{"127.0.0.1:8770", "localhost:8770", "[::1]:8770"} {
		q = httptest.NewRequest("POST", "http://"+host+"/api/guest", nil)
		b, err := g.base(q)
		if err == nil && (strings.Contains(b, "127.0.0.1") || strings.Contains(b, "localhost") || strings.Contains(b, "[::1]") || !strings.HasSuffix(b, ":8770")) {
			t.Errorf("CONTROL: from %s, %s", host, b)
		}
	}
}

// Without Guests, her panel is as before: her token alone, none set, everything through.
func TestWithoutGuestsThePanelIsAsBefore(t *testing.T) {
	w := &Web{}
	srv := httptest.NewServer(w.guard("", nil, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, "ok") })))
	defer srv.Close()
	q, _ := http.NewRequest("GET", srv.URL+"/api/conversation", nil)
	q.Header.Set("X-Forwarded-For", lan)
	res, err := http.DefaultClient.Do(q)
	if err != nil || res.StatusCode != 200 {
		t.Errorf("no guests, no token: %v %v", res.StatusCode, err)
	}
}

// With her token set and no Open named, this device's loopback is not open (a desktop of several accounts: token.go):
// it carries her token as before. Without a token, this device is open by default (her own screen, a kiosk).
func TestThisDeviceIsOpenOnlyWithoutAToken(t *testing.T) {
	r := newGuestRig(t, Guests{})
	if code, _ := r.do(t, phone(), "GET", "/api/conversation", "", ""); code != http.StatusUnauthorized {
		t.Errorf("her token set, this device with none: %d", code)
	}
	if code, _ := r.do(t, phone(), "GET", "/api/conversation", "", "", "Authorization", "Bearer "+rigToken); code != 200 {
		t.Errorf("CONTROL: this device with her token: %d", code)
	}
	g, _ := newGuests(Guests{}, "8770", false)
	if q := httptest.NewRequest("GET", "/", nil); !g.open(q) { // httptest's source: 192.0.2.1, not this device
		q.RemoteAddr = "127.0.0.1:5000"
		if !g.open(q) {
			t.Error("no token: this device not open")
		}
	} else {
		t.Error("CONTROL: no token, another device open")
	}
}

// The routes never a guest's are the panel's own and what its host names (guests.deny): the panel knows none of a
// host's. CONTROL: a host's route it does not name reads as any under the grant's paths.
func TestAHostNamesItsOwnRoutesNeverAGuests(t *testing.T) {
	for _, x := range []struct {
		deny []string
		want int
	}{{[]string{"/metis/"}, http.StatusForbidden}, {nil, 200}} {
		r := newGuestRig(t, Guests{Base: "http://192.168.1.20:8770", Deny: x.deny})
		id, _ := r.mintFor(t, `{}`)
		a := phone()
		if code, _ := r.do(t, a, "GET", "/g/"+id, "", lan); code != http.StatusSeeOther {
			t.Fatalf("a scan: %d", code)
		}
		if code, _ := r.do(t, a, "GET", "/metis/surprises/", "", lan); code != x.want {
			t.Errorf("deny %v: a guest's /metis/surprises/: %d, want %d", x.deny, code, x.want)
		}
		if code, _ := r.do(t, a, "GET", "/api/debug/mic", "", lan); code != http.StatusForbidden {
			t.Errorf("deny %v: the panel's own /api/debug/mic: %d", x.deny, code)
		}
	}
}
