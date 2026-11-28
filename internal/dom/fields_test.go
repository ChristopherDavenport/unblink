package dom_test

import (
	"bytes"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"

	"github.com/christopherdavenport/unblink/internal/dom"
	"github.com/christopherdavenport/unblink/internal/page"
)

func loadFields(t *testing.T) *page.Page {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/fields.input.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	u, _ := url.Parse("https://example.com/login")
	p := &page.Page{RequestURL: u, FinalURL: u, Doc: doc, Raw: raw}
	if err := dom.Extract(p); err != nil {
		t.Fatalf("extract: %v", err)
	}
	return p
}

// assertSelectorResolves checks that a field's selector compiles and matches
// exactly one element, the one carrying the field's name (or, for a nameless
// field, the wanted element).
func assertSelectorResolves(t *testing.T, doc *html.Node, f page.Field, wantAttr, wantVal string) {
	t.Helper()
	sel, err := cascadia.Compile(f.Selector)
	if err != nil {
		t.Errorf("field %q: selector %q does not compile: %v", f.Name, f.Selector, err)
		return
	}
	got := sel.MatchAll(doc)
	if len(got) != 1 {
		t.Errorf("field %q: selector %q matches %d elements, want 1", f.Name, f.Selector, len(got))
		return
	}
	for _, a := range got[0].Attr {
		if a.Key == wantAttr && a.Val == wantVal {
			return
		}
	}
	t.Errorf("field %q: selector %q resolves to the wrong element %v", f.Name, f.Selector, got[0].Attr)
}

func TestFormlessFieldsInventory(t *testing.T) {
	p := loadFields(t)
	type want struct{ key, label, typ string }
	// key is the name, else the id, that identifies the element.
	wants := []want{
		{"q", "Search the site", "search"},
		{"email", "Email", "email"},
		{"pw", "Password", "password"},
		{"remember", "Remember me", "checkbox"},
		{"lang", "Language", "select"},
		{"", "Notes", "textarea"},
		{"nick", "Nickname", "text"},
		{"dangling", "Dangling form reference", "text"},
		// A label with for= labels its for target, never the input it wraps.
		{"wrapped", "", "text"},
		{"other", "Labels other", "text"},
		// A wrapping label labels only its first labelable descendant.
		{"first-in-label", "Pair", "text"},
		{"second-in-label", "", "text"},
	}
	got := p.Meta.FormlessFields
	if len(got) != len(wants) {
		var names []string
		for _, f := range got {
			names = append(names, f.Name+"/"+f.Label)
		}
		t.Fatalf("formless fields = %v, want %d of them", names, len(wants))
	}
	for i, w := range wants {
		f := got[i]
		if f.Label != w.label || f.Type != w.typ {
			t.Errorf("field %d (%s): label %q type %q, want %q %q", i, f.Name, f.Label, f.Type, w.label, w.typ)
		}
		switch {
		case f.Name != "":
			assertSelectorResolves(t, p.Doc, f, "name", f.Name)
		case w.key != "":
			assertSelectorResolves(t, p.Doc, f, "id", w.key)
		default:
			assertSelectorResolves(t, p.Doc, f, "class", "notes")
		}
	}
	if f := got[3]; f.Checked != "true" {
		t.Errorf("remember checked = %q, want true", f.Checked)
	}
	if f := got[4]; f.Value != "Deutsch" {
		t.Errorf("lang value = %q, want the selected option", f.Value)
	}
	if !got[1].Required {
		t.Error("email lost required")
	}
}

func TestFormFieldsCarryLabelAndSelector(t *testing.T) {
	p := loadFields(t)
	if len(p.Meta.Forms) != 1 {
		t.Fatalf("forms = %d, want 1", len(p.Meta.Forms))
	}
	fields := p.Meta.Forms[0].Fields
	byName := map[string]page.Field{}
	var order []string
	for _, f := range fields {
		byName[f.Name] = f
		order = append(order, f.Name)
	}
	if strings.Join(order, ",") != "topic,token,mail,outside" {
		t.Fatalf("form fields = %v", order)
	}
	// The wrapping label's text leaves out the select's own options.
	for name, label := range map[string]string{"topic": "Topic", "mail": "Your email", "outside": "Owned through form="} {
		f := byName[name]
		if f.Label != label {
			t.Errorf("%s label = %q, want %q", name, f.Label, label)
		}
		assertSelectorResolves(t, p.Doc, f, "name", name)
	}
	// A hidden input still submits with the form, as before, but has nothing for
	// an agent to address.
	if tok := byName["token"]; tok.Value != "x" || tok.Selector != "" || tok.Label != "" {
		t.Errorf("hidden token = %+v, want its value and no selector or label", tok)
	}
}

// A form-associated custom element outside any form, or stamped by the engine as
// ownerless although it sits inside one, is formless; it keeps its entries.
func TestFormlessCustomField(t *testing.T) {
	val := func(name string) string { return ` name="` + name + `" ` + page.FormValueAttr + `="` + name + `=v" ` }
	p := extractInline(t, `
	<form id="f" `+page.FormKeyAttr+`="1">
	  <x-in`+val("inside")+`></x-in>
	  <x-in`+val("unowned")+page.FormOwnerAttr+`="" aria-label="Shadow field"></x-in>
	</form>
	<label for="c">Coupon</label>
	<x-in id="c"`+val("coupon")+`></x-in>`)
	if n := len(p.Meta.Forms[0].Fields); n != 1 {
		t.Errorf("form fields = %d, want 1", n)
	}
	var got []string
	for _, f := range p.Meta.FormlessFields {
		got = append(got, f.Name+"="+f.Value+"/"+f.Label+"/"+f.Selector)
	}
	if len(got) != 2 || !strings.HasPrefix(got[0], "unowned=v/Shadow field/") || got[1] != "coupon=v/Coupon/#c" {
		t.Errorf("formless custom fields = %v", got)
	}
}

func TestNoFormlessFieldsOnFormOnlyPage(t *testing.T) {
	p := extractInline(t, `<form><input name="a"><label>B <input name="b"></label></form>
	<input type="hidden" name="h"><button>Go</button>`)
	if len(p.Meta.FormlessFields) != 0 {
		t.Errorf("formless = %+v, want none", p.Meta.FormlessFields)
	}
	if f := p.Meta.Forms[0].Fields[1]; f.Label != "B" {
		t.Errorf("b label = %q", f.Label)
	}
}
