package pump

import "time"

// How a pump answers a dose, as measured on a real 523 on 2026-12-31.
// Other models have not been checked.

// maxBolusLimit is the highest maximum bolus a pump can be set to, and what
// this one has until Loop sets it.
const maxBolusLimit = 25

const (
	stroke        = 0.025
	timePerStroke = 1800 * time.Millisecond
)

// bolusDuration is how long a dose takes. The first stroke is all but
// immediate: a 0.025 U dose was over in less than 0.8 s, while 0.5 U was
// still going after 21 s.
func bolusDuration(units float64) time.Duration {
	strokes := int(units/stroke + 0.5)
	if strokes < 1 {
		return 0
	}
	return 500*time.Millisecond + time.Duration(strokes-1)*timePerStroke
}

func (p *Pump) bolusing() bool { return p.now().Before(p.bolusUntil) }

// refusal is the error code that answers a dose, or 0 if the pump takes it.
// A suspended pump takes it, and so does one whose reservoir reads 0 U.
func (p *Pump) refusal(units float64) byte {
	switch {
	case p.unprimed:
		return errCommandRefused
	case p.bolusing():
		return errBolusInProgress
	case units > p.maxBolus:
		return errMaxSettingExceeded
	}
	return 0
}

// What the pump's status says about a rewind. A 523 also read 2 between
// these two, while it was being loaded and primed.
const (
	statusRewound = 1
	statusReady   = 3
)

func (p *Pump) readiness() byte {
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
	p.unprimed = unprimed
	p.note(note)
}

// SetMessage puts up a message such as low reservoir, or clears it. Until it
// is cleared the pump takes a dose but refuses to suspend.
func (p *Pump) SetMessage(waiting bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.message = waiting
	if waiting {
		p.note("a message waits to be cleared")
	} else {
		p.note("the message was cleared")
	}
}

func errorName(code byte) string {
	switch code {
	case errCommandRefused:
		return "command refused"
	case errMaxSettingExceeded:
		return "max setting exceeded"
	case errBolusInProgress:
		return "bolus in progress"
	}
	return "unknown error"
}
