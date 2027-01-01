package pump

import (
	"bytes"
	"testing"
	"time"
)

// dosePump is a pump with a clock the test moves.
func dosePump(t *testing.T, reservoir float64) (p *Pump, a [3]byte, wait func(time.Duration)) {
	a = addr(t, "636781")
	p = New(Config{Address: a, Model: "523", Reservoir: 100})
	if err := p.SetReservoir(reservoir); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 31, 11, 0, 0, 0, time.UTC)
	p.SetClock(func() time.Time { return now })
	return p, a, func(d time.Duration) { now = now.Add(d) }
}

// expect sends a dose and checks the answer: 0 for an acknowledgement, or
// the error code.
func expect(t *testing.T, p *Pump, a [3]byte, units float64, code byte) {
	t.Helper()
	m, ok := replyTo(t, p, bolusArguments(a, units, 40))
	switch {
	case !ok:
		t.Fatalf("%g U was not answered", units)
	case code == 0 && m.Type != MsgPumpAck:
		t.Fatalf("%g U was answered with %#x %x, expected an ack", units, m.Type, m.Body[:1])
	case code != 0 && (m.Type != MsgErrorResponse || m.Body[0] != code):
		t.Fatalf("%g U was answered with %#x %x, expected error %#x", units, m.Type, m.Body[:1], code)
	}
}

func expectDelivered(t *testing.T, p *Pump, n int) {
	t.Helper()
	if d := p.Delivered(); len(d) != n {
		t.Fatalf("delivered %v, expected %d", d, n)
	}
}

func TestARepeatDuringABolusIsRefused(t *testing.T) {
	p, a, wait := dosePump(t, 100)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.5, 0)
	wait(800 * time.Millisecond)
	expect(t, p, a, 0.5, errPumpBusy)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, errPumpBusy)
	expectDelivered(t, p, 1)
}

// The dangerous one: once the bolus is over, a repeat is a second bolus.
func TestARepeatAfterABolusIsDeliveredAgain(t *testing.T) {
	for _, c := range []struct {
		units float64
		gap   time.Duration
	}{{0.1, 10 * time.Second}, {0.025, 800 * time.Millisecond}} {
		p, a, wait := dosePump(t, 100)
		p.Receive(short(a, MsgBolus))
		expect(t, p, a, c.units, 0)
		wait(c.gap)
		expect(t, p, a, c.units, 0)
		expectDelivered(t, p, 2)
	}
}

func TestAnotherMessageClosesTheBolusCommand(t *testing.T) {
	p, a, wait := dosePump(t, 100)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, 0)
	wait(10 * time.Second)
	p.Receive(short(a, MsgReadPumpStatus))
	if out := p.Receive(bolusArguments(a, 0.1, 40)); out != nil {
		t.Errorf("a repeat after a status read was answered: %x", out)
	}
	expectDelivered(t, p, 1)
}

func TestADoseOverTheMaximumIsRefused(t *testing.T) {
	p, a, _ := dosePump(t, 100)
	p.Receive(short(a, MsgSetMaxBolus))
	p.Receive(arguments(a, MsgSetMaxBolus, []byte{2, 0, 10})) // 1 U, as Loop sent it to the 523
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 2, errMaxSettingExceeded)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 1, 0)
	expectDelivered(t, p, 1)
}

func TestAnUnprimedPumpRefuses(t *testing.T) {
	p, a, _ := dosePump(t, 176)
	p.Rewind()
	if m, _ := replyTo(t, p, short(a, MsgReadPumpStatus)); m.Body[1] != 1 {
		t.Errorf("a rewound pump reads %d, expected 1", m.Body[1])
	}
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, errCommandRefused)
	expectDelivered(t, p, 0)

	p.Prime()
	if m, _ := replyTo(t, p, short(a, MsgReadPumpStatus)); m.Body[1] != 3 {
		t.Errorf("a primed pump reads %d, expected 3", m.Body[1])
	}
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, 0)
}

func TestAPumpReadingZeroStillDelivers(t *testing.T) {
	p, a, _ := dosePump(t, 0)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.3, 0)
	expectDelivered(t, p, 1)
	if got := p.State().Reservoir; got != 0 {
		t.Errorf("the reservoir reads %g U, expected 0", got)
	}
}

func TestAWaitingMessageBlocksSuspendOnly(t *testing.T) {
	p, a, _ := dosePump(t, 0)
	suspend := func() Message {
		p.Receive(short(a, MsgSuspendResume))
		m, _ := replyTo(t, p, arguments(a, MsgSuspendResume, []byte{1, 1}))
		return m
	}
	p.SetMessage(true)
	if m := suspend(); m.Type != MsgErrorResponse || m.Body[0] != errPumpBusy || p.State().Suspended {
		t.Errorf("suspend was answered with %#x %x", m.Type, m.Body[:1])
	}
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, 0)

	p.SetMessage(false)
	if m := suspend(); m.Type != MsgPumpAck || !p.State().Suspended {
		t.Error("the pump did not suspend once the message was cleared")
	}
}

// The replies a 523 gave at 54.2 U and a 522 at 32.5 U.
func TestReservoirMatchesARealReply(t *testing.T) {
	if got := reservoirBody(54.2, "523"); !bytes.Equal(got, []byte{4, 0, 0, 0x08, 0x78}) {
		t.Errorf("54.2 U is sent as %x", got)
	}
	if got := reservoirBody(32.5, "522"); !bytes.Equal(got, []byte{2, 0x01, 0x45}) {
		t.Errorf("32.5 U is sent as %x", got)
	}
}

// The times are those of MinimedKit's PumpModel.bolusDeliveryTime. The
// simulator is up to a stroke quicker, as its first one is immediate.
func TestBolusSpeed(t *testing.T) {
	for _, c := range []struct {
		model string
		units float64
		want  time.Duration
	}{
		{"522", 0.5, 20 * time.Second},
		{"522", 10, 400 * time.Second},
		{"523", 0.5, 40 * time.Second},
		{"523", 2, 80 * time.Second},
		{"523", 7.5, 300 * time.Second},
		{"523", 10, 300 * time.Second},
		{"523", 25, 300 * time.Second},
	} {
		got := bolusDuration(c.units, c.model)
		if got > c.want || got < c.want-2*time.Second {
			t.Errorf("%g U takes a %s %s, expected about %s", c.units, c.model, got, c.want)
		}
		if in := deliveredAfter(got, c.units, c.model); in < c.units-0.051 || in > c.units {
			t.Errorf("a %s has given %g of %g U at the end", c.model, in, c.units)
		}
	}
	// 10 U starts at double speed, until the extra 2.5 U is in.
	if in := deliveredAfter(time.Minute, 10, "523"); in != 3 {
		t.Errorf("a 523 has given %g of 10 U after a minute, expected 3", in)
	}
}

func TestASuspendedPumpTakesADose(t *testing.T) {
	p, a, _ := dosePump(t, 100)
	p.Suspend(true)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, 0)
	m, _ := replyTo(t, p, short(a, MsgReadPumpStatus))
	if m.Body[2] != 1 || m.Body[3] != 1 {
		t.Errorf("reads bolusing=%d suspended=%d, expected both", m.Body[2], m.Body[3])
	}
}

func TestABolusIsRecordedOnceItIsAllIn(t *testing.T) {
	p, a, wait := dosePump(t, 100)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.5, 0)
	wait(20 * time.Second)
	p.Tick()
	if page, _ := p.historyPage(0); page[0] != 0 {
		t.Error("a bolus still going is already in history")
	}
	wait(20 * time.Second)
	p.Tick()
	if page, _ := p.historyPage(0); page[0] != evBolusNormal {
		t.Error("a finished bolus is not in history")
	}
}
