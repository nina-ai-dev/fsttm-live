//go:build !linux

package audio

// smallPipe: no way to size a pipe on Apple's systems (and others): the system's own size.
func smallPipe(uintptr) {}
