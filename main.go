// mdtsim is a Medtronic insulin pump as Loop sees it: a simulated pump
// behind a simulated RileyLink, served over Bluetooth from a Linux adapter
// so that a phone can pair it and loop with it.
//
// What it is for is uncertain delivery -- a bolus the pump took and Loop
// could not hear it take -- which is hard to produce with real hardware and
// is the state most likely to be mishandled. Arm it with -silence
// arguments, bolus from the phone, and watch Loop decide what to believe.
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/LoopKit/mdtsim/pkg/pump"
	"github.com/LoopKit/mdtsim/pkg/rileylink"
)

func main() {
	serial := flag.String("serial", "636781", "the pump's serial: the six hex digits entered in Loop when the pump is added")
	model := flag.String("model", "723", "the pump model. The generation (the last two digits) decides how a dose is packed: an x23 and later takes 40ths of a unit, earlier pumps 10ths")
	reservoir := flag.Float64("reservoir", 150, "units of insulin in the reservoir")
	silence := flag.String("silence", "none", "leave half of the next bolus command unanswered: none, command (Loop never sends the dose, so nothing is delivered), arguments (the pump takes the dose and Loop does not hear it, which is uncertain delivery) or lost (the dose never reaches the pump: uncertain to Loop, and nothing is delivered). A running simulator changes on a signal: USR1 for arguments, USR2 for lost, HUP for none")
	hci := flag.Int("hci", -1, "Bluetooth adapter to serve the RileyLink from: 0 for hci0, -1 for the first with LE support. A history frame needs a bigger ATT MTU than a Pi 3B's own 4.1 radio will negotiate, so name a 4.2 or later dongle")
	rlFile := flag.String("rileylink", "rileylink.toml", "the simulated RileyLink's address and name, so the phone sees the same one from run to run")
	rlName := flag.String("rlname", "", "name the simulated RileyLink, and keep the name (at most 29 characters). Without it, a name Loop gave it, else \":: Fake RileyLink NN ::\" from the last number of this machine's IP address")
	api := flag.String("api", ":8081", "address for the web page and the HTTP API, which show the pump and change the silence, the range and the model while it runs; empty for neither")
	trace := flag.Bool("v", false, "log every packet")
	quiet := flag.Bool("q", false, "log less")
	flag.Parse()

	switch {
	case *trace:
		log.SetLevel(log.TraceLevel)
	case *quiet:
		log.SetLevel(log.WarnLevel)
	default:
		log.SetLevel(log.InfoLevel)
	}

	address, err := parseSerial(*serial)
	if err != nil {
		fatalf("-serial: %s", err)
	}
	if !pump.KnownModel(*model) {
		fatalf("-model: %q is not one of %s", *model, strings.Join(pump.Models, ", "))
	}
	wanted, err := pump.ParseSilence(*silence)
	if err != nil {
		fatalf("-silence: %s", err)
	}

	p := pump.New(pump.Config{Address: address, Model: *model, Reservoir: *reservoir})
	if wanted != pump.SilenceNone {
		// Armed before the phone can ask for anything, so the first bolus
		// is the one that goes wrong.
		p.Silence(wanted, pump.MsgBolus)
		log.Warnf("the next bolus will have its %s half unanswered", *silence)
	}

	// The RileyLink keeps its address and name from run to run, as a real
	// one does, so the phone does not see a new RileyLink each time.
	id, err := rileylink.LoadIdentity(*rlFile)
	if err != nil {
		fatalf("could not read the RileyLink's identity: %s", err)
	}
	if *rlName != "" {
		if err := rileylink.CheckName(*rlName); err != nil {
			fatalf("-rlname: %s", err)
		}
		if err := id.SetName(*rlName); err != nil {
			fatalf("could not keep the RileyLink's name: %s", err)
		}
	}
	name := id.CurrentName()
	if err := rileylink.CheckName(name); err != nil {
		fatalf("%s: %s; name it with -rlname", *rlFile, err)
	}

	server := rileylink.NewServer(rileylink.NewFirmware(p), name, func(name string) {
		if err := id.SetName(name); err != nil {
			log.Warnf("could not keep the name %q: %s", name, err)
		}
	})

	log.Infof("a Medtronic %s with %.0f U; add it in Loop as pump ID %s",
		*model, *reservoir, strings.ToUpper(*serial))
	if err := rileylink.ServeGATT(server, *hci, id.Address); err != nil {
		fatalf("could not serve the RileyLink: %s", err)
	}

	go func() {
		for range time.Tick(time.Second) {
			p.Tick()
		}
	}()

	if *api != "" {
		go serveAPI(*api, p, server.Name)
	}

	// ServeGATT returns once the adapter is open: gatt serves from its own
	// goroutines, so returning from main here would end the simulator
	// before Bluetooth had powered on. Stay until told to stop.
	// The silence can be changed while the phone stays connected, so one
	// pairing and one history serve a whole run of cases.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGHUP)
	for sig := range signals {
		switch sig {
		case syscall.SIGUSR1:
			p.Silence(pump.SilenceArguments, pump.MsgBolus)
			log.Warnf("%s: the next bolus is taken and not acknowledged", sig)
		case syscall.SIGUSR2:
			p.Silence(pump.SilenceLost, pump.MsgBolus)
			log.Warnf("%s: the next bolus never reaches the pump", sig)
		case syscall.SIGHUP:
			p.Silence(pump.SilenceNone, pump.MsgBolus)
			log.Warnf("%s: answering every bolus", sig)
		default:
			log.Infof("stopping on %s", sig)
			return
		}
	}
}

// parseSerial reads the pump ID the way Loop takes it: six hex digits,
// which are the three address bytes every message carries.
func parseSerial(s string) ([3]byte, error) {
	var a [3]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 3 {
		return a, fmt.Errorf("a pump serial is six hex digits, such as 636781; %q is not", s)
	}
	copy(a[:], b)
	return a, nil
}

func errorf(format string, args ...interface{}) error {
	return fmt.Errorf(format, args...)
}

func fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "mdtsim: "+format+"\n", args...)
	os.Exit(1)
}
