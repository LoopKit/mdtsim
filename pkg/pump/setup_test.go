package pump

import "testing"

// TestLoopSetupSequence walks what MinimedPumpIDSetupViewController sends
// after the model and firmware reads. Every step has to be answered, or
// setup stops with "Pump did not respond in time".
func TestLoopSetupSequence(t *testing.T) {
	a := addr(t, "636781")
	p := New(Config{Address: a, Model: "723", Reservoir: 100})

	// An x23 is asked about its radio partner. Enabled with one ID is the
	// answer that lets setup go on without pairing one.
	m, ok := replyTo(t, p, short(a, MsgReadOtherDevicesStatus))
	if !ok || m.Type != MsgReadOtherDevicesStatus || m.Body[1] != 1 {
		t.Fatalf("readOtherDevicesStatus: %v %#x", ok, m.Type)
	}
	m, ok = replyTo(t, p, short(a, MsgReadOtherDevicesIDs))
	if !ok || m.Type != MsgReadOtherDevicesIDs || m.Body[1] != 1 {
		t.Fatalf("readOtherDevicesIDs: %v %#x", ok, m.Type)
	}

	// Older pumps are asked about remotes instead. One whole ID, each
	// digit flagged as in use.
	m, ok = replyTo(t, p, short(a, MsgReadRemoteControlIDs))
	if !ok || m.Type != MsgReadRemoteControlIDs {
		t.Fatalf("readRemoteControlIDs: %v %#x", ok, m.Type)
	}
	for i := 1; i <= 6; i++ {
		if m.Body[i]&0x10 == 0 {
			t.Errorf("remote digit %d is not flagged as in use", i)
		}
	}
	if m.Body[7]&0x10 != 0 {
		t.Error("a second remote is listed")
	}

	// A basal schedule in two frames: the command is acked, then each
	// frame, and only the first frame follows a command.
	if m, ok = replyTo(t, p, short(a, MsgSetBasalProfileStandard)); !ok || m.Type != MsgPumpAck {
		t.Fatal("the basal profile command was not acked")
	}
	if m, ok = replyTo(t, p, arguments(a, MsgSetBasalProfileStandard, []byte{0x01, 40, 0, 0})); !ok || m.Type != MsgPumpAck {
		t.Fatal("the first schedule frame was not acked")
	}
	if m, ok = replyTo(t, p, arguments(a, MsgSetBasalProfileStandard, []byte{0x82})); !ok || m.Type != MsgPumpAck {
		t.Fatal("the last schedule frame was not acked")
	}
	if _, ok = replyTo(t, p, arguments(a, MsgSetBasalProfileStandard, []byte{0x83})); ok {
		t.Error("a frame after the last one was answered")
	}

	for _, c := range []byte{MsgSetMaxBolus, MsgSetMaxBasalRate, MsgSetRemoteControlID, MsgSetRemoteControlEnabled, MsgSelectBasalProfile, MsgChangeTime} {
		if m, ok = replyTo(t, p, short(a, c)); !ok || m.Type != MsgPumpAck {
			t.Fatalf("%s: the command was not acked", messageName(c))
		}
		if m, ok = replyTo(t, p, arguments(a, c, []byte{1, 1})); !ok || m.Type != MsgPumpAck {
			t.Fatalf("%s: the arguments were not acked", messageName(c))
		}
	}
}
