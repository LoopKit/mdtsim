package pump

import (
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/LoopKit/mdtsim/pkg/encoding"
	"github.com/LoopKit/mdtsim/pkg/rileylink"
)

// These drive the pump through the simulated RileyLink firmware, the way
// Loop does: the phone writes a SendAndListen to the data characteristic
// and reads back either the pump's packet or a receive timeout. It is the
// timeout, at the right moment, that Loop turns into an uncertain bolus.

const (
	codeRxTimeout = 0xAA
	codeSuccess   = 0xDD
)

// sendAndListen builds the command the phone writes: sendChannel,
// repeatCount, delay, listenChannel, timeoutMS, retryCount,
// preambleExtension, then the packet (RileyLinkBLEKit/Command.swift).
func sendAndListen(packet []byte, timeoutMS uint32) []byte {
	p := make([]byte, 0, 12+len(packet))
	p = append(p, 0)    // send channel
	p = append(p, 0)    // repeat count
	p = append(p, 0, 0) // delay
	p = append(p, 0)    // listen channel
	p = binary.BigEndian.AppendUint32(p, timeoutMS)
	p = append(p, 0)    // retry count
	p = append(p, 0, 0) // preamble extension
	p = append(p, packet...)
	return append([]byte{byte(len(p) + 1), 5}, p...)
}

// heard pulls the pump's message out of a firmware response, or reports
// the response code when there is no packet.
func heard(t *testing.T, rsp []byte) (Message, byte) {
	t.Helper()
	if len(rsp) == 0 {
		t.Fatal("the RileyLink said nothing at all")
	}
	if rsp[0] != codeSuccess {
		return Message{}, rsp[0]
	}
	// success, rssi, counter, then the packet.
	m, ok := ParseMessage(rsp[3:])
	if !ok {
		t.Fatalf("the RileyLink reported a packet that is not a message: %x", rsp[3:])
	}
	return m, codeSuccess
}

func TestThroughTheRileyLink(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	fw := rileylink.NewFirmware(p)

	// A read comes back as a heard packet.
	m, code := heard(t, fw.Handle(sendAndListen(short(a, MsgGetPumpModel), 100)))
	if code != codeSuccess || m.Type != MsgGetPumpModel {
		t.Fatalf("getPumpModel came back as %#x / %#x", code, m.Type)
	}
	if got := string(m.Body[2:5]); got != "723" {
		t.Errorf("model reads as %q", got)
	}

	// A bolus: the command is acked, then the arguments are acked.
	if m, code = heard(t, fw.Handle(sendAndListen(short(a, MsgBolus), 100))); code != codeSuccess || m.Type != MsgPumpAck {
		t.Fatalf("the bolus command came back as %#x / %#x", code, m.Type)
	}
	if m, code = heard(t, fw.Handle(sendAndListen(bolusArguments(a, 1.5, 40), 100))); code != codeSuccess || m.Type != MsgPumpAck {
		t.Fatalf("the bolus arguments came back as %#x / %#x", code, m.Type)
	}
	if d := p.Delivered(); len(d) != 1 || d[0].Units != 1.5 {
		t.Fatalf("delivered %v, expected one 1.5 U bolus", d)
	}
}

// TestUncertainBolusThroughTheRileyLink is the whole point: Loop hears the
// command acked and then hears nothing about the dose, while the pump has
// taken it. MinimedKit sees PumpOpsError.noResponse on the arguments,
// wraps it as PumpCommandError.arguments, and setNormalBolus turns that
// into SetBolusError.uncertain -- which LoopKit/MinimedKit#53 then reports
// as PumpManagerError.uncertainDelivery instead of .communication.
func TestUncertainBolusThroughTheRileyLink(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	fw := rileylink.NewFirmware(p)
	p.Silence(SilenceArguments, MsgBolus)

	if m, code := heard(t, fw.Handle(sendAndListen(short(a, MsgBolus), 50))); code != codeSuccess || m.Type != MsgPumpAck {
		t.Fatalf("the command half must be acked, or Loop calls the failure certain: %#x / %#x", code, m.Type)
	}

	if _, code := heard(t, fw.Handle(sendAndListen(bolusArguments(a, 4.0, 40), 50))); code != codeRxTimeout {
		t.Fatalf("the arguments came back as %#x, expected a receive timeout", code)
	}

	// The insulin is in the patient. Loop does not know it.
	d := p.Delivered()
	if len(d) != 1 || d[0].Units != 4.0 {
		t.Fatalf("delivered %v, expected the 4 U to have gone in anyway", d)
	}
	if got := p.reservoir; got != 96 {
		t.Errorf("reservoir reads %g U, expected 96", got)
	}
}

// A refused bolus: nothing answers the command, so Loop never sends the
// dose. MinimedKit reports PumpCommandError.command, which becomes
// SetBolusError.certain, and no insulin moves.
func TestRefusedBolusThroughTheRileyLink(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	fw := rileylink.NewFirmware(p)
	p.Silence(SilenceCommand, MsgBolus)

	if _, code := heard(t, fw.Handle(sendAndListen(short(a, MsgBolus), 50))); code != codeRxTimeout {
		t.Fatalf("the command came back as %#x, expected a receive timeout", code)
	}
	if d := p.Delivered(); len(d) != 0 {
		t.Errorf("delivered %v, expected nothing", d)
	}
}

// The firmware reports the version Loop checks for, so it uses the 16-bit
// packet delay and the preamble extension.
func TestFirmwareVersion(t *testing.T) {
	p := New(Config{Address: addr(t, "636781")})
	fw := rileylink.NewFirmware(p)
	rsp := fw.Handle([]byte{1, 2}) // GetVersion
	if len(rsp) < 2 || rsp[0] != codeSuccess {
		t.Fatalf("GetVersion came back as %x", rsp)
	}
	if got := string(rsp[1:]); got != rileylink.RadioVersion {
		t.Errorf("version reads %q, expected %q", got, rileylink.RadioVersion)
	}
}

// A pump message Loop would not recognise never reaches it.
func TestCrosstalkIsNotAnswered(t *testing.T) {
	p := New(Config{Address: addr(t, "636781")})
	fw := rileylink.NewFirmware(p)
	other := addr(t, "123456")
	if _, code := heard(t, fw.Handle(sendAndListen(short(other, MsgGetPumpModel), 50))); code != codeRxTimeout {
		t.Error("another pump's message was answered")
	}
}

func TestPacketFramingIsStable(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a})
	raw := encoding.DecodePacket(p.ack())
	if got := hex.EncodeToString(raw); got != "a76367810600" {
		t.Errorf("ack framing is %s", got)
	}
}
