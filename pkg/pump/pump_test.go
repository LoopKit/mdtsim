package pump

import (
	"encoding/hex"
	"testing"

	"github.com/LoopKit/mdtsim/pkg/encoding"
)

func addr(t *testing.T, s string) [3]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 3 {
		t.Fatalf("bad address %q", s)
	}
	var a [3]byte
	copy(a[:], b)
	return a
}

// short builds the command half of a command, or a read: a one-byte body.
func short(a [3]byte, msgType byte) []byte {
	return Message{PacketType: PacketCarelink, Address: a, Type: msgType, Body: []byte{0}}.Packet()
}

// arguments builds the second half, with the body padded to 65 bytes as
// CarelinkLongMessageBody pads it.
func arguments(a [3]byte, msgType byte, body []byte) []byte {
	padded := make([]byte, bodyLong)
	copy(padded, body)
	return Message{PacketType: PacketCarelink, Address: a, Type: msgType, Body: padded}.Packet()
}

// bolusArguments packs a dose the way BolusCarelinkMessageBody does.
func bolusArguments(a [3]byte, units float64, scale int) []byte {
	strokes := int(units * float64(scale))
	if scale >= 40 {
		return arguments(a, MsgBolus, []byte{0x02, byte(strokes >> 8), byte(strokes)})
	}
	return arguments(a, MsgBolus, []byte{0x01, byte(strokes)})
}

func replyTo(t *testing.T, p *Pump, packet []byte) (Message, bool) {
	t.Helper()
	out := p.Receive(packet)
	if out == nil {
		return Message{}, false
	}
	m, ok := ParseMessage(out)
	if !ok {
		t.Fatalf("the pump sent a packet that is not a message: %x", out)
	}
	return m, true
}

// TestAckMatchesACapturedPacket checks the pump's acknowledgement against
// the one in MinimedKit's own test mock (MockPumpMessageSender.swift
// answers unknown messages with this captured ack from pump 636781), so
// the framing here is the framing Loop decodes.
func TestAckMatchesACapturedPacket(t *testing.T) {
	const captured = "a969a39966b1566555b235"
	raw, err := hex.DecodeString(captured)
	if err != nil {
		t.Fatal(err)
	}
	msg := encoding.DecodePacket(raw)
	if msg == nil {
		t.Fatal("the captured ack does not decode")
	}
	if got, want := hex.EncodeToString(msg), "a76367810600"; got != want {
		t.Fatalf("the captured ack is %s, expected %s", got, want)
	}

	p := New(Config{Address: addr(t, "636781")})
	if got := hex.EncodeToString(encoding.DecodePacket(p.ack())); got != "a76367810600" {
		t.Errorf("the pump's ack is %s", got)
	}
}

func TestReadsAndCommands(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})

	m, ok := replyTo(t, p, short(a, MsgGetPumpModel))
	if !ok || m.Type != MsgGetPumpModel {
		t.Fatalf("getPumpModel: %v %#x", ok, m.Type)
	}
	if got := string(m.Body[2:5]); got != "723" {
		t.Errorf("model reads as %q", got)
	}

	m, ok = replyTo(t, p, short(a, MsgReadPumpStatus))
	if !ok || m.Body[2] != 0 || m.Body[3] != 0 {
		t.Errorf("a pump doing nothing reads as bolusing=%d suspended=%d", m.Body[2], m.Body[3])
	}

	p.Suspend(true)
	m, _ = replyTo(t, p, short(a, MsgReadPumpStatus))
	if m.Body[3] != 1 {
		t.Error("a suspended pump does not read as suspended")
	}
	p.Suspend(false)

	// A command is acked, then its arguments are acked.
	if m, ok = replyTo(t, p, short(a, MsgBolus)); !ok || m.Type != MsgPumpAck {
		t.Fatalf("the bolus command was not acked: %v %#x", ok, m.Type)
	}
	if m, ok = replyTo(t, p, bolusArguments(a, 2.5, 40)); !ok || m.Type != MsgPumpAck {
		t.Fatalf("the bolus arguments were not acked: %v %#x", ok, m.Type)
	}
	if d := p.Delivered(); len(d) != 1 || d[0].Units != 2.5 {
		t.Errorf("delivered %v, expected one 2.5 U bolus", d)
	}
}

// A pump ignores another pump's traffic, which is what keeps Loop from
// acting on a stranger's pump.
func TestIgnoresAnotherAddress(t *testing.T) {
	p := New(Config{Address: addr(t, "636781")})
	if out := p.Receive(short(addr(t, "123456"), MsgGetPumpModel)); out != nil {
		t.Errorf("answered a message for another pump: %x", out)
	}
}

// TestSilenceArgumentsIsTheUncertainCase is the behaviour this simulator
// exists for. The pump acks the bolus command, takes the dose when the
// arguments arrive, and then says nothing -- so Loop cannot tell whether
// the insulin is running. MinimedKit reports that as
// PumpCommandError.arguments, which setNormalBolus turns into
// SetBolusError.uncertain.
func TestSilenceArgumentsIsTheUncertainCase(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	p.Silence(SilenceArguments, MsgBolus)

	if m, ok := replyTo(t, p, short(a, MsgBolus)); !ok || m.Type != MsgPumpAck {
		t.Fatal("the command half must still be acked, or the failure is certain instead")
	}
	if out := p.Receive(bolusArguments(a, 3.0, 40)); out != nil {
		t.Errorf("the pump answered the arguments: %x", out)
	}
	// The insulin went in regardless. This is exactly why the delivery is
	// uncertain rather than failed, and why Loop must not offer to repeat it.
	if d := p.Delivered(); len(d) != 1 || d[0].Units != 3.0 {
		t.Errorf("delivered %v, expected the 3 U to have been taken anyway", d)
	}
}

// TestSilenceLostIsUncertainWithNothingDelivered: to Loop this is the same
// as TestSilenceArgumentsIsTheUncertainCase -- the command half acked, the
// dose unanswered -- but the pump never had the dose. History then has no
// bolus in it, which is how a driver that trusts history learns to take the
// dose back out.
func TestSilenceLostIsUncertainWithNothingDelivered(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	p.Silence(SilenceLost, MsgBolus)

	if m, ok := replyTo(t, p, short(a, MsgBolus)); !ok || m.Type != MsgPumpAck {
		t.Fatal("the command half must still be acked, or the failure is certain instead")
	}
	// Loop repeats the arguments before it gives up; none of them arrive.
	for i := 0; i < 3; i++ {
		if out := p.Receive(bolusArguments(a, 3.0, 40)); out != nil {
			t.Errorf("the pump answered the arguments: %x", out)
		}
	}
	if d := p.Delivered(); len(d) != 0 {
		t.Errorf("delivered %v, expected nothing: the dose never reached the pump", d)
	}

	// Once it is answering again, the next bolus goes through normally.
	p.Silence(SilenceNone, MsgBolus)
	replyTo(t, p, short(a, MsgBolus))
	if m, ok := replyTo(t, p, bolusArguments(a, 1.0, 40)); !ok || m.Type != MsgPumpAck {
		t.Fatal("the pump did not ack a bolus after the silence was lifted")
	}
	if d := p.Delivered(); len(d) != 1 || d[0].Units != 1.0 {
		t.Errorf("delivered %v, expected only the 1 U sent after the silence", d)
	}
}

// TestSilenceCommandIsTheCertainCase: nothing answers the command half, so
// Loop never sends the dose and no insulin moves.
func TestSilenceCommandIsTheCertainCase(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	p.Silence(SilenceCommand, MsgBolus)

	if out := p.Receive(short(a, MsgBolus)); out != nil {
		t.Errorf("the pump answered the command: %x", out)
	}
	if d := p.Delivered(); len(d) != 0 {
		t.Errorf("delivered %v, expected nothing", d)
	}
}

// Arguments without the command that precedes them are not acted on.
func TestArgumentsWithoutTheCommand(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	if out := p.Receive(bolusArguments(a, 5, 40)); out != nil {
		t.Errorf("answered stray arguments: %x", out)
	}
	if d := p.Delivered(); len(d) != 0 {
		t.Errorf("delivered %v from stray arguments", d)
	}
}

// Doses are packed in 40ths of a unit from the x23 on and 10ths before.
func TestBolusPacking(t *testing.T) {
	for _, c := range []struct {
		model string
		scale int
		units float64
	}{
		{"723", 40, 2.5},
		{"723", 40, 0.025},
		{"522", 10, 2.5},
		{"522", 10, 0.1},
	} {
		a := addr(t, "636781")
		p := New(Config{Address: a, Model: c.model, Reservoir: 100})
		if got := p.InsulinBitPackingScale(); got != c.scale {
			t.Errorf("%s packs in %dths, expected %dths", c.model, got, c.scale)
		}
		p.Receive(short(a, MsgBolus))
		p.Receive(bolusArguments(a, c.units, c.scale))
		d := p.Delivered()
		if len(d) != 1 || d[0].Units != c.units {
			t.Errorf("%s: delivered %v, expected %g U", c.model, d, c.units)
		}
	}
}

// A packet that is not a message gets no answer, as a real pump gives none.
func TestRejectsRubbish(t *testing.T) {
	p := New(Config{Address: addr(t, "636781")})
	for _, s := range []string{"", "00", "0102030405", "ffffffffffffffff"} {
		b, _ := hex.DecodeString(s)
		if out := p.Receive(b); out != nil {
			t.Errorf("answered %q with %x", s, out)
		}
	}
}
