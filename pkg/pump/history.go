package pump

import (
	"time"

	"github.com/LoopKit/mdtsim/pkg/encoding"
)

// A history page is how the pump hands over what it has done. Loop reads
// pages to reconcile what it believes against what the pump recorded --
// which is the only way it can settle a bolus it was unable to confirm.
//
// The page is 1024 bytes: events packed from the front, zeroes to the end,
// and a CRC-16 over the first 1022 in the last two, big-endian
// (HistoryPage.swift). It comes over the air in 16 frames of 64 bytes, each
// its own message, the phone acknowledging each one (getHistoryPage in
// PumpOpsSession.swift).
const (
	pageSize   = 1024
	frameSize  = 64
	frameCount = pageSize / frameSize
)

// Event types, as recorded in a page (PumpEventType.swift). Only the bolus
// is built here: it is what an uncertain delivery has to be reconciled
// from, and an event type the simulator cannot fill in correctly is worse
// than one it does not offer at all.
const evBolusNormal = 0x01

// Pump error codes (PumpErrorCode.swift).
const (
	errAlarmActive        = 0x07
	errCommandRefused     = 0x08
	errMaxSettingExceeded = 0x09
	errPumpBusy           = 0x0c
	errPageDoesNotExist   = 0x0d
)

// historyXfer is a page being handed over, a frame at a time.
type historyXfer struct {
	frames [][]byte
	next   int // the frame to send when the phone next acknowledges one
}

// encodeTimestamp packs a time the way a history event carries it: five
// bytes, with the month split across the top two bits of the first two
// (DateComponents(pumpEventBytes:)).
func encodeTimestamp(t time.Time) []byte {
	month := int(t.Month())
	return []byte{
		byte(t.Second())&0x3f | byte(month>>2)<<6,
		byte(t.Minute())&0x3f | byte(month&0x03)<<6,
		byte(t.Hour()) & 0x1f,
		byte(t.Day()) & 0x1f,
		byte(t.Year()-2000) & 0x7f,
	}
}

// bolusEvent is one normal bolus as the pump records it
// (BolusNormalPumpEvent).
//
// There are two layouts and the pump model picks which. A larger pump
// (generation 23 and up) writes amounts as big-endian pairs and carries an
// unabsorbed total; an older one writes each amount in a single byte and
// has no unabsorbed field, making the record 9 bytes rather than 13. Both
// are written here: a 522 is the pump in LoopKit/MinimedKit#30, so getting
// the short record wrong would be getting the interesting case wrong.
func bolusEvent(programmed, delivered float64, at time.Time, model string) []byte {
	scale := insulinBitPackingScale(model)
	pulses := func(units float64) int { return int(units*float64(scale) + 0.5) }

	var e []byte
	if largerModel(model) {
		p, d := pulses(programmed), pulses(delivered)
		e = []byte{
			evBolusNormal,
			byte(p >> 8), byte(p), // programmed
			byte(d >> 8), byte(d), // delivered
			0, 0, // unabsorbed insulin total
			0, // duration, in half hours: zero for a normal bolus
		}
	} else {
		e = []byte{
			evBolusNormal,
			byte(pulses(programmed)),
			byte(pulses(delivered)),
			0, // duration
		}
	}
	stamp := encodeTimestamp(at)
	stamp[3] |= sentByRadio
	return append(e, stamp...)
}

// sentByRadio marks the day of an event the pump was told to do, rather
// than one programmed with its own buttons.
const sentByRadio = 0x40

// largerModel reports whether this model uses the 13-byte bolus record
// rather than the 9-byte one (PumpModel.larger).
func largerModel(model string) bool { return generation(model) >= 23 }

// buildPage lays events out in a page, oldest first, and seals it with its
// CRC. Events run from the front and the rest stays zero, which is what
// HistoryPage skips over.
func buildPage(events [][]byte) []byte {
	page := make([]byte, pageSize)
	at := 0
	for _, e := range events {
		if at+len(e) > pageSize-2 {
			// A real pump starts a new page rather than truncating an
			// event. Nothing here fills a page, so this only guards the
			// invariant.
			break
		}
		at += copy(page[at:], e)
	}
	crc := encoding.CRC16(page[:pageSize-2])
	page[pageSize-2] = byte(crc >> 8)
	page[pageSize-1] = byte(crc)
	return page
}

// frames cuts a page into the 16 frames the pump sends. Each frame's body
// is its number, counted from 1, with the top bit set on the last one,
// followed by its 64 bytes (GetHistoryPageCarelinkMessageBody).
func framesFor(page []byte) [][]byte {
	out := make([][]byte, 0, frameCount)
	for i := 0; i < frameCount; i++ {
		n := byte(i + 1)
		if i == frameCount-1 {
			n |= 0x80
		}
		body := make([]byte, 0, 1+frameSize)
		body = append(body, n)
		body = append(body, page[i*frameSize:(i+1)*frameSize]...)
		out = append(out, body)
	}
	return out
}

// historyPage builds the page the pump would hand over for pageNum. Page 0
// is the most recent; this simulator keeps everything it has done in that
// one page and has no others, so any later page does not exist -- which is
// how a real pump says "that is all", and how getHistoryEvents knows to
// stop asking.
func (p *Pump) historyPage(pageNum int) ([]byte, bool) {
	if pageNum != 0 {
		return nil, false
	}
	events := make([][]byte, 0, len(p.delivered))
	for _, b := range p.delivered {
		if p.now().Before(b.At.Add(bolusDuration(b.Units, p.model))) {
			// A real pump records a bolus once it is all in.
			continue
		}
		events = append(events, bolusEvent(b.Programmed, b.Units, b.At, p.model))
	}
	return buildPage(events), true
}

// errorResponse is the pump refusing, with a code (PumpErrorMessageBody).
// Its body is one byte, so it reads as a short message, like an ack.
func (p *Pump) errorResponse(code byte) []byte {
	return Message{PacketType: PacketCarelink, Address: p.address, Type: MsgErrorResponse, Body: []byte{code}}.Packet()
}

// nextFrame hands over the next frame of a page in progress, or nil when
// there is no transfer or it is finished. The phone acknowledges the last
// frame too and expects nothing back for it.
func (p *Pump) nextFrame() []byte {
	if p.xfer == nil || p.xfer.next >= len(p.xfer.frames) {
		p.xfer = nil
		return nil
	}
	body := p.xfer.frames[p.xfer.next]
	p.xfer.next++
	return p.reply(MsgGetHistoryPage, body)
}
