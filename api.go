package main

import (
	"encoding/json"
	"net/http"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/LoopKit/mdtsim/pkg/pump"
)

// apiHandler shows the pump's state and lets a tester steer it:
//
//	GET  /status           the pump, what it delivered, and what happened lately
//	POST /silence          {"mode":"arguments"}   what the next bolus meets:
//	                       none, command, arguments or lost (see -silence)
//	POST /outage           {"on":true}            out of the RileyLink's range
//	                       {"seconds":300}        the same, for a while
//	                       {"on":false}           back in range
//	POST /pump             {"model":"522","reservoir":80,"battery":1.25,
//	                        "suspended":true,"primed":false,
//	                        "message":true,
//	                        "emptyReservoir":true}  any of these; the rest stay
//	POST /press            {"button":"esc"}       or act, on the pump itself
//
// Every POST answers with the status that results.
func apiHandler(p *pump.Pump, rileyLink func() string) http.Handler {
	mux := http.NewServeMux()
	status := func(w http.ResponseWriter) {
		writeJSON(w, struct {
			pump.State
			RileyLink string   `json:"rileyLink"`
			Models    []string `json:"models"`
		}{p.State(), rileyLink(), pump.Models})
	}
	// post runs change on a decoded body and answers with the status.
	post := func(path string, change func(body map[string]json.RawMessage) error) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "POST to "+path, http.StatusMethodNotAllowed)
				return
			}
			body := map[string]json.RawMessage{}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
				http.Error(w, "the body is not a JSON object: "+err.Error(), http.StatusBadRequest)
				return
			}
			if err := change(body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			status(w)
		})
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(indexHTML))
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) { status(w) })

	post("/silence", func(body map[string]json.RawMessage) error {
		var mode string
		if err := field(body, "mode", &mode); err != nil {
			return err
		}
		s, err := pump.ParseSilence(mode)
		if err != nil {
			return err
		}
		p.Silence(s, pump.MsgBolus)
		log.Warnf("api; the next bolus meets silence %q", s)
		return nil
	})

	post("/outage", func(body map[string]json.RawMessage) error {
		if _, ok := body["seconds"]; ok {
			var seconds float64
			if err := field(body, "seconds", &seconds); err != nil {
				return err
			}
			if seconds <= 0 || seconds > 86400 {
				return errorf("an outage lasts up to a day of seconds, not %g", seconds)
			}
			d := time.Duration(seconds * float64(time.Second))
			p.OutageFor(d)
			log.Warnf("api; the pump is out of range for %s", d)
			return nil
		}
		var on bool
		if err := field(body, "on", &on); err != nil {
			return err
		}
		p.SetOutOfRange(on)
		log.Warnf("api; the pump is out of range: %v", on)
		return nil
	})

	post("/press", func(body map[string]json.RawMessage) error {
		var button string
		if err := field(body, "button", &button); err != nil {
			return err
		}
		switch button {
		case "esc":
			p.Press(pump.ButtonESC)
		case "act":
			p.Press(pump.ButtonACT)
		default:
			return errorf("%q is not esc or act", button)
		}
		return nil
	})

	post("/tempBasal", func(body map[string]json.RawMessage) error {
		var rate, minutes float64
		if err := field(body, "rate", &rate); err != nil {
			return err
		}
		if err := field(body, "minutes", &minutes); err != nil {
			return err
		}
		return p.SetTempBasal(rate, time.Duration(minutes*float64(time.Minute)))
	})

	post("/pump", func(body map[string]json.RawMessage) error {
		if len(body) == 0 {
			return errorf("give at least one of model, reservoir, battery, suspended, primed, message and emptyReservoir")
		}
		for name := range body {
			switch name {
			case "model", "reservoir", "battery", "suspended", "primed", "message", "emptyReservoir":
			default:
				return errorf("%q is not model, reservoir, battery, suspended, primed, message or emptyReservoir", name)
			}
		}
		// Read everything before changing anything, so a bad value
		// leaves the pump as it was.
		var (
			model              string
			reservoir, battery float64
			suspended          bool
			primed, message    bool
			emptyReservoir     bool
		)
		for name, into := range map[string]interface{}{
			"model": &model, "reservoir": &reservoir, "battery": &battery, "suspended": &suspended,
			"primed": &primed, "message": &message, "emptyReservoir": &emptyReservoir,
		} {
			if _, ok := body[name]; ok {
				if err := field(body, name, into); err != nil {
					return err
				}
			}
		}
		if _, ok := body["model"]; ok && !pump.KnownModel(model) {
			return errorf("%q is not a pump model", model)
		}
		if _, ok := body["reservoir"]; ok && (reservoir < 0 || reservoir > 300) {
			return errorf("a reservoir holds 0 to 300 U, not %g", reservoir)
		}
		if _, ok := body["battery"]; ok && (battery < 0 || battery > 2) {
			return errorf("a battery is 0 to 2 V, not %g", battery)
		}
		if _, ok := body["reservoir"]; ok {
			if err := p.SetReservoir(reservoir); err != nil {
				return err
			}
		}
		if _, ok := body["battery"]; ok {
			if err := p.SetBattery(battery); err != nil {
				return err
			}
		}
		if _, ok := body["model"]; ok {
			if err := p.SetModel(model); err != nil {
				return err
			}
			log.Warnf("api; the pump is now a %s", model)
		}
		if _, ok := body["suspended"]; ok {
			p.Suspend(suspended)
		}
		if _, ok := body["primed"]; ok {
			if primed {
				p.Prime()
			} else {
				p.Rewind()
			}
		}
		if _, ok := body["message"]; ok {
			p.SetMessage(message)
		}
		if _, ok := body["emptyReservoir"]; ok {
			p.SetEmptyReservoir(emptyReservoir)
		}
		return nil
	})
	return mux
}

// serveAPI serves the web page and the API on addr until the process ends.
func serveAPI(addr string, p *pump.Pump, rileyLink func() string) {
	log.Infof("web page and API on %s", addr)
	if err := http.ListenAndServe(addr, apiHandler(p, rileyLink)); err != nil {
		log.Errorf("the web page and API stopped: %s", err)
	}
}

// field decodes body[name] into v, and says which field was wrong.
func field(body map[string]json.RawMessage, name string, v interface{}) error {
	raw, ok := body[name]
	if !ok {
		return errorf("%q is missing", name)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return errorf("%q is the wrong kind of value: %s", name, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
