//go:build android || ios

package vad

import (
	"fmt"
	"os"
)

// New on Android: Silero VAD in the ONNX runtime the app loaded (NewSilero; a device without it, the old 32-bit
// tablet, has no detector: the endpointer keeps WebRTC's alone). TEN VAD needs sherpa-onnx's features: not here.
func New(c Config) (Detector, error) {
	if _, err := os.Stat(c.Model); err != nil {
		return nil, fmt.Errorf("vad model: %w", err)
	}
	if kind, _, _ := c.defaults(); kind != "silero" {
		return nil, fmt.Errorf("vad kind %q: only silero in the Android build", kind)
	}
	return NewSilero(c)
}
