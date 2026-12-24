# panel.v1: what the next change of the contract takes

Open items, to land together in the next change of `panel.proto` (every copy of it changes with it: nina-car's
`qt/proto/panel.proto` must equal this one).

Nothing is open now. The three items that were here landed together on 24 December 2026:

- **Events in order** (asked by ivx-controller, 2026-12-22; IVX-API-04): `Event.seq` and `Event.run`; `State` and
  `Events` say `through` and `run`. Her panel numbers each event once, as it takes it into her facts and her
  conversation (`internal/plugins/web/order.go`); over HTTP the number is the stream's `id:` line, `/api/state`'s
  two keys and two headers of the lists. nina-car's echo list (`GrpcPort::echoed`) and its 2 s window go with it.
- **The person's words as they are heard** (s-1b002603, `steps/live-scenarios.md` row 3): `Interim`, `Heard`,
  `Ignored` (`asleep_ignored`), `Echo`. In them `seq` is the hearing's number, her JSON's; the stream's is
  `Event.seq`, one level above.
- **Her surprises** (row 5): `Surprises` (`unseen`, `open`) as an event and in `Facts`.

A stream that falls 256 events behind is ended now, where an event was dropped in silence before: a view takes the
stream again and reads her snapshots.
