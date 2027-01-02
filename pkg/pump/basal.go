package pump

import (
	"fmt"
	"math"
	"time"
)

// What basal insulin does to the reservoir and the history.
//
// Seen on a real 523 (SN 788161) on 2026-12-31 and 2027-01-01, unless it says
// otherwise:
//   - It carries out a temp basal without acknowledging it. Loop finds out
//     by reading it back. A 522 (SN 588088) does the same.
//   - It refuses one while suspended, as the 522 does, during a bolus and
//     during an alarm.
//   - A temp basal goes on after a suspend and resume, on the 522 too. Its
//     time runs on while suspended, and the resume records no scheduled basal.
//   - Basal goes on during a bolus.
//   - The records it writes, and their order.
//
// From a real 551's page in MinimedKit's tests: a temp basal that runs out
// writes the start of the scheduled basal, at the second it ends. In LoopKit's
// testReconcilingBasalProfileStartBeforeResume, one that runs out while the
// pump is suspended writes it at the resume instead.
//
// Guesses:
//   - Basal goes in one pulse at a time, each when its insulin is due, and a
//     change of rate keeps the part of a pulse that was due.
//   - A schedule change during a temp basal is not recorded.
//   - An x22 refuses a temp basal during a bolus or an alarm as the 523 does.

type basalSegment struct {
	start time.Duration // from midnight
	rate  float64
}

type tempBasal struct {
	rate float64
	ends time.Time
}

// Totals is the insulin that has left the reservoir, by what it was for.
type Totals struct {
	Bolus float64 `json:"bolus"`
	Basal float64 `json:"basal"`
	Prime float64 `json:"prime"`
}

func pulse(model string) float64 {
	if generation(model) >= 23 {
		return 0.025
	}
	return 0.05
}

// decodeSchedule reads BasalSchedule.rawValue: three bytes for each segment,
// the rate in 40ths of a unit an hour and the start in half hours.
func decodeSchedule(raw []byte) []basalSegment {
	var out []basalSegment
	for i := 0; i+3 <= len(raw); i += 3 {
		start := time.Duration(raw[i+2]) * 30 * time.Minute
		if start >= 24*time.Hour || (len(out) > 0 && start <= out[len(out)-1].start) {
			break
		}
		out = append(out, basalSegment{start, float64(int(raw[i])|int(raw[i+1])<<8) / 40})
	}
	return out
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// scheduled is the segment in force at t, or -1 without a schedule.
func (p *Pump) scheduled(t time.Time) int {
	in := -1
	for i, s := range p.schedule {
		if s.start <= t.Sub(midnight(t)) {
			in = i
		}
	}
	return in
}

// nextSegment is when the schedule next changes.
func (p *Pump) nextSegment(t time.Time) time.Time {
	for _, s := range p.schedule {
		if at := midnight(t).Add(s.start); at.After(t) {
			return at
		}
	}
	return midnight(t).AddDate(0, 0, 1)
}

func (p *Pump) basalRunning() bool { return !p.suspended && p.alarm == 0 && !p.unprimed }

// basalRate is the rate being delivered at t.
func (p *Pump) basalRate(t time.Time) float64 {
	switch i := p.scheduled(t); {
	case !p.basalRunning():
		return 0
	case p.temp != nil:
		return p.temp.rate
	case i >= 0:
		return p.schedule[i].rate
	}
	return 0
}

// advance delivers everything due since it was last called, stopping wherever
// something changes. The caller holds the lock.
func (p *Pump) advance() {
	now := p.now()
	if p.clock.IsZero() || now.Before(p.clock) {
		p.clock = now
	}
	for p.clock.Before(now) {
		next := now
		stop := func(t time.Time) {
			if t.After(p.clock) && t.Before(next) {
				next = t
			}
		}
		segment := p.nextSegment(p.clock)
		stop(segment)
		stop(p.bolusUntil)
		if p.temp != nil {
			stop(p.temp.ends)
		}

		p.deliverBasal(p.basalRate(p.clock)*next.Sub(p.clock).Hours(), next)
		p.clock = next
		if p.bolusOpen {
			p.deliverBolus(next)
		}
		switch {
		case p.temp != nil && !next.Before(p.temp.ends):
			p.temp = nil
			p.note("the temp basal ran out")
			if p.basalRunning() {
				p.recordSchedule(next)
			}
		case p.temp == nil && p.basalRunning() && next.Equal(segment):
			p.recordSchedule(next)
		}
	}
}

func (p *Pump) deliverBasal(units float64, at time.Time) {
	p.basalDue += units
	size := pulse(p.model)
	if n := math.Floor(p.basalDue/size + 1e-6); n > 0 {
		p.basalDue = max(0, p.basalDue-n*size)
		p.totals.Basal += n * size
		p.draw(n*size, at)
	}
}

// deliverBolus brings the running bolus up to date, and records it once it
// is all in.
func (p *Pump) deliverBolus(at time.Time) {
	b := &p.delivered[len(p.delivered)-1]
	over := !at.Before(p.bolusUntil)
	in := b.Units
	if !over {
		in = deliveredAfter(at.Sub(b.At), b.Programmed, p.model)
	}
	if more := in - p.drawn; more > 1e-9 {
		p.drawn = in
		p.totals.Bolus += more
		p.draw(more, at)
	}
	if over {
		p.closeBolus()
	}
}

func (p *Pump) closeBolus() {
	b := p.delivered[len(p.delivered)-1]
	p.bolusOpen = false
	p.record(func(model string) []byte { return bolusEvent(b.Programmed, b.Units, b.At, model) })
}

// changeTempBasal carries out ChangeTempBasalCarelinkMessageBody. Zero half
// hours cancels.
func (p *Pump) changeTempBasal(body []byte) []byte {
	if len(body) < 4 {
		return nil
	}
	if code := p.tempRefusal(); code != 0 {
		p.note("refused a temp basal: " + errorName(code))
		return p.errorResponse(code)
	}
	p.startTempBasal(int(body[1])<<8|int(body[2]), body[3], remoteStamp(p.now()))
	return nil
}

// SetTempBasal sets a temp basal with the pump's own buttons, in steps of
// half an hour, or cancels one with a length of zero.
func (p *Pump) SetTempBasal(rate float64, length time.Duration) error {
	halfHours := length / (30 * time.Minute)
	if rate < 0 || rate > 35 || length%(30*time.Minute) != 0 || halfHours < 0 || halfHours > 48 {
		return fmt.Errorf("a temp basal is 0 to 35 U/h in half hours up to 24 h, not %g U/h for %s", rate, length)
	}
	p.lock()
	defer p.mu.Unlock()
	if code := p.tempRefusal(); code != 0 {
		return fmt.Errorf("no temp basal now: %s", errorName(code))
	}
	p.startTempBasal(int(rate*40+0.5), byte(halfHours), encodeTimestamp(p.now()))
	return nil
}

func (p *Pump) startTempBasal(strokes int, halfHours byte, stamp []byte) {
	now := p.now()
	p.record(always(append(append([]byte{evTempBasal, byte(strokes)}, stamp...), byte(strokes>>8))))
	p.record(always(append([]byte{evTempBasalDuration, halfHours}, stamp...)))
	if halfHours == 0 {
		p.temp = nil
		p.note("the temp basal was cancelled")
		p.recordSchedule(now)
	} else {
		length := time.Duration(halfHours) * 30 * time.Minute
		p.temp = &tempBasal{float64(strokes) / 40, now.Add(length)}
		p.note(fmt.Sprintf("temp basal of %g U/h for %s", p.temp.rate, length))
	}
}

func (p *Pump) tempRefusal() byte {
	switch {
	case p.alarm != 0:
		return errAlarmActive
	case p.suspended, p.unprimed:
		return errCommandRefused
	case p.bolusing():
		return errPumpBusy
	}
	return 0
}

// tempBasalBody answers ReadTempBasal: the rate in 40ths of a unit an hour
// and the minutes left, rounded up.
func (p *Pump) tempBasalBody() []byte {
	body := make([]byte, 7)
	body[0] = 6
	if p.temp != nil {
		strokes := int(p.temp.rate*40 + 0.5)
		left := int(math.Ceil(p.temp.ends.Sub(p.now()).Minutes()))
		body[3], body[4] = byte(strokes>>8), byte(strokes)
		body[5], body[6] = byte(left>>8), byte(left)
	}
	return body
}

// scheduleFrame takes one frame of the basal schedule and reports whether it
// was the last.
func (p *Pump) scheduleFrame(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if body[0]&0x7f == 1 {
		p.scheduleRaw = nil
	}
	p.scheduleRaw = append(p.scheduleRaw, body[1:]...)
	if body[0]&0x80 == 0 {
		return false
	}
	p.schedule = decodeSchedule(p.scheduleRaw)
	p.note(fmt.Sprintf("basal schedule written by Loop: %d segments, now %g U/h", len(p.schedule), p.basalRate(p.now())))
	return true
}
