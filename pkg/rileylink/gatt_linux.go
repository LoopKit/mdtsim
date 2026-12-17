package rileylink

import (
	"sync"
	"time"

	"github.com/paypal/gatt"
	log "github.com/sirupsen/logrus"

	"github.com/LoopKit/mdtsim/pkg/bluetooth"
)

// ServeGATT serves the RileyLink from Bluetooth adapter hci<hci> (the
// first with LE support when hci is negative), from its own random static
// address when address is not empty: the Identity's, which stays the same
// from run to run so the phone sees one RileyLink rather than a new one
// each time.
//
// Which adapter matters. paypal/gatt answers neither prepared (long)
// writes nor, reliably, long reads, so every command and every response
// has to fit in a single ATT operation, and a Medtronic history frame
// needs NeededMTU bytes for that. A real RileyLink is used at the 23-byte
// default, with iOS splitting longer writes for it; here the phone has to
// raise the MTU, which it does only for a Bluetooth 4.2 or later radio. So
// name the dongle rather than leave the adapter to chance.
func ServeGATT(s *Server, hci int, address string) error {
	d, err := gatt.NewDevice(bluetooth.ServerOptions(hci, address != "")...)
	if err != nil {
		return err
	}
	if address != "" {
		if err := bluetooth.SetRandomAddress(d, address); err != nil {
			return err
		}
		log.Infof("pkg rileylink; serving the RileyLink from its own address %s", address)
	}

	d.Handle(
		gatt.CentralConnected(func(c gatt.Central) {
			log.Infof("pkg rileylink; ** New connection from: %s", c.ID())
			go reportMTU(c)
		}),
		gatt.CentralDisconnected(func(c gatt.Central) {
			log.Infof("pkg rileylink; ** disconnect: %s", c.ID())
			s.SetNotify(nil)
			// gatt starts advertising again once the link is gone. Saying
			// so tells a phone that cannot find the RileyLink from one
			// that is still connected to it.
			log.Infof("pkg rileylink; advertising again as %q", s.Name())
		}),
	)

	onStateChanged := func(d gatt.Device, st gatt.State) {
		log.Infof("pkg rileylink; Bluetooth state: %s", st)
		if st != gatt.StatePoweredOn {
			return
		}
		main := gatt.NewService(gatt.MustParseUUID(MainServiceUUID))

		data := main.AddCharacteristic(gatt.MustParseUUID(DataCharUUID))
		data.HandleReadFunc(func(rsp gatt.ResponseWriter, req *gatt.ReadRequest) {
			b := s.ReadData()
			// A response the link cannot carry would be cut short here and
			// reach MinimedKit as a packet that does not decode, which
			// looks like radio trouble rather than the configuration
			// problem it is.
			if len(b) > req.Cap {
				log.Errorf("pkg rileylink; the phone can read only %d bytes of a %d-byte response; "+
					"the link needs an ATT MTU of %d", req.Cap, len(b), NeededMTU)
			}
			rsp.Write(b)
		})
		data.HandleWriteFunc(func(r gatt.Request, b []byte) byte {
			s.WriteData(b)
			return gatt.StatusSuccess
		})

		count := main.AddCharacteristic(gatt.MustParseUUID(ResponseCountUUID))
		count.HandleReadFunc(func(rsp gatt.ResponseWriter, req *gatt.ReadRequest) {
			rsp.Write([]byte{s.ResponseCount()})
		})
		count.HandleNotifyFunc(func(r gatt.Request, n gatt.Notifier) {
			log.Infof("pkg rileylink; the phone listens for responses; *** OK to talk to the pump ***")
			var nMtx sync.Mutex
			s.SetNotify(func(c uint8) {
				nMtx.Lock()
				defer nMtx.Unlock()
				if n.Done() {
					return
				}
				if _, err := n.Write([]byte{c}); err != nil {
					log.Warnf("pkg rileylink; response count not sent: %s", err)
				}
			})
		})

		name := main.AddCharacteristic(gatt.MustParseUUID(CustomNameCharUUID))
		name.HandleReadFunc(func(rsp gatt.ResponseWriter, req *gatt.ReadRequest) {
			rsp.Write([]byte(s.Name()))
		})
		name.HandleWriteFunc(func(r gatt.Request, b []byte) byte {
			if err := s.SetName(string(b)); err != nil {
				log.Warnf("pkg rileylink; not renamed: %s", err)
				return gatt.StatusUnexpectedError
			}
			log.Infof("pkg rileylink; renamed %q", string(b))
			// Advertise the new name, as a real RileyLink does after a
			// rename. While the phone is connected this only changes what
			// the next scan sees.
			if err := d.AdvertiseNameAndServices(s.Name(), []gatt.UUID{main.UUID()}); err != nil {
				log.Warnf("pkg rileylink; could not advertise the new name: %s", err)
			}
			return gatt.StatusSuccess
		})

		tick := main.AddCharacteristic(gatt.MustParseUUID(TimerTickCharUUID))
		tick.HandleReadFunc(func(rsp gatt.ResponseWriter, req *gatt.ReadRequest) { rsp.Write([]byte{0}) })
		tick.HandleNotifyFunc(func(r gatt.Request, n gatt.Notifier) {
			// A RileyLink ticks once a minute, which wakes Loop to loop.
			go func() {
				var t byte
				for !n.Done() {
					time.Sleep(time.Minute)
					t++
					n.Write([]byte{t})
				}
			}()
		})

		fw := main.AddCharacteristic(gatt.MustParseUUID(FirmwareVersionUUID))
		fw.SetValue([]byte(BLEVersion))

		led := main.AddCharacteristic(gatt.MustParseUUID(LEDModeCharUUID))
		led.HandleReadFunc(func(rsp gatt.ResponseWriter, req *gatt.ReadRequest) { rsp.Write([]byte{s.LEDMode()}) })
		led.HandleWriteFunc(func(r gatt.Request, b []byte) byte {
			if len(b) > 0 {
				s.SetLEDMode(b[0])
			}
			return gatt.StatusSuccess
		})

		if err := d.AddService(main); err != nil {
			log.Fatalf("pkg rileylink; could not add the RileyLink service: %s", err)
		}

		battery := gatt.NewService(gatt.MustParseUUID(BatteryServiceUUID))
		battery.AddCharacteristic(gatt.MustParseUUID(BatteryLevelUUID)).SetValue([]byte{100})
		if err := d.AddService(battery); err != nil {
			log.Fatalf("pkg rileylink; could not add the battery service: %s", err)
		}

		// Loop finds RileyLinks by their main service UUID.
		if err := d.AdvertiseNameAndServices(s.Name(), []gatt.UUID{main.UUID()}); err != nil {
			log.Fatalf("pkg rileylink; could not advertise: %s", err)
		}
		log.Infof("pkg rileylink; advertising as %q", s.Name())
	}
	return d.Init(onStateChanged)
}

// reportMTU says whether the link the phone settled on carries a history
// frame in each direction; gatt starts at the 23-byte default and raises
// it when the phone asks. A link too small does not fail here -- it fails
// the first time Loop reads a page -- so this is the moment to say so.
func reportMTU(c gatt.Central) {
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		mtu := c.MTU()
		if mtu <= 23 {
			continue
		}
		if mtu < NeededMTU {
			log.Errorf("pkg rileylink; the phone negotiated an ATT MTU of %d, below the %d a history frame needs "+
				"(a %d-byte write or a %d-byte read); reads of a page will be cut short",
				mtu, NeededMTU, LargestWrite, LargestResponse)
		} else {
			log.Infof("pkg rileylink; the phone negotiated an ATT MTU of %d", mtu)
		}
		return
	}
	log.Errorf("pkg rileylink; the phone kept the 23-byte default ATT MTU, too small for a Medtronic packet "+
		"(it needs %d). Use a Bluetooth 4.2 or later adapter and name it with -hci", NeededMTU)
}
