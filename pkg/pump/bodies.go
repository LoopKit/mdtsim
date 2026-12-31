package pump

import (
	"fmt"
	"math"
	"time"
)

// The bodies a pump sends back. Each is padded to 65 bytes by reply();
// the lengths and offsets are the ones MinimedKit reads.

// modelBody is what GetPumpModelCarelinkMessageBody reads: the model's
// three ASCII digits at offset 2.
func modelBody(model string) []byte {
	b := []byte{0x09, byte(len(model))}
	return append(b, []byte(model)...)
}

// statusBody is ReadPumpStatusMessageBody: bolusing at 2, suspended at 3.
// MinimedKit does not read readiness, at 1.
func statusBody(readiness byte, bolusing, suspended bool) []byte {
	flag := func(v bool) byte {
		if v {
			return 1
		}
		return 0
	}
	return []byte{0x03, readiness, flag(bolusing), flag(suspended)}
}

// reservoirBody is ReadRemainingInsulinMessageBody, which reads the
// strokes remaining as a big-endian pair at 3..4 for the x23 and later,
// and at 1..2 for older pumps, divided by the model's pulses per unit.
func reservoirBody(units float64, model string) []byte {
	pulses := 20
	if generation(model) >= 23 {
		pulses = 40
	}
	strokes := int(math.Round(units * float64(pulses)))
	if generation(model) >= 23 {
		return []byte{0x04, 0, 0, byte(strokes >> 8), byte(strokes)}
	}
	return []byte{0x02, byte(strokes >> 8), byte(strokes)}
}

// batteryBody is GetBatteryCarelinkMessageBody: the volts as a big-endian
// pair at 1..3, in hundredths.
func batteryBody(volts float64) []byte {
	v := int(math.Round(volts * 100))
	return []byte{0x03, 0x00, byte(v >> 8), byte(v)}
}

// timeBody is ReadTimeCarelinkMessageBody: hour, minute, second, then the
// year as a big-endian pair, month and day.
func timeBody(t time.Time) []byte {
	return []byte{
		0x07,
		byte(t.Hour()), byte(t.Minute()), byte(t.Second()),
		byte(t.Year() >> 8), byte(t.Year()),
		byte(t.Month()), byte(t.Day()),
	}
}

func firmwareBody() []byte {
	s := "VER 2.4A1.1"
	return append([]byte{byte(len(s))}, []byte(s)...)
}

// otherDevicesStatusBody says the pump's radio partner option is on
// (ReadOtherDevicesStatusMessageBody reads byte 1).
func otherDevicesStatusBody() []byte {
	return []byte{1, 1}
}

// otherDevicesIDsBody lists one partner: a count in byte 1, then each ID
// as four bytes starting at byte 3 (ReadOtherDevicesIDsMessageBody).
func otherDevicesIDsBody() []byte {
	return []byte{6, 1, 0, 0x01, 0x02, 0x03, 0x04}
}

// remoteControlIDsBody lists one remote, 999999: six digits from byte 1,
// each with the 0x10 bit set to say it is in use
// (ReadRemoteControlIDsMessageBody).
func remoteControlIDsBody() []byte {
	return []byte{0, 0x19, 0x19, 0x19, 0x19, 0x19, 0x19}
}

// decodeBolus reads the dose out of a bolus command's arguments, the
// inverse of BolusCarelinkMessageBody: a length byte then that many bytes
// of strokes, which are 40ths of a unit on the x23 and later and 10ths
// before.
func decodeBolus(body []byte, model string) float64 {
	if len(body) < 2 {
		return 0
	}
	n := int(body[0])
	if n < 1 || n > 2 || len(body) < 1+n {
		return 0
	}
	strokes := 0
	for _, b := range body[1 : 1+n] {
		strokes = strokes<<8 | int(b)
	}
	return float64(strokes) / float64(insulinBitPackingScale(model))
}

// decodeMaxBolus reads the inverse of ChangeMaxBolusMessageBody: a length
// byte, then that many bytes of 10ths of a unit.
func decodeMaxBolus(body []byte) (float64, bool) {
	if len(body) < 2 {
		return 0, false
	}
	n := int(body[0])
	if n < 1 || n > 2 || len(body) < 1+n {
		return 0, false
	}
	tenths := 0
	for _, b := range body[1 : 1+n] {
		tenths = tenths<<8 | int(b)
	}
	return float64(tenths) / 10, true
}

func messageName(t byte) string {
	switch t {
	case MsgPumpAck:
		return "pumpAck"
	case MsgBolus:
		return "bolus"
	case MsgPowerOn:
		return "powerOn"
	case MsgGetPumpModel:
		return "getPumpModel"
	case MsgReadPumpStatus:
		return "readPumpStatus"
	case MsgReadRemainingInsulin:
		return "readRemainingInsulin"
	case MsgGetBattery:
		return "getBattery"
	case MsgReadTime:
		return "readTime"
	case MsgSuspendResume:
		return "suspendResume"
	case MsgButtonPress:
		return "buttonPress"
	case MsgReadTempBasal:
		return "readTempBasal"
	case MsgChangeTempBasal:
		return "changeTempBasal"
	case MsgReadSettings:
		return "readSettings"
	case MsgGetHistoryPage:
		return "getHistoryPage"
	case MsgSetBasalProfileStandard, MsgSetBasalProfileA, MsgSetBasalProfileB:
		return "setBasalProfile"
	case MsgSetMaxBolus:
		return "setMaxBolus"
	case MsgSetMaxBasalRate:
		return "setMaxBasalRate"
	case MsgSetRemoteControlID:
		return "setRemoteControlID"
	case MsgSetRemoteControlEnabled:
		return "setRemoteControlEnabled"
	case MsgReadRemoteControlIDs:
		return "readRemoteControlIDs"
	case MsgReadOtherDevicesIDs:
		return "readOtherDevicesIDs"
	case MsgReadOtherDevicesStatus:
		return "readOtherDevicesStatus"
	}
	return fmt.Sprintf("message %#x", t)
}

// silenceName says what a silence does, from the phone's side: an
// uncertain delivery is one where the phone gets no acknowledgement of the
// dose, and the two uncertain cases differ only in whether the pump got it.
func silenceName(s Silence) string {
	switch s {
	case SilenceCommand:
		return "the pump does not acknowledge the first bolus packet (which carries no amount), so the phone never sends the amount: certainly not delivered"
	case SilenceArguments:
		return "the phone sends the amount and gets no acknowledgement; the pump received it and delivers: uncertain to the phone, delivered"
	case SilenceLost:
		return "the phone sends the amount and gets no acknowledgement; the pump never received it: uncertain to the phone, not delivered"
	}
	return "the pump acknowledges both bolus packets and delivers"
}
