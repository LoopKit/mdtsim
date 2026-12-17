package rileylink

// What a BLE link to the simulated RileyLink has to carry.
//
// The RileyLink's own characteristics are tiny, but the data
// characteristic carries whole radio packets, and the phone reads and
// writes them in one go. These sizes are what decides whether the
// transport works at all: a link too small does not fail at connect time,
// it fails the first time Loop reads a history page.
//
// They are sized for the longest Medtronic packet, which is also right for
// a RileyLink shared with the pod simulator: an Eros packet (five header
// bytes, thirty-one of body and a CRC) is less than half as long.
const (
	// longestMessage is a Medtronic message with a long body: the packet
	// type, the pump's three-byte serial and the message type, a 65-byte
	// body (CarelinkLongMessageBody), and the CRC-8 after it.
	longestMessage = 1 + 3 + 1 + 65 + 1

	// LongestPacket is that message on the air: 4b/6b coding sends six
	// bits for every nibble, so three bytes for every two and a part byte
	// rounded up, and a zero byte ends the packet.
	//
	// A history frame fills a long body, so this is not a theoretical
	// maximum. It is what reading history costs -- and reading history is
	// the only way a bolus Loop could not confirm is ever settled.
	LongestPacket = (longestMessage*3+1)/2 + 1

	// LargestResponse is the longest the phone reads from the data
	// characteristic in one ATT read: a SendAndListen's response code,
	// RSSI and packet counter before the packet the radio heard.
	LargestResponse = 1 + 1 + 1 + LongestPacket

	// LargestWrite is the longest command the phone writes to it: the
	// length byte and the opcode before SendAndListen's parameters and
	// the packet to send.
	LargestWrite = 1 + 1 + sendAndListenParams + LongestPacket

	// NeededMTU is the smallest ATT MTU that carries both. paypal/gatt
	// answers neither prepared (long) writes nor, reliably, long reads, so
	// each has to fit in a single operation: a write costs three bytes of
	// ATT header, a read one.
	NeededMTU = max(LargestWrite+3, LargestResponse+1)
)
