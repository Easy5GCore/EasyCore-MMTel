package simservs

import (
	"encoding/json"
	"fmt"
)

// CompiledFormat is the version of the engine form Compile writes. A
// reader that finds another number ignores the compiled row and parses the
// document instead.
const CompiledFormat = 1

// Divert is one standard forwarding slot of the compiled view: On when the
// service is active, the rule is not deactivated and it has a target.
type Divert struct {
	On     bool   `json:"on"`
	Target string `json:"target"`
}

// Compiled is the queryable and decision-ready view of one subscriber's
// document: the flat columns the fleet reads filter on, the constructs the
// TAS cannot evaluate, and the rules in the form the engine uses. The
// document stays authoritative; the view is rebuilt from it.
type Compiled struct {
	CFU, CFB, CFNRy, CFNRc, CFNL Divert
	// NoReplyS is the document's NoReplyTimer (0 when absent).
	NoReplyS int
	// Barring and presentation services, as the standard rules set them.
	ICB, OCB, ACR, OIRRestricted, OIP, TIP, TIR, CW bool
	// Unsupported lists the rules with a condition the engine cannot
	// evaluate.
	Unsupported []UnsupportedRule
	// Engine is what the engine decides from.
	Engine Services
}

// Compile reads a document into its compiled view. The engine form is
// exactly what Read returns, so deciding from it equals deciding from the
// document.
func Compile(doc []byte) (Compiled, error) {
	d, err := ParseDocument(doc)
	if err != nil {
		return Compiled{}, err
	}
	f := FormOf(d)
	div := func(x Forward) Divert {
		return Divert{On: f.CDIVActive && x.Active && x.Target != "", Target: x.Target}
	}
	c := Compiled{
		CFU: div(f.CFU), CFB: div(f.CFB), CFNRy: div(f.CFNR), CFNRc: div(f.CFNRc), CFNL: div(f.CFNL),
		ICB:           f.ICBActive && f.BAIC,
		ACR:           f.ICBActive && f.ACR,
		OCB:           f.OCBActive && (f.BAOC || f.BOIC || f.BOICExHC),
		OIRRestricted: f.OIR == "restricted",
		OIP:           f.OIP, TIP: f.TIP, TIR: f.TIR, CW: f.CW,
		Unsupported: FindUnsupported(d),
		Engine:      Read(d),
	}
	c.NoReplyS = c.Engine.CDIV.NoReplyTimer
	return c, nil
}

type engineEnvelope struct {
	Format   int      `json:"f"`
	Services Services `json:"s"`
}

// EngineJSON is the stored engine form.
func (c Compiled) EngineJSON() ([]byte, error) {
	return json.Marshal(engineEnvelope{Format: CompiledFormat, Services: c.Engine})
}

// UnsupportedJSON is the stored list of constructs the engine cannot
// evaluate ("[]" when there are none).
func (c Compiled) UnsupportedJSON() ([]byte, error) {
	if c.Unsupported == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(c.Unsupported)
}

// ParseEngine reads a stored engine form. It refuses another format, so
// the caller falls back to the document.
func ParseEngine(b []byte) (Services, error) {
	var e engineEnvelope
	if err := json.Unmarshal(b, &e); err != nil {
		return Services{}, err
	}
	if e.Format != CompiledFormat {
		return Services{}, fmt.Errorf("engine form %d is not the one this build reads (%d)", e.Format, CompiledFormat)
	}
	return e.Services, nil
}
