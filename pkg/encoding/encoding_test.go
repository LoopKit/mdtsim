package encoding

import (
	"encoding/hex"
	"testing"
)

// The vectors are MinimedKit's own, from MinimedKitTests/MinimedPacketTests.swift,
// so the coding here is byte for byte what a pump and Loop exchange.
const (
	decoded = "a259705504a24117043a0e080b003d3d00015b030105d817790a0f00000300008b1702000e080b0000"
	encoded = "ab2959595965574ab2d31c565748ea54e55a54b5558cd8cd55557194b56357156535ac5659956a55c55555556355555568bc5657255554e55a54b5555555b100"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecode4b6b(t *testing.T) {
	got, ok := Decode4b6b(mustHex(t, encoded))
	if !ok {
		t.Fatal("not decodable")
	}
	// The last byte of the decoded data is the CRC.
	want := mustHex(t, decoded+"71")
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Errorf("got  %x\nwant %x", got, want)
	}
}

// TestEncodePacket frames the message from the capture and expects the
// capture back. Swift's own testEncode4b6b passes a message that already
// carries its CRC, so encodedData() appends a second one (which is 0x00 for
// this message) and its expectation is a byte longer than the real packet.
func TestEncodePacket(t *testing.T) {
	got := EncodePacket(mustHex(t, decoded))
	if hex.EncodeToString(got) != encoded {
		t.Errorf("got  %x\nwant %s", got, encoded)
	}
}

func TestDecodePacket(t *testing.T) {
	got := DecodePacket(mustHex(t, encoded))
	if hex.EncodeToString(got) != decoded {
		t.Errorf("got  %x\nwant %s", got, decoded)
	}
}

// A packet whose CRC does not check is not a packet, as testInvalidCRC asks.
func TestDecodePacketRejectsBadCRC(t *testing.T) {
	bad := Encode4b6b(mustHex(t, decoded)) // no CRC appended
	if got := DecodePacket(append(bad, 0)); got != nil {
		t.Errorf("accepted a packet with no CRC: %x", got)
	}
}

func TestDecodePacketRejectsNonCodes(t *testing.T) {
	if got := DecodePacket(mustHex(t, "0102030405")); got != nil {
		t.Errorf("accepted data that is not 4b6b: %x", got)
	}
}

func TestDecode4b6bRejectsNonCodes(t *testing.T) {
	if _, ok := Decode4b6b(mustHex(t, "0102030405")); ok {
		t.Error("accepted data that is not 4b6b")
	}
}

func TestCRC8(t *testing.T) {
	// The CRC the captured packet carries.
	if got := CRC8(mustHex(t, decoded)); got != 0x71 {
		t.Errorf("CRC8 = %#x, want 0x71", got)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, s := range []string{"", "00", "a7123456068c", decoded} {
		b := mustHex(t, s)
		got, ok := Decode4b6b(Encode4b6b(b))
		if !ok {
			t.Fatalf("%s: not decodable", s)
		}
		// A zero byte ends a packet, so data containing one is not expected
		// to survive; the packet layer appends the CRC and a terminator.
		if s == "00" {
			continue
		}
		if len(got) < len(b) || hex.EncodeToString(got[:len(b)]) != s {
			t.Errorf("%s: round trip gave %x", s, got)
		}
	}
}
