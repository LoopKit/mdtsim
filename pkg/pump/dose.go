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
// A suspended pump takes it.
func (p *Pump) refusal(units float64) byte {
	switch {
	case p.reservoir <= 0:
		// The 523 read 0 U and had not been primed since its battery
		// change; which of the two it objected to is not known.
		return errCommandRefused
	case p.bolusing():
		return errBolusInProgress
	case units > p.maxBolus:
		return errMaxSettingExceeded
	}
	return 0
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
