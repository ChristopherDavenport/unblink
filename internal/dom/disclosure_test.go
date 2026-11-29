package dom_test

import (
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/dom"
)

func TestMarkDisclosures(t *testing.T) {
	cases := []struct{ name, in, want, notWant string }{
		{"collapsed button: a marked label, panel untouched",
			`<div><button aria-expanded="false"><span class="label">Official interpretation</span><span class="cue"></span></button><div hidden="">PANEL</div></div>`,
			`<p data-unblink-disclosure="collapsed"><span class="label">▸ Official interpretation</span><span class="cue"></span></p><div hidden="">PANEL</div>`, ""},
		{"expanded button: a label without the marker",
			`<button aria-expanded="true">Shipping</button><div>Ships in two days.</div>`,
			`<p data-unblink-disclosure="expanded">Shipping</p>`, "▸"},
		{"role=button keeps its element",
			`<div role="button" aria-expanded="false">More options</div>`,
			`<div role="button" data-unblink-disclosure="collapsed">▸ More options</div>`, ""},
		{"leading whitespace before the label",
			"<button aria-expanded=\"false\">\n   <span>Label</span></button>",
			`<span>▸ Label</span>`, ""},
		{"icon-only toggle left alone",
			`<button aria-expanded="false" aria-label="Menu"><svg></svg></button>`,
			`<button aria-label="Menu"><svg></svg></button>`, "▸"},
		{"a button without aria-expanded is not a disclosure",
			`<button>Copy</button>`,
			`<button>Copy</button>`, "▸"},
		{"server-rendered accordion header: a label, unmarked",
			`<div><button>Official interpretation of 2(a)(2)</button><div>` + strings.Repeat("Commentary text. ", 15) + `</div></div>`,
			`<p data-unblink-disclosure="expanded">Official interpretation of 2(a)(2)</p>`, "▸"},
		{"a short button before a panel stays a control",
			`<div><button>Copy code</button><pre>` + strings.Repeat("x := 1\n", 40) + `</pre></div>`,
			`<button>Copy code</button>`, ""},
		{"a long button with no panel after it stays a control",
			`<p>Intro.</p><button>Subscribe to our newsletter</button>`,
			`<button>Subscribe to our newsletter</button>`, ""},
		{"a combobox input is not a disclosure",
			`<input role="combobox" aria-expanded="false" value="x">`,
			`aria-expanded="false"`, "▸"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := parse(t, `<html><body>`+c.in+`</body></html>`)
			dom.MarkDisclosures(doc)
			got := renderString(t, doc)
			if !strings.Contains(got, c.want) {
				t.Errorf("got %s\nwant it to contain %s", got, c.want)
			}
			if c.notWant != "" && strings.Contains(got, c.notWant) {
				t.Errorf("got %s\nwant no %s", got, c.notWant)
			}
		})
	}
	dom.MarkDisclosures(nil)
}

// A second pass (a fallback reducing a region of an already-marked tree) marks
// nothing twice, and the count reads the marks that survived.
func TestMarkDisclosuresIdempotentAndCounted(t *testing.T) {
	doc := parse(t, `<html><body>
		<div role="button" aria-expanded="false">A</div>
		<button aria-expanded="false">B</button>
		<button aria-expanded="true">C</button>
		<button aria-expanded="false"></button></body></html>`)
	if !dom.HasDisclosures(doc) {
		t.Fatal("HasDisclosures = false on a tree with disclosures")
	}
	dom.MarkDisclosures(doc)
	dom.MarkDisclosures(doc)
	if dom.HasDisclosures(doc) {
		t.Error("HasDisclosures = true after marking")
	}
	got := renderString(t, doc)
	if strings.Count(got, "▸") != 2 {
		t.Errorf("want 2 markers after two passes, got %s", got)
	}
	if n := dom.CountCollapsedDisclosures(doc); n != 2 {
		t.Errorf("CountCollapsedDisclosures = %d, want 2", n)
	}
}
