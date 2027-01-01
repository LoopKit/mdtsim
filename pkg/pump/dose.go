package pump

import (
	"fmt"
	"math"
	"time"
)

// How a pump answers a dose, as measured on a real 523 on 2026-12-31.
// Other models have not been checked.

// maxBolusLimit is the highest maximum bolus a pump can be set to, and what
// this one has until Loop sets it.
const maxBolusLimit = 25

const firstStroke = 500 * time.Millisecond

// On an x23 or later a dose over fastOver units is given in fastDuration, by
// doubling or tripling the normal rate at the start.
const (
	fastOver       = 7.5
	fastDuration   = 5 * time.Minute
	unitsPerMinute = 1.5
)

func isFast(units float64, model string) bool {
	return generation(model) >= 23 && units > fastOver
}

// strokes is how many strokes a dose takes per unit, and how long each one
// takes. The speeds are MinimedKit's (PumpModel.bolusDeliveryTime): 1.5 U a
// minute, or half that on an x23 or later for less than 1 U.
func strokes(units float64, model string) (perUnit float64, each time.Duration) {
	switch {
	case generation(model) < 23:
		return 20, 2 * time.Second
	case units < 1:
		return 40, 2 * time.Second
	}
	return 40, time.Second
}

// bolusDuration is how long a dose takes. The first stroke is all but
// immediate: on a 523 a 0.025 U dose was over in less than 0.8 s.
func bolusDuration(units float64, model string) time.Duration {
	if isFast(units, model) {
		return fastDuration
	}
	perUnit, each := strokes(units, model)
	n := int(units*perUnit + 0.5)
	if n < 1 {
		return 0
	}
	return firstStroke + time.Duration(n-1)*each
}

// deliveredAfter is how much of a dose is in after a while, as
// PumpModel.estimateBolusProgress has it.
func deliveredAfter(elapsed time.Duration, units float64, model string) float64 {
	if elapsed < firstStroke {
		return 0
	}
	if isFast(units, model) {
		in, left := 0.0, units
		for left > 0 {
			in += min(left, elapsed.Minutes()*unitsPerMinute, fastOver)
			left -= fastOver
		}
		return math.Floor(in*20) / 20
	}
	perUnit, each := strokes(units, model)
	return min(units, float64(1+int((elapsed-firstStroke)/each))/perUnit)
}

func (p *Pump) bolusing() bool { return p.now().Before(p.bolusUntil) }

// stopBolus cuts a running bolus short at what has gone in so far.
func (p *Pump) stopBolus() {
	if !p.bolusing() {
		return
	}
	b := &p.delivered[len(p.delivered)-1]
	p.deliverBolus(p.now())
	b.Units = p.drawn
	p.bolusUntil = p.now()
	p.closeBolus()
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
func (p *Pump) Rewind() {
	p.lock()
	defer p.mu.Unlock()
	p.stopBolus()
	p.temp, p.unprimed, p.unloaded = nil, true, false
	p.record(always(append([]byte{evRewind, 0}, encodeTimestamp(p.now())...)))
	p.note("rewound")
}

// What the 523 was primed with: the tubing by hand, then the cannula.
const (
	tubingPrime  = 2.1
	cannulaPrime = 0.9
)

// Prime makes a rewound pump ready again. A real one takes about a minute
// over it, and wrote the basal's start before the cannula's prime.
func (p *Pump) Prime() {
	p.lock()
	defer p.mu.Unlock()
	if !p.unprimed {
		return
	}
	now := p.now()
	p.unprimed, p.unloaded = false, false
	p.totals.Prime += tubingPrime + cannulaPrime
	p.draw(tubingPrime+cannulaPrime, now)
	p.record(always(primeEvent(0, tubingPrime, now)))
	p.recordSchedule(now)
	p.record(always(primeEvent(cannulaPrime, cannulaPrime, now)))
	p.note(fmt.Sprintf("primed with %g U", tubingPrime+cannulaPrime))
}

func errorName(code byte) string {
	switch code {
	case errAlarmActive:
		return "an alarm is active"
	case errCommandRefused:
		return "command refused"
	case errMaxSettingExceeded:
		return "max setting exceeded"
	case errPumpBusy:
		return "pump is busy"
	}
	return "unknown error"
}
