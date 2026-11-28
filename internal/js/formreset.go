package js

import (
	"strings"

	"golang.org/x/net/html"
)

// Form reset for native controls. The engine keeps a control's current state in
// the node tree (the value attribute, textarea text, checked, an option's
// selected), the same attributes that hold its default in the markup, so there
// is no separate default to reset to. Instead each control's state is recorded
// just before the engine first changes it — by a script's property write, a
// user edit or a click — and reset puts that back. A control nothing has
// changed is already at its default. (A script that changes the markup default
// with setAttribute after that first write is not tracked.)

// controlDefault is a control's state before its first write.
type controlDefault struct {
	value    string       // input value / textarea text
	checked  bool         // checkbox / radio checkedness
	selected []*html.Node // a select's selected options
}

// noteDefault records n's state the first time the engine is about to change it.
func (b *bridge) noteDefault(n *html.Node) {
	if _, ok := b.controlDefaults[n]; ok {
		return
	}
	if b.controlDefaults == nil {
		b.controlDefaults = make(map[*html.Node]controlDefault)
	}
	var d controlDefault
	switch n.Data {
	case "select":
		d.selected = selectedOptions(n)
	case "textarea":
		d.value = textContent(n)
	default:
		d.value = getAttr(n, "value")
		d.checked = hasAttr(n, "checked")
	}
	b.controlDefaults[n] = d
	trimNodeState(b, b.controlDefaults, &b.controlDefaultsBound)
}

// resetControl puts a native control back to its recorded default and forgets
// any uncommitted edit, as a form reset does.
func (b *bridge) resetControl(n *html.Node) {
	delete(b.editStart, n)
	delete(b.textSelections, n)
	d, ok := b.controlDefaults[n]
	if !ok {
		return
	}
	switch n.Data {
	case "select":
		keep := make(map[*html.Node]bool, len(d.selected))
		for _, o := range d.selected {
			keep[o] = true
		}
		b.setSelected(n, func(_ int, o *html.Node) bool { return keep[o] })
	case "textarea":
		if textContent(n) != d.value {
			b.setControlValue(n, d.value)
		}
	case "input":
		switch strings.ToLower(getAttr(n, "type")) {
		case "checkbox", "radio":
			if hasAttr(n, "checked") != d.checked {
				b.setChecked(n, d.checked)
			}
		case "hidden", "submit", "reset", "button", "image", "file":
			// A value write on these sets the value attribute — the default
			// itself — so there is nothing to put back.
		default:
			if getAttr(n, "value") != d.value {
				b.setControlValue(n, d.value)
			}
		}
	}
}
