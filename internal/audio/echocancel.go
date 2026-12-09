package audio

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// EchoCancel is her echo canceller, a PulseAudio module (module-echo-cancel) loaded only while it has work: from the
// moment she takes the floor (any voice of hers) until she is asleep with the floor not hers (the user, 2026-12-08:
// pero's PipeWire ran its canceller all day at ~10% of a Pi 4's core, asleep and silent). Asleep, her microphone is
// its master, raw: the wake word hears it as it is. Loading took ~5 ms and unloading ~4 ms on Pascal (PulseAudio 15.99).
//
// What the speakers play is her echo too (the radio, above all). A player cannot name her canceller's sink, which is
// there only while she is awake (Pascal, 2026-12-09: MPD named it, and played into nothing while she slept), so it
// plays on the default sink; loaded, the canceller takes the streams playing on its master and is the default sink,
// so a stream that starts while she is awake (the radio she was asked for) starts in it; unloaded, they go back.
type EchoCancel struct {
	Module string // module-echo-cancel
	Args   string // its arguments, as for pactl load-module (source_master, sink_master, source_name, sink_name, aec_*)
	// parsed from Args
	Source, Sink, SourceMaster, SinkMaster string
	idx                                    string // the loaded module's index; "" when unloaded
	before                                 string // the default sink before it was loaded ("": not changed)
	run                                    func(args ...string) (string, error)
}

var ecArg = regexp.MustCompile(`(?:^|\s)(source_master|sink_master|source_name|sink_name)=("[^"]*"|\S+)`)

// NewEchoCancel reads the canceller's arguments: the four device names are required (the names it creates are her
// microphone and speaker while loaded; the masters are hers while it is not).
func NewEchoCancel(module, args string) (*EchoCancel, error) {
	if module == "" {
		module = "module-echo-cancel"
	}
	c := &EchoCancel{Module: module, Args: strings.TrimSpace(args), run: pactl}
	for _, m := range ecArg.FindAllStringSubmatch(c.Args, -1) {
		v := strings.Trim(m[2], `"`)
		switch m[1] {
		case "source_master":
			c.SourceMaster = v
		case "sink_master":
			c.SinkMaster = v
		case "source_name":
			c.Source = v
		case "sink_name":
			c.Sink = v
		}
	}
	if c.Source == "" || c.Sink == "" || c.SourceMaster == "" || c.SinkMaster == "" {
		return nil, fmt.Errorf("echo_cancel: source_master, sink_master, source_name and sink_name are all needed (%q)", c.Args)
	}
	return c, nil
}

func pactl(args ...string) (string, error) {
	out, err := exec.Command("pactl", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("pactl %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Loaded: is it loaded now (by this switch)?
func (c *EchoCancel) Loaded() bool { return c.idx != "" }

// Adopt: at the start, a canceller of the same name that another loader left (a login script, a crash of ours while
// it was loaded) is unloaded: this switch is the only one. Reports what it unloaded.
func (c *EchoCancel) Adopt() ([]string, error) {
	out, err := c.run("list", "short", "modules")
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) < 3 || f[1] != c.Module || !ecArg.MatchString(f[2]) {
			continue
		}
		for _, m := range ecArg.FindAllStringSubmatch(f[2], -1) {
			if m[1] == "source_name" && strings.Trim(m[2], `"`) == c.Source {
				if _, err := c.run("unload-module", f[0]); err != nil {
					return gone, err
				}
				gone = append(gone, f[0])
			}
		}
	}
	return gone, nil
}

// Load loads it (nothing when loaded already).
func (c *EchoCancel) Load() (time.Duration, error) {
	if c.idx != "" {
		return 0, nil
	}
	t := time.Now()
	idx, err := c.run("load-module", c.Module, c.Args)
	if err != nil {
		return time.Since(t), err
	}
	c.idx = idx
	// the default sink, and what plays on its master, are the canceller's while it is loaded
	if def, err := c.run("get-default-sink"); err == nil && def != "" && def != c.Sink {
		if _, err := c.run("set-default-sink", c.Sink); err == nil {
			c.before = def
		}
	}
	// a stream that will not move (one held to its sink: Pascal, 2026-12-09, "Invalid argument") stays where it is;
	// the canceller is loaded all the same (an error here left her switch thinking it off, and it was never unloaded)
	c.moveStreams(c.SinkMaster, c.Sink)
	return time.Since(t), nil
}

// moveStreams: every stream playing on the sink from goes to the sink to. The first error is returned, after the
// others are tried.
func (c *EchoCancel) moveStreams(from, to string) error {
	sinks, err := c.run("list", "short", "sinks")
	if err != nil {
		return err
	}
	idx := ""
	for _, l := range strings.Split(sinks, "\n") {
		if f := strings.Split(l, "\t"); len(f) >= 2 && f[1] == from {
			idx = f[0]
		}
	}
	if idx == "" {
		return nil
	}
	ins, err := c.run("list", "short", "sink-inputs")
	if err != nil {
		return err
	}
	var first error
	for _, l := range strings.Split(ins, "\n") {
		if f := strings.Split(l, "\t"); len(f) >= 2 && f[1] == idx {
			if _, err := c.run("move-sink-input", f[0], to); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

// Unload unloads it (nothing when not loaded).
func (c *EchoCancel) Unload() (time.Duration, error) {
	if c.idx == "" {
		return 0, nil
	}
	t := time.Now()
	// the default sink back (unless someone chose another since), and what plays in it to its master: PulseAudio
	// would move them to the default by itself, this keeps them on the master whatever the default is
	if c.before != "" {
		if def, err := c.run("get-default-sink"); err == nil && def == c.Sink {
			c.run("set-default-sink", c.before)
		}
		c.before = ""
	}
	c.moveStreams(c.Sink, c.SinkMaster)
	_, err := c.run("unload-module", c.idx)
	c.idx = ""
	return time.Since(t), err
}

// sourceOutputOf: the index of the source output (recording stream) a process holds, from pactl's list.
func sourceOutputOf(list string, pid int) string {
	idx := ""
	for _, l := range strings.Split(list, "\n") {
		l = strings.TrimSpace(l)
		if i, ok := strings.CutPrefix(l, "Source Output #"); ok {
			idx = i
		} else if l == fmt.Sprintf("application.process.id = \"%d\"", pid) && idx != "" {
			return idx
		}
	}
	return ""
}
