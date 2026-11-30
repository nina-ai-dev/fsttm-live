//go:build android

package vad

import "errors"

type Neural struct{}

type Config struct {
	Kind      string
	Model     string
	Threshold float32
	MinSpeech float32
}

// New: no sherpa-onnx in the Android build (yet): the endpointer keeps WebRTC's detector alone.
func New(Config) (*Neural, error) { return nil, errors.New("vad: not in the Android build") }

func (n *Neural) Frame([]byte) bool { return true }
func (n *Neural) Close()            {}
