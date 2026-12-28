# Nina's wake word (openWakeWord)

- `melspectrogram.onnx`, `embedding_model.onnx`: openWakeWord's shared models, release v0.5.1
  (github.com/dscripka/openWakeWord, Apache-2.0; the embedding is Google's speech_embedding).
- `nina.onnx`: Nina's own classifier, trained 2026-11-26 with openWakeWord's train.py on clips of
  Paradee's four voices (`scripts/wakeword`: gen_clips.py, nina.yml). On the night's tests: the
  person's tries recorded on pero 5 of 5 (through the echo canceller), 1 false wake in 10.7 h of
  openWakeWord's validation audio at threshold 0.5.
- `stop.onnx`, `wait.onnx`: an interrupter set heard over her voice (`dialog.wake.stops`), trained 2026-12-19 the same
  way (`scripts/wakeword/gen_word.py`: the word alone and in short phrases, near words and plain speech as the
  negatives; nina.yml's config with the word's name). On held-out clips, at threshold 0.3: stop 94 % recall, 1.3 % of
  near words and speech, 0.09 false an hour of the validation audio; wait 82 %, 3.7 %, 0.19 an hour (at 0.5: stop 93 %,
  0.00; wait 75 %, 0.09). They listen only while her voice plays or is paused.

Used by `dialog.wake.engine: oww` (internal/oww), `model: ~/repo/nina-ai-dev/fsttm-live/models/oww`.

Tried and kept out (2026-11-26): 200,000 steps with a 64-wide layer learned the four voices (9 of 10
synthetic names) and lost the person (4 of 5) and the quiet (7 false wakes an hour): more voices
would be the way to a better model, not more training on these.

Tried and kept out (2026-12-19): stop and wait trained again with narration among the backgrounds (her voice under the
person's word): better under a loud voice (residue -60 dBFS: stop 0.70 at a -20 dBFS word, from 0.26) but worse at the
Pixel's residue (-85: stop 0.17 / 0.69 / 0.48 at -40 / -30 / -20, from 0.51 / 0.84 / 0.85) and her voice alone scored
higher (0.05-0.12, from 0.005).
