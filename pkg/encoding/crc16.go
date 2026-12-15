package encoding

// CRC16 is the check a history page carries in its last two bytes
// (CRC16.swift): CCITT-FALSE, initialised to 0xffff, polynomial 0x1021,
// no reflection and no final xor. MinimedKit does it from a table; the
// polynomial is the same thing and is easier to read.
func CRC16(data []byte) uint16 {
	crc := uint16(0xffff)
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
