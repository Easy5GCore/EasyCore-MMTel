package engine

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
	"github.com/Easy5GCore/EasyCore-MMTel/xcap"
)

// The compiled view must decide exactly as the XML does: for many real
// and generated documents, the engine form equals what Read returns, and
// every scenario gives the same simulation from either.

func corpusDocs(t *testing.T) []string {
	t.Helper()
	var docs []string
	// The fuzz corpora seeds of the document parser.
	files, _ := filepath.Glob("../simservs/testdata/fuzz/FuzzCheck/*")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "[]byte(") {
				u, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(l, "[]byte("), ")"))
				if err == nil {
					docs = append(docs, u)
				}
			}
		}
	}
	if len(docs) < 5 {
		t.Fatalf("only %d seed documents found", len(docs))
	}
	// The documents the characterization tests use.
	for _, c := range []string{"", "<busy/>", "<no-answer/>", "<not-reachable/>", "<not-registered/>", "<anonymous/>", "<rule-deactivated/>",
		"<international/>", "<media>video</media>", "<cp:sphere value=\"work\"/>", "<busy/><no-answer/>",
		`<cp:identity><cp:one id="tel:+15125550200"/></cp:identity>`,
		`<cp:validity><cp:from>2020-01-01T00:00:00Z</cp:from><cp:until>2099-01-01T00:00:00Z</cp:until></cp:validity>`} {
		docs = append(docs, charHead+cfuXML(c)+charFoot, charHead+icbXML(c)+charFoot)
	}
	// The provisioned default, and with every form field turned on.
	d := simservs.NewDocument(simservs.DefaultProvision())
	docs = append(docs, string(xcap.MarshalDocument(d)))
	return docs
}

var (
	conds = []string{"<busy/>", "<no-answer/>", "<not-reachable/>", "<not-registered/>", "<anonymous/>", "<roaming/>", "<international/>",
		"<international-exHC/>", "<communication-diverted/>", "<rule-deactivated/>", "<media>audio</media>", "<media>video</media>",
		`<cp:identity><cp:one id="tel:+15125550200"/><cp:one id="sip:x@example.com"/></cp:identity>`,
		`<cp:identity><cp:many domain="example.com"><cp:except id="sip:a@example.com"/></cp:many></cp:identity>`,
		`<cp:identity><cp:many/></cp:identity>`,
		`<cp:validity><cp:from>2020-01-01T00:00:00Z</cp:from><cp:until>2099-01-01T00:00:00Z</cp:until></cp:validity>`,
		`<cp:validity><cp:from>2001-01-01T00:00:00Z</cp:from><cp:until>2002-01-01T00:00:00Z</cp:until></cp:validity>`,
		`<cp:sphere value="work"/>`, `<presence-status/>`, `<ocp:external-list/>`}
	targets = []string{"tel:+15125550111", "15125550112", "+1-512-555-0113", "sip:+15125550114@" + dom, "sip:bob@example.com", "", "tel:+15125550100",
		"tel:+15125550999", "voicemail"}
)

func genRule(r *rand.Rand, id string, forward bool) string {
	var cs strings.Builder
	for i := 0; i < r.Intn(4); i++ {
		cs.WriteString(conds[r.Intn(len(conds))])
	}
	act := `<allow>false</allow>`
	if forward {
		act = `<forward-to><target>` + targets[r.Intn(len(targets))] + `</target>`
		if r.Intn(3) == 0 {
			act += `<notify-caller>false</notify-caller>`
		}
		act += `</forward-to>`
	} else if r.Intn(4) == 0 {
		act = `<allow>true</allow>`
	}
	return `<cp:rule id="` + id + `"><cp:conditions>` + cs.String() + `</cp:conditions><cp:actions>` + act + `</cp:actions></cp:rule>`
}

func genDoc(r *rand.Rand) string {
	active := func() string { return []string{` active="true"`, ` active="false"`, ``}[r.Intn(3)] }
	var b strings.Builder
	svc := func(name string, forward bool, extra string) {
		if r.Intn(5) == 0 {
			return
		}
		b.WriteString(`<` + name + active() + `>` + extra + `<cp:ruleset>`)
		for i := 0; i < r.Intn(5); i++ {
			b.WriteString(genRule(r, fmt.Sprintf("r%d", i), forward))
		}
		b.WriteString(`</cp:ruleset></` + name + `>`)
	}
	svc("communication-diversion", true, []string{"", "<NoReplyTimer>30</NoReplyTimer>", "<NoReplyTimer>3</NoReplyTimer>", "<NoReplyTimer>x</NoReplyTimer>"}[r.Intn(4)])
	svc("incoming-communication-barring", false, "")
	svc("outgoing-communication-barring", false, "")
	for _, n := range []string{"originating-identity-presentation", "terminating-identity-presentation", "terminating-identity-presentation-restriction", "communication-waiting"} {
		if r.Intn(4) != 0 {
			b.WriteString(`<` + n + active() + `/>`)
		}
	}
	if r.Intn(4) != 0 {
		b.WriteString(`<originating-identity-presentation-restriction` + active() + `><default-behaviour>` +
			[]string{"presentation-restricted", "presentation-not-restricted"}[r.Intn(2)] + `</default-behaviour></originating-identity-presentation-restriction>`)
	}
	return charHead + b.String() + charFoot
}

func scenarios() []Scenario {
	var out []Scenario
	callers := []string{"+15125550200", "sip:x@example.com", "15125550777", "sip:a@example.com", ""}
	called := []string{"+15125550100", "011442071234567", "15125559999", "999", "sip:bob@example.com"}
	for _, st := range []string{"", StateBusy, StateNoAnswer, StateNotReachable, StateUnregistered} {
		for _, cl := range callers {
			for _, anon := range []bool{false, true} {
				for _, video := range []bool{false, true} {
					out = append(out, Scenario{Caller: cl, Called: "+15125550100", State: st, Anonymous: anon, Video: video})
				}
			}
		}
		for _, c := range called {
			out = append(out, Scenario{Case: "orig", Caller: "+15125550100", Called: c, State: st})
			out = append(out, Scenario{Caller: "+15125550200", Called: "+15125550100", State: st, History: "<sip:+15125550300@" + dom + ">;index=1.1;cause=302"})
		}
	}
	return out
}

func recFor(doc string, withEngine bool) (store.Record, error) {
	rec := store.Record{IMSI: "001010000000001", MSISDN: "15125550100", Doc: []byte(doc), Version: 1}
	if withEngine {
		c, err := simservs.Compile([]byte(doc))
		if err != nil {
			return rec, err
		}
		if rec.Engine, err = c.EngineJSON(); err != nil {
			return rec, err
		}
		rec.CompiledVersion = 1
	}
	return rec, nil
}

func lookupRec(rec store.Record, dnd bool) Lookup {
	return func(id string) (Subscriber, bool, error) {
		if !strings.Contains(id, rec.MSISDN) {
			return Subscriber{}, false, nil
		}
		svc, _, _, err := rec.Services()
		if err != nil {
			return Subscriber{}, false, err
		}
		return Subscriber{IMSI: rec.IMSI, MSISDN: rec.MSISDN, Doc: svc, DND: dnd, Mailbox: Mailbox{Box: "15125550100", Enabled: true, Busy: true, NoAnswer: true, Unreach: dnd}}, true, nil
	}
}

// seen tallies the outcomes the comparisons covered, so the test cannot
// pass by only ever comparing "continue".
var seen = map[string]int{}

func checkSame(t *testing.T, name, doc string) {
	t.Helper()
	cfg := cfg
	cfg.Voicemail = Voicemail{Enabled: true, Host: "vm." + dom}
	cfg.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) }
	xmlRec, err := recFor(doc, false)
	if err != nil {
		t.Fatal(err)
	}
	compRec, err := recFor(doc, true)
	if err != nil {
		return // the document does not parse: neither path decides
	}
	d, _ := simservs.ParseDocument([]byte(doc))
	if want, got := simservs.Read(d), mustServices(t, compRec); !reflect.DeepEqual(want, got) {
		t.Fatalf("%s: engine form differs from the document\nxml:      %+v\ncompiled: %+v\n%s", name, want, got, doc)
	}
	if _, src, _, _ := compRec.Services(); src != "compiled" {
		t.Fatalf("%s: compiled record read from %s", name, src)
	}
	if _, src, why, _ := xmlRec.Services(); src != "xml" || why != "missing" {
		t.Fatalf("%s: record without a compiled row read from %s (%s)", name, src, why)
	}
	for i, sc := range scenarios() {
		for _, dnd := range []bool{false, true} {
			if dnd && i%3 != 0 {
				continue
			}
			a, errA := Simulate(cfg, sc, lookupRec(xmlRec, dnd))
			b, errB := Simulate(cfg, sc, lookupRec(compRec, dnd))
			if (errA == nil) != (errB == nil) {
				t.Fatalf("%s %+v: errors differ: %v / %v", name, sc, errA, errB)
			}
			seen[a.Outcome.Action+"/"+a.Outcome.Service]++
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("%s %+v dnd=%v: decisions differ\nxml:      %+v\ncompiled: %+v\n%s", name, sc, dnd, a, b, doc)
			}
		}
	}
}

func mustServices(t *testing.T, r store.Record) simservs.Services {
	t.Helper()
	s, _, _, err := r.Services()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCompiledDecidesLikeXMLCorpus(t *testing.T) {
	for i, doc := range corpusDocs(t) {
		checkSame(t, fmt.Sprintf("corpus %d", i), doc)
	}
}

func TestCompiledDecidesLikeXMLGenerated(t *testing.T) {
	n := 50
	if testing.Short() {
		n = 30
	}
	r := rand.New(rand.NewSource(20261231))
	parsed := 0
	for i := 0; i < n; i++ {
		doc := genDoc(r)
		if _, err := simservs.ParseDocument([]byte(doc)); err == nil {
			parsed++
		}
		checkSame(t, fmt.Sprintf("generated %d", i), doc)
	}
	if parsed < n/2 {
		t.Fatalf("only %d of %d generated documents parse", parsed, n)
	}
	for _, k := range []string{"divert/CFU", "reject/ICB", "reject/OCB", "divert/CFB", "divert/CFNRy", "divert/CFNRc", "divert/DND", "continue/"} {
		if seen[k] == 0 {
			t.Errorf("no comparison reached %s: %v", k, seen)
		}
	}
}

// A compiled row from another format, or one that is stale, is never used.
func TestCompiledFallbackReasons(t *testing.T) {
	doc := charHead + cfuXML("") + charFoot
	rec, _ := recFor(doc, true)
	rec.Engine = []byte(`{"f":99,"s":{}}`)
	if _, src, why, err := rec.Services(); err != nil || src != "xml" || why != "unreadable" {
		t.Fatalf("%s %s %v", src, why, err)
	}
	rec.Engine = nil
	rec.CompiledVersion = 3
	if _, src, why, _ := rec.Services(); src != "xml" || why != "stale" {
		t.Fatalf("%s %s", src, why)
	}
}
