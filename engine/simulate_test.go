package engine

import (
	"reflect"
	"strings"
	"testing"
)

func simOf(t *testing.T, body string, sc Scenario) Simulation {
	t.Helper()
	sim, err := Simulate(cfg, sc, lookupOf(subFromXML(t, body)))
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

func evXML(cond, target string) string {
	return `<communication-diversion active="true"><cp:ruleset><cp:rule id="` + cond + `"><cp:conditions><` + cond + `/></cp:conditions>` +
		`<cp:actions><forward-to><target>` + target + `</target></forward-to></cp:actions></cp:rule></cp:ruleset></communication-diversion>`
}

func TestSimulateEventStates(t *testing.T) {
	for _, c := range []struct{ cond, state, service string }{
		{"busy", StateBusy, "CFB"}, {"no-answer", StateNoAnswer, "CFNRy"}, {"not-reachable", StateNotReachable, "CFNRc"},
	} {
		body := evXML(c.cond, "+15125550111")
		sim := simOf(t, body, Scenario{Caller: "+15125550200", Called: "+15125550100", State: c.state})
		if sim.Outcome.Action != "divert" || sim.Outcome.Service != c.service || !strings.Contains(sim.Outcome.Target, "15125550111") ||
			!reflect.DeepEqual(sim.Matched, []string{"communication-diversion/" + c.cond}) {
			t.Errorf("%s: %+v", c.state, sim)
		}
		// The same rule does nothing while the line is free.
		idle := simOf(t, body, Scenario{Caller: "+15125550200", Called: "+15125550100"})
		if idle.Outcome.Action != "continue" || len(idle.Matched) != 0 {
			t.Errorf("idle: %+v", idle)
		}
	}
	// An event with no forward: the network's own answer.
	sim := simOf(t, "", Scenario{Caller: "+15125550200", Called: "+15125550100", State: StateBusy})
	if sim.Outcome.Action != "reject" || sim.Outcome.Code != 486 {
		t.Errorf("%+v", sim.Outcome)
	}
}

func TestSimulateRulesAndStates(t *testing.T) {
	// CFU: the rule that matched is named, and the decision is Decide's.
	sim := simOf(t, cfuXML(""), Scenario{Caller: "+15125550200", Called: "+15125550100"})
	if sim.Outcome.Action != "divert" || sim.Outcome.Service != "CFU" || !reflect.DeepEqual(sim.Matched, []string{"communication-diversion/r"}) {
		t.Fatalf("%+v", sim)
	}
	want, err := Decide(cfg, sim.Request, lookupOf(subFromXML(t, cfuXML(""))))
	if err != nil || !reflect.DeepEqual(want, sim.Decision) {
		t.Fatalf("the dry run is not Decide:\n%+v\n%+v (%v)", want, sim.Decision, err)
	}
	// Anonymous caller against anonymous call rejection.
	acr := `<incoming-communication-barring active="true"><cp:ruleset><cp:rule id="acr"><cp:conditions><anonymous/></cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></incoming-communication-barring>`
	sim = simOf(t, acr, Scenario{Caller: "+15125550200", Called: "+15125550100", Anonymous: true})
	if sim.Outcome.Code != 433 || sim.Outcome.Service != "ACR" || !reflect.DeepEqual(sim.Matched, []string{"incoming-communication-barring/acr"}) {
		t.Fatalf("%+v", sim)
	}
	if sim = simOf(t, acr, Scenario{Caller: "+15125550200", Called: "+15125550100"}); sim.Outcome.Action != "continue" {
		t.Fatalf("%+v", sim)
	}
	// Not registered: a CFNL rule.
	nl := `<communication-diversion active="true"><cp:ruleset><cp:rule id="nl"><cp:conditions><not-registered/></cp:conditions><cp:actions><forward-to><target>+15125550111</target></forward-to></cp:actions></cp:rule></cp:ruleset></communication-diversion>`
	if sim = simOf(t, nl, Scenario{Caller: "+15125550200", Called: "+15125550100", State: StateUnregistered}); sim.Outcome.Service != "CFNL" {
		t.Fatalf("%+v", sim)
	}
	// Originating barring applies to the caller's own services.
	ocb := `<outgoing-communication-barring active="true"><cp:ruleset><cp:rule id="intl"><cp:conditions><international/></cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></outgoing-communication-barring>`
	sim = simOf(t, ocb, Scenario{Case: "orig", Caller: "+15125550100", Called: "011442071234567"})
	if sim.Outcome.Action != "reject" || sim.Outcome.Service != "OCB" || !reflect.DeepEqual(sim.Matched, []string{"outgoing-communication-barring/intl"}) {
		t.Fatalf("%+v", sim)
	}
}

func TestSimulateRefusesWhatItCannotRun(t *testing.T) {
	l := lookupOf(subFromXML(t, ""))
	for _, sc := range []Scenario{{Caller: "+1"}, {Called: "+1", State: "asleep"}, {Called: "+1", Case: "x"}, {Case: "orig", Called: "+1"}} {
		if _, err := Simulate(cfg, sc, l); err == nil {
			t.Errorf("%+v was accepted", sc)
		}
	}
	// An unknown subscriber continues, not known.
	sim, err := Simulate(cfg, Scenario{Caller: "+15125550200", Called: "+19995550000"}, l)
	if err != nil || sim.Decision.Known || sim.Outcome.Action != "continue" {
		t.Fatalf("%v %+v", err, sim)
	}
}
