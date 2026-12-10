// radar reads the HLK-LD2410C mmWave radar on the Raspberry Pi's UART and says whether someone is
// in front of Nina's screen (the user, 2026-11-24): it publishes sensor.nina_viewer to Home Assistant
// (state present | absent; distance in m, trend approaching | departing | still, near, in_reach),
// or posts it to Nina's panel (-nina: her persona's "presence" action; no Home Assistant, the user, 2026-12-03),
// and drives the kiosk's screen through its idle helpers: someone within reach lifts the black
// overlay (and keeps it lifted while they stay), nobody for -off puts it up. A touch still works as
// before (swayidle). The LD2410 gives distance only: no angle, so the face does not turn.
//
//	radar [-dev /dev/serial0] [-hass http://homeassistant.local:8123 -hass http://192.168.1.140:8123]
//	radar -nina http://127.0.0.1:8770      (Nina's persona alone: her panel; -hass as well to publish to both)
//
// Later the same pieces (internal/ld2410, internal/presence) become a plugin of Nina's own process.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/fsttm-live/internal/ld2410"
	"github.com/nina-ai-dev/fsttm-live/internal/presence"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	dev := flag.String("dev", "/dev/serial0", "the radar's UART")
	baud := flag.Int("baud", 256000, "its speed")
	token := flag.String("token", "~/.config/fsttm/hass.token", "Home Assistant's token file")
	entity := flag.String("entity", "sensor.nina_viewer", "the entity published")
	off := flag.Duration("off", 60*time.Second, "nobody this long: the screen's black overlay (0: never; the idle timer darkens it)")
	wake := flag.String("wake-cmd", "/usr/local/lib/ha-pi-kiosk/idle-wake.sh", "lifts the overlay")
	blank := flag.String("off-cmd", "/usr/local/lib/ha-pi-kiosk/idle-off.sh", "puts it up")
	screen := flag.Bool("screen", true, "drive the screen")
	var cl Clutter
	stillMin := flag.Uint("still-min", 0, "a still target this strong (0-100) is someone; weaker is the mount's (pero: 60)")
	nearCM := flag.Uint("near-cm", 0, "a moving target this near (cm) is the mount's: a fan, the case (pero: 40)")
	movingMin := flag.Uint("moving-min", 40, "a moving target beyond -near-cm this strong (0-100) is someone")
	nudge := flag.String("nudge-cmd", "", "run while someone is present (at most every -nudge-every): the screen's idle timer reset and its lock lifted (pero: idle-nudge.sh; with -off 0 the timer darkens it, the radar only wakes it)")
	nudgeEvery := flag.Duration("nudge-every", 30*time.Second, "how often -nudge-cmd runs while someone stays")
	quiet := flag.Duration("quiet-after", 0, "after it darkens the screen, what it sees this long is not someone (a radar behind the screen sees the panel go off; pero: 12s)")
	anywhere := flag.Bool("anywhere", false, "the screen lit for anyone present, whatever their distance (a radar whose distances are its mount's)")
	var hass, nina list
	flag.Var(&hass, "hass", "a Home Assistant to publish to (repeat; default http://homeassistant.local:8123 without -nina; none: the screen only)")
	flag.Var(&nina, "nina", "Nina's panel to post presence to (repeat), e.g. http://127.0.0.1:8770")
	ninaToken := flag.String("nina-token", "~/.config/nina/panel.token", "her panel's token file (nina-core: every request carries it; none there: posted without)")
	flag.Parse()
	log.SetFlags(log.Ltime)
	cl = Clutter{StillMin: uint8(min(*stillMin, 100)), NearCM: uint16(*nearCM), MovingMin: uint8(min(*movingMin, 100))}
	if len(hass) == 0 && len(nina) == 0 {
		hass = list{"http://homeassistant.local:8123"}
	}
	if len(hass) == 1 && hass[0] == "none" { // the screen only: no Home Assistant, no token
		hass = nil
	}
	var tok []byte
	if len(hass) > 0 {
		var err error
		if tok, err = os.ReadFile(home(*token)); err != nil {
			log.Fatal(err)
		}
	}
	var ninaTok string // her panel's token (nina-core's panel answers 401 without it), read once
	if len(nina) > 0 {
		if b, err := os.ReadFile(home(*ninaToken)); err == nil {
			ninaTok = strings.TrimSpace(string(b))
		}
	}
	port, err := ld2410.Open(*dev, *baud)
	if err != nil {
		log.Fatal(err)
	}

	tr := &presence.Tracker{C: presence.Default}
	var mu sync.Mutex
	var st presence.State
	var lastFrame time.Time
	var darkAt time.Time // when it darkened the screen (its own -quiet-after from then)
	publish := func(s presence.State) {
		state := "absent"
		if s.Present {
			state = "present"
		}
		attrs := map[string]any{"friendly_name": "Nina's viewer", "icon": "mdi:account-eye", "distance": s.Distance,
			"trend": s.Trend, "near": s.Near, "in_reach": s.InReach, "moving": s.Moving, "still": s.Still,
			"since": s.Since.Format(time.RFC3339), "source": "ld2410c"}
		b, _ := json.Marshal(map[string]any{"state": state, "attributes": attrs})
		if len(nina) > 0 {
			arg, _ := json.Marshal(map[string]any{"present": s.Present, "near": s.Near, "in_reach": s.InReach,
				"distance": s.Distance, "trend": s.Trend})
			body, _ := json.Marshal(map[string]any{"action": "presence", "arg": string(arg)})
			for _, n := range nina {
				c := &http.Client{Timeout: 3 * time.Second}
				req, _ := http.NewRequest("POST", strings.TrimRight(n, "/")+"/api/do", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				if ninaTok != "" {
					req.Header.Set("Authorization", "Bearer "+ninaTok)
				}
				resp, err := c.Do(req)
				if err != nil {
					log.Printf("%s: %v", n, err)
					continue
				}
				if resp.StatusCode != http.StatusOK {
					log.Printf("%s: %s", n, resp.Status)
				}
				resp.Body.Close()
			}
		}
		for _, h := range hass {
			req, _ := http.NewRequest("POST", strings.TrimRight(h, "/")+"/api/states/"+*entity, bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
			req.Header.Set("Content-Type", "application/json")
			c := &http.Client{Timeout: 3 * time.Second}
			if resp, err := c.Do(req); err != nil {
				log.Printf("%s: %v", h, err)
			} else {
				resp.Body.Close()
			}
		}
	}
	go func() {
		err := ld2410.Scan(port, func(f ld2410.Frame) {
			now := time.Now()
			mu.Lock()
			if !darkAt.IsZero() && now.Sub(darkAt) < *quiet { // the panel going off, not a person
				f = ld2410.Frame{}
			}
			s, changed := tr.Update(cl.Someone(f), now)
			first := lastFrame.IsZero()
			st, lastFrame = s, now
			mu.Unlock()
			if first { // the radar speaks: say so, and publish where things stand
				log.Printf("frames from %s (target %d, nearest %d cm)", *dev, f.Target, f.Nearest())
				changed = true
			}
			if changed {
				log.Printf("%s %.2f m %s near=%v reach=%v", map[bool]string{true: "present", false: "absent"}[s.Present], s.Distance, s.Trend, s.Near, s.InReach)
				go publish(s)
			}
		})
		log.Fatalf("the radar: %v", err)
	}()

	// the screen, and a heartbeat for Home Assistant (its states are lost on a restart) and for Nina (a restart of hers)
	overlay := func() bool { return exec.Command("pgrep", "-x", "swaylock").Run() == nil }
	run := func(cmd string) {
		if out, err := exec.Command(cmd).CombinedOutput(); err != nil {
			log.Printf("%s: %v %s", cmd, err, out)
		}
	}
	blanked := false
	var nudged time.Time
	beat := 0
	for range time.Tick(time.Second) {
		mu.Lock()
		s, lf := st, lastFrame
		mu.Unlock()
		if time.Since(lf) > 5*time.Second && !lf.IsZero() {
			log.Printf("no frames from the radar for %v", time.Since(lf).Round(time.Second))
		}
		if beat++; beat%30 == 0 {
			go publish(s)
		}
		if *nudge != "" && s.Present && time.Since(nudged) >= *nudgeEvery {
			nudged = time.Now()
			go run(*nudge)
		}
		if !*screen {
			continue
		}
		switch {
		case s.Present && (s.InReach || *anywhere) && (blanked || overlay()): // dark by its own idle-off (an HDMI screen: its power, no overlay) or an overlay
			log.Printf("someone %.2f m away: the screen wakes", s.Distance)
			run(*wake)
			blanked = false
		case *off > 0 && !s.Present && !s.Since.IsZero() && time.Since(s.Since) >= *off && !blanked && !overlay():
			log.Printf("nobody for %v: the screen goes black", *off)
			mu.Lock()
			darkAt = time.Now()
			mu.Unlock()
			run(*blank)
			blanked = true
		case s.Present:
			blanked = false
		}
	}
	fmt.Println()
}

// home: a path with ~/ as the account's home.
func home(p string) string {
	if strings.HasPrefix(p, "~/") {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, p[2:])
	}
	return p
}
