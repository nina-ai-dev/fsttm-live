#!/usr/bin/env bash
# Downloads the voice detectors audio.confirm uses (models/vad/README.md: sources, sha256, licences) into
# $1 (default ~/.local/share/nina/models/vad). Idempotent: a file already there with the right sha256 is kept.
set -euo pipefail
dir=${1:-$HOME/.local/share/nina/models/vad}
base=https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models
mkdir -p "$dir"
fetch() { # name sha256
	local f=$dir/$1
	if [[ -f $f ]] && echo "$2  $f" | sha256sum -c --quiet - 2>/dev/null; then return; fi
	curl -fsSL -o "$f.tmp" "$base/$1"
	if ! echo "$2  $f.tmp" | sha256sum -c --quiet -; then
		rm -f "$f.tmp"; echo "vad-models: $1: wrong sha256, not installed" >&2; return 1
	fi
	mv "$f.tmp" "$f"; echo "vad-models: $1 installed in $dir"
}
fetch ten-vad.onnx 718cb7eef47e3cf5ddbe7e967a7503f46b8b469c0706872f494dfa921b486206
fetch silero_vad.onnx 9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6
