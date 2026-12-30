//go:build android || nosherpa

package kws

import "errors"

// On Android there is no local wake word (sherpa-onnx's Go module links Linux's libraries): the
// app listens while it is in front, so the dialogue runs without a spotter. The same with the build tag nosherpa: a
// machine whose config names no local wake word or voice detector (the car) ships without sherpa-onnx, 31 MB.

type Spotter struct{}

func New(dir, keywords string, threshold float32) (*Spotter, error) {
	return nil, errors.New("kws: no local wake word in this build")
}

func (k *Spotter) Begin()             {}
func (k *Spotter) Feed([]byte) string { return "" }
func (k *Spotter) End() string        { return "" }

// Stops: none in this build (its host is told so by NewStops and keeps the stop words it has).
type Stops struct {
	Peak func(frames, dropped, heard int)
}

func NewStops(k *Spotter, file string, on func(label string)) (*Stops, error) {
	return nil, errors.New("kws: no spotter in this build")
}

func (s *Stops) Hear([]byte) {}
