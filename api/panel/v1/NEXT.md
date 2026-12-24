# panel.v1: what the next change of the contract takes

Open items, to land together in the next change of `panel.proto` (every copy of it changes with it: nina-car's
`qt/proto/panel.proto` must equal this one).

Nothing is open now. Landed on 25 December 2026, after the items below:

- **Her mood and its look** (asked by ivx-controller for the car, where her host can run moods): `Mood` (`artwork`,
  `mood`, `since`, `moon`, `pinned`: her JSON's key `override`), as `Event.mood` (her event `persona`, at each
  evaluation) and in `Facts.mood` (the last one told, for a view that opens now). A host that runs no moods tells
  none: a view then keeps its own look. With it her `persona` is no longer a kind that is shown and not typed, and it
  comes in `Recent` as her surprises do. The copy in ivx-hmi (`nina-qt/qt/proto/panel.proto`) must change with it.

Landed on 24 December 2026, after the items below:

- **A host's card that asks** (asked for the car's question card, s-6cc9d47a `steps/question-card.md`): `AskedCard`
  and `AskedOption`, as `Event.card`: the host's own event `card` (a kind the host declares), told at every change of
  the card (open, answered, lapsed, replaced, withdrawn, and open again with the same card and generation). A press
  goes back through `Do` as the host's action `choice_answer`.

The items that were here before landed together on 24 December 2026:

- **Events in order** (asked by ivx-controller, 2026-12-22; IVX-API-04): `Event.seq` and `Event.run`; `State` and
  `Events` say `through` and `run`. Her panel numbers each event once, as it takes it into her facts and her
  conversation (`internal/plugins/web/order.go`); over HTTP the number is the stream's `id:` line, `/api/state`'s
  two keys and two headers of the lists. nina-car's echo list (`GrpcPort::echoed`) and its 2 s window go with it.
- **The person's words as they are heard** (s-1b002603, `steps/live-scenarios.md` row 3): `Interim`, `Heard`,
  `Ignored` (`asleep_ignored`), `Echo`. In them `seq` is the hearing's number, her JSON's; the stream's is
  `Event.seq`, one level above.
- **The bubble around the words** (asked for by the car's view, from what a web view of hers draws): `Voice` (`vad_start`), `VoiceEnd`
  (`vad_end`), `BargePause`, `BargeIn`, `NotWords` (`phantom_name`, `asleep_local`), `BareName`, `Aside`, `Typed`.
  The keys a view draws by; her measures beside them stay in her log. `barge_duck`, which older web views still
  name, is no longer made (since 3a8b85c her ears say `barge_pause`); `typed_shown` is a mark a page puts on a turn
  itself, no key of her event.
- **Her surprises** (row 5): `Surprises` (`unseen`, `open`) as an event and in `Facts`.

A stream that falls 256 events behind is ended now, where an event was dropped in silence before: a view takes the
stream again and reads her snapshots.
