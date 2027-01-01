package pump

import (
	"testing"
	"time"
)

// bolus runs both halves of a bolus and reports whether each was answered.
func bolus(t *testing.T, p *Pump, a [3]byte, units float64, scale int) (command, dose bool) {
	t.Helper()
	_, command = replyTo(t, p, short(a, MsgBolus))
	_, dose = replyTo(t, p, bolusArguments(a, units, scale))
	return command, dose
}

// Out of range the pump hears nothing, so unlike a silence it neither
// answers nor takes the dose, and it works again when it is back.
func TestOutOfRangeHearsNothing(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a})

	p.SetOutOfRange(true)
	if _, ok := replyTo(t, p, short(a, MsgGetPumpModel)); ok {
		t.Fatal("a pump out of range answered a read")
	}
	if command, dose := bolus(t, p, a, 1.5, 40); command || dose {
		t.Fatalf("a pump out of range answered a bolus: command %v, dose %v", command, dose)
	}
	if got := p.Delivered(); len(got) != 0 {
		t.Fatalf("a pump out of range took %v", got)
	}
	s := p.State()
	if !s.OutOfRange || s.Unheard != 3 || s.LastAsked == nil {
		t.Fatalf("state out of range: outOfRange %v, unheard %d, lastAsked %v", s.OutOfRange, s.Unheard, s.LastAsked)
	}

	p.SetOutOfRange(false)
	if command, dose := bolus(t, p, a, 1.5, 40); !command || !dose {
		t.Fatalf("back in range the bolus was not answered: command %v, dose %v", command, dose)
	}
	if got := p.Delivered(); len(got) != 1 || got[0].Units != 1.5 {
		t.Fatalf("back in range the pump took %v, expected one bolus of 1.5 U", got)
	}
}

// A timed outage ends by itself.
func TestTimedOutageEnds(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a})
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	p.SetClock(func() time.Time { return now })

	p.OutageFor(5 * time.Minute)
	now = now.Add(4*time.Minute + 59*time.Second)
	if _, ok := replyTo(t, p, short(a, MsgGetPumpModel)); ok {
		t.Fatal("the pump answered before the outage was over")
	}
	if s := p.State(); !s.OutOfRange || s.OutageEnds == nil {
		t.Fatalf("state during the outage: %+v", s)
	}
	now = now.Add(time.Second)
	if _, ok := replyTo(t, p, short(a, MsgGetPumpModel)); !ok {
		t.Fatal("the pump did not answer once the outage was over")
	}
	if s := p.State(); s.OutOfRange || s.OutageEnds != nil {
		t.Fatalf("state after the outage: outOfRange %v, ends %v", s.OutOfRange, s.OutageEnds)
	}

	// Bringing the pump back by hand ends a timed outage early.
	p.OutageFor(time.Hour)
	p.SetOutOfRange(false)
	if _, ok := replyTo(t, p, short(a, MsgGetPumpModel)); !ok {
		t.Fatal("the pump did not answer after being brought back")
	}
}

// Changing the model changes how the pump reads a dose and what it says
// it is, and a model MinimedKit does not know is refused.
func TestSetModel(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723"})

	if err := p.SetModel("999"); err == nil {
		t.Fatal("999 was taken as a pump model")
	}
	if err := p.SetModel("522"); err != nil {
		t.Fatal(err)
	}
	m, ok := replyTo(t, p, short(a, MsgGetPumpModel))
	if !ok || string(m.Body[2:5]) != "522" {
		t.Fatalf("the pump says it is %q", m.Body)
	}
	if got := p.InsulinBitPackingScale(); got != 10 {
		t.Fatalf("a 522 packs doses in %dths", got)
	}
	// A 522 dose is one byte of tenths.
	if command, dose := bolus(t, p, a, 2.5, 10); !command || !dose {
		t.Fatal("the 522 did not answer its bolus")
	}
	if got := p.Delivered(); len(got) != 1 || got[0].Units != 2.5 {
		t.Fatalf("the 522 took %v, expected 2.5 U", got)
	}
	for _, model := range Models {
		if err := p.SetModel(model); err != nil {
			t.Errorf("%s: %s", model, err)
		}
	}
}

// A model change drops a command the old model had half taken.
func TestSetModelDropsAHalfDoneCommand(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a})
	replyTo(t, p, short(a, MsgBolus))
	if err := p.SetModel("522"); err != nil {
		t.Fatal(err)
	}
	if _, ok := replyTo(t, p, bolusArguments(a, 1, 10)); ok {
		t.Fatal("the pump took a dose whose command an earlier model acked")
	}
	if got := p.Delivered(); len(got) != 0 {
		t.Fatalf("delivered %v", got)
	}
}

func TestSilenceNamesRoundTrip(t *testing.T) {
	for _, s := range []Silence{SilenceNone, SilenceCommand, SilenceArguments, SilenceLost} {
		got, err := ParseSilence(s.String())
		if err != nil || got != s {
			t.Errorf("%v round-trips to %v, %v", s, got, err)
		}
	}
	if _, err := ParseSilence("sometimes"); err == nil {
		t.Error(`"sometimes" was taken as a silence`)
	}
}

func TestStateAndLimits(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Reservoir: 100})
	p.Silence(SilenceArguments, MsgBolus)
	bolus(t, p, a, 1, 40)
	later := time.Now().Add(time.Minute)
	p.now = func() time.Time { return later }

	s := p.State()
	if s.Serial != "636781" || s.Model != "723" || s.Reservoir != 99 || s.Silence != "arguments" {
		t.Fatalf("state: %+v", s)
	}
	if len(s.Delivered) != 1 || len(s.Events) == 0 {
		t.Fatalf("an unheard bolus is missing from the state: %+v", s)
	}
	for _, bad := range []float64{-1, 301} {
		if p.SetReservoir(bad) == nil {
			t.Errorf("a reservoir of %g was accepted", bad)
		}
	}
	if p.SetBattery(3) == nil {
		t.Error("a 3 V battery was accepted")
	}
	// Only the latest events are kept.
	for i := 0; i < maxEvents*2; i++ {
		p.Suspend(i%2 == 0)
	}
	if n := len(p.State().Events); n != maxEvents {
		t.Fatalf("%d events kept, expected %d", n, maxEvents)
	}
}
