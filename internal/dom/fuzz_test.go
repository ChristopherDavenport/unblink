package dom_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/dom"
	"github.com/christopherdavenport/unblink/internal/page"
)

// FuzzParseExtract throws arbitrary bytes at the full DOM surface that consumes
// untrusted page markup: parse, structural extraction, structured data, find,
// and visible-text rendering. The invariant is simply "never panic, never hang"
// — x/net/html guarantees a tree for any input, and everything downstream must
// cope with whatever tree that is.
func FuzzParseExtract(f *testing.F) {
	for _, fixture := range []string{
		"../../testdata/article.input.html",
		"../../testdata/structured.input.html",
		"../../testdata/fields.input.html",
	} {
		if b, err := os.ReadFile(fixture); err == nil {
			f.Add(b)
		}
	}
	// label for= cycles and nesting around formless fields.
	f.Add([]byte(`<label for=a><label for=b><input id=b><input id=a form=x></label></label><label><select><option>o</select></label>`))
	f.Add([]byte(`<table><tr><td rowspan="3" colspan="2">x<td>y<tr><td itemscope itemprop=a>`))
	f.Add([]byte(`<script type="application/ld+json">{"@type":[{]}</script><base href="//">`))
	f.Add([]byte("<a href=\"\x00%zz://[\">t</a><form enctype=multipart/form-data><select><option>"))
	// aria-labelledby self-reference, a two-node cycle, and a missing IDREF must
	// not loop or recurse the accessible-name computation.
	f.Add([]byte(`<button id="s" aria-labelledby="s">x</button>` +
		`<b id="a" aria-labelledby="b">A</b><b id="b" aria-labelledby="a c">B</b>`))
	// Duplicate ids and deeply nested landmarks stress the id index + region walk.
	f.Add([]byte(`<main><nav><section aria-label=x><header><footer><form aria-label=y>` +
		`<button id="d">1</button><button id="d">2</button></form></footer></header></section></nav></main>`))
	// A repeating record-set drives collection detection (root synthesis + the
	// Records round-trip) via Extract below.
	f.Add([]byte(`<main><ul>` +
		strings.Repeat(`<li class="p"><h2 class="n">t</h2><a href="/x" data-id="1">b</a><span class="pr">$1</span></li>`, 4) +
		`</ul></main>`))

	base, _ := url.Parse("https://fuzz.example/dir/page")
	f.Fuzz(func(t *testing.T, data []byte) {
		p := &page.Page{Raw: data}
		if err := dom.Parse(p); err != nil {
			return
		}
		_ = dom.Extract(p)
		_ = dom.Tables(p.Doc)
		_ = dom.JSONLD(p.Doc)
		_ = dom.Microdata(p.Doc, base)
		_ = dom.Find(p.Doc, "a", 5)
		_ = dom.Text(p.Doc, true)
		_, _, _ = dom.Records(p.Doc, "div", map[string]dom.FieldSpec{"t": {Selector: "a"}, "h": {Selector: "img", Attr: "src"}}, 20)
		_, _, _ = dom.Records(p.Doc, "", map[string]dom.FieldSpec{"t": {Selector: "a"}}, 20)
		dom.StripDuplicateBlocks(p.Doc) // mutates, so keep it last
	})
}
