package pump

import (
	"fmt"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// Silence says which half of a command the pump leaves unanswered, which
// is the whole point of this simulator: where the silence falls decides
// whether Loop treats a bolus as refused or as uncertain.
//
// MinimedKit runs a command as two exchanges (runCommandWithArguments):
// a short message the pump acks, then the arguments the pump acks. A
// failure in the first is PumpCommandError.command, which setNormalBolus
// turns into SetBolusError.certain; a failure in the second is
// PumpCommandError.arguments, which becomes SetBolusError.uncertain. Only
// the second leaves a pump that may be delivering insulin nobody recorded.
type Silence int

const (
	// Answer everything, as a pump in range does.
	SilenceNone Silence = iota
	// Ignore the short message: Loop never gets as far as sending the
	// dose, so the bolus is certainly not delivered.
	SilenceCommand
	// Ack the short message, take the dose, and send no acknowledgement of
	// it. Loop gets no ack for the dose, which is what makes a delivery
	// uncertain; here the pump did receive it and delivers.
	SilenceArguments
	// Ack the short message and never receive the dose, as when it is lost
	// on the air. Loop sees exactly what it sees for SilenceArguments --
	// no ack for the dose, an uncertain bolus -- but no insulin moves and
	// nothing goes into history. It is the half of the uncertain case that
	// history has to settle the other way.
	SilenceLost
)

// Bolus is a dose the pump took.
type Bolus struct {
	Units      float64   `json:"units"`      // what went in, less than programmed if it was stopped
	Programmed float64   `json:"programmed"` // what was asked for
	At         time.Time `json:"at"`
}

// Pump is a Medtronic pump on the air.
type Pump struct {
	mu      sync.Mutex
	address [3]byte
	model   string

	awakeUntil time.Time

	suspended bool
	unprimed  bool    // rewound, and not primed since
	unloaded  bool    // had an empty reservoir alarm, and not rewound since
	alarm     byte    // the alarm that is active, or 0
	message   bool    // a message, such as low reservoir, waits to be cleared
	reservoir float64 // units left
	drawn     float64 // units the latest bolus has taken from the reservoir
	maxBolus  float64 // the largest dose it accepts, in units
	battery   float64 // volts

	schedule    []basalSegment // the standard profile, once Loop writes it
	scheduleRaw []byte         // the frames of one being written
	temp        *tempBasal     // the one running, if any
	basalDue    float64        // units due that do not make up a pulse yet
	totals      Totals
	clock       time.Time // everything due before this has been delivered
	history     []record  // oldest first

	delivered []Bolus
	bolusOpen bool // the latest bolus is still going in
	// bolusUntil is when the dose being delivered is all in.
	bolusUntil time.Time

	screen     screen
	menuDepth  int
	escPressed bool // ESC was pressed while the message showed
	lastPress  time.Time

	// silence applies to the next command of silenceType, once.
	silence     Silence
	silenceType byte

	// expecting is the message type whose arguments the pump is waiting
	// for, having acked its short message.
	expecting byte

	// xfer is the history page being handed over, if one is.
	xfer *historyXfer

	// outOfRange is the pump too far from the RileyLink to hear it, until
	// told otherwise; outageUntil is the same for a while. Either way the
	// pump hears nothing, so it neither answers nor acts.
	outOfRange  bool
	outageUntil time.Time

	// What the tester sees: when the phone last asked for anything, how
	// many packets went unheard, and the last few things that happened.
	lastAsked time.Time
	unheard   int
	events    []Event

	now func() time.Time
}

// Config is how a simulated pump starts out.
type Config struct {
	// Address is the pump's serial, the six hex digits Loop is given
	// when the pump is added, as three bytes.
	Address [3]byte
	// Model is "723", "522" and so on. The generation (the last two
	// digits) decides how a dose is packed: see InsulinBitPackingScale.
	Model string
	// Reservoir is the units of insulin in it.
	Reservoir float64
}

// New makes a pump that answers for Address.
func New(c Config) *Pump {
	if c.Model == "" {
		c.Model = "723"
	}
	if c.Reservoir == 0 {
		c.Reservoir = 150
	}
	return &Pump{
		address:   c.Address,
		model:     c.Model,
		reservoir: c.Reservoir,
		maxBolus:  maxBolusLimit,
		battery:   1.45,
		now:       time.Now,
	}
}

// lock takes the lock and brings delivery up to date.
func (p *Pump) lock() {
	p.mu.Lock()
	p.advance()
}

// Tick brings delivery up to date, so that what happens at the pump is noted
// when it happens and not when somebody next asks.
func (p *Pump) Tick() {
	p.lock()
	p.mu.Unlock()
}

// SetClock replaces the pump's clock, for tests.
func (p *Pump) SetClock(now func() time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now, p.clock = now, now()
}

// Silence makes the pump leave one half of the next command of this
// message type unanswered. Loop's own retries inside that exchange are
// part of the same half, so the silence holds until the half is over.
func (p *Pump) Silence(s Silence, msgType byte) {
	p.lock()
	defer p.mu.Unlock()
	if s != p.silence {
		p.note("the next " + messageName(msgType) + ": " + silenceName(s))
	}
	p.silence, p.silenceType = s, msgType
}

// SetOutOfRange takes the pump out of the RileyLink's range, or brings it
// back. Out of range it hears nothing: no answer, and no dose taken, which
// is what tells this apart from a silence. It ends a timed outage too.
func (p *Pump) SetOutOfRange(out bool) {
	p.lock()
	defer p.mu.Unlock()
	p.outOfRange, p.outageUntil = out, time.Time{}
	if out {
		p.note("out of range of the RileyLink")
	} else {
		p.note("back in range of the RileyLink")
	}
}

// OutageFor takes the pump out of range for d, after which it answers
// again by itself, as a pump does when its wearer walks back.
func (p *Pump) OutageFor(d time.Duration) {
	p.lock()
	defer p.mu.Unlock()
	p.outOfRange, p.outageUntil = false, p.now().Add(d)
	p.note("out of range of the RileyLink for " + d.String())
}

// unreachable is whether the pump can hear the RileyLink right now.
func (p *Pump) unreachable() bool {
	if p.outOfRange {
		return true
	}
	if p.outageUntil.IsZero() {
		return false
	}
	if p.now().Before(p.outageUntil) {
		return true
	}
	p.outageUntil = time.Time{}
	p.note("back in range of the RileyLink")
	return false
}

// SetModel makes this a different pump: "522", "723" and so on. The model
// decides how a dose and a history record are packed, so anything half
// done is dropped. Loop reads the model when the pump is added and keeps
// it, so a pump already added has to be added again to see the change.
func (p *Pump) SetModel(model string) error {
	if !KnownModel(model) {
		return fmt.Errorf("%q is not a pump model; the models are %s", model, strings.Join(Models, ", "))
	}
	p.lock()
	defer p.mu.Unlock()
	p.model, p.expecting, p.xfer = model, 0, nil
	p.note("now a " + model)
	return nil
}

// SetReservoir fills (or drains) the reservoir to units.
func (p *Pump) SetReservoir(units float64) error {
	if units < 0 || units > 300 {
		return fmt.Errorf("a reservoir holds 0 to 300 U, not %g", units)
	}
	p.lock()
	defer p.mu.Unlock()
	p.reservoir = units
	return nil
}

// SetBattery sets the battery's voltage: a fresh alkaline is about 1.5,
// and a pump complains below about 1.2.
func (p *Pump) SetBattery(volts float64) error {
	if volts < 0 || volts > 2 {
		return fmt.Errorf("a battery is 0 to 2 V, not %g", volts)
	}
	p.lock()
	defer p.mu.Unlock()
	p.battery = volts
	return nil
}

// Delivered is every bolus the pump took, in order. A bolus Loop could not
// confirm is still in here: that is what makes the delivery uncertain
// rather than failed, and what Loop reconciles from history later.
func (p *Pump) Delivered() []Bolus {
	p.lock()
	defer p.mu.Unlock()
	return append([]Bolus(nil), p.delivered...)
}

// Suspend stops and restarts delivery, as the pump's own buttons would.
func (p *Pump) Suspend(suspended bool) {
	p.lock()
	defer p.mu.Unlock()
	p.setSuspended(suspended, false)
	if suspended {
		p.note("suspended at the pump")
	} else {
		p.note("resumed at the pump")
	}
}

// InsulinBitPackingScale is how a dose is packed for this model: 40ths of
// a unit from the x23 on, 10ths before (PumpModel.swift).
func (p *Pump) InsulinBitPackingScale() int {
	p.lock()
	defer p.mu.Unlock()
	return insulinBitPackingScale(p.model)
}

func insulinBitPackingScale(model string) int {
	if generation(model) >= 23 {
		return 40
	}
	return 10
}

func generation(model string) int {
	if len(model) != 3 {
		return 0
	}
	return int(model[1]-'0')*10 + int(model[2]-'0')
}

// Receive answers one packet, or returns nil to say nothing at all, which
// the RileyLink reports to Loop as a receive timeout.
func (p *Pump) Receive(packet []byte) []byte {
	m, ok := ParseMessage(packet)
	if !ok {
		log.Debugf("pump; a packet that is not a message: %x", packet)
		return nil
	}
	if m.Address != p.address {
		// Another pump's traffic. A real one stays quiet, which is what
		// stops Loop acting on a stranger's pump (PumpOpsError.crosstalk).
		log.Debugf("pump; not for %x: %x", p.address, m.Address)
		return nil
	}

	p.lock()
	defer p.mu.Unlock()

	p.lastAsked = p.now()
	if p.unreachable() {
		// Nothing arrives, so nothing is answered and nothing is done.
		p.unheard++
		log.Debugf("pump; out of range, did not hear %s", messageName(m.Type))
		return nil
	}

	silent := p.isSilent(m)
	if silent {
		log.Infof("pump; saying nothing to %s (%s)", messageName(m.Type), silenceName(p.silence))
		p.note("said nothing to " + messageName(m.Type) + ": " + silenceName(p.silence))
	}

	if m.IsShort() {
		if silent {
			// The pump never heard the command, so it does nothing.
			return nil
		}
		return p.receiveShort(m)
	}

	if silent && p.silence == SilenceLost {
		// The dose never arrived, so there is nothing to act on. The
		// command half stays open, as it does in a pump still waiting.
		return nil
	}

	// The pump acts on arguments it has received whether or not its answer
	// is heard. Dropping the packet before this point would make a silent
	// arguments exchange look like nothing was delivered, which is the
	// opposite of what makes it dangerous.
	out := p.receiveArguments(m)
	if silent {
		return nil
	}
	return out
}

// isSilent reports whether this message is the one the pump has been told
// to ignore, and clears the instruction once that half of the command is
// over.
func (p *Pump) isSilent(m Message) bool {
	if p.silence == SilenceNone || m.Type != p.silenceType {
		return false
	}
	switch p.silence {
	case SilenceCommand:
		// The short message is never acked, so Loop never sends the
		// arguments; the instruction stands until it gives up and asks
		// for something else.
		return m.IsShort()
	case SilenceArguments, SilenceLost:
		if m.IsShort() {
			return false // ack the command half, as a real pump does
		}
		return true
	}
	return false
}

// receiveShort answers a read, or the command half of a two-part command.
func (p *Pump) receiveShort(m Message) []byte {
	if p.expecting == MsgBolus {
		// Any other message closes a bolus command to repeats of its dose.
		p.expecting = 0
	}
	switch m.Type {
	// Reads: the pump answers with the data itself.
	case MsgGetPumpModel:
		return p.reply(MsgGetPumpModel, modelBody(p.model))
	case MsgReadPumpStatus:
		return p.reply(MsgReadPumpStatus, statusBody(p.readiness(), p.bolusing(), p.suspended))
	case MsgReadErrorStatus:
		return p.reply(MsgReadErrorStatus, p.errorStatusBody())
	case MsgReadRemainingInsulin:
		return p.reply(MsgReadRemainingInsulin, reservoirBody(p.reservoir, p.model))
	case MsgReadTempBasal:
		return p.reply(MsgReadTempBasal, p.tempBasalBody())
	case MsgGetBattery:
		return p.reply(MsgGetBattery, batteryBody(p.battery))
	case MsgReadTime:
		return p.reply(MsgReadTime, timeBody(p.now()))
	case MsgReadFirmwareVersion:
		return p.reply(MsgReadFirmwareVersion, firmwareBody())

	// Setup asks whether the pump already has a radio partner, and offers
	// to pair one if not. The simulator says it has, so setup goes
	// straight on: it broadcasts nothing for a partner to listen to.
	case MsgReadOtherDevicesStatus:
		return p.reply(MsgReadOtherDevicesStatus, otherDevicesStatusBody())
	case MsgReadOtherDevicesIDs:
		return p.reply(MsgReadOtherDevicesIDs, otherDevicesIDsBody())
	case MsgReadRemoteControlIDs:
		return p.reply(MsgReadRemoteControlIDs, remoteControlIDsBody())

	// An acknowledgement from the phone, which during a history read is
	// how it asks for the frame after the one it just got. At any other
	// time there is nothing to say back.
	case MsgPumpAck:
		return p.nextFrame()

	// Commands: the pump acks and waits for the arguments.
	case MsgPowerOn, MsgBolus, MsgButtonPress, MsgSuspendResume,
		MsgSelectBasalProfile, MsgChangeTempBasal, MsgChangeTime,
		MsgGetHistoryPage,
		MsgSetBasalProfileStandard, MsgSetBasalProfileA, MsgSetBasalProfileB,
		MsgSetMaxBolus, MsgSetMaxBasalRate,
		MsgSetRemoteControlID, MsgSetRemoteControlEnabled:
		p.expecting = m.Type
		return p.ack()
	}

	log.Warnf("pump; nothing to say to %s (%#x)", messageName(m.Type), m.Type)
	return nil
}

// receiveArguments carries out a command the pump already acked.
func (p *Pump) receiveArguments(m Message) []byte {
	if p.expecting != m.Type {
		// A real pump expects the command before its arguments.
		log.Warnf("pump; arguments for %s without the command", messageName(m.Type))
		return nil
	}
	p.expecting = 0

	switch m.Type {
	case MsgPowerOn:
		// The body is how long to stay awake, in minutes.
		minutes := 1
		if len(m.Body) >= 2 && m.Body[1] > 0 {
			minutes = int(m.Body[1])
		}
		p.awakeUntil = p.now().Add(time.Duration(minutes) * time.Minute)
	case MsgBolus:
		units := decodeBolus(m.Body, p.model)
		// The command stays open, so a repeat of the dose is a dose again.
		p.expecting = MsgBolus
		if code := p.refusal(units); code != 0 {
			log.Infof("pump; refusing %.3f U with %#x", units, code)
			p.note(fmt.Sprintf("refused a bolus of %.3f U: %s", units, errorName(code)))
			return p.errorResponse(code)
		}
		// The pump takes the dose the moment it has the arguments --
		// before it answers. Loop hearing the answer or not makes no
		// difference to the insulin, which is why an unanswered
		// arguments exchange is uncertain and not a refusal.
		p.bolusUntil = p.now().Add(bolusDuration(units, p.model))
		p.delivered = append(p.delivered, Bolus{Units: units, Programmed: units, At: p.now()})
		p.drawn, p.bolusOpen = 0, true
		log.Infof("pump; delivering %.2f U of %.1f U", units, p.reservoir)
		p.note(fmt.Sprintf("took a bolus of %.2f U", units))
	case MsgSetMaxBolus:
		if units, ok := decodeMaxBolus(m.Body); ok {
			p.maxBolus = units
			p.note(fmt.Sprintf("maximum bolus set to %g U", units))
		}
	case MsgSuspendResume:
		if len(m.Body) >= 2 {
			return p.suspendResume(m.Body[1] != 0)
		}
	case MsgButtonPress:
		if len(m.Body) >= 2 {
			p.press(m.Body[1])
		}
	case MsgChangeTempBasal:
		return p.changeTempBasal(m.Body)
	case MsgSetBasalProfileStandard, MsgSetBasalProfileA, MsgSetBasalProfileB:
		// A schedule comes in numbered frames, each acked, and only the
		// first follows a command. The top bit marks the last one.
		if !p.scheduleFrame(m.Body) {
			p.expecting = m.Type
		}
	case MsgGetHistoryPage:
		pageNum := 0
		if len(m.Body) >= 2 {
			pageNum = int(m.Body[1])
		}
		page, ok := p.historyPage(pageNum)
		if !ok {
			log.Infof("pump; no history page %d", pageNum)
			p.xfer = nil
			return p.errorResponse(errPageDoesNotExist)
		}
		// Unlike every other command, the answer to the arguments is the
		// data itself rather than an acknowledgement: the first frame.
		p.xfer = &historyXfer{frames: framesFor(page)}
		log.Infof("pump; handing over history page %d, %d events in all", pageNum, len(p.history))
		p.note(fmt.Sprintf("handed over history page %d", pageNum))
		return p.nextFrame()
	}
	return p.ack()
}
