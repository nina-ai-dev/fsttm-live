package audio

import (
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
	want := "list short|unload-module 36|load-module module-echo-cancel|unload-module 41"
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
