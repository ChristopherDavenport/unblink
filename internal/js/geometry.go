package js

import (
	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Nominal geometry (ADR 0024). The engine has no layout, so it cannot measure
// a box. It used to report a zero-size box for every element but <html> and
// <body>, and on the web platform that is not "unknown": an element with an
// empty box generates no box, so it is hidden. Page code read every rendered
// element as invisible (a chart that waits for its container to have a size
// never drew; jQuery's :visible was false everywhere), while the engine's own
// IntersectionObserver said the same elements were fully in view.
//
// The model is one declared, deterministic answer: every element that would
// generate a box is a block as wide as the viewport and of no height, at its
// top-left corner (0, 0, 1280, 0), as in a layout that formed no line boxes;
// one that would not (hasBox is false) has an empty box and no client rects.
// <html> and <body> are the viewport itself (1280x720). All geometry reads
// give that answer: getBoundingClientRect, getClientRects, offset/client/
// scroll sizes, offsetParent, and the ResizeObserver and IntersectionObserver
// entries (a zero-area target that intersects has ratio 1). Every box is the
// same, so nothing reads as a measurement. The model claims only what the
// engine knows: whether an element is rendered at all, judged from the tree as
// innerText judges it.
//
// Why no height. A box as tall as the viewport was tried first: it let a chart
// that waits for a non-zero size draw (owid), but a virtualised list or code
// editor divides its height by each line's, decided one viewport-tall line
// fitted, and rendered only that (lit.dev's and react.dev's code samples).
// Height is what decides how much a virtualiser shows, and with none every
// item fits.

// boxlessTags never generate a box: metadata, script and template content, and
// elements a browser's UA stylesheet gives display:none.
var boxlessTags = map[string]bool{
	"head": true, "title": true, "meta": true, "link": true, "base": true, "style": true,
	"script": true, "noscript": true, "template": true, "datalist": true, "param": true,
	"source": true, "track": true, "noframes": true, "noembed": true, "area": true,
}

// boxless reports whether element n, by itself, generates no box.
func boxless(n *html.Node) bool {
	if n.Namespace != "" {
		return false // SVG and MathML content draws
	}
	if boxlessTags[n.Data] || hasAttr(n, "hidden") {
		return true
	}
	switch n.Data {
	case "dialog":
		if !hasAttr(n, "open") {
			return true // dialog:not([open]) { display: none }
		}
	case "audio":
		if !hasAttr(n, "controls") {
			return true // audio:not([controls]) { display: none }
		}
	}
	return inlineStyleDecl(n, "display") == "none"
}

// hasBox reports whether element n would generate a box: it is connected
// (through any shadow host), and neither it nor an ancestor is boxless or the
// hidden content of a closed <details>.
func (b *bridge) hasBox(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	var child *html.Node
	for p := n; p != nil; {
		if p == b.doc {
			return true
		}
		if p.Type == html.ElementNode {
			if boxless(p) {
				return false
			}
			if child != nil && p.Data == "details" && p.Namespace == "" && !hasAttr(p, "open") &&
				child != firstChildElement(p, "summary") {
				return false
			}
		}
		child = p
		if p.Parent == nil {
			host, ok := b.shadowHostOf[p]
			if !ok {
				return false // detached
			}
			p = host
			continue
		}
		p = p.Parent
	}
	return false
}

// nominalBoxHeight is the height of every non-root box (see above).
const nominalBoxHeight = 0

// rectFor is n's bounding box under the nominal model.
func (b *bridge) rectFor(n *html.Node) goja.Value {
	switch {
	case b.isViewportRoot(n):
		return b.viewportRect()
	case b.hasBox(n):
		return b.blockRect()
	}
	return b.zeroRect()
}

// blockRect is the DOMRect of a rendered element's nominal box.
func (b *bridge) blockRect() goja.Value {
	o := b.vm.NewObject()
	for _, k := range []string{"x", "y", "top", "left"} {
		_ = o.Set(k, 0)
	}
	_ = o.Set("right", viewportWidth)
	_ = o.Set("width", viewportWidth)
	_ = o.Set("bottom", nominalBoxHeight)
	_ = o.Set("height", nominalBoxHeight)
	_ = o.Set("toJSON", func(goja.FunctionCall) goja.Value { return o })
	return o
}
