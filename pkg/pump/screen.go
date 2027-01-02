package pump

import (
	"math"
	"time"
)

// What is open on the pump's screen and what that does to a suspend or a
// resume, as seen on a real 523 on 2026-12-31 and 2027-01-01. Other models
// have not been checked.

type screen int

const (
	screenHome    screen = iota // home, or the normal bolus screen
	screenStatus                // opened by ESC from home
	screenMenu                  // opened by ACT
	screenMessage               // a message, such as low reservoir
)

func (s screen) String() string {
	return [...]string{"home", "status", "menu", "message"}[s]
}

// Buttons (ButtonPressCarelinkMessageBody.swift).
const (
	ButtonESC = 1
	ButtonACT = 2
)

const (
	// messageTimeout is how long a message stays on the screen after the
	// last button press. It still waits to be cleared after that.
	messageTimeout = 30 * time.Second
	// maxMenuDepth is as deep as the menus go here.
	maxMenuDepth = 4
)

// open is what is on the screen now.
func (p *Pump) open() screen {
	if p.screen == screenMessage && p.now().Sub(p.lastPress) >= messageTimeout {
		p.screen = screenHome
	}
	return p.screen
}

func (p *Pump) show(s screen) {
	p.screen, p.menuDepth, p.escPressed, p.lastPress = s, 0, false, p.now()
}

// Press presses a button on the pump.
func (p *Pump) Press(button byte) {
	p.lock()
	defer p.mu.Unlock()
	p.press(button)
}

func (p *Pump) press(button byte) {
	now := p.open()
	p.lastPress = p.now()
	switch button {
	case ButtonESC:
		switch {
		case now == screenMessage:
			p.escPressed = true // the message says "ESC, ACT to clear"
		case now == screenHome && p.message:
			p.show(screenMessage)
		case now == screenHome:
			p.show(screenStatus)
		case now == screenMenu && p.menuDepth > 1:
			p.menuDepth--
		default:
			p.show(screenHome)
		}
		p.note("ESC pressed; the screen shows: " + p.screen.String())
	case ButtonACT:
		switch {
		case now == screenMessage && p.escPressed:
			p.message = false
			p.show(screenHome)
		case now == screenMessage:
		case now == screenMenu:
			p.menuDepth = min(p.menuDepth+1, maxMenuDepth)
		default:
			p.show(screenMenu)
			p.menuDepth = 1
		}
		p.note("ACT pressed; the screen shows: " + p.screen.String())
	}
}

// SetMessage puts up a message such as low reservoir, or clears it. During a
// bolus it waits behind the bolus screen until ESC is pressed.
func (p *Pump) SetMessage(waiting bool) {
	p.lock()
	defer p.mu.Unlock()
	p.setMessage(waiting)
}

func (p *Pump) setMessage(waiting bool) {
	p.message = waiting
	if waiting {
		if !p.bolusing() {
			p.show(screenMessage)
		}
		p.note("a message waits to be cleared")
		return
	}
	if p.screen == screenMessage {
		p.show(screenHome)
	}
	p.note("the message was cleared")
}

// lowReservoirLevels are where the 523 put up a low reservoir message.
var lowReservoirLevels = []float64{20, 10, 0}

// draw takes insulin from the reservoir.
func (p *Pump) draw(units float64, at time.Time) {
	before := p.reservoir
	p.reservoir = max(0, math.Round((before-units)*1e6)/1e6)
	for _, level := range lowReservoirLevels {
		level += 0.01 // doses such as 0.1 are not exact in binary
		if before > level && p.reservoir <= level {
			p.setMessage(true)
			left := byte(p.reservoir*10 + 0.5)
			p.record(always(append([]byte{evLowReservoir, left}, encodeTimestamp(at)...)))
		}
	}
}

// setSuspended stops or restarts delivery and writes it down.
func (p *Pump) setSuspended(suspend, byRadio bool) {
	if suspend {
		p.stopBolus()
	}
	was := p.suspended
	p.suspended = suspend
	p.recordSuspend(suspend, byRadio)
	if was && !suspend && p.temp == nil {
		p.recordSchedule(p.now())
	}
}

// suspendResume answers a suspend or a resume. With a screen open the pump
// refuses to suspend, and acknowledges a resume but stays suspended.
func (p *Pump) suspendResume(suspend bool) []byte {
	if p.alarm != 0 {
		p.note("refused to suspend or resume: an alarm is active")
		return p.errorResponse(errAlarmActive)
	}
	if s := p.open(); s != screenHome {
		if suspend {
			p.note("refused to suspend: the screen shows: " + s.String())
			return p.errorResponse(errPumpBusy)
		}
		p.note("acknowledged a resume without acting on it: the screen shows: " + s.String())
		p.recordSuspend(false, true)
		return p.ack()
	}
	p.setSuspended(suspend, true)
	if suspend {
		p.note("suspended by Loop")
	} else {
		p.note("resumed by Loop")
	}
	return p.ack()
}

// alarmEmptyReservoir is the alarm's code, in history and in message 0x75.
const alarmEmptyReservoir = 0x3e

// SetEmptyReservoir raises the alarm the pump gives when it cannot push any
// further, or clears it. It stops delivery; once cleared, the pump still has
// to be rewound and primed before it takes a dose.
func (p *Pump) SetEmptyReservoir(alarm bool) {
	p.lock()
	defer p.mu.Unlock()
	if alarm == (p.alarm != 0) {
		return
	}
	now := p.now()
	p.suspended = alarm
	if !alarm {
		p.record(always(append([]byte{evClearAlarm, p.alarm}, encodeTimestamp(now)...)))
		p.alarm = 0
		p.note("the empty reservoir alarm was cleared")
		return
	}
	p.stopBolus()
	p.alarm, p.reservoir, p.unprimed, p.unloaded = alarmEmptyReservoir, 0, true, true
	p.temp = nil
	p.record(always(append([]byte{evAlarm, p.alarm, 0x03, 0x33}, encodeTimestamp(now)...)))
	p.note("empty reservoir alarm")
}

// errorStatusBody answers message 0x75, which carries the active alarm.
func (p *Pump) errorStatusBody() []byte {
	return []byte{0x01, p.alarm}
}
