package pump

import (
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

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
	later := time.Now().Add(bolusDuration(4, "723"))
	p.now = func() time.Time { return later }
	if got := p.State().Reservoir; got != 96 {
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

// TestHistoryFitsTheLink measures what a BLE link to the simulated
// RileyLink actually has to carry, which is what the sizes in
// pkg/rileylink are checked against before the phone is allowed to talk
// over it. A history frame is the longest thing either side sends, so the
// constants are checked here against real frames rather than against the
// arithmetic that produced them: getting this wrong does not fail at
// connect time, it fails the first time Loop reads a page.
func TestHistoryFitsTheLink(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	fw := rileylink.NewFirmware(p)

	// A bolus, so the page has an event in it, and then the whole page.
	fw.Handle(sendAndListen(short(a, MsgBolus), 100))
	fw.Handle(sendAndListen(bolusArguments(a, 1.5, 40), 100))
	fw.Handle(sendAndListen(short(a, MsgGetHistoryPage), 100))

	write := sendAndListen(arguments(a, MsgGetHistoryPage, []byte{0x01, 0x00}), 100)
	rsp := fw.Handle(write)
	frames := 0
	for {
		m, code := heard(t, rsp)
		if code != codeSuccess || m.Type != MsgGetHistoryPage {
			t.Fatalf("frame %d came back as %#x / %#x", frames+1, code, m.Type)
		}
		frames++

		// The packet is what the phone reads, after the response code,
		// RSSI and counter in front of it.
		if got := len(rsp) - 3; got != rileylink.LongestPacket {
			t.Errorf("frame %d is %d bytes on the air; LongestPacket says %d", frames, got, rileylink.LongestPacket)
		}
		if len(rsp) > rileylink.LargestResponse {
			t.Errorf("frame %d makes the phone read %d bytes, past LargestResponse (%d)", frames, len(rsp), rileylink.LargestResponse)
		}
		if len(write) > rileylink.LargestWrite {
			t.Errorf("asking for frame %d makes the phone write %d bytes, past LargestWrite (%d)", frames, len(write), rileylink.LargestWrite)
		}
		if m.Body[0]&0x80 != 0 {
			break
		}
		write = sendAndListen(short(a, MsgPumpAck), 100)
		rsp = fw.Handle(write)
	}
	if frames != frameCount {
		t.Errorf("the page came over in %d frames, expected %d", frames, frameCount)
	}

	// The MTU the transport asks the phone for has to cover both
	// directions, and nothing here may exceed it.
	if rileylink.NeededMTU < rileylink.LargestResponse+1 || rileylink.NeededMTU < rileylink.LargestWrite+3 {
		t.Errorf("NeededMTU (%d) does not carry a %d-byte read and a %d-byte write",
			rileylink.NeededMTU, rileylink.LargestResponse, rileylink.LargestWrite)
	}
}
