package dialogue

import (
	"github.com/nina-ai-dev/fsttm-live/internal/audio"
)

// echoSwitch: her echo canceller loaded by her own floor (audio.echo_cancel; dialog.Engine.SetEcho decides when).
// Asleep, her microphone is the canceller's master, raw (her wake word hears it without echo cancellation), and her
// voice would play to its master sink. Loaded, her microphone's recording moves to the cancelled source and her
// next reply plays to its sink (its reference). Unloading, her microphone moves back first: nothing is left on a
// source that goes. A canceller of the same name another loader left is unloaded at the start.
func (n *Dialogue) echoSwitch(module, args string) (*audio.EchoCancel, error) {
	ec, err := audio.NewEchoCancel(module, args)
	if err != nil {
		return nil, err
	}
	gone, err := ec.Adopt()
	if err != nil {
		n.Ev.Ev("echo_cancel", map[string]any{"adopt_err": err.Error()})
	} else if len(gone) > 0 {
		n.Ev.Ev("echo_cancel", map[string]any{"adopted": gone, "source": ec.Source})
	}
	n.capt.Device = "pulse:" + ec.SourceMaster
	n.spk.SetDevice("pulse:" + ec.SinkMaster)
	n.Engine.SetEcho(func(on bool) error {
		if on {
			d, err := ec.Load()
			if err != nil {
				return err
			}
			n.spk.SetDevice("pulse:" + ec.Sink)
			if err := n.capt.Move(ec.Source); err != nil {
				n.Ev.Ev("echo_cancel", map[string]any{"move_err": err.Error(), "load_ms": d.Milliseconds()})
			}
			return nil
		}
		if err := n.capt.Move(ec.SourceMaster); err != nil {
			n.Ev.Ev("echo_cancel", map[string]any{"move_err": err.Error()})
		}
		n.spk.SetDevice("pulse:" + ec.SinkMaster)
		_, err := ec.Unload()
		return err
	})
	return ec, nil
}
