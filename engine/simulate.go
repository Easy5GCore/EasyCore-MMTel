package engine

import (
	"fmt"
	"strings"
	"time"
)

// Call states the dry run knows.
const (
	StateIdle         = "idle"          // registered and free
	StateBusy         = "busy"          // registered, the line is busy
	StateNoAnswer     = "no-answer"     // registered, rings and is not answered
	StateNotReachable = "not-reachable" // registered, the network cannot reach the UE
	StateUnregistered = "unregistered"  // not registered
)

// Scenario is a call to try: who calls whom and the state of the called
// party. Numbers may be written as digits, with a '+', or as SIP and tel
// URIs.
type Scenario struct {
	// Caller and Called are the parties. Case "term" (the default)
	// serves Called; "orig" serves Caller.
	Caller, Called string
	Case           string
	// State is the called party's state (see the State constants); the
	// default is idle.
	State string
	// Anonymous makes the call come with the caller's identity withheld.
	Anonymous bool
	Video     bool
	// History is a History-Info value, to try a call that was already
	// diverted.
	History string
	// At is the time for validity conditions; zero is now.
	At time.Time
}

// Outcome is what the call finally does in the scenario's state.
type Outcome struct {
	// Action: continue (rings the called party), reject, divert,
	// voicemail, feature, conference.
	Action  string `json:"action"`
	Code    int    `json:"code,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Service string `json:"service,omitempty"`
	Target  string `json:"target,omitempty"`
}

// Simulation is the answer to a Scenario.
type Simulation struct {
	// Decision is exactly what Decide returns for the request the
	// scenario stands for (what the TAS would get).
	Decision Decision `json:"decision"`
	// Outcome reads the decision in the scenario's state: an event
	// diversion (busy, no answer, not reachable) is applied when the
	// state is that event.
	Outcome Outcome `json:"outcome"`
	// Matched are the rules behind the outcome, "service/rule-id".
	Matched []string `json:"matched"`
	// Request is the request the scenario was turned into.
	Request Request `json:"request"`
}

// Simulate runs a scenario through Decide, the same function production
// calls, with the same lookup. Nothing is changed: a feature code is
// reported, not carried out.
func Simulate(cfg Config, sc Scenario, lookup Lookup) (Simulation, error) {
	if sc.Case == "" {
		sc.Case = "term"
	}
	if sc.Case != "orig" && sc.Case != "term" {
		return Simulation{}, fmt.Errorf("case %q is neither orig nor term", sc.Case)
	}
	switch sc.State {
	case "", StateIdle, StateBusy, StateNoAnswer, StateNotReachable, StateUnregistered:
	default:
		return Simulation{}, fmt.Errorf("state %q is not one of idle, busy, no-answer, not-reachable, unregistered", sc.State)
	}
	if strings.TrimSpace(sc.Called) == "" {
		return Simulation{}, fmt.Errorf("called party is required")
	}
	if !sc.At.IsZero() {
		at := sc.At
		cfg.Now = func() time.Time { return at }
	}
	caller, called := partyURI(cfg, sc.Caller), partyURI(cfg, sc.Called)
	req := Request{Case: sc.Case, RegState: "reg", RURI: called, From: caller, PAI: caller, Video: sc.Video,
		CallID: "dry-run", History: sc.History}
	if sc.Caller == "" {
		req.From, req.PAI = "", ""
	}
	if sc.Anonymous {
		req.From, req.PAI, req.Privacy = "sip:anonymous@anonymous.invalid", "", "id"
	}
	if sc.Case == "term" {
		req.Served = called
	} else {
		req.Served = caller
		if req.Served == "" {
			return Simulation{}, fmt.Errorf("caller is required for an originating call")
		}
	}
	if sc.State == StateUnregistered {
		req.RegState = "unreg"
	}
	d, err := Decide(cfg, req, lookup)
	if err != nil {
		return Simulation{}, err
	}
	out := Outcome{Action: d.Action, Code: d.Code, Reason: d.Reason, Service: d.Service, Target: d.Target}
	// The rules behind the outcome: setup-time ones, and the event rule
	// only when the state is that event.
	matched := []string{}
	for _, m := range d.Matched {
		if !isEventMatch(m) {
			matched = append(matched, m)
		}
	}
	if d.Action == "continue" && sc.Case == "term" {
		ev := map[string]struct{ target, name string }{
			StateBusy:         {d.Busy, "busy"},
			StateNoAnswer:     {d.NoAnswer, "no-answer"},
			StateNotReachable: {d.Unreach, "not-reachable"},
		}
		if e, ok := ev[sc.State]; ok && e.target != "" {
			out.Action, out.Target, out.Service = "divert", e.target, eventService(d, e.name)
			matched = append(matched, eventRules(d.Matched, e.name)...)
		} else if ok {
			// The event happens and nothing takes the call.
			out.Action = map[string]string{StateBusy: "reject", StateNoAnswer: "reject", StateNotReachable: "reject"}[sc.State]
			out.Code = map[string]int{StateBusy: 486, StateNoAnswer: 408, StateNotReachable: 480}[sc.State]
			out.Reason = reasonFor(out.Code)
			out.Service = ""
		}
	}
	return Simulation{Decision: d, Outcome: out, Matched: matched, Request: req}, nil
}

// eventService names the service behind an event diversion.
func eventService(d Decision, event string) string {
	if d.Service == "VM" || len(eventRules(d.Matched, event)) == 0 {
		return "VM"
	}
	return map[string]string{"busy": "CFB", "no-answer": "CFNRy", "not-reachable": "CFNRc"}[event]
}

// eventRules are the matched rules of one event.
func eventRules(matched []string, event string) []string {
	var out []string
	for _, m := range matched {
		if strings.HasPrefix(m, event+":") {
			out = append(out, strings.TrimPrefix(m, event+":"))
		}
	}
	return out
}

// partyURI turns a number or URI into the SIP URI a request carries.
func partyURI(cfg Config, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	low := strings.ToLower(p)
	if strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:") || strings.HasPrefix(low, "tel:") {
		return p
	}
	return "sip:" + p + "@" + cfg.Domain + ";user=phone"
}

// isEventMatch: a Matched entry of an event diversion ("busy:...").
func isEventMatch(m string) bool {
	for _, e := range []string{"busy:", "no-answer:", "not-reachable:"} {
		if strings.HasPrefix(m, e) {
			return true
		}
	}
	return false
}
