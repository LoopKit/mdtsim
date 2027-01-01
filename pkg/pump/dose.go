package pump

import (
	"fmt"
	"time"
)

// How a pump answers a dose, as measured on a real 523 on 2026-12-31.
// Other models have not been checked.

// maxBolusLimit is the highest maximum bolus a pump can be set to, and what
// this one has until Loop sets it.
const maxBolusLimit = 25

const (
	strokesPerUnit = 40
	stroke         = 1.0 / strokesPerUnit
	firstStroke    = 500 * time.Millisecond
	timePerStroke  = 1800 * time.Millisecond
)

// bolusDuration is how long a dose takes. The first stroke is all but
// immediate: a 0.025 U dose was over in less than 0.8 s, while 0.5 U was
// still going after 21 s.
func bolusDuration(units float64) time.Duration {
	strokes := int(units/stroke + 0.5)
	if strokes < 1 {
		return 0
	}
	return firstStroke + time.Duration(strokes-1)*timePerStroke
}

func (p *Pump) bolusing() bool { return p.now().Before(p.bolusUntil) }

// stopBolus cuts a running bolus short at what has gone in so far.
func (p *Pump) stopBolus() {
	if !p.bolusing() {
		return
	}
	b := &p.delivered[len(p.delivered)-1]
	strokes := 0
	if elapsed := p.now().Sub(b.At) - firstStroke; elapsed >= 0 {
		strokes = 1 + int(elapsed/timePerStroke)
	}
	b.Units = min(b.Units, float64(strokes)/strokesPerUnit)
	p.reservoir += max(0, p.drawn-b.Units)
	p.bolusUntil = p.now()
	p.note(fmt.Sprintf("the bolus stopped at %.3f of %.3f U", b.Units, b.Programmed))
}

// refusal is the error code that answers a dose, or 0 if the pump takes it.
// A suspended pump takes it, and so does one whose reservoir reads 0 U.
func (p *Pump) refusal(units float64) byte {
	switch {
	case p.unprimed:
		return errCommandRefused
	case p.bolusing():
		return errPumpBusy
	case units > p.maxBolus:
		return errMaxSettingExceeded
	}
	return 0
}

// What the pump's status says about a rewind. A 523 also read 2 between
// these two, while it was being loaded and primed.
const (
	statusUnloaded = 0 // since an empty reservoir alarm
	statusRewound  = 1
	statusReady    = 3
)

func (p *Pump) readiness() byte {
	if p.unloaded {
		return statusUnloaded
	}
	if p.unprimed {
		return statusRewound
	}
	return statusReady
}

// Rewind leaves the pump refusing doses until Prime.
func (p *Pump) Rewind() { p.setUnprimed(true, "rewound") }

// Prime makes a rewound pump ready again.
func (p *Pump) Prime() { p.setUnprimed(false, "primed") }

func (p *Pump) setUnprimed(unprimed bool, note string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unprimed, p.unloaded = unprimed, false
	p.note(note)
}

func errorName(code byte) string {
	switch code {
	case errCommandRefused:
		return "command refused"
	case errMaxSettingExceeded:
		return "max setting exceeded"
	case errPumpBusy:
		return "pump is busy"
	}
	return "unknown error"
}
