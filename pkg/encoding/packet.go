package encoding

// A Medtronic packet on the air is the message, a CRC-8 over it, the whole
// lot in 4b/6b, and a zero byte to mark the end -- MinimedKit's
// Radio/MinimedPacket.swift.

// EncodePacket frames a message as the pump transmits it.
func EncodePacket(message []byte) []byte {
	withCRC := make([]byte, 0, len(message)+1)
	withCRC = append(withCRC, message...)
	withCRC = append(withCRC, CRC8(message))
	return append(Encode4b6b(withCRC), 0)
}

// DecodePacket returns the message a packet carries, or nil when it is not
// 4b/6b, is empty, or its CRC does not check -- the three cases where
// MinimedPacket's initializer gives nil and Loop reports couldNotDecode.
func DecodePacket(packet []byte) []byte {
	decoded, ok := Decode4b6b(packet)
	if !ok || len(decoded) == 0 {
		return nil
	}
	message, crc := decoded[:len(decoded)-1], decoded[len(decoded)-1]
	if CRC8(message) != crc {
		return nil
	}
	return message
}
