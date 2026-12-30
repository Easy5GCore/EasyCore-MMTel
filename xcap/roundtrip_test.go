package xcap

import (
	"bytes"
	"errors"
	"testing"
)

// A serialised element parses back to the same bytes, also when the
// fragment used a prefix from its context.
func TestRoundTripIsStable(t *testing.T) {
	for _, in := range []string{
		`<cp:a xmlns:p="urn:p"/>`,
		`<cp:a xmlns:p="urn:p" p:x="1"><p:b/></cp:a>`,
		`<a xmlns="urn:d" xmlns:z="urn:z"><z:b/></a>`,
		`<A><![CDATA[]]></A>`,
	} {
		e, err := Parse([]byte(in), map[string]string{"cp": nsCP})
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		first := Marshal(e)
		e2, err := Parse(first, nil)
		if err != nil {
			t.Fatalf("%s: output %s does not parse: %v", in, first, err)
		}
		if second := Marshal(e2); !bytes.Equal(first, second) {
			t.Fatalf("%s: not stable:\n%s\n%s", in, first, second)
		}
	}
}

// What is not well-formed XML with namespaces is refused.
func TestParseRefusesWhatIsNotXML(t *testing.T) {
	for _, in := range []string{
		`<a></b>`,
		`<a><b></a></b>`,
		`<p:a xmlns:p="urn:p"></q:a>`,
		`<a xmlns:p=""/>`,
		`<0/>`,
		`<a 1b="x"/>`,
		`<a xmlns:0="urn:x"/>`,
		`<a xmlns:xmlns="urn:x"/>`,
		`<a xmlns:xml="urn:x"/>`,
	} {
		if _, err := Parse([]byte(in), nil); err == nil || !errors.Is(err, ErrNotXML) {
			t.Errorf("%s: accepted (%v)", in, err)
		}
	}
	// names may be any XML name: letters of any script, digits after the first, '.', '-', '_'
	for _, in := range []string{`<a.b-c_d/>`, `<é1 x.y="1"/>`, `<_a/>`, `<a.b:c xmlns:a.b="urn:x"/>`, `<a xml:lang="en"/>`} {
		if _, err := Parse([]byte(in), nil); err != nil {
			t.Errorf("%s: refused: %v", in, err)
		}
	}
}
