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
  x23 on, 10ths before), history pages, and the silence controls above.
- `pkg/rileylink` — the simulated RileyLink, taken from
  [LoopKit/pod#39](https://github.com/LoopKit/pod/pull/39) with its radio
  interface renamed from `Pod` to `Device`, and its BLE transport resized
  for a Medtronic packet. **This copy is temporary**: it belongs in a
  package both simulators import, and the rename goes back upstream when
  that happens.
- `main.go` — the command: a pump, a RileyLink around it, and the
  RileyLink served over Bluetooth.

## History pages

History is the only way Loop ever settles a bolus it could not confirm, so
the page handover is here too. A page is 1024 bytes — events packed from
the front, zeroes to the end, a CRC-16 over the first 1022 in the last two
— and it comes over the air in sixteen frames of sixty-four bytes, the
phone acknowledging each one to ask for the next. A page the pump does not
have is refused with `pageDoesNotExist`, which is how a reader learns it
has everything.

A dose the pump took but could not be heard acknowledging is **in that
page**, which is the point: a driver that trusts history finds it, and one
that doesn't stacks the next bolus on top of insulin nobody counted.

The CRC is checked against two real pages lifted from MinimedKit's own
tests (`pkg/pump/testdata`), not against this simulator's arithmetic, and
the bolus reader in the tests is anchored on a record out of one of them
before it is trusted to check what the encoder writes.

## How the pump answers a dose

These replies match a real 523, tested on the bench on 2026-12-31
(`pkg/pump/dose.go`). On 2027-01-01 a real 522 answered the same way to a
dose when idle, during a bolus, repeated, and over the maximum. Other models
have not been checked.

Bolus speeds are MinimedKit's (`PumpModel.bolusDeliveryTime`): 1.5 U a minute.
An x23 or later gives less than 1 U at half that, and more than 7.5 U in 5
minutes.

| The dose arrives | The pump | Insulin |
|---|---|---|
| Idle, or suspended | acknowledges | delivered |
| While a bolus is running | `pumpBusy` | none |
| Again, after that bolus is over, with no other message in between | acknowledges | **delivered a second time** |
| Again, after another message, such as a status read | says nothing | none |
| Over the maximum bolus | `maxSettingExceeded` | none |
| Reservoir reading 0 U | acknowledges | delivered |
| Rewound and not primed | `commandRefused` | none |

A bolus goes into history when it is finished, with the time it started. One
that was stopped is recorded with what went in.

The second byte of the pump's status says whether it is ready: 1 after a
rewind and 3 once primed. The 523 also read 2 in between, while it was being
loaded and primed; the simulator goes straight from 1 to 3.

The 523 also sometimes answered a new dose with `pumpBusy` while idle,
some seconds after a repeated 0.025 U dose, and delivered nothing. The
simulator does not do that.

## Basal insulin and the reservoir

The pump delivers the schedule Loop writes to it, and nothing before that.
Insulin leaves the reservoir as it goes in, a bolus included. `totals` in
`/status` is what really went in, whatever Loop knows of it.

| | What the simulator does | From |
|---|---|---|
| Temp basal set or cancelled | carried out, and **not acknowledged**: Loop reads it back | a 523 and a 522 |
| Temp basal while suspended, during a bolus, or during an alarm | `commandRefused`, `pumpBusy`, error 7 | a 523, and a 522 while suspended; the rest of the x22 is a **guess** |
| Basal during a bolus | goes on | a 523's reservoir |
| History for temp basals, suspend, resume, rewind, prime, alarms and low reservoir | the same bytes, in the same order | a 523, and a 522 for suspend and resume |
| A temp basal runs out | the scheduled basal's start is recorded at that second | a 551 |
| Basal leaves in pulses of 0.025 U (0.05 U before the x23), each when it is due | a change of rate keeps the part of a pulse that was due | **guess** |
| Suspend and resume during a temp basal | it goes on after the resume, its time having run on, and no scheduled basal is recorded | a 523 and a 522 |
| A temp basal runs out while suspended | the scheduled basal's start is recorded at the resume | history in LoopKit's tests |
| The schedule changes during a temp basal | nothing recorded | **guess** |
| Rewind, then prime | 3 U primed and basal back at once; a real one took about a minute | simplified |

## When a screen is open on the pump

Loop cancels a bolus by suspending the pump, and what is on the pump's screen
decides whether that works. This also matches the 523, tested on 2026-12-31
and 2027-01-01 (`pkg/pump/screen.go`).

| On the screen | Suspend | Resume | Bolus |
|---|---|---|---|
| Home, or the normal bolus screen | works | works | works |
| Status, a menu or a message | `pumpBusy` (0x0c) | **acknowledged, but stays suspended** | works |
| Empty reservoir alarm | error 7 | error 7 | `commandRefused` |

A 522 did the same with its status screen open, and after a low reservoir
warning it ignored a resume until ESC then ACT. A resume with a menu open was
not tried on either, and a bolus only on the 523, with the status screen or a
message.

- **Buttons**: Loop can press them by radio, and a tester can with `/press`.
  ESC opens the status screen from home, and goes back one level from
  anywhere else. ACT opens a menu. The simulator never delivers anything
  from a menu, which a real pump can.
- **Low reservoir message**: it comes up at 20, 10 and 0 U. During a bolus
  it waits behind the bolus screen until ESC is pressed. ESC then ACT clears
  it; ESC alone does not. It leaves the screen 30 seconds after the last
  button press, but still waits to be cleared. No reply says it is waiting.
- **Empty reservoir alarm**: raised with `/pump`. Delivery stops and the
  pump reports itself suspended. Message 0x75 reads `013e` until the alarm
  is cleared, and the pump must then be rewound and primed.

## Running it

The Bluetooth transport needs a Linux adapter, so this runs on a Pi, not on
a Mac:

```
go build && ./mdtsim -serial 636781 -model 723
```

Loop then finds `:: Fake RileyLink NN ::` in its RileyLink list, and the
pump is added with the serial given here. The RileyLink keeps its address
and name in `rileylink.toml`, so the phone sees the same one at every
start.

To make a bolus uncertain, arm it before the phone asks for anything:

```
./mdtsim -serial 636781 -silence arguments
```

The pump then acknowledges the bolus command, takes the dose, and says
nothing about it — and the dose is in the next history page, where a
driver that trusts history will find it.

**Which adapter matters.** A history frame is 108 bytes on the air, so the
phone writes 122 bytes to ask for one and reads 111 back, and neither a
long write nor a long read can be relied on through `paypal/gatt`: the link
needs an ATT MTU of 125. A phone asks for that much only of a Bluetooth 4.2
or later radio, so name a dongle with `-hci` rather than use a Pi 3B's own
4.1 radio. The simulator says so at connect time instead of leaving it to
be discovered when a page read is cut short.

## Steering it while it runs

One pairing can serve a whole run of cases. The simulator serves a web page
and a JSON API on `-api` (`:8081` unless told otherwise; `-api ""` for
neither), so open `http://<the Pi>:8081/` in a browser. The page is
self-contained and needs no internet on the Pi.

![The web page](docs/screenshot.png)

It shows the reservoir and battery, when the phone last asked the pump for
anything, every bolus the pump took (heard or not), and what happened
lately. It changes three things:

- **What the next bolus meets.** A bolus is two packets from the phone: a
  first one that says a bolus is coming, with no amount in it, and a second
  that carries the amount. The pump acknowledges each. Uncertain delivery
  is the phone sending the amount and getting no acknowledgement, and the
  pump may or may not have received it, so there are two cases:
  `arguments` (the pump received the amount and delivers) and `lost` (it
  never received it, so nothing is delivered and nothing is in history).
  Loop sees the same thing in both. With `command` the pump does not
  acknowledge the first packet, the phone never sends the amount, and it
  knows nothing was delivered. The choice stays until it is changed.
- **The range between the RileyLink and the pump**: out of range, the pump
  hears nothing, so it neither answers nor acts. The phone keeps its
  Bluetooth link to the RileyLink, which is what a pump left in another
  room looks like. It can be out of range until brought back, or for a
  number of minutes.
- **The pump itself**: the model (any that MinimedKit knows, 508 to 754),
  reservoir, battery, and suspended or not. The model decides how doses and
  history are packed. Loop reads it when the pump is added and keeps it, so
  after a model change delete the pump in Loop and add it again.

The same from a shell:

```bash
curl -s rpi:8081/status
curl -s -XPOST rpi:8081/silence -d '{"mode":"arguments"}'   # none, command, arguments, lost
curl -s -XPOST rpi:8081/outage  -d '{"on":true}'            # out of range until {"on":false}
curl -s -XPOST rpi:8081/outage  -d '{"seconds":300}'        # out of range for five minutes
curl -s -XPOST rpi:8081/pump    -d '{"model":"522","reservoir":80,"battery":1.25,"suspended":true}'
```

`primed` (false after a rewind), `message` (one waits to be cleared) and
`emptyReservoir` (the alarm is active) work the same way, and
`/press -d '{"button":"esc"}'` (or `act`) presses a button on the pump.
`/tempBasal -d '{"rate":0.5,"minutes":30}'` sets a temp basal as the pump's
own buttons would, which history tells apart from one of Loop's; 0 minutes
cancels. `/pump` takes any of its fields and leaves the rest alone. Every POST
answers with the status that results, and a request with a bad value
changes nothing. The API has no password: run it on a bench network.

Signals still work for the silence: `USR1` for `arguments`, `USR2` for
`lost`, `HUP` for `none`.

## Still to do

- Settings reads.
- The Max Delivery alarm. A 522 raised it after about 21 U in 20 minutes: it
  stopped, answered as it does for an empty reservoir alarm, and 0x75 read
  `0133`. ESC then ACT cleared it, with no rewind needed.
- The alerts a 523 broadcasts while a message or alarm waits. Loop can hear
  one instead of the answer to its command.
- Reply timing. A 523 answers in about 155 ms, but takes about 0.55 s to
  refuse a suspend, while the RileyLink is already sending it again.
- More history event types. An event type the simulator fills in wrongly is
  worse than one it does not offer, so the rest wait until there is
  something to check them against.

## Tests

```
go test ./...
```
