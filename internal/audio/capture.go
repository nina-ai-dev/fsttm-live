// Package audio is the runtime's sound: the microphone (arecord), the local endpointer
// (WebRTC VAD) and the speaker (aplay), all as plain processes so the same binary runs on a
// Raspberry Pi.
package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Rate      = 16000
	FrameLen  = 320 // 20 ms at 16 kHz, in samples
	frameByte = FrameLen * 2
)

// Frame is 20 ms of the speech channel and the level of the echo reference channel (the
// ReSpeaker's channel 5 is what the array is playing: non-zero means its echo canceller has a
// reference).
type Frame struct {
	PCM []byte // s16le mono, 16 kHz
	Ref int    // RMS of the reference channel, 0 if none
	// Room: the recording's stamp (Capture.Gate), by which a frame read under a gate since changed is known; 0: none
	Room uint64
}

// Capture runs arecord and sends frames until the process ends.
type Capture struct {
	Device   string // ALSA device (hw:ArrayUAC10), pulse:SOURCE, pipewire:NODE (pipewire.go), or none (silence: headless, a SITL)
	Channels int    // 6 for the ReSpeaker (firmware 6ch), 1 for a plain mic
	Speech   int    // the channel to keep (0: the ReSpeaker's processed speech)
	Ref      int    // the echo reference channel, -1 for none
	// Deaf: whether nobody hears this microphone now (its switch is off: the endpointer then takes every frame for
	// silence). After DeafAfter such frames in a row, with nothing at the echo reference, the next ones are let go here:
	// each woke four goroutines to judge silence, 50 times a second, for a microphone that is off (a car's Pi, 2 January
	// 2027: most of her wakes at rest). The recording goes on and Deaf is asked at each frame, so the first frame after
	// the switch is heard as before. nil: every frame is sent.
	Deaf      func() bool
	DeafAfter int
	deaf      int // such frames in a row so far
	// Gate: whether the recording may start now, and the stamp its frames carry. Asked once at each Run, under mu, so
	// that a Stop after the gate's shutting finds the recorder or the Run finds the gate shut. nil: no gate.
	Gate  func() (stamp uint64, open bool)
	stamp uint64
	mu    sync.Mutex
	cmd   *exec.Cmd
	pw    io.Closer // a pipewire: device's stream (no process)
}

// Move takes the running recording to another PulseAudio source without stopping it (pactl move-source-output: no
// gap past ~26 ms on Pascal), and a restart of the capture opens that one. Only for a pulse: device.
func (c *Capture) Move(source string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !strings.HasPrefix(c.Device, "pulse:") {
		return fmt.Errorf("capture: %s is not a PulseAudio source", c.Device)
	}
	if c.Device == "pulse:"+source {
		return nil
	}
	c.Device = "pulse:" + source
	if c.cmd == nil || c.cmd.Process == nil {
		return nil // not running: its next start opens the new one
	}
	list, err := pactl("list", "source-outputs")
	if err != nil {
		return err
	}
	idx := sourceOutputOf(list, c.cmd.Process.Pid)
	if idx == "" {
		return fmt.Errorf("capture: no recording stream of process %d", c.cmd.Process.Pid)
	}
	_, err = pactl("move-source-output", idx, source)
	return err
}

var errShut = errors.New("capture: the gate is shut")

// gated: the Gate asked for this Run, under mu.
func (c *Capture) gated() error {
	if c.Gate == nil {
		return nil
	}
	stamp, open := c.Gate()
	if !open {
		return errShut
	}
	c.stamp = stamp
	return nil
}

func (c *Capture) Run(out chan<- Frame) error {
	if c.Device == "none" { // no microphone (a SITL, headless: words come typed): silence, paced like a device
		c.mu.Lock()
		err := c.gated()
		c.mu.Unlock()
		if err != nil {
			return err
		}
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			if c.Gate != nil {
				if stamp, open := c.Gate(); !open || stamp != c.stamp {
					return errShut // no recorder for Stop to end
				}
			}
			if !c.unheard(0) {
				out <- Frame{PCM: make([]byte, frameByte), Room: c.stamp}
			}
		}
		return nil
	}
	if node, ok := strings.CutPrefix(c.Device, "pipewire:"); ok { // a PipeWire node: her own stream, no program
		c.mu.Lock()
		if err := c.gated(); err != nil {
			c.mu.Unlock()
			return err
		}
		r, err := pwRecord(node, Rate, c.Channels)
		if err == nil {
			c.pw = r
		}
		c.mu.Unlock()
		if err != nil {
			return err
		}
		defer func() { c.mu.Lock(); r.Close(); c.pw = nil; c.mu.Unlock() }()
		return c.frames(r, out)
	}
	c.mu.Lock() // Move may change the device and needs the process
	var cmd *exec.Cmd
	if src, ok := strings.CutPrefix(c.Device, "pulse:"); ok { // a PulseAudio source, e.g. an echo canceller's
		cmd = exec.Command("parec", "-d", src, "--rate="+strconv.Itoa(Rate), "--channels="+strconv.Itoa(c.Channels),
			"--format=s16le", "--latency-msec=20")
	} else {
		cmd = exec.Command("arecord", "-q", "-D", c.Device, "-c", strconv.Itoa(c.Channels), "-r", strconv.Itoa(Rate), "-f", "S16_LE", "-t", "raw")
	}
	if err := c.gated(); err != nil {
		c.mu.Unlock()
		return err
	}
	r, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		c.cmd = cmd
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	defer cmd.Wait()
	return c.frames(r, out)
}

// frames: the recording's interleaved channels, 20 ms at a time: the one she hears, and the reference's level.
func (c *Capture) frames(r io.Reader, out chan<- Frame) error {
	buf := make([]byte, frameByte*c.Channels)
	stride := 2 * c.Channels
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		f := Frame{PCM: make([]byte, frameByte), Room: c.stamp}
		var ref float64
		for i := 0; i < FrameLen; i++ {
			copy(f.PCM[2*i:], buf[i*stride+2*c.Speech:i*stride+2*c.Speech+2])
			if c.Ref >= 0 {
				v := float64(int16(binary.LittleEndian.Uint16(buf[i*stride+2*c.Ref:])))
				ref += v * v
			}
		}
		if c.Ref >= 0 {
			f.Ref = int(math.Sqrt(ref / FrameLen))
		}
		if !c.unheard(f.Ref) {
			out <- f
		}
	}
}

// refStill: an echo reference under this (dBFS) is nothing playing: the endpointer takes no voice for one over hers
// there (barge.frame), and its envelope has fallen under it, from full scale, in 1.75 s.
const refStill = -70

// DeafFrames: Capture.DeafAfter for an endpointer of this hang and pre-roll: what was open when the microphone went off
// has ended, the pre-roll is silence, and the reference's envelope is under refStill. More silence changes nothing in it.
func DeafFrames(hang, preRoll time.Duration) int {
	return int((max(hang, preRoll) + 3*time.Second) / (20 * time.Millisecond))
}

// unheard: this frame, its reference's level ref, is one of those let go (Deaf).
func (c *Capture) unheard(ref int) bool {
	if c.Deaf == nil || dbfs(ref) > refStill || !c.Deaf() {
		c.deaf = 0
		return false
	}
	if c.deaf < c.DeafAfter {
		c.deaf++
		return false
	}
	return true
}

func (c *Capture) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stop()
}

// StopShut: Stop, unless what records now was started under the gate as it is (a gate shut and opened meanwhile has a
// new stamp: the recorder of the new opening is not ended by a late call).
func (c *Capture) StopShut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Gate != nil {
		if stamp, open := c.Gate(); open && stamp == c.stamp {
			return
		}
	}
	c.stop()
}

func (c *Capture) stop() {
	if c.cmd != nil && c.cmd.Process != nil {
		c.cmd.Process.Kill()
	}
	if c.pw != nil {
		c.pw.Close()
	}
}

// RMS of s16le PCM.
func RMS(b []byte) int {
	var s float64
	n := len(b) / 2
	if n == 0 {
		return 0
	}
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(b[i:])))
		s += v * v
	}
	return int(math.Sqrt(s / float64(n)))
}
