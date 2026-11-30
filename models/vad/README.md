# Voice detectors (audio.confirm)

The endpointer's neural confirm stage (`internal/vad`, sherpa-onnx) runs one of these models. They are not
in this repository: `scripts/vad-models.sh` downloads them from sherpa-onnx's release, checks their sha256 and
puts them in `~/.local/share/nina/models/vad` (or the folder given as its argument).

| file | sha256 | source | licence |
|---|---|---|---|
| ten-vad.onnx | 718cb7eef47e3cf5ddbe7e967a7503f46b8b469c0706872f494dfa921b486206 | [TEN VAD](https://github.com/TEN-framework/ten-vad) by Agora, via sherpa-onnx `asr-models` | Apache-2.0 with Agora's additional conditions (see below) |
| silero_vad.onnx | 9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6 | [Silero VAD](https://github.com/snakers4/silero-vad), via sherpa-onnx `asr-models` | MIT |

Powered by ten-vad.

**TEN VAD's licence** is Apache-2.0 plus conditions: it may be deployed only for your own application(s) and
their direct end users, not in a way that competes with Agora's offerings or that enables third parties to
develop or deploy applications with it, and derivative works stay under the same licence. That is why the
model is fetched from its publisher on each machine rather than redistributed here. Read the full text at
https://github.com/TEN-framework/ten-vad/blob/main/LICENSE before using it outside a personal installation;
Silero VAD (MIT) has no such conditions and is the alternative (`audio.confirm.model: …/silero_vad.onnx`).

Bench (cmd/vad-bench, AudioSet sample, 2026-11-30): typing 9 starts → TEN 2, Silero 2; speech clips kept
80/80 → TEN 75/80, Silero 68/80; confirm latency p50 TEN 40 ms, Silero 200 ms. Threshold 0.5 for both.

**Android** (nina-pocket): no sherpa-onnx there, so `vad.New` runs Silero VAD directly in the ONNX runtime the
app loads for the wake word (`internal/vad/silero.go`; cmd/vad-bench's `silero-ort`: the same results as
sherpa's Silero within a clip). TEN VAD needs sherpa's features and is not offered there. With
`audio.confirm.pref: true` the filter is the person's choice (`prefs.noise_filter`, her settings), offered only
where the detector loads: the old 32-bit tablet has no ONNX runtime and never shows it.
