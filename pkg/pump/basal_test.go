package pump

import (
	"encoding/hex"
	"math"
	"strings"
	"testing"
	"time"
)

// basalPump has a clock the test moves, and the schedule given as pairs of
// start hour and rate, written the way Loop writes it.
func basalPump(t *testing.T, model string, at time.Time, schedule ...float64) (p *Pump, a [3]byte, set func(time.Time)) {
	t.Helper()
	a = addr(t, "636781")
	p = New(Config{Address: a, Model: model, Reservoir: 100})
	now := at
	p.SetClock(func() time.Time { return now })

	raw := make([]byte, 192)
	for i := 0; i < len(schedule); i += 2 {
		strokes := int(schedule[i+1]*40 + 0.5)
		copy(raw[i/2*3:], []byte{byte(strokes), byte(strokes >> 8), byte(schedule[i] * 2)})
	}
	p.Receive(short(a, MsgSetBasalProfileStandard))
	for frame := 0; frame < 3; frame++ {
		number := byte(frame + 1)
		if frame == 2 {
			number |= 0x80
		}
		expectAck(t, mustReply(t, p, arguments(a, MsgSetBasalProfileStandard, append([]byte{number}, raw[frame*64:(frame+1)*64]...))))
	}
	return p, a, func(to time.Time) { now = to; p.Tick() }
}

func mustReply(t *testing.T, p *Pump, packet []byte) Message {
	t.Helper()
	m, ok := replyTo(t, p, packet)
	if !ok {
		t.Fatal("no answer")
	}
	return m
}

// setTemp sends a temp basal and returns the error code, 0 for an
// acknowledgement, or -1 for silence.
func setTemp(t *testing.T, p *Pump, a [3]byte, rate float64, halfHours byte) int {
	t.Helper()
	expectAck(t, mustReply(t, p, short(a, MsgChangeTempBasal)))
	strokes := int(rate*40 + 0.5)
	m, ok := replyTo(t, p, arguments(a, MsgChangeTempBasal, []byte{3, byte(strokes >> 8), byte(strokes), halfHours}))
	switch {
	case !ok:
		return -1
	case m.Type == MsgErrorResponse:
		return int(m.Body[0])
	}
	return 0
}

func expectHistory(t *testing.T, p *Pump, want ...string) {
	t.Helper()
	var got []string
	for _, r := range p.history {
		got = append(got, hex.EncodeToString(r(p.model)))
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("history:\n%s\nexpected:\n%s", g, w)
	}
}

func expectUnits(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s: %g U, expected %g", what, got, want)
	}
}

// The records are the real 523's, from 2026-12-31. Its clock was in 2007.
func TestTempBasalAndSuspendAreRecordedAsA523DoesIt(t *testing.T) {
	at := time.Date(2007, time.January, 1, 1, 18, 26, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1.2)
	if got := setTemp(t, p, a, 0.5, 1); got != -1 {
		t.Errorf("a temp basal was answered with %#x; a 523 says nothing", got)
	}
	set(at.Add(4 * time.Second))
	setTemp(t, p, a, 0, 0)
	set(at.Add(15 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	set(at.Add(17 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	expectHistory(t, p,
		"33141a5201410700", "16011a52014107",
		"33001e5201410700", "16001e52014107", "7b001e52010107003000",
		"1e012952014107",
		"1f202b52014107", "7b002b52010107003000")
}

// The records are the real pumps', from 2027-01-01.
func TestATempBasalGoesOnAfterASuspend(t *testing.T) {
	at := time.Date(2007, time.January, 2, 13, 10, 20, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1.2)
	setTemp(t, p, a, 2, 1)
	set(at.Add(71 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	set(at.Add(212 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	if got := p.State().BasalRate; got != 2 {
		t.Errorf("after the resume the basal rate is %g", got)
	}
	set(at.Add(277 * time.Second))
	setTemp(t, p, a, 0, 0)
	expectHistory(t, p,
		"3350144a0d420700", "1601144a0d4207",
		"1e011f4b0d4207", "1f20344d0d4207",
		"3300394e0d420700", "1600394e0d4207", "7b00394e0d0207003000")

	at = time.Date(2005, time.January, 1, 12, 59, 31, 0, time.UTC)
	p, a, set = basalPump(t, "522", at, 0, 1.2)
	if got := setTemp(t, p, a, 2, 1); got != -1 {
		t.Errorf("a temp basal was answered with %#x; a 522 says nothing", got)
	}
	set(at.Add(23 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	set(at.Add(105 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	expectHistory(t, p,
		"33501f7b0c410500", "16011f7b0c4105",
		"1e00367b0c4105", "1f0010410d4105")
}

func TestATempBasalRunsOutWhileSuspended(t *testing.T) {
	at := time.Date(2027, time.January, 1, 10, 0, 0, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1)
	setTemp(t, p, a, 2, 1)
	set(at.Add(15 * time.Minute))
	p.Suspend(true)
	before := len(p.history)
	set(at.Add(40 * time.Minute))
	if got := len(p.history) - before; got != 0 {
		t.Errorf("%d records written while suspended", got)
	}
	p.Suspend(false)
	if got := p.history[len(p.history)-1](p.model); got[0] != evBasalStart {
		t.Errorf("the resume ends with %x", got)
	}
	expectUnits(t, "delivered", p.State().Totals.Basal, 0.5)
}

// The records are the real 523's, but for the time: it took a minute.
func TestRewindAndPrimeAreRecorded(t *testing.T) {
	at := time.Date(2007, time.January, 2, 4, 5, 24, 0, time.UTC)
	p, _, _ := basalPump(t, "523", at, 0, 1.2)
	p.Rewind()
	p.Prime()
	expectHistory(t, p,
		"21001845040207",
		"03000000151845240207", "7b001845040207003000", "03000900091845040207")
	s := p.State()
	expectUnits(t, "primed", s.Totals.Prime, 3)
	expectUnits(t, "left", s.Reservoir, 97)
}

func TestTempBasalIsReadBack(t *testing.T) {
	at := time.Date(2027, time.January, 1, 10, 0, 0, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1)
	read := func() string {
		return hex.EncodeToString(mustReply(t, p, short(a, MsgReadTempBasal)).Body[:7])
	}
	if got := read(); got != "06000000000000" {
		t.Errorf("without a temp basal it reads %s", got)
	}
	setTemp(t, p, a, 3, 1)
	set(at.Add(10 * time.Second))
	if got := read(); got != "0600000078001e" {
		t.Errorf("reads %s", got)
	}
	set(at.Add(6*time.Minute + 30*time.Second))
	if got := read(); got != "06000000780018" {
		t.Errorf("with 23.5 minutes left it reads %s", got)
	}
}

func TestTempBasalRefusals(t *testing.T) {
	at := time.Date(2027, time.January, 1, 10, 0, 0, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 1, 0)
	if got := setTemp(t, p, a, 2, 1); got != errPumpBusy {
		t.Errorf("during a bolus: %#x", got)
	}
	set(at.Add(time.Minute))
	p.Suspend(true)
	if got := setTemp(t, p, a, 2, 1); got != errCommandRefused {
		t.Errorf("suspended: %#x", got)
	}
	p.SetEmptyReservoir(true)
	if got := setTemp(t, p, a, 2, 1); got != errAlarmActive {
		t.Errorf("during an alarm: %#x", got)
	}
}

func TestInsulinAddsUp(t *testing.T) {
	at := time.Date(2027, time.January, 1, 22, 0, 0, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 0.5, 23, 2)
	set(at.Add(90 * time.Minute)) // 1 h at 0.5, then 30 min at 2
	expectUnits(t, "scheduled basal", p.State().Totals.Basal, 1.5)

	setTemp(t, p, a, 3, 1) // runs out at midnight, unheard
	p.SetOutOfRange(true)
	set(at.Add(3 * time.Hour)) // 1.5 from the temp basal, then 1 h at 0.5
	p.SetOutOfRange(false)
	expectUnits(t, "after a temp basal", p.State().Totals.Basal, 3.5)

	p.Suspend(true)
	set(at.Add(4 * time.Hour))
	expectUnits(t, "after a suspend", p.State().Totals.Basal, 3.5)
	p.Suspend(false)

	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 4, 0)
	set(at.Add(4*time.Hour + time.Minute))
	expectUnits(t, "a minute into a bolus", p.State().Totals.Bolus, 1.5)
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	set(at.Add(5 * time.Hour))

	s := p.State()
	expectUnits(t, "left", s.Reservoir, 100-s.Totals.Basal-s.Totals.Bolus)
	expectUnits(t, "the stopped bolus", s.Totals.Bolus, 1.5)
}

// The end of a temp basal is that of a real 551, whose page is in
// MinimedKit's HistoryPageTests.testTempBasalDecoding, like the temp basal
// itself, which was set at the pump.
func TestATempBasalRunsOutIntoTheSchedule(t *testing.T) {
	at := time.Date(2016, time.April, 18, 13, 0, 20, 0, time.UTC)
	p, _, set := basalPump(t, "551", at, 0, 1, 12, 0.25, 16, 0.35)
	if err := p.SetTempBasal(0.2, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	set(at.Add(4 * time.Hour))
	expectHistory(t, p,
		"330854000d121000", "160154000d1210",
		"7b01541e0d1210180a00",
		"7b024000101210200e00")
}

func TestHistoryGoesOnToAnotherPage(t *testing.T) {
	at := time.Date(2027, time.January, 1, 10, 0, 0, 0, time.UTC)
	p, a, set := basalPump(t, "523", at, 0, 1)
	for i := 0; i < 100; i++ { // 1500 bytes
		set(at.Add(time.Duration(i) * time.Minute))
		setTemp(t, p, a, float64(i)/40, 1)
	}
	first, _ := p.historyPage(1)
	last, ok := p.historyPage(0)
	if !ok || first[0] != evTempBasal || first[1] != 0 {
		t.Errorf("page 1 starts %x", first[:8])
	}
	if last[0] != evTempBasal || last[1] != 68 {
		t.Errorf("page 0 starts %x", last[:8])
	}
	if _, ok := p.historyPage(2); ok {
		t.Error("there is a third page")
	}
}

func TestAnX22RecordsNoScheduledBasal(t *testing.T) {
	at := time.Date(2005, time.January, 1, 0, 21, 37, 0, time.UTC)
	p, a, set := basalPump(t, "522", at, 0, 1)
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	set(at.Add(4 * time.Second))
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	expectHistory(t, p, "1e002555004105", "1f002955004105") // a real 522's
}
