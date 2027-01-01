// Package pump is a Medtronic insulin pump as Loop talks to it: it takes
// the packets a (simulated) RileyLink hears and answers them the way a
// pump would.
//
// The protocol is MinimedKit's. A message is a packet type, the pump's
// three-byte serial, a message type and a body (PumpMessage.swift). A
// command is two exchanges: a short message the pump acknowledges, then
// the arguments the pump acknowledges in turn
// (PumpOpsSession.runCommandWithArguments). That split is what makes a
// bolus uncertain rather than refused -- see Pump.Receive.
package pump

import "github.com/LoopKit/mdtsim/pkg/encoding"

// Packet types (PacketType.swift).
const (
	PacketMySentry = 0xA2
	PacketMeter    = 0xA5
	PacketCarelink = 0xA7
	PacketSensor   = 0xA8
)

// Message types, the ones Loop sends or expects (MessageType.swift).
const (
	MsgAlert                  = 0x01
	MsgMySentryPumpStatus     = 0x04
	MsgPumpAck                = 0x06
	MsgErrorResponse          = 0x15
	MsgChangeTime             = 0x40
	MsgBolus                  = 0x42
	MsgSelectBasalProfile     = 0x4a
	MsgChangeTempBasal        = 0x4c
	MsgSuspendResume          = 0x4d
	MsgButtonPress            = 0x5b
	MsgPowerOn                = 0x5d
	MsgReadTime               = 0x70
	MsgGetBattery             = 0x72
	MsgReadRemainingInsulin   = 0x73
	MsgReadFirmwareVersion    = 0x74
	MsgReadErrorStatus        = 0x75
	MsgGetHistoryPage         = 0x80
	MsgGetPumpModel           = 0x8d
	MsgReadTempBasal          = 0x98
	MsgReadSettings           = 0xc0
	MsgReadCurrentPageNumber  = 0x9d
	MsgReadPumpStatus         = 0xce
	MsgReadCurrentGlucosePage = 0xcd
	MsgGetGlucosePage         = 0x9a

	// What Loop's pump setup sends beyond the above: it checks the radio
	// options and writes the basal schedule and delivery limits.
	MsgSetBasalProfileA        = 0x30
	MsgSetBasalProfileB        = 0x31
	MsgSetMaxBolus             = 0x41
	MsgSetRemoteControlID      = 0x51
	MsgSetRemoteControlEnabled = 0x57
	MsgSetMaxBasalRate         = 0x6e
	MsgSetBasalProfileStandard = 0x6f
	MsgReadRemoteControlIDs    = 0x76
	MsgReadOtherDevicesIDs     = 0xf0
	MsgReadOtherDevicesStatus  = 0xf3
)

// bodyLong is the length of a Carelink long body; every read response and
// every set of command arguments is this size, padded with zeroes
// (CarelinkLongMessageBody.length).
const bodyLong = 65

// Message is one decoded pump message.
type Message struct {
	PacketType byte
	Address    [3]byte
	Type       byte
	Body       []byte
}

// ParseMessage reads a message off the air, or reports false when the
// packet is not one: bad 4b6b, a bad CRC, or too short to hold a message.
func ParseMessage(packet []byte) (Message, bool) {
	raw := encoding.DecodePacket(packet)
	if len(raw) < 6 {
		return Message{}, false
	}
	m := Message{PacketType: raw[0], Type: raw[4], Body: raw[5:]}
	copy(m.Address[:], raw[1:4])
	return m, true
}

// Packet frames a message for the air.
func (m Message) Packet() []byte {
	raw := make([]byte, 0, 5+len(m.Body))
	raw = append(raw, m.PacketType)
	raw = append(raw, m.Address[:]...)
	raw = append(raw, m.Type)
	raw = append(raw, m.Body...)
	return encoding.EncodePacket(raw)
}

// IsShort reports whether this is the command half of a two-part command,
// or a plain read: a one-byte body (CarelinkShortMessageBody).
func (m Message) IsShort() bool { return len(m.Body) == 1 }

// reply builds an answer from this pump, with the body padded as a real
// one pads it.
func (p *Pump) reply(msgType byte, body []byte) []byte {
	padded := make([]byte, bodyLong)
	copy(padded, body)
	return Message{PacketType: PacketCarelink, Address: p.address, Type: msgType, Body: padded}.Packet()
}

// ack is the pump's acknowledgement, whose body is a single zero byte
// (PumpAckMessageBody.length == 1).
func (p *Pump) ack() []byte {
	return Message{PacketType: PacketCarelink, Address: p.address, Type: MsgPumpAck, Body: []byte{0}}.Packet()
}
