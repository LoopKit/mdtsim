package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LoopKit/mdtsim/pkg/pump"
)

type status struct {
	Model      string   `json:"model"`
	Serial     string   `json:"serial"`
	Reservoir  float64  `json:"reservoir"`
	Battery    float64  `json:"battery"`
	Suspended  bool     `json:"suspended"`
	Primed     bool     `json:"primed"`
	Message    bool     `json:"message"`
	Silence    string   `json:"silence"`
	OutOfRange bool     `json:"outOfRange"`
	OutageEnds *string  `json:"outageEnds"`
	RileyLink  string   `json:"rileyLink"`
	Models     []string `json:"models"`
	Delivered  []struct {
		Units float64 `json:"units"`
	} `json:"delivered"`
}

func testAPI(t *testing.T) (*pump.Pump, func(method, path, body string) (int, status, string)) {
	t.Helper()
	p := pump.New(pump.Config{Address: [3]byte{0x63, 0x67, 0x81}})
	srv := httptest.NewServer(apiHandler(p, func() string { return "a RileyLink" }))
	t.Cleanup(srv.Close)
	return p, func(method, path, body string) (int, status, string) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		rsp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer rsp.Body.Close()
		var raw strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := rsp.Body.Read(buf)
			raw.Write(buf[:n])
			if err != nil {
				break
			}
		}
		var s status
		if rsp.StatusCode == http.StatusOK && strings.HasPrefix(rsp.Header.Get("Content-Type"), "application/json") {
			if err := json.Unmarshal([]byte(raw.String()), &s); err != nil {
				t.Fatalf("%s %s: %s in %s", method, path, err, raw.String())
			}
		}
		return rsp.StatusCode, s, raw.String()
	}
}

func TestStatus(t *testing.T) {
	_, call := testAPI(t)
	code, s, raw := call("GET", "/status", "")
	if code != 200 || s.Serial != "636781" || s.Model != "723" || s.Silence != "none" || s.RileyLink != "a RileyLink" {
		t.Fatalf("status %d: %+v", code, s)
	}
	if len(s.Models) == 0 || !strings.Contains(raw, `"delivered": []`) {
		t.Fatalf("models %v; an empty delivered list should be [], in %s", s.Models, raw)
	}
}

func TestSilenceOverTheAPI(t *testing.T) {
	_, call := testAPI(t)
	for _, mode := range []string{"arguments", "lost", "command", "none"} {
		if code, s, _ := call("POST", "/silence", `{"mode":"`+mode+`"}`); code != 200 || s.Silence != mode {
			t.Errorf("%s: %d, silence %q", mode, code, s.Silence)
		}
	}
	for _, bad := range []string{`{"mode":"maybe"}`, `{}`, `{"mode":3}`, `not json`} {
		if code, _, _ := call("POST", "/silence", bad); code != 400 {
			t.Errorf("%s: %d, expected 400", bad, code)
		}
	}
	if code, _, _ := call("GET", "/silence", ""); code != 405 {
		t.Errorf("GET /silence: %d, expected 405", code)
	}
	if _, s, _ := call("GET", "/status", ""); s.Silence != "none" {
		t.Errorf("a refused request changed the silence to %q", s.Silence)
	}
}

func TestOutageOverTheAPI(t *testing.T) {
	_, call := testAPI(t)
	if code, s, _ := call("POST", "/outage", `{"on":true}`); code != 200 || !s.OutOfRange || s.OutageEnds != nil {
		t.Fatalf("on: %d %+v", code, s)
	}
	if code, s, _ := call("POST", "/outage", `{"on":false}`); code != 200 || s.OutOfRange {
		t.Fatalf("off: %d %+v", code, s)
	}
	if code, s, _ := call("POST", "/outage", `{"seconds":90}`); code != 200 || !s.OutOfRange || s.OutageEnds == nil {
		t.Fatalf("timed: %d %+v", code, s)
	}
	for _, bad := range []string{`{"seconds":0}`, `{"seconds":-5}`, `{"seconds":1e9}`, `{"on":"yes"}`, `{}`} {
		if code, _, _ := call("POST", "/outage", bad); code != 400 {
			t.Errorf("%s: %d, expected 400", bad, code)
		}
	}
}

func TestPumpOverTheAPI(t *testing.T) {
	_, call := testAPI(t)
	code, s, _ := call("POST", "/pump", `{"model":"522","reservoir":80,"battery":1.25,"suspended":true}`)
	if code != 200 || s.Model != "522" || s.Reservoir != 80 || s.Battery != 1.25 || !s.Suspended {
		t.Fatalf("%d %+v", code, s)
	}
	// One field leaves the rest alone.
	if code, s, _ := call("POST", "/pump", `{"suspended":false}`); code != 200 || s.Model != "522" || s.Reservoir != 80 || s.Suspended {
		t.Fatalf("%d %+v", code, s)
	}
	for _, bad := range []string{`{}`, `{"model":"999"}`, `{"reservoir":500}`, `{"battery":"low"}`, `{"colour":"blue"}`, `{"model":"723","reservoir":-1}`, `{"reservoir":10,"battery":9}`} {
		if code, _, _ := call("POST", "/pump", bad); code != 400 {
			t.Errorf("%s: %d, expected 400", bad, code)
		}
	}
	// A request with one bad value changes nothing.
	if _, s, _ := call("GET", "/status", ""); s.Model != "522" || s.Reservoir != 80 {
		t.Errorf("a refused request changed the pump: %+v", s)
	}
}

func TestPageAndNotFound(t *testing.T) {
	_, call := testAPI(t)
	if code, _, raw := call("GET", "/", ""); code != 200 || !strings.Contains(raw, "Medtronic pump simulator") {
		t.Fatalf("/: %d", code)
	}
	if code, _, _ := call("GET", "/nothing", ""); code != 404 {
		t.Fatalf("/nothing: %d, expected 404", code)
	}
}

func TestPress(t *testing.T) {
	_, call := testAPI(t)
	if code, _, body := call("POST", "/press", `{"button":"esc"}`); code != 200 || !strings.Contains(body, `"screen": "status"`) {
		t.Errorf("answered %d %s", code, body)
	}
	if code, _, _ := call("POST", "/press", `{"button":"up"}`); code != 400 {
		t.Errorf("an unknown button answered %d, expected 400", code)
	}
}

func TestEmptyReservoir(t *testing.T) {
	_, call := testAPI(t)
	if code, s, body := call("POST", "/pump", `{"emptyReservoir":true}`); code != 200 || !s.Suspended || !strings.Contains(body, `"emptyReservoir": true`) {
		t.Errorf("answered %d %s", code, body)
	}
}

func TestPrimedAndMessage(t *testing.T) {
	_, call := testAPI(t)
	if code, s, _ := call("GET", "/status", ""); code != 200 || !s.Primed || s.Message {
		t.Fatalf("starts as %d %+v, expected primed with no message", code, s)
	}
	if code, s, _ := call("POST", "/pump", `{"primed":false,"message":true}`); code != 200 || s.Primed || !s.Message {
		t.Errorf("answered %d %+v", code, s)
	}
	if code, s, _ := call("POST", "/pump", `{"primed":true}`); code != 200 || !s.Primed || !s.Message {
		t.Errorf("answered %d %+v", code, s)
	}
}
