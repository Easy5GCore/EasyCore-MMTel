package daemon

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
)

const cfuDocXML = `<simservs xmlns="` + simservs.NS + `" xmlns:cp="` + simservs.NSCP + `"><communication-diversion active="true"><cp:ruleset>` +
	`<cp:rule id="u"><cp:conditions/><cp:actions><forward-to><target>tel:+15551230009</target></forward-to></cp:actions></cp:rule>` +
	`</cp:ruleset></communication-diversion></simservs>`

func decideURL(string) string {
	q := url.Values{"case": {"term"}, "reg": {"reg"}, "served": {"sip:+" + msisdn + "@" + domain + ";user=phone"}, "ruri": {"sip:+" + msisdn + "@" + domain + ";user=phone"},
		"from": {"sip:+15551230002@" + domain}, "pai": {"sip:+15551230002@" + domain}, "cid": {"c1"}}
	return "/v1/decide?" + q.Encode()
}

// Decisions are the same from the compiled form and from the XML, and the
// source is counted.
func TestDecideReadsCompiledAndFallsBack(t *testing.T) {
	s, be := newTestServer(t, testConfig())
	r := be.recs[imsi]
	r.Doc, r.ETag = []byte(cfuDocXML), store.ETag([]byte(cfuDocXML))
	be.recs[imsi] = r
	h := s.Control()

	xmlOnly := do(t, h, "GET", decideURL(""), "127.0.0.1", "").Body.String() // no compiled row
	c, err := simservs.Compile(r.Doc)
	if err != nil {
		t.Fatal(err)
	}
	r.Engine, _ = c.EngineJSON()
	r.CompiledVersion = r.Version
	be.recs[imsi] = r
	compiled := do(t, h, "GET", decideURL(""), "127.0.0.1", "").Body.String()
	if xmlOnly != compiled || !strings.Contains(compiled, `"divert"`) {
		t.Fatalf("decisions differ:\n%s\n%s", xmlOnly, compiled)
	}
	r.Engine, r.CompiledVersion = nil, r.Version+4
	be.recs[imsi] = r
	if stale := do(t, h, "GET", decideURL(""), "127.0.0.1", "").Body.String(); stale != compiled {
		t.Fatalf("a stale row changed the decision:\n%s", stale)
	}
	m := do(t, h, "GET", "/metrics", "127.0.0.1", "").Body.String()
	for _, want := range []string{
		`easyims_mmtel_decide_source_total{source="compiled"} 1`,
		`easyims_mmtel_decide_source_total{source="xml",reason="missing"} 1`,
		`easyims_mmtel_decide_source_total{source="xml",reason="stale"} 1`,
	} {
		if !strings.Contains(m, want) {
			t.Errorf("metrics lack %q:\n%s", want, m)
		}
	}
}

func TestSimulateEndpoint(t *testing.T) {
	s, be := newTestServer(t, testConfig())
	r := be.recs[imsi]
	r.Doc, r.ETag = []byte(cfuDocXML), store.ETag([]byte(cfuDocXML))
	be.recs[imsi] = r
	h := s.Control()
	rr := do(t, h, "GET", "/v1/simulate?"+url.Values{"caller": {"+15551230002"}, "called": {"+" + msisdn}}.Encode(), "127.0.0.1", "")
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	var sim engine.Simulation
	if err := json.Unmarshal(rr.Body.Bytes(), &sim); err != nil {
		t.Fatal(err)
	}
	if sim.Outcome.Action != "divert" || sim.Outcome.Service != "CFU" || len(sim.Matched) != 1 || sim.Matched[0] != "communication-diversion/u" {
		t.Fatalf("%+v", sim)
	}
	// The simulation's decision is the one a real call gets.
	real := do(t, h, "GET", decideURL(""), "127.0.0.1", "").Body.String()
	var rd engine.Decision
	_ = json.Unmarshal([]byte(real), &rd)
	if rd.Target != sim.Decision.Target || rd.Action != sim.Decision.Action || rd.History != sim.Decision.History {
		t.Fatalf("dry run and call differ:\n%+v\n%+v", rd, sim.Decision)
	}
	for _, q := range []string{"", "called=" + msisdn + "&state=asleep", "called=" + msisdn + "&at=yesterday"} {
		if rr := do(t, h, "GET", "/v1/simulate?"+q, "127.0.0.1", ""); rr.Code != 400 {
			t.Errorf("%q: %d", q, rr.Code)
		}
	}
	if len(be.puts) != 0 {
		t.Fatal("a dry run wrote")
	}
}
