//go:build !pipewire

package audio

import (
	"errors"
	"io"
)

// Built without libpipewire (no -tags pipewire): a pipewire: device is refused, by name.
var errNoPipeWire = errors.New("pipewire: this program is built without PipeWire (-tags pipewire)")

type pwPlayer struct{ io.WriteCloser }

func (p *pwPlayer) Kill() {}

func pwRecord(string, int, int) (io.ReadCloser, error) { return nil, errNoPipeWire }
func pwPlay(string, int) (*pwPlayer, error)            { return nil, errNoPipeWire }

// PipeWireBuilt: this program can open a pipewire: device.
const PipeWireBuilt = false
