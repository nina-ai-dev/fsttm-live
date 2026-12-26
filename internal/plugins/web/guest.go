package web

// Guest sessions (the user, 2026-12-18: "protect all of your links from being visible from local network by tokens
// … the QR code scan … which produce a separate session, I mean HTTP session, especially for this token for 1 hour,
// and people can speak to [her] round robin … Make it generic that we can reuse it in mapper").
//
// With Guests set, nothing of her panel is served to the network without one of: her token (token.go), a source
// Guests.Open names (default: this device, her own screen), or a guest session. A session comes from a ticket:
// someone who already passes asks for one (POST /api/guest, with a Grant), her screen shows its address as a QR
// code, and each scan of it (GET /g/TICKET) opens a session of its own, in a cookie, for Guests.Session (an hour).
// Its terminal takes its turn at her floor as every remote one does (sessions.go: round robin).
//
// A Grant says what a ticket's sessions reach: the paths they read, her actions they may ask (POST /api/do), her
// remote microphone and voice, where a scan lands, and the asker's claims, read back by its page (GET /api/guest:
// the mapper's route, its start, end and revision). Revoked (DELETE /api/guest?ticket=), its sessions end with it;
// the mapper revokes on a closure or a new revision. Never to a loopback address: a phone cannot reach it.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// Guests is her panel's guard on the network, and its guest sessions.
type Guests struct {
	// Open: who passes with no token and no session: "local" (this device: her own screen), "tailnet", networks
	// (192.168.1.0/24). Default: local, when her panel has no token; with one, none (token.go: on a desktop of several
	// accounts, this device's loopback is not only hers), unless named here.
	Open []string `yaml:"open"`
	// Session: a session's life (default 1h). Ticket: a ticket's, while its QR code is up (default 10m).
	Session string `yaml:"session"`
	Ticket  string `yaml:"ticket"`
	// Base: the address a phone reaches the panel at (http://192.168.1.20:8770). Default: the address the asker
	// reached it at, when not this device's own; else this device's first network address and the panel's port.
	Base string `yaml:"base"`
	// Deny: more URL prefixes never a guest's, whatever its grant: the host's own private routes among its static
	// ones (a host serving its records at /records/ names it here). The panel's own (guestDenied) always are.
	Deny []string `yaml:"deny"`
}

// Grant is what a ticket's sessions reach.
type Grant struct {
	Scope   string         `json:"scope"`   // whose: "panel" (default), or the asker's ("mapper")
	Landing string         `json:"landing"` // where a scan lands (default "/")
	Paths   []string       `json:"paths"`   // the URL prefixes it reads (default "/": her page, its state, events, conversation)
	Actions []string       `json:"actions"` // her actions it may ask (default: type, wake)
	Voice   *bool          `json:"voice"`   // her remote microphone and voice (/api/audio; default: on)
	Claims  map[string]any `json:"claims"`  // the asker's, read back by its page
	Uses    int            `json:"uses"`    // scans it takes (0: any while it lasts)
	Minutes int            `json:"minutes"` // a session's life, if shorter than Guests.Session
}

// guestDenied: the panel's own routes never a guest's, whatever its grant (its microphone's recordings); a host adds
// its own by Guests.Deny.
var guestDenied = []string{"/api/debug/"}

// panelActions: a panel guest's actions by default: say something, wake her.
var panelActions = []string{"type", "wake"}

const (
	defaultSession = time.Hour
	defaultTicket  = 10 * time.Minute
	guestPath      = "/api/guest"
	redeemPath     = "/g/"
)

type ticket struct {
	id      string
	grant   Grant
	expires time.Time
	uses    int // scans taken
	revoked bool
}

type guest struct {
	id      string
	t       *ticket
	expires time.Time
}

// guests: the live tickets and sessions (in memory: her restart ends them).
type guests struct {
	cfg     Guests
	session time.Duration
	tlife   time.Duration
	open    func(*http.Request) bool
	deny    []string // guestDenied and Guests.Deny
	now     func() time.Time
	port    string

	mu       sync.Mutex
	tickets  map[string]*ticket
	sessions map[string]*guest
}

func newGuests(cfg Guests, port string, token bool) (*guests, error) {
	g := &guests{cfg: cfg, now: time.Now, port: port, tickets: map[string]*ticket{}, sessions: map[string]*guest{},
		deny: append(slices.Clone(guestDenied), cfg.Deny...)}
	var err error
	if g.session, err = life(cfg.Session, defaultSession); err != nil {
		return nil, err
	}
	if g.tlife, err = life(cfg.Ticket, defaultTicket); err != nil {
		return nil, err
	}
	open := cfg.Open
	if len(open) == 0 && !token {
		open = []string{"local"}
	}
	g.open = from(open)
	return g, nil
}

func life(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errors.New("guests: " + strconv.Quote(s) + " is not a duration (1h, 10m)")
	}
	return d, nil
}

// from: whether a request's source is one of these ("local", "tailnet", networks): writersOnly's words.
func from(list []string) func(*http.Request) bool {
	var nets []*net.IPNet
	local, tail := false, false
	for _, x := range list {
		switch x {
		case "local":
			local = true
		case "tailnet":
			tail = true
		default:
			if _, n, err := net.ParseCIDR(x); err == nil {
				nets = append(nets, n)
			} else if ip := net.ParseIP(x); ip != nil {
				nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(len(ip)*8, len(ip)*8)})
			}
		}
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	_, ts6, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")
	return func(r *http.Request) bool {
		ip := source(r)
		ok := ip != nil && (local && ip.IsLoopback() || tail && (cgnat.Contains(ip) || ts6.Contains(ip)))
		for _, n := range nets {
			ok = ok || ip != nil && n.Contains(ip)
		}
		return ok
	}
}

func randomID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// mint: a ticket for this grant (its defaults filled).
func (g *guests) mint(gr Grant) *ticket {
	if gr.Scope == "" {
		gr.Scope = "panel"
	}
	if gr.Landing == "" || !strings.HasPrefix(gr.Landing, "/") || strings.HasPrefix(gr.Landing, "//") {
		gr.Landing = "/"
	}
	if len(gr.Paths) == 0 {
		gr.Paths = []string{"/"}
	}
	if gr.Actions == nil {
		gr.Actions = panelActions
	}
	if gr.Voice == nil {
		on := true
		gr.Voice = &on
	}
	t := &ticket{id: randomID(), grant: gr, expires: g.now().Add(g.tlife)}
	g.mu.Lock()
	g.sweep()
	g.tickets[t.id] = t
	g.mu.Unlock()
	return t
}

// redeem: a scan of a ticket, a session of its own (nil: no such ticket, or it ended or is used up).
func (g *guests) redeem(id string) *guest {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweep()
	t := g.tickets[id]
	if t == nil || t.revoked || (t.grant.Uses > 0 && t.uses >= t.grant.Uses) {
		return nil
	}
	t.uses++
	d := g.session
	if m := time.Duration(t.grant.Minutes) * time.Minute; m > 0 && m < d {
		d = m
	}
	s := &guest{id: randomID(), t: t, expires: g.now().Add(d)}
	g.sessions[s.id] = s
	return s
}

// of: the live session a cookie names (nil: none).
func (g *guests) of(id string) *guest {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.sessions[id]
	if s == nil || s.t.revoked || !g.now().Before(s.expires) {
		delete(g.sessions, id)
		return nil
	}
	return s
}

// revoke: a ticket ended, and every session of it.
func (g *guests) revoke(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.tickets[id]
	if t == nil {
		return false
	}
	t.revoked = true
	delete(g.tickets, id)
	for k, s := range g.sessions {
		if s.t == t {
			delete(g.sessions, k)
		}
	}
	return true
}

// sweep: the ended tickets and sessions dropped. Holds g.mu.
func (g *guests) sweep() {
	now := g.now()
	for k, s := range g.sessions {
		if !now.Before(s.expires) {
			delete(g.sessions, k)
		}
	}
	for k, t := range g.tickets {
		if !now.Before(t.expires) {
			delete(g.tickets, k) // its sessions keep their own hour
		}
	}
}

// reaches: whether a session's grant takes this request. Never what deny names, never a ticket of its own; reads
// under its paths; her remote microphone if its voice is on; her actions it names; nothing else that changes her.
func (s *guest) reaches(r *http.Request, action string, deny []string) bool {
	p := r.URL.Path
	for _, d := range deny {
		if strings.HasPrefix(p, d) {
			return false
		}
	}
	gr := s.t.grant
	switch {
	case p == guestPath:
		return r.Method == http.MethodGet // its own session, read back
	case p == "/api/audio":
		return *gr.Voice
	case r.Method == http.MethodPost && p == "/api/do":
		return slices.Contains(gr.Actions, action)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		return false
	}
	for _, pre := range gr.Paths {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

type guestKey struct{}

// guestOf: the guest session a request came in, if it did.
func guestOf(r *http.Request) *guest {
	s, _ := r.Context().Value(guestKey{}).(*guest)
	return s
}

// guard: her panel on the network (Guests set): her token, a guest session, or an open source; a scan of a ticket
// opens one. Without Guests: her token alone (tokenOnly), as before.
func (w *Web) guard(token string, g *guests, next http.Handler) http.Handler {
	if g == nil {
		return tokenOnly(token, w.cookie(), next)
	}
	owner := tokenOnly(token, w.cookie(), next) // the token's own ways: its header, its cookie, ?token=
	name := w.title()
	gcookie := w.cookie() + "_guest"
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, redeemPath); ok && r.Method == http.MethodGet {
			s := g.redeem(id)
			if s == nil {
				refuse(rw, r, name, http.StatusGone, "This code has ended. Scan the one on "+name+"'s screen again.")
				return
			}
			http.SetCookie(rw, &http.Cookie{Name: gcookie, Value: s.id, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
				Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", Expires: s.expires,
				MaxAge: int(s.expires.Sub(g.now()).Seconds())})
			http.Redirect(rw, r, s.t.grant.Landing, http.StatusSeeOther)
			return
		}
		if token != "" && carries(r, token, w.cookie()) {
			owner.ServeHTTP(rw, r)
			return
		}
		// a live guest session before an open source: a phone that scanned on an open network (the Wi-Fi) is that
		// guest for its hour, its page reading its own claims; an ended one falls to the source as any device
		if c, err := r.Cookie(gcookie); err == nil {
			if s := g.of(c.Value); s != nil {
				action := ""
				if r.Method == http.MethodPost && r.URL.Path == "/api/do" { // its action read, the body kept for her
					b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
					r.Body = io.NopCloser(bytes.NewReader(b))
					var a struct{ Action string }
					json.Unmarshal(b, &a)
					action = a.Action
				}
				if !s.reaches(r, action, g.deny) {
					refuse(rw, r, name, http.StatusForbidden, "Not for a guest of "+name+"'s.")
					return
				}
				next.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), guestKey{}, s)))
				return
			}
		}
		if g.open(r) {
			next.ServeHTTP(rw, r)
			return
		}
		refuse(rw, r, name, http.StatusUnauthorized, name+"'s panel: scan the QR code on its screen to talk from this device.")
	})
}

// carries: the request has the token (its header, its cookie, or ?token= on a read: tokenOnly takes it from there).
func carries(r *http.Request, token, cookie string) bool {
	same := func(s string) bool { return s != "" && s == token }
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") && same(strings.TrimPrefix(a, "Bearer ")) {
		return true
	}
	if c, err := r.Cookie(cookie); err == nil && same(c.Value) {
		return true
	}
	return r.URL.Query().Has("token") && (r.Method == http.MethodGet || r.Method == http.MethodHead)
}

// refuse: a page's words for a person (a page asked for, titled with the panel's name), JSON for her cards.
func refuse(rw http.ResponseWriter, r *http.Request, name string, code int, words string) {
	if strings.HasPrefix(r.URL.Path, "/api/") || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(code)
		json.NewEncoder(rw).Encode(map[string]string{"error": words})
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(code)
	io.WriteString(rw, `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><title>`+html.EscapeString(name)+`</title>`+
		`<p style="font:1.2em sans-serif;margin:2em">`+html.EscapeString(words)+`</p>`)
}

// serveGuest: /api/guest. POST: a ticket (not a guest's to ask): its address, its QR code, its end. GET: a guest
// its own session (its scope, claims, end); anyone else the live tickets' count. DELETE ?ticket=: one revoked.
func (w *Web) serveGuest(g *guests) http.HandlerFunc {
	name := w.title()
	return func(rw http.ResponseWriter, r *http.Request) {
		s := guestOf(r)
		switch r.Method {
		case http.MethodGet:
			if s != nil {
				writeJSON(rw, map[string]any{"scope": s.t.grant.Scope, "claims": s.t.grant.Claims, "expires": s.expires.UTC().Format(time.RFC3339)})
				return
			}
			g.mu.Lock()
			g.sweep()
			n, m := len(g.tickets), len(g.sessions)
			g.mu.Unlock()
			writeJSON(rw, map[string]any{"tickets": n, "sessions": m})
		case http.MethodPost:
			if s != nil {
				refuse(rw, r, name, http.StatusForbidden, "A guest cannot ask for more guests.")
				return
			}
			var gr Grant
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&gr); err != nil && err != io.EOF {
				jsonError(rw, err)
				return
			}
			base, err := g.base(r)
			if err != nil {
				jsonError(rw, err)
				return
			}
			t := g.mint(gr)
			u := base + redeemPath + t.id
			png, err := qrcode.Encode(u, qrcode.Medium, 320)
			if err != nil {
				jsonError(rw, err)
				return
			}
			writeJSON(rw, map[string]any{"ticket": t.id, "url": u, "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
				"expires": t.expires.UTC().Format(time.RFC3339), "minutes": int(g.session.Minutes())})
		case http.MethodDelete:
			if s != nil {
				refuse(rw, r, name, http.StatusForbidden, "Not for a guest of "+name+"'s.")
				return
			}
			if !g.revoke(r.URL.Query().Get("ticket")) {
				refuse(rw, r, name, http.StatusNotFound, "no such ticket")
				return
			}
			writeJSON(rw, map[string]any{"revoked": true})
		default:
			rw.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

// guestRoutes: /api/guest by each of its methods (a pattern without one conflicts with her panel's "GET /").
func (w *Web) guestRoutes(mux *http.ServeMux, g *guests) {
	h := w.serveGuest(g)
	for _, m := range []string{"GET", "POST", "DELETE"} {
		mux.HandleFunc(m+" "+guestPath, h)
	}
}

// base: the address a phone reaches her panel at, never a loopback one: Guests.Base; the address the asker came
// to, when it is not this device's own; this device's first network address and the panel's port.
func (g *guests) base(r *http.Request) (string, error) {
	if g.cfg.Base != "" {
		return strings.TrimSuffix(g.cfg.Base, "/"), nil
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	if h, _, err := net.SplitHostPort(host); err == nil && !loopbackName(h) || err != nil && host != "" && !loopbackName(host) {
		return scheme + "://" + host, nil
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			return (&url.URL{Scheme: "http", Host: net.JoinHostPort(n.IP.String(), g.port)}).String(), nil
		}
	}
	return "", errors.New("no address a phone reaches her panel at: set guests.base")
}

func loopbackName(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}
