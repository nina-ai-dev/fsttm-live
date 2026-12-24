# panel.v1: what the next change of the contract takes

Open items, to land together in the next change of `panel.proto` (every copy of it changes with it: nina-car's
`qt/proto/panel.proto` must equal this one).

## Events in order: a sequence, and a snapshot "through" it

Asked by ivx-controller (2026-12-22), with IVX-API-04 as the rule.
- **Today:** a view that opens or comes back asks `GetState`, then `GetConversation`, while `Stream` already runs. The
  view cannot tell an event already in the snapshot from a later one. nina-car d2ee5cb works around it with an echo
  list: for 2 s after the conversation is drawn, a turn or reply equal to one at its end is not told again.
- **Why that's not enough:**
  - A person who says "yes" twice inside the window loses the second from the display.
  - A reply being spoken at reconnect shows only once it is done.
- **The fix:**
  - Every `Event` on `Stream` carries a `seq`: monotonic for her core's run, with a run id so a restart is told apart.
  - `State` and the conversation's answer carry `through`: the last `seq` they include.
  - A view subscribes, reads the snapshot, and applies only events with `seq > through`.
- **When it lands:** nina-car's echo list (`GrpcPort::echoed`) goes, and so does its 2 s window.

## The person's words as they are heard

From the port of Nina Live's screen to the car (s-1b002603, `steps/live-scenarios.md` row 3; 2026-12-24).
- **Today:** her web view draws the person's words while they speak (`interim`), then as heard (`heard`), and marks
  what she let pass (`asleep_ignored`: said while she slept; `echo`: her own voice heard back). None of the four is
  in `Event`, so a view over gRPC shows a turn only when it is complete: the person sees nothing while they speak.
- **The fix:** four kinds in `Event`, each with those of her JSON's fields that a view draws (`heard` also has
  `after_end_ms`, a measure for her log, left out):
  - `Interim interim`: `seq` (the hearing's number), `text`.
  - `Heard heard`: `seq`, `text`, `late`, `tentative`, `interim` (it was an interim taken as the end).
  - `Ignored asleep_ignored`: `text`.
  - `Echo echo`: `seq`, `text`, `overlap`.
- **The hearing's `seq` is not the stream's:** with the item above, the stream's own number needs another name in
  these messages' frame (the event's), or one of the two is renamed. To settle when both are written.

## Her surprises (the flag)

The same port, row 5.
- **Today:** her state's sticky fact `surprises` (`unseen`, `open`: how many surprises she has not shown, and how
  many are open) is HTTP only. The car's view has Live's flag and never shows it.
- **The fix:** `Surprises surprises` in `Event` and in `State`: `unseen`, `open`, both whole numbers. The view
  shows the flag while `unseen` is above 0, as `nina-card.js` does.
