package js

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// A long session whose page keeps replacing its controls must not keep every
// control it ever had alive through the per-node state maps; a control still in
// the document keeps its state.
func TestNodeStateStaysBounded(t *testing.T) {
	doc, err := html.Parse(strings.NewReader(`<html><body><input id="keep"></body></html>`))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://example.com/")
	eng := New(WithTimeout(2 * time.Second))
	defer eng.Close()
	lc, err := eng.Open(context.Background(), doc, base, Env{})
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()
	c := lc.(*Context)

	var sizes [5]int
	var keepEdit, keepDefault bool
	err = c.run(context.Background(), false, nil, nil, func(*goja.Runtime) {
		b := c.bridge
		body := findTag(b.doc, "body")
		keep := findByID(b.doc, "keep")
		b.noteEdit(keep)
		b.noteDefault(keep)
		for i := 0; i < 5000; i++ {
			n := &html.Node{Type: html.ElementNode, Data: "input"}
			body.AppendChild(n)
			b.noteEdit(n)
			b.noteDefault(n)
			b.setCaret(n, 0, 1)
			b.dialogReturn(n, "x")
			b.scrollNodeTo(n, scrollPos{y: 1})
			detach(n)
		}
		sizes = [5]int{len(b.editStart), len(b.controlDefaults), len(b.textSelections), len(b.dialogReturns), len(b.elemScroll)}
		_, keepEdit = b.editStart[keep]
		_, keepDefault = b.controlDefaults[keep]
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range sizes {
		if n > 2*nodeStateMin+1 {
			t.Errorf("map %d holds %d entries after 5000 removed controls; want at most %d", i, n, 2*nodeStateMin+1)
		}
	}
	if !keepEdit || !keepDefault {
		t.Error("a control still in the document lost its state")
	}
}
