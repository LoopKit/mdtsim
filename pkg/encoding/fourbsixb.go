// Package encoding is the 4b/6b line coding a Medtronic pump and a
// RileyLink use on the air, and the CRC-8 that protects a packet.
//
// MinimedKit does this coding itself, in software, and leaves the
// RileyLink's own encoding switched off: see MinimedKit's
// Radio/FourByteSixByteEncoding.swift and Radio/MinimedPacket.swift.
// (OmnipodKit's Eros is the other way round -- it asks the firmware for
// manchester.) So a simulated pump has to do the same coding to be heard.
package encoding

// codes maps each nibble to the six bits sent for it.
var codes = [16]byte{21, 49, 50, 35, 52, 37, 38, 22, 26, 25, 42, 11, 44, 13, 14, 28}

// codesRev is codes inverted; 0xff marks a six-bit group that is not a code.
var codesRev = func() [64]byte {
	var t [64]byte
	for i := range t {
		t[i] = 0xff
	}
	for nibble, code := range codes {
		t[code] = byte(nibble)
	}
	return t
}()

// Encode4b6b sends each nibble as six bits, padding the last byte with the
// high bits of the next code, as the Swift does.
func Encode4b6b(src []byte) []byte {
	out := make([]byte, 0, len(src)*3/2+1)
	acc, bits := 0, 0
	for _, b := range src {
		acc = acc<<6 | int(codes[b>>4])
		bits += 6
		acc = acc<<6 | int(codes[b&0x0f])
		bits += 6
		for bits >= 8 {
			out = append(out, byte(acc>>(bits-8)))
			bits -= 8
			acc &= 0xffff >> (16 - bits)
		}
	}
	if bits > 0 {
		out = append(out, byte(acc<<(8-bits)))
	}
	return out
}

// Decode4b6b stops at a zero byte, which ends a packet, and reports
// whether every six-bit group was a code.
func Decode4b6b(src []byte) ([]byte, bool) {
	out := make([]byte, 0, len(src)*2/3+1)
	acc, bits := 0, 0
	for _, b := range src {
		if b == 0 {
			break
		}
		acc = acc<<8 + int(b)
		bits += 8
		if bits >= 12 {
			hi := codesRev[(acc>>(bits-6))&0b111111]
			lo := codesRev[(acc>>(bits-12))&0b111111]
			if hi == 0xff || lo == 0xff {
				return nil, false
			}
			out = append(out, hi<<4+lo)
			bits -= 12
			acc &= 0xffff >> (16 - bits)
		}
	}
	return out, true
}
