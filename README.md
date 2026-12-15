# mdtsim — a Medtronic pump simulator for Loop

`mdtsim` answers Loop the way a Medtronic pump does, so the pump paths in
MinimedKit can be exercised without a pump: faults, a flat refusal, and
above all **uncertain delivery**, which is hard to produce with real
hardware and is the state most likely to be mishandled.

It is the Medtronic counterpart to [LoopKit/pod](https://github.com/LoopKit/pod),
and the two are meant to share one simulated RileyLink.

## Why uncertain delivery needs a simulator

MinimedKit runs a pump command as two exchanges
(`PumpOpsSession.runCommandWithArguments`):

1. a **short message**, which the pump acknowledges, and
2. the **arguments** — for a bolus, the dose — which the pump acknowledges
   in turn.

Where the silence falls decides everything:

| Silence | MinimedKit | `setNormalBolus` | Insulin |
|---|---|---|---|
| The short message | `PumpCommandError.command` | `SetBolusError.certain` | none |
| The arguments | `PumpCommandError.arguments` | `SetBolusError.uncertain` | **probably delivered** |

The second is the dangerous one: the pump has the dose and acts on it, and
Loop never hears that it did. The simulator models this honestly — it
takes the insulin and *then* stays quiet:

```go
p.Silence(pump.SilenceArguments, pump.MsgBolus)
```

Getting that order wrong would make the case look like nothing was
delivered, which is the opposite of what makes it hazardous.

## What is here

- `pkg/encoding` — 4b/6b line coding, CRC-8 and packet framing. MinimedKit
  does this coding itself in software and leaves the RileyLink's own
  encoding off (`Radio/FourByteSixByteEncoding.swift`), so a simulated pump
  has to do the same. Checked against the captured packet in MinimedKit's
  `MinimedPacketTests.swift` and the captured ack in its
  `MockPumpMessageSender.swift`.
- `pkg/pump` — the pump: reads (model, status, reservoir, battery, time),
  the two-phase command protocol, dose packing (40ths of a unit from the
  x23 on, 10ths before), and the silence controls above.
- `pkg/rileylink` — the simulated RileyLink, taken from
  [LoopKit/pod#39](https://github.com/LoopKit/pod/pull/39) with its radio
  interface renamed from `Pod` to `Device`. **This copy is temporary**: it
  belongs in a package both simulators import, and the rename goes back
  upstream when that happens.

## Still to do

- **The BLE transport.** `pkg/rileylink`'s GATT server is Linux-only and
  stays in LoopKit/pod#39 for now, so nothing here yet advertises to a
  phone. Its `largestResponse` is also sized for an Eros packet; a
  Medtronic response body is 65 bytes, so a message is 70 and its packet
  about 106, and that constant has to grow before Loop can read one.
- History pages, so a dose Loop could not confirm can be reconciled the
  way MinimedKit reconciles it.
- Temp basal and settings reads.

## Tests

```
go test ./...
```
