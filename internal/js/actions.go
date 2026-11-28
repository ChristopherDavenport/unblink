package js

import (
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Action is one synthetic DOM interaction the engine replays after the page's own
// scripts and lifecycle events have run, so delegated or just-attached listeners
// are in place. Selector is resolved against the live document; Value (when set)
// is written to the target form control before the event fires so listeners that
// read el.value observe it. Matched is filled by the engine — true when Selector
// resolved to a node during replay.
type Action struct {
	// Selector is a CSS selector (cascadia). Empty targets the focused element
	// (document.activeElement) for the keyboard events and type.
	Selector string
	// Type is "click" (default), "dblclick", "contextmenu", "hover", "focus",
	// "input", "change", "keydown", "keyup", "keypress", "type", "submit",
	// "scroll" (a scroll step; see scrollStep — an empty Selector scrolls the
	// viewport), or any other event name (dispatched as a plain Event).
	Type string
	// Value is written to the target control before dispatch; for type it is
	// the text typed one key at a time instead. On a <select> it names an
	// option by value, else by label/text.
	Value string
	// Values names several options of a <select multiple> (by value or text).
	Values []string
	// Key is the key for keydown/keyup/keypress (e.g. "Enter", "ArrowDown", "a",
	// or a chord such as "Control+a"); defaults to Enter.
	Key string
	// Keys, for keydown, is a sequence of key presses, each a key or a chord
	// ("Control+a"); see ParseKeyChord.
	Keys []string
	// Modifiers are held for the whole action: they set ctrlKey/shiftKey/
	// altKey/metaKey on its mouse and keyboard events.
	Modifiers Modifiers
	// Clear (type) empties the control first; PressEnter (type) presses Enter
	// after the text.
	Clear      bool
	PressEnter bool

	// Times repeats the action, settling after each repetition the way a batch
	// settles between actions (<= 1: once). For scroll: so content each step
	// loads is in place before the next.
	Times int

	Matched  bool   // engine-filled output: did Selector resolve during replay?
	Err      string // engine-filled output: why the action could not run (nothing was dispatched)
	Scrolled int    // engine-filled output: scroll steps that moved (a cancelled wheel blocks one)

	// WaitFor/WaitText, when set, hold the post-dispatch settle open until the
	// selector resolves and/or the text appears (or the budget elapses), so an agent
	// can "click, then wait for the result". WaitTimeout overrides the settle
	// budget for this action (0: the context's default; capped like a render's).
	WaitFor     string
	WaitText    string
	WaitTimeout time.Duration

	// Dialogs answers the alert/confirm/prompt calls the page makes from this
	// action until the operation ends (the zero value accepts).
	Dialogs DialogPolicy
}

// targetsFocus reports whether an action type acts on the focused element when
// its selector is empty — the keyboard, which a browser routes to focus.
func targetsFocus(typ string) bool {
	switch typ {
	case "keydown", "keyup", "keypress", "type":
		return true
	}
	return false
}

// eventShape maps an action type to (bubbles, cancelable) per the DOM spec for
// the events unblink dispatches. input/change are non-cancelable; click, keydown
// and submit bubble and are cancelable.
func eventShape(typ string) (bubbles, cancelable bool) {
	switch typ {
	case "input", "change":
		return true, false
	default: // click, keydown, submit, and anything else
		return true, true
	}
}

// runActions replays actions in order, after fireLifecycle. For each it resolves
// the node, optionally writes a control value, then dispatches — a realistic
// gesture for click/hover/focus, or a single event otherwise — through the normal
// capture → target → bubble path. Unmatched selectors are skipped (best-effort);
// actions[i].Matched records whether the selector resolved. The slice is shared
// with the caller and is safe to read after Dispatch returns (the engine's <-done
// wait gives the happens-before edge). This path is Dispatch-only (Render does
// not run actions).
func (b *bridge) runActions(actions []Action) {
	for i := range actions {
		b.runAction(&actions[i])
	}
}

// runAction resolves and performs one action, recording Matched and, when the
// action cannot be performed, Err (before anything is dispatched).
func (b *bridge) runAction(a *Action) {
	typ := a.Type
	if typ == "" {
		typ = "click"
	}
	var n *html.Node
	if a.Selector == "" && typ == "scroll" {
		a.Matched = true // the viewport
		if b.scrollStep(nil) {
			a.Scrolled++
		}
		return
	}
	if a.Selector == "" && targetsFocus(typ) {
		n = b.activeEl
		if n == nil || !b.isConnected(n) {
			a.Err = "no element has focus: pass a selector, or focus one first (event=focus or a click)"
			return
		}
	} else {
		n = b.queryPierce(b.doc, a.Selector) // pierce shadow: target controls a component rendered into its shadow root
	}
	if n == nil {
		return // a.Matched stays false
	}
	a.Matched = true
	switch typ {
	case "click", "dblclick", "contextmenu":
		if disabledControlAt(n) != nil {
			return // a browser delivers no mouse events or click to a disabled control
		}
	}
	if n.Data == "select" && (a.Value != "" || len(a.Values) > 0) {
		wanted := a.Values
		if len(wanted) == 0 {
			wanted = []string{a.Value}
		}
		if err := b.selectOptionsFor(n, wanted); err != nil {
			a.Err = err.Error()
			return
		}
	} else if len(a.Values) > 0 {
		a.Err = "values applies to a <select>; the target is <" + n.Data + ">"
		return
	} else if a.Value != "" && typ != "type" {
		delete(b.textSelections, n) // like a script's write: the caret goes to the new end
		b.setControlValue(n, a.Value)
	}
	switch typ {
	case "scroll":
		if b.scrollStep(n) {
			a.Scrolled++
		}
	case "click":
		b.pressGesture(n, 0, 1, a.Modifiers)
	case "dblclick":
		b.dispatchDblClick(n, a.Modifiers)
	case "contextmenu":
		b.pressGesture(n, 2, 1, a.Modifiers)
	case "hover":
		b.dispatchHover(n)
	case "focus":
		b.focusNode(n)
	case "type":
		b.typeText(n, a.Value, a.Clear, a.PressEnter, a.Modifiers)
	case "keydown":
		if len(a.Keys) > 0 {
			for _, k := range a.Keys {
				c, err := parseChord(k, true)
				if err != nil {
					continue // validated by the caller; never reached for a well-formed list
				}
				b.pressChord(n, c, a.Modifiers)
			}
			return
		}
		c, _ := parseChord(a.Key, false)
		b.pressChord(n, c, a.Modifiers)
	case "keyup", "keypress":
		c, _ := parseChord(a.Key, false)
		mods := a.Modifiers
		for _, name := range c.mods {
			mods.ParseModifier(name)
		}
		b.dispatchOnNode(n, b.keyEvent(typ, c.key, n, mods))
	default:
		bubbles, cancelable := eventShape(typ)
		b.dispatchOnNode(n, b.newEvent(typ, bubbles, cancelable, b.wrap(n)))
	}
}

// isTextEntry reports whether n is a control that accepts typed character input
// (so a printable keydown appends to its value).
func isTextEntry(n *html.Node) bool {
	switch n.Data {
	case "textarea":
		return true
	case "input":
		switch strings.ToLower(getAttr(n, "type")) {
		case "", "text", "search", "email", "url", "tel", "password", "number":
			return true
		}
	}
	return false
}

// controlText reads a control's current value the way setControlValue writes it.
func controlText(n *html.Node) string {
	if n.Data == "textarea" {
		return textContent(n)
	}
	return getAttr(n, "value")
}

// ancestorForm returns the nearest <form> ancestor of n (the form a control's
// implicit-submission Enter targets), or nil.
func ancestorForm(n *html.Node) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "form" {
			return p
		}
	}
	return nil
}

// dispatchHover replays a pointer entering n: pointerover → mouseover →
// mouseenter → mousemove. mouseenter is the non-bubbling counterpart of
// mouseover. Drives hover-reveal menus and tooltips.
func (b *bridge) dispatchHover(n *html.Node) {
	b.dispatchOnNode(n, b.newUIEvent("pointerover", true, true, b.wrap(n)))
	b.dispatchOnNode(n, b.newUIEvent("mouseover", true, true, b.wrap(n)))
	b.dispatchOnNode(n, b.newUIEvent("mouseenter", false, false, b.wrap(n)))
	b.dispatchOnNode(n, b.newUIEvent("mousemove", true, true, b.wrap(n)))
}

// setControlValue writes val to a form control the way the .value accessor reads
// it: as textarea content for <textarea>, otherwise the value attribute. It
// reports through the mutation sink (domVersion is the settle and staleness
// signal — a value-only write must invalidate live-page snapshots) but not
// through afterAttr: a .value= property write must not fire a custom element's
// attributeChangedCallback the way a real setAttribute would.
func (b *bridge) setControlValue(n *html.Node, val string) {
	b.noteDefault(n)
	if n.Data == "select" {
		b.selectByValue(n, val) // a select's value is its selected option (selectstate.go)
		return
	}
	if n.Data == "textarea" {
		setTextContent(n, val)
		b.onMutate(mutationRecord{typ: "characterData", target: n})
		return
	}
	old := getAttr(n, "value")
	setAttr(n, "value", val)
	b.onMutate(mutationRecord{typ: "attributes", target: n, attr: "value", oldValue: old})
}
