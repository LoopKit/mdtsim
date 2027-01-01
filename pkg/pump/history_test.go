package pump

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LoopKit/mdtsim/pkg/encoding"
	"github.com/LoopKit/mdtsim/pkg/rileylink"
)

// goldenPage reads one of the real pump pages in testdata.
func goldenPage(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	page, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("decoding %s: %v", name, err)
	}
	if len(page) != pageSize {
		t.Fatalf("%s is %d bytes, expected %d", name, len(page), pageSize)
	}
	return page
}

// TestCRC16MatchesRealPages checks the page check against bytes real pumps
// produced, rather than against this simulator's own arithmetic. Both
// fixtures carry their CRC in the last two bytes, so each one either
// agrees or it doesn't.
func TestCRC16MatchesRealPages(t *testing.T) {
	for _, name := range []string{"page-551.hex", "page-523.hex"} {
		page := goldenPage(t, name)
		want := uint16(page[pageSize-2])<<8 | uint16(page[pageSize-1])
		if got := encoding.CRC16(page[:pageSize-2]); got != want {
			t.Errorf("%s: CRC16 gives %#04x, the page says %#04x", name, got, want)
		}
	}
}

// decodeBolusRecord reads a bolus event back the way BolusNormalPumpEvent
// does. It is written out here, in the test, so the encoder is checked
// against MinimedKit's reading of the format rather than against itself.
type bolusRecord struct {
	programmed, delivered float64
	at                    time.Time
	remote                bool
	length                int
}

func decodeBolusRecord(b []byte, model string) bolusRecord {
	scale := float64(insulinBitPackingScale(model))
	var r bolusRecord
	var ts []byte
	if largerModel(model) {
		r.length = 13
		r.programmed = float64(int(b[1])<<8|int(b[2])) / scale
		r.delivered = float64(int(b[3])<<8|int(b[4])) / scale
		ts = b[8:13]
	} else {
		r.length = 9
		r.programmed = float64(b[1]) / scale
		r.delivered = float64(b[2]) / scale
		ts = b[4:9]
	}
	r.remote = ts[3]&0x40 != 0
	second := int(ts[0] & 0x3f)
	minute := int(ts[1] & 0x3f)
	hour := int(ts[2] & 0x1f)
	day := int(ts[3] & 0x1f)
	month := int((ts[0]&0xc0)>>4) + int((ts[1]&0xc0)>>6)
	year := int(ts[4]&0x7f) + 2000
	r.at = time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	return r
}

// TestDecoderReadsARealBolus anchors the decoder above against a bolus a
// real 523 recorded, so the round-trip test that uses it means something.
// The record is 01 006a 006a 0000 00 0c6d544717 from testDroppedBolus:
// 106 fortieths of a unit, which is 2.65 U, at 20:45:12 on 7 January 2023.
func TestDecoderReadsARealBolus(t *testing.T) {
	raw, err := hex.DecodeString("01006a006a0000000c6d544717")
	if err != nil {
		t.Fatal(err)
	}
	r := decodeBolusRecord(raw, "523")
	if r.programmed != 2.65 || r.delivered != 2.65 {
		t.Errorf("reads as %g U programmed, %g U delivered; expected 2.65 of each", r.programmed, r.delivered)
	}
	want := time.Date(2023, time.January, 7, 20, 45, 12, 0, time.UTC)
	if !r.at.Equal(want) {
		t.Errorf("reads as %s, expected %s", r.at, want)
	}

	// The record really is in that page, at the offset the page parser
	// would reach it from.
	page := goldenPage(t, "page-523.hex")
	if !containsBytes(page, raw) {
		t.Error("the 523 page does not contain the record this test claims to come from it")
	}
}

func containsBytes(haystack, needle []byte) bool {
	return strings.Contains(hex.EncodeToString(haystack), hex.EncodeToString(needle))
}

// TestBolusRecordRoundTrip: what the simulator writes reads back as what
// it meant, for both record layouts.
func TestBolusRecordRoundTrip(t *testing.T) {
	at := time.Date(2026, time.December, 15, 14, 7, 42, 0, time.UTC)
	for _, tc := range []struct {
		model string
		units float64
	}{
		{"723", 2.65},  // larger record, 40ths
		{"754", 10.25}, // larger record, a dose over one byte of 40ths
		{"522", 2.6},   // short record, 10ths
		{"515", 0.1},   // short record, the smallest dose
	} {
		r := decodeBolusRecord(bolusEvent(tc.units, tc.units, at, tc.model), tc.model)
		if r.programmed != tc.units || r.delivered != tc.units {
			t.Errorf("%s: %g U reads back as %g programmed, %g delivered", tc.model, tc.units, r.programmed, r.delivered)
		}
		if !r.remote {
			t.Errorf("%s: the record does not say the bolus was sent by radio", tc.model)
		}
		if !r.at.Equal(at) {
			t.Errorf("%s: %s reads back as %s", tc.model, at, r.at)
		}
		if got := len(bolusEvent(tc.units, tc.units, at, tc.model)); got != r.length {
			t.Errorf("%s: record is %d bytes, the reader expects %d", tc.model, got, r.length)
		}
	}
}

// A month over three has to survive being split across two bytes.
func TestTimestampCarriesEveryMonth(t *testing.T) {
	for m := 1; m <= 12; m++ {
		at := time.Date(2026, time.Month(m), 15, 1, 2, 3, 0, time.UTC)
		if got := decodeBolusRecord(bolusEvent(1, 1, at, "723"), "723").at; !got.Equal(at) {
			t.Errorf("%s reads back as %s", at, got)
		}
	}
}

// TestPageIsSealedWithItsCRC: a page this simulator builds passes the same
// check a real one does, which is the first thing HistoryPage does before
// it will look at a single event.
func TestPageIsSealedWithItsCRC(t *testing.T) {
	at := time.Date(2026, time.December, 15, 14, 7, 42, 0, time.UTC)
	page := buildPage([][]byte{bolusEvent(3, 3, at, "723")})
	if len(page) != pageSize {
		t.Fatalf("page is %d bytes", len(page))
	}
	want := uint16(page[pageSize-2])<<8 | uint16(page[pageSize-1])
	if got := encoding.CRC16(page[:pageSize-2]); got != want {
		t.Errorf("the page does not pass its own check: %#04x vs %#04x", got, want)
	}
	// Events run from the front; the rest is the zeroes the page parser
	// skips over.
	if page[0] != evBolusNormal {
		t.Errorf("the first event does not start the page: %#x", page[0])
	}
	for i := 13; i < pageSize-2; i++ {
		if page[i] != 0 {
			t.Fatalf("byte %d after the only event is %#x, expected zero", i, page[i])
		}
	}
}

// readHistoryPage does what PumpOpsSession.getHistoryPage does: ask for a
// page, then acknowledge each frame to get the next, until the frame with
// the top bit set. It returns the page, or the pump's error code.
func readHistoryPage(t *testing.T, fw *rileylink.Firmware, a [3]byte, pageNum int) ([]byte, byte, bool) {
	t.Helper()

	m, code := heard(t, fw.Handle(sendAndListen(short(a, MsgGetHistoryPage), 100)))
	if code != codeSuccess || m.Type != MsgPumpAck {
		t.Fatalf("the command half came back as %#x / %#x", code, m.Type)
	}

	m, code = heard(t, fw.Handle(sendAndListen(arguments(a, MsgGetHistoryPage, []byte{0x01, byte(pageNum)}), 100)))
	if code != codeSuccess {
		t.Fatalf("the arguments came back as %#x", code)
	}
	if m.Type == MsgErrorResponse {
		return nil, m.Body[0], false
	}
	if m.Type != MsgGetHistoryPage {
		t.Fatalf("the arguments were answered with %#x, expected a frame", m.Type)
	}

	var page []byte
	expected := 1
	for {
		if n := int(m.Body[0] & 0x7f); n != expected {
			t.Fatalf("frame %d arrived as frame %d", expected, n)
		}
		page = append(page, m.Body[1:1+frameSize]...)
		last := m.Body[0]&0x80 != 0
		expected++

		// The phone acknowledges every frame, the last one included; it
		// expects nothing back for that one.
		rsp := fw.Handle(sendAndListen(short(a, MsgPumpAck), 100))
		if last {
			return page, 0, true
		}
		if m, code = heard(t, rsp); code != codeSuccess {
			t.Fatalf("frame %d came back as %#x", expected, code)
		}
	}
}

// TestReadsAHistoryPageThroughTheRileyLink walks the whole handover: two
// exchanges to ask, then sixteen frames of sixty-four bytes, each one
// acknowledged. What comes out has to be a page a real reader would accept.
func TestReadsAHistoryPageThroughTheRileyLink(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	at := time.Date(2026, time.December, 15, 14, 7, 42, 0, time.UTC)
	now := at
	p.SetClock(func() time.Time { return now })
	fw := rileylink.NewFirmware(p)

	// One bolus, delivered normally.
	heard(t, fw.Handle(sendAndListen(short(a, MsgBolus), 100)))
	heard(t, fw.Handle(sendAndListen(bolusArguments(a, 2.65, 40), 100)))
	now = at.Add(bolusDuration(2.65, "723"))

	page, _, ok := readHistoryPage(t, fw, a, 0)
	if !ok {
		t.Fatal("page 0 was refused")
	}
	if len(page) != pageSize {
		t.Fatalf("the page came back as %d bytes, expected %d", len(page), pageSize)
	}
	want := uint16(page[pageSize-2])<<8 | uint16(page[pageSize-1])
	if got := encoding.CRC16(page[:pageSize-2]); got != want {
		t.Errorf("the page that came over the air fails its check: %#04x vs %#04x", got, want)
	}
	r := decodeBolusRecord(page, "723")
	if r.delivered != 2.65 {
		t.Errorf("history says %g U was delivered, expected 2.65", r.delivered)
	}
	if !r.at.Equal(at) {
		t.Errorf("history puts the bolus at %s, expected %s", r.at, at)
	}
}

// TestAnUncertainBolusIsInHistory is the reason for all of this.
//
// Loop asked for a bolus, heard the command acknowledged, and then heard
// nothing about the dose. It cannot know whether insulin went in. The only
// way it ever finds out is the pump's own history -- so if the dose were
// missing from the page, a driver that trusted history would quietly lose
// it, and the next bolus would stack on top of insulin nobody counted.
func TestAnUncertainBolusIsInHistory(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})
	at := time.Date(2026, time.December, 15, 14, 7, 42, 0, time.UTC)
	now := at
	p.SetClock(func() time.Time { return now })
	fw := rileylink.NewFirmware(p)

	p.Silence(SilenceArguments, MsgBolus)
	if m, code := heard(t, fw.Handle(sendAndListen(short(a, MsgBolus), 50))); code != codeSuccess || m.Type != MsgPumpAck {
		t.Fatalf("the command half must be acked: %#x / %#x", code, m.Type)
	}
	if _, code := heard(t, fw.Handle(sendAndListen(bolusArguments(a, 3.0, 40), 50))); code != codeRxTimeout {
		t.Fatalf("the arguments came back as %#x, expected a receive timeout", code)
	}

	// Loop knows nothing. The pump knows, and says so once the bolus is in.
	now = at.Add(bolusDuration(3, "723"))
	page, _, ok := readHistoryPage(t, fw, a, 0)
	if !ok {
		t.Fatal("page 0 was refused")
	}
	r := decodeBolusRecord(page, "723")
	if r.delivered != 3.0 {
		t.Fatalf("history says %g U, expected the unconfirmed 3 U to be recorded", r.delivered)
	}
	if !r.at.Equal(at) {
		t.Errorf("history puts it at %s, expected %s", r.at, at)
	}
}

// Asking past the end is how a reader learns it has everything:
// getHistoryEvents stops when a page does not exist.
func TestPageOneDoesNotExist(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723"})
	fw := rileylink.NewFirmware(p)

	_, code, ok := readHistoryPage(t, fw, a, 1)
	if ok {
		t.Fatal("page 1 was handed over; this simulator keeps one page")
	}
	if code != errPageDoesNotExist {
		t.Errorf("page 1 was refused with %#x, expected %#x", code, errPageDoesNotExist)
	}
}

// An empty pump still has a page, and it still has to pass its check:
// a reader sees a page of zeroes, which it skips over, and no events.
func TestAnEmptyPageIsStillAValidPage(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723"})
	fw := rileylink.NewFirmware(p)

	page, _, ok := readHistoryPage(t, fw, a, 0)
	if !ok {
		t.Fatal("page 0 was refused on a pump that has done nothing")
	}
	want := uint16(page[pageSize-2])<<8 | uint16(page[pageSize-1])
	if got := encoding.CRC16(page[:pageSize-2]); got != want {
		t.Errorf("the empty page fails its check: %#04x vs %#04x", got, want)
	}
	if page[0] != 0 {
		t.Errorf("the empty page starts with %#x, expected a zero to skip", page[0])
	}
}

// An acknowledgement outside a page handover is not an invitation to send
// one: the pump says nothing, as it does to anything else it has no answer
// for.
func TestAnAckWithNoPageInFlightIsIgnored(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723"})
	if out := p.Receive(short(a, MsgPumpAck)); out != nil {
		t.Errorf("the pump answered a stray acknowledgement with %x", out)
	}
}
