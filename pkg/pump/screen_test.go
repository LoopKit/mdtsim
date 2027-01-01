package pump

import (
	"bytes"
	"testing"
	"time"
)

// send runs a two-part command and returns the answer to its arguments.
func send(t *testing.T, p *Pump, a [3]byte, msgType byte, body ...byte) Message {
	t.Helper()
	p.Receive(short(a, msgType))
	m, ok := replyTo(t, p, arguments(a, msgType, append([]byte{byte(len(body))}, body...)))
	if !ok {
		t.Fatalf("%#x was not answered", msgType)
	}
	return m
}

func expectError(t *testing.T, m Message, code byte) {
	t.Helper()
	if m.Type != MsgErrorResponse || m.Body[0] != code {
		t.Fatalf("answered with %#x %x, expected error %#x", m.Type, m.Body[:1], code)
	}
}

func expectAck(t *testing.T, m Message) {
	t.Helper()
	if m.Type != MsgPumpAck {
		t.Fatalf("answered with %#x %x, expected an ack", m.Type, m.Body[:1])
	}
}

func TestAnOpenStatusScreenBlocksCancellingABolus(t *testing.T) {
	p, a, wait := dosePump(t, 100)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 1, 0)
	send(t, p, a, MsgButtonPress, ButtonESC)
	wait(10 * time.Second)
	expectError(t, send(t, p, a, MsgSuspendResume, 1), errPumpBusy)

	send(t, p, a, MsgButtonPress, ButtonESC)
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))

	// 0.5 s for the first stroke and 1.8 s for each after it.
	if d := p.Delivered(); len(d) != 1 || d[0].Units != 0.15 || d[0].Programmed != 1 {
		t.Errorf("delivered %+v, expected 0.15 of 1 U", d)
	}
	if got := p.State().Reservoir; got < 99.849 || got > 99.851 {
		t.Errorf("%g U left, expected 99.85", got)
	}
	page, _ := p.historyPage(0)
	if want := []byte{evBolusNormal, 0, 40, 0, 6}; !bytes.Equal(page[:5], want) {
		t.Errorf("history starts %x, expected %x", page[:5], want)
	}
}

func TestEachESCClosesOneMenuLevel(t *testing.T) {
	p, a, _ := dosePump(t, 100)
	p.Press(ButtonACT)
	p.Press(ButtonACT)
	for i := 0; i < 2; i++ {
		expectError(t, send(t, p, a, MsgSuspendResume, 1), errPumpBusy)
		p.Press(ButtonESC)
	}
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
}

func TestAResumeWithAScreenOpenIsAcknowledgedButIgnored(t *testing.T) {
	p, a, _ := dosePump(t, 100)
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
	p.Press(ButtonESC)
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	if !p.State().Suspended {
		t.Fatal("resumed with the status screen open")
	}
	p.Press(ButtonESC)
	expectAck(t, send(t, p, a, MsgSuspendResume, 0))
	if p.State().Suspended {
		t.Error("still suspended with the screen closed")
	}
}

func TestALowReservoirMessageWaitsBehindABolus(t *testing.T) {
	p, a, wait := dosePump(t, 20.5)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 2.5, 0)
	if s := p.State(); !s.Message || s.Screen != "home" {
		t.Fatalf("message %v on screen %q, expected one waiting behind home", s.Message, s.Screen)
	}
	p.Press(ButtonESC)
	expectError(t, send(t, p, a, MsgSuspendResume, 1), errPumpBusy)

	// It leaves the screen by itself, but still waits.
	wait(messageTimeout)
	if s := p.State(); !s.Message || s.Screen != "home" {
		t.Fatalf("message %v on screen %q after the timeout", s.Message, s.Screen)
	}
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
}

func TestESCThenACTClearsAMessage(t *testing.T) {
	p, a, _ := dosePump(t, 100)
	p.SetMessage(true)
	p.Press(ButtonACT)
	if !p.State().Message {
		t.Fatal("ACT alone cleared the message")
	}
	for i := 0; i < 7; i++ {
		p.Press(ButtonESC)
	}
	expectError(t, send(t, p, a, MsgSuspendResume, 1), errPumpBusy)
	p.Press(ButtonACT)
	if s := p.State(); s.Message || s.Screen != "home" {
		t.Fatalf("message %v on screen %q after ESC then ACT", s.Message, s.Screen)
	}
	expectAck(t, send(t, p, a, MsgSuspendResume, 1))
}

// The replies are the ones the 523 gave.
func TestEmptyReservoirAlarm(t *testing.T) {
	p, a, _ := dosePump(t, 5)
	reads := func(msgType byte, want ...byte) {
		t.Helper()
		if m, _ := replyTo(t, p, short(a, msgType)); !bytes.Equal(m.Body[:len(want)], want) {
			t.Errorf("%#x reads %x, expected %x", msgType, m.Body[:len(want)], want)
		}
	}
	reads(MsgReadErrorStatus, 1, 0)

	p.SetEmptyReservoir(true)
	reads(MsgReadErrorStatus, 1, 0x3e)
	reads(MsgReadPumpStatus, 3, 0, 0, 1)
	expectError(t, send(t, p, a, MsgSuspendResume, 1), errAlarmActive)
	expectError(t, send(t, p, a, MsgSuspendResume, 0), errAlarmActive)
	expectError(t, send(t, p, a, MsgChangeTempBasal, 0, 40, 1), errAlarmActive)
	p.Receive(short(a, MsgBolus))
	expect(t, p, a, 0.1, errCommandRefused)

	p.SetEmptyReservoir(false)
	reads(MsgReadErrorStatus, 1, 0)
	reads(MsgReadPumpStatus, 3, 0, 0, 0)
	p.Rewind()
	reads(MsgReadPumpStatus, 3, 1, 0, 0)
	p.Prime()
	reads(MsgReadPumpStatus, 3, 3, 0, 0)
}
