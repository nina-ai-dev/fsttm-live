package audio

import (
	"errors"
	"strings"
	"testing"
)

const pascalEC = `source_master=alsa_input.pci-0000_00_1f.3.HiFi__hw_sofhdadsp_6__source sink_master=alsa_output.pci-0000_00_1f.3.HiFi__hw_sofhdadsp__sink ` +
	`source_name=nina_ec_source sink_name=nina_ec_sink aec_method=webrtc rate=16000 channels=1 ` +
	`aec_args="analog_gain_control=0 digital_gain_control=0 noise_suppression=1 high_pass_filter=1"`

func TestEchoCancelArgs(t *testing.T) {
	c, err := NewEchoCancel("", pascalEC)
	if err != nil {
		t.Fatal(err)
	}
	if c.Module != "module-echo-cancel" || c.Source != "nina_ec_source" || c.Sink != "nina_ec_sink" ||
		!strings.HasSuffix(c.SourceMaster, "sofhdadsp_6__source") || !strings.HasSuffix(c.SinkMaster, "sofhdadsp__sink") {
		t.Fatalf("%+v", c)
	}
	if _, err := NewEchoCancel("", "source_name=x sink_name=y"); err == nil {
		t.Fatal("no masters taken")
	}
}

// Load and unload once each; Adopt unloads a canceller of the same source name another loader left, not others.
func TestEchoCancelLoadUnloadAdopt(t *testing.T) {
	c, _ := NewEchoCancel("", pascalEC)
	var calls []string
	c.run = func(args ...string) (string, error) {
		calls = append(calls, strings.Join(args[:min(2, len(args))], " "))
		switch args[0] {
		case "load-module":
			if args[2] != pascalEC {
				t.Fatalf("args changed: %q", args[2])
			}
			return "41", nil
		case "list":
			if args[2] != "modules" {
				return "", nil
			}
			return "36\tmodule-echo-cancel\t" + pascalEC + "\n37\tmodule-echo-cancel\tsource_master=a sink_master=b source_name=other sink_name=o\n5\tmodule-switch-on-connect\t", nil
		}
		return "", nil
	}
	gone, err := c.Adopt()
	if err != nil || len(gone) != 1 || gone[0] != "36" {
		t.Fatalf("adopt: %v %v", gone, err)
	}
	c.Load()
	c.Load()
	if !c.Loaded() {
		t.Fatal("not loaded")
	}
	c.Unload()
	c.Unload()
	want := "list short|unload-module 36|load-module module-echo-cancel|get-default-sink|list short|list short|unload-module 41"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls %s, want %s", got, want)
	}
}

func TestSourceOutputOf(t *testing.T) {
	list := "Source Output #12\n\tDriver: protocol-native.c\n\tProperties:\n\t\tapplication.name = \"parec\"\n\t\tapplication.process.id = \"999\"\n\n" +
		"Source Output #345\n\tProperties:\n\t\tapplication.process.id = \"4242\"\n"
	if sourceOutputOf(list, 4242) != "345" || sourceOutputOf(list, 999) != "12" || sourceOutputOf(list, 1) != "" {
		t.Fatal("wrong stream")
	}
}

// Loaded, the canceller is the default sink and takes what plays on its master (the radio: Pascal, 2026-12-09, MPD
// named the canceller's sink and played into nothing while she slept); unloaded, both go back. A stream on another
// sink stays where it is.
func TestEchoCancelTakesTheStreams(t *testing.T) {
	c, _ := NewEchoCancel("", pascalEC)
	def := "alsa_output.pci-0000_00_1f.3.HiFi__hw_sofhdadsp__sink"
	loaded := false
	var moves []string
	c.run = func(args ...string) (string, error) {
		switch args[0] {
		case "load-module":
			loaded = true
			return "41", nil
		case "unload-module":
			loaded = false
		case "get-default-sink":
			return def, nil
		case "set-default-sink":
			def = args[1]
		case "move-sink-input":
			if args[1] == "13" && loaded && len(moves) == 1 { // held to its sink: it will not move
				return "", errors.New("pactl move-sink-input: exit status 1: Failure: Invalid argument")
			}
			moves = append(moves, args[1]+">"+args[2])
		case "list":
			switch args[2] {
			case "sinks":
				l := "5\talsa_output.pci-0000_00_1f.3.HiFi__hw_sofhdadsp__sink\tmodule-alsa-card.c\ts16le 2ch 48000Hz\tRUNNING\n" +
					"7\talsa_output.pci-0000_01_00.1.hdmi-stereo\tmodule-alsa-card.c\ts16le 2ch 48000Hz\tSUSPENDED"
				if loaded {
					l += "\n9\tnina_ec_sink\tmodule-echo-cancel.c\tfloat32le 1ch 16000Hz\tRUNNING"
				}
				return l, nil
			case "sink-inputs":
				if loaded && len(moves) > 0 { // after the moves: MPD and the browser in the canceller
					return "12\t9\t40\tprotocol-native.c\ts16le 2ch 44100Hz\n13\t9\t41\tprotocol-native.c\tfloat32le 2ch 48000Hz\n14\t7\t42\tprotocol-native.c\ts16le 2ch 44100Hz", nil
				}
				return "12\t5\t40\tprotocol-native.c\ts16le 2ch 44100Hz\n13\t5\t41\tprotocol-native.c\tfloat32le 2ch 48000Hz\n14\t7\t42\tprotocol-native.c\ts16le 2ch 44100Hz", nil
			}
		}
		return "", nil
	}
	if _, err := c.Load(); err != nil {
		t.Fatal(err)
	}
	if def != "nina_ec_sink" {
		t.Fatalf("loaded: the default is %s", def)
	}
	if got := strings.Join(moves, " "); got != "12>nina_ec_sink" {
		t.Fatalf("loaded: moves %s", got)
	}
	if !c.Loaded() {
		t.Fatal("a stream that would not move: not loaded")
	}
	moves = moves[:0:0]
	moves = append(moves, "") // the fake's state: the streams are in the canceller now
	if _, err := c.Unload(); err != nil {
		t.Fatal(err)
	}
	if def != "alsa_output.pci-0000_00_1f.3.HiFi__hw_sofhdadsp__sink" {
		t.Fatalf("unloaded: the default is %s", def)
	}
	master := "alsa_output.pci-0000_00_1f.3.HiFi__hw_sofhdadsp__sink"
	if got := strings.Join(moves[1:], " "); got != "12>"+master+" 13>"+master {
		t.Fatalf("unloaded: moves %s", got)
	}
}
