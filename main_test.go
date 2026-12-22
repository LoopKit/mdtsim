package main

import (
	"testing"

	"github.com/LoopKit/mdtsim/pkg/pump"
)

// A pump serial is what Loop is given when the pump is added, and the
// pump answers nothing addressed to anyone else, so a serial read wrongly
// here looks like a pump out of range rather than a typo.
func TestParseSerial(t *testing.T) {
	for _, c := range []struct {
		in   string
		want [3]byte
		ok   bool
	}{
		{"636781", [3]byte{0x63, 0x67, 0x81}, true},
		{"abcdef", [3]byte{0xab, 0xcd, 0xef}, true},
		{"ABCDEF", [3]byte{0xab, 0xcd, 0xef}, true},
		{"000000", [3]byte{0, 0, 0}, true},
		{"63678", [3]byte{}, false},   // five digits
		{"6367812", [3]byte{}, false}, // seven
		{"6367g1", [3]byte{}, false},  // not hex
		{" 36781", [3]byte{}, false},  // a space is not a digit
		{"0x6367", [3]byte{}, false},
		{"", [3]byte{}, false},
	} {
		got, err := parseSerial(c.in)
		if c.ok && err != nil {
			t.Errorf("parseSerial(%q): %s", c.in, err)
			continue
		}
		if !c.ok {
			if err == nil {
				t.Errorf("parseSerial(%q) was accepted as %x", c.in, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("parseSerial(%q) is %x, expected %x", c.in, got, c.want)
		}
	}
}

// Which half goes unanswered is the whole difference between a bolus that
// certainly did not happen and one that probably did, so the flag must not
// quietly land on the wrong one.
func TestParseSilence(t *testing.T) {
	for _, c := range []struct {
		in   string
		want pump.Silence
		ok   bool
	}{
		{"none", pump.SilenceNone, true},
		{"", pump.SilenceNone, true},
		{"command", pump.SilenceCommand, true},
		{"arguments", pump.SilenceArguments, true},
		{"ARGUMENTS", pump.SilenceArguments, true},
		{"argument", pump.SilenceNone, false},
		{"uncertain", pump.SilenceNone, false},
	} {
		got, err := pump.ParseSilence(c.in)
		if c.ok != (err == nil) {
			t.Errorf("pump.ParseSilence(%q) gave %v, %v", c.in, got, err)
			continue
		}
		if c.ok && got != c.want {
			t.Errorf("pump.ParseSilence(%q) is %v, expected %v", c.in, got, c.want)
		}
	}
}
