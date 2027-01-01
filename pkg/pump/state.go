package pump

import (
	"fmt"
	"strings"
	"time"
)

// Models are the pumps this can be, the ones MinimedKit knows
// (PumpModel.swift). The last two digits are the generation, which decides
// how doses and history are packed; the first says how big the reservoir
// is, which Loop does not ask the pump about.
var Models = []string{
	"508", "511", "711", "512", "712", "515", "715", "522", "722",
	"523", "723", "530", "730", "540", "740", "551", "751", "554", "754",
}

// KnownModel is whether model is one of Models.
func KnownModel(model string) bool {
	for _, m := range Models {
		if m == model {
			return true
		}
	}
	return false
}

// String is the name a silence goes by on the command line and in the API.
func (s Silence) String() string {
	switch s {
	case SilenceCommand:
		return "command"
	case SilenceArguments:
		return "arguments"
	case SilenceLost:
		return "lost"
	}
	return "none"
}

// ParseSilence is the inverse of String.
func ParseSilence(s string) (Silence, error) {
	switch strings.ToLower(s) {
	case "none", "":
		return SilenceNone, nil
	case "command":
		return SilenceCommand, nil
	case "arguments":
		return SilenceArguments, nil
	case "lost":
		return SilenceLost, nil
	}
	return SilenceNone, fmt.Errorf("%q is not none, command, arguments or lost", s)
}

// Event is something that happened at the pump, for the tester to read.
type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// maxEvents is how many of the latest events are kept.
const maxEvents = 50

// note records an event. The caller holds the lock.
func (p *Pump) note(text string) {
	p.events = append(p.events, Event{At: p.now(), Text: text})
	if len(p.events) > maxEvents {
		p.events = p.events[len(p.events)-maxEvents:]
	}
}

// State is the pump as a tester sees it.
type State struct {
	Serial    string  `json:"serial"`
	Model     string  `json:"model"`
	Reservoir float64 `json:"reservoir"`
	Battery   float64 `json:"battery"`
	Suspended bool    `json:"suspended"`
	Primed    bool    `json:"primed"`
	Message   bool    `json:"message"`
	// Screen is what is open on the pump: home, status, menu or message.
	Screen         string `json:"screen"`
	EmptyReservoir bool   `json:"emptyReservoir"` // the alarm is active

	// Silence is what happens to the next bolus: none, command, arguments
	// or lost. SilenceMeans says it in words.
	Silence      string `json:"silence"`
	SilenceMeans string `json:"silenceMeans"`

	// OutOfRange is whether the pump can hear the RileyLink at all.
	// OutageEnds is when a timed outage is over; without it the pump
	// stays out of range until it is brought back.
	OutOfRange bool       `json:"outOfRange"`
	OutageEnds *time.Time `json:"outageEnds,omitempty"`
	// Unheard is how many packets arrived while it was out of range.
	Unheard int `json:"unheard"`

	// LastAsked is when the phone last sent this pump anything, heard or
	// not: a stale time means Loop is not talking to the RileyLink.
	LastAsked *time.Time `json:"lastAsked,omitempty"`

	// Delivered is every bolus the pump took, including any Loop could
	// not confirm. It is also what history hands over.
	Delivered []Bolus `json:"delivered"`

	// BasalRate is in units an hour; TempBasalEnds is set during a temp basal.
	BasalRate     float64    `json:"basalRate"`
	TempBasalEnds *time.Time `json:"tempBasalEnds,omitempty"`
	// Totals is the insulin that has gone in, whatever Loop knows of it.
	Totals Totals `json:"totals"`

	Events []Event `json:"events"`

	Now time.Time `json:"now"`
}

// State is a snapshot of the pump.
func (p *Pump) State() State {
	p.lock()
	defer p.mu.Unlock()
	s := State{
		Serial:         fmt.Sprintf("%X", p.address[:]),
		Model:          p.model,
		Reservoir:      p.reservoir,
		Battery:        p.battery,
		Suspended:      p.suspended,
		Primed:         !p.unprimed,
		Message:        p.message,
		Screen:         p.open().String(),
		EmptyReservoir: p.alarm == alarmEmptyReservoir,
		Silence:        p.silence.String(),
		SilenceMeans:   silenceName(p.silence),
		OutOfRange:     p.unreachable(),
		Unheard:        p.unheard,
		Delivered:      append([]Bolus{}, p.delivered...),
		Events:         append([]Event{}, p.events...),
		BasalRate:      p.basalRate(p.now()),
		Totals:         p.totals,
		Now:            p.now(),
	}
	if p.temp != nil {
		t := p.temp.ends
		s.TempBasalEnds = &t
	}
	if !p.outageUntil.IsZero() {
		t := p.outageUntil
		s.OutageEnds = &t
	}
	if !p.lastAsked.IsZero() {
		t := p.lastAsked
		s.LastAsked = &t
	}
	return s
}
