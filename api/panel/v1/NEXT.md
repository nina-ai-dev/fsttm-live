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
