package js

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Input fidelity for interact: modifier keys, key chords, typing with a caret,
// mouse button/detail variants and the change-on-commit rule, modeled on what
// Chromium dispatches for a real user (UI Events, HTML "user interaction").

// Modifiers is the set of modifier keys held during an action.
type Modifiers struct {
	Ctrl, Shift, Alt, Meta bool
}

// ParseModifier maps a modifier key name (Shift, Control/Ctrl, Alt, Meta;
// case-insensitive) onto m, reporting whether the name is one.
func (m *Modifiers) ParseModifier(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "shift":
		m.Shift = true
	case "control", "ctrl":
		m.Ctrl = true
	case "alt":
		m.Alt = true
	case "meta":
		m.Meta = true
	default:
		return false
	}
	return true
}

// suppressesText reports whether the held modifiers turn a printable key into
// a shortcut: Control, Alt or Meta with a character inserts nothing.
func (m Modifiers) suppressesText() bool { return m.Ctrl || m.Alt || m.Meta }

func (m Modifiers) has(name string) bool {
	switch name {
	case "Control":
		return m.Ctrl
	case "Shift":
		return m.Shift
	case "Alt":
		return m.Alt
	case "Meta":
		return m.Meta
	}
	return false
}

// applyModifiers writes the modifier flags (and a matching getModifierState)
// onto an engine-built mouse or keyboard event.
func (b *bridge) applyModifiers(o *goja.Object, m Modifiers) {
	_ = o.Set("ctrlKey", m.Ctrl)
	_ = o.Set("shiftKey", m.Shift)
	_ = o.Set("altKey", m.Alt)
	_ = o.Set("metaKey", m.Meta)
	_ = o.Set("getModifierState", func(call goja.FunctionCall) goja.Value {
		return b.vm.ToValue(m.has(call.Argument(0).String()))
	})
}

// keyChord is one key press with the modifiers it holds: "Control+a" is
// Control held around a. mods lists the chord's modifier keys in press order.
type keyChord struct {
	mods []string // canonical modifier key names ("Control", "Shift", …)
	held Modifiers
	key  keyInfo
}

// ParseKeyChord parses one entry of interact's keys: a key name ("Enter",
// "ArrowDown", "a", "Space", "F5") optionally prefixed by modifiers joined with
// "+" ("Control+a", "Shift+Tab", "Control+Shift+K"; "Control++" is Control and
// the "+" key). An unknown key or modifier is an error.
func ParseKeyChord(s string) error {
	_, err := parseChord(s, true)
	return err
}

// parseChord splits s into modifiers and a key. strict rejects names it does
// not know; lenient (the legacy `key` parameter) keeps an unrecognized string
// as a key of that name so a handler still sees a keydown.
func parseChord(s string, strict bool) (keyChord, error) {
	if s == "" {
		if strict {
			return keyChord{}, fmt.Errorf("empty key")
		}
		return keyChord{key: resolveKey("")}, nil
	}
	keyPart, modPart := s, ""
	switch {
	case s == "+":
	case strings.HasSuffix(s, "++"):
		keyPart, modPart = "+", s[:len(s)-2]
	default:
		if i := strings.LastIndex(s, "+"); i > 0 {
			keyPart, modPart = s[i+1:], s[:i]
		}
	}
	var c keyChord
	if modPart != "" {
		for _, p := range strings.Split(modPart, "+") {
			var one Modifiers
			if !one.ParseModifier(p) {
				if !strict {
					return keyChord{key: resolveKey(s)}, nil
				}
				return keyChord{}, fmt.Errorf("unknown modifier %q in key %q (use Shift, Control, Alt or Meta)", p, s)
			}
			name := named(strings.ToLower(strings.TrimSpace(p)))
			if !c.held.has(name) {
				c.mods = append(c.mods, name)
			}
			c.held.ParseModifier(p)
		}
	}
	info, ok := lookupKey(keyPart)
	if !ok {
		if strict {
			return keyChord{}, fmt.Errorf("unknown key %q (a key name such as Enter, Tab, ArrowDown, Backspace, or one character; use event=type to type text)", keyPart)
		}
		info = resolveKey(keyPart)
	}
	if c.held.Shift {
		info = shifted(info)
	}
	c.key = info
	return c, nil
}

// usShift is the US-layout shifted character for each unshifted key, so
// "Shift+1" is the "!" a user's Shift+1 types.
var usShift = map[rune]rune{
	'1': '!', '2': '@', '3': '#', '4': '$', '5': '%', '6': '^', '7': '&', '8': '*', '9': '(', '0': ')',
	'-': '_', '=': '+', '[': '{', ']': '}', '\\': '|', ';': ':', '\'': '"', ',': '<', '.': '>', '/': '?', '`': '~',
}

// shifted is the key Shift turns info into: a lowercase letter's capital, a
// digit or punctuation key's shifted symbol. code and keyCode stay the
// physical key's, as in a browser.
func shifted(info keyInfo) keyInfo {
	if !info.printable || utf8.RuneCountInString(info.char) != 1 {
		return info
	}
	r, _ := utf8.DecodeRuneInString(info.char)
	switch {
	case r >= 'a' && r <= 'z':
		r -= 'a' - 'A'
	default:
		s, ok := usShift[r]
		if !ok {
			return info
		}
		r = s
	}
	info.key, info.char = string(r), string(r)
	return info
}

// pointerInit is the mouse state one synthesized pointer/mouse event carries.
type pointerInit struct {
	button  int // 0 primary, 2 secondary
	buttons int // the buttons held while it fires
	detail  int // click count (mouse family only; pointer events report 0)
	mods    Modifiers
}

// mouseEvent builds an interact mouse/pointer event for n with the given state.
func (b *bridge) mouseEvent(typ string, bubbles, cancelable bool, n *html.Node, p pointerInit) *domEvent {
	ev := b.newUIEvent(typ, bubbles, cancelable, b.wrap(n))
	_ = ev.js.Set("button", p.button)
	_ = ev.js.Set("buttons", p.buttons)
	if !strings.HasPrefix(typ, "pointer") {
		_ = ev.js.Set("detail", p.detail)
	}
	b.applyModifiers(ev.js, p.mods)
	return ev
}

// pressGesture replays one mouse press at n with the given button: pointerdown →
// mousedown → (focus) → pointerup → mouseup, then click for the primary button
// (carrying the element's activation behaviour) or contextmenu for the
// secondary one. detail is the click count the mouse events report (2 for the
// second press of a double-click). The sequence always completes regardless of
// preventDefault — browsers still deliver click when pointerdown is canceled,
// and usePress cancels pointerdown yet expects click.
func (b *bridge) pressGesture(n *html.Node, button, detail int, mods Modifiers) {
	held := 1
	if button == 2 {
		held = 2
	}
	down := pointerInit{button: button, buttons: held, detail: detail, mods: mods}
	up := pointerInit{button: button, detail: detail, mods: mods}
	b.dispatchOnNode(n, b.mouseEvent("pointerdown", true, true, n, down))
	b.dispatchOnNode(n, b.mouseEvent("mousedown", true, true, n, down))
	// Browsers move focus to the nearest focusable ancestor on mousedown.
	if ft := focusableTarget(n); ft != nil {
		b.focusNode(ft)
	}
	b.dispatchOnNode(n, b.mouseEvent("pointerup", true, true, n, up))
	b.dispatchOnNode(n, b.mouseEvent("mouseup", true, true, n, up))
	if button == 2 {
		b.dispatchOnNode(n, b.mouseEvent("contextmenu", true, true, n, pointerInit{button: 2, mods: mods}))
		return
	}
	// The click carries the element's activation behaviour (a checkbox toggles,
	// a radio button takes its group, a label forwards).
	b.clickActivate(n, func() bool { return b.dispatchOnNode(n, b.mouseEvent("click", true, true, n, up)) })
}

// dispatchDblClick is a double-click: two presses (detail 1, then 2), then
// dblclick.
func (b *bridge) dispatchDblClick(n *html.Node, mods Modifiers) {
	b.pressGesture(n, 0, 1, mods)
	b.pressGesture(n, 0, 2, mods)
	b.dispatchOnNode(n, b.mouseEvent("dblclick", true, true, n, pointerInit{detail: 2, mods: mods}))
}

// keyEvent builds a keyboard event for n with the held modifiers.
func (b *bridge) keyEvent(typ string, info keyInfo, n *html.Node, mods Modifiers) *domEvent {
	ev := b.newKeyEvent(typ, info, true, true, b.wrap(n))
	if typ == "keypress" && info.key == "Enter" {
		_ = ev.js.Set("charCode", 13) // Enter's keypress carries the CR it produces
	}
	if isModifierKey(info.key) {
		_ = ev.js.Set("location", 1) // the left-hand key
	}
	b.applyModifiers(ev.js, mods)
	return ev
}

func isModifierKey(k string) bool {
	switch k {
	case "Control", "Shift", "Alt", "Meta":
		return true
	}
	return false
}

// pressChord presses one chord at n with base modifiers already held: each of
// the chord's modifier keys goes down (keydown with its own flag set), then the
// key is pressed, then the modifiers come up in reverse order.
func (b *bridge) pressChord(n *html.Node, c keyChord, base Modifiers) {
	held := base
	var pressed []keyInfo
	for _, name := range c.mods {
		if held.has(name) {
			continue
		}
		held.ParseModifier(name)
		mk := resolveKey(name)
		pressed = append(pressed, mk)
		b.dispatchOnNode(n, b.keyEvent("keydown", mk, n, held))
	}
	b.pressKey(n, c.key, held)
	for i := len(pressed) - 1; i >= 0; i-- {
		mk := pressed[i]
		switch mk.key {
		case "Control":
			held.Ctrl = false
		case "Shift":
			held.Shift = false
		case "Alt":
			held.Alt = false
		case "Meta":
			held.Meta = false
		}
		b.dispatchOnNode(n, b.keyEvent("keyup", mk, n, held))
	}
}

// pressKey replays one key press at n in Chromium's order: keydown; then, for a
// key that produces a character (or Enter), keypress; then the default action
// — insert the character at the caret with beforeinput/input, delete for
// Backspace/Delete, select all for Control/Meta+A, a line break in a textarea
// or commit + implicit submission for Enter in an input; then keyup. A
// canceled keydown skips keypress and the default action; a canceled keypress
// or beforeinput skips the edit. Tab moves focus, and keyup then goes to the
// element focus moved to. Enter on a button or link, and Space (on keyup) on
// a button, checkbox or radio button, activate it with a click.
func (b *bridge) pressKey(n *html.Node, info keyInfo, mods Modifiers) {
	if !b.dispatchOnNode(n, b.keyEvent("keydown", info, n, mods)) {
		b.dispatchOnNode(n, b.keyEvent("keyup", info, n, mods))
		return
	}
	text := isTextEntry(n) && !hasAttr(n, "readonly") && !controlDisabled(n)
	spaceClick := false
	switch {
	case info.key == "Tab" && !mods.Ctrl && !mods.Alt && !mods.Meta:
		b.moveFocus(n, mods.Shift)
		up := b.activeEl
		if up == nil {
			up = b.bodyNode()
		}
		if up != nil {
			n = up
		}
	case info.key == "Backspace" || info.key == "Delete":
		if text {
			b.deleteText(n, info.key == "Backspace")
		}
	case (mods.Ctrl || mods.Meta) && strings.EqualFold(info.key, "a"):
		if text {
			b.selectAllText(n)
		}
	case info.key == "Enter" && !mods.suppressesText():
		if b.dispatchOnNode(n, b.keyEvent("keypress", info, n, mods)) {
			switch {
			case n.Data == "textarea" && text:
				b.insertText(n, "\n", "insertLineBreak")
			case enterActivates(n):
				b.syntheticClick(n)
			case n.Data == "input":
				// Enter commits a text field's edit (change), then submits its form.
				b.commitChange(n)
				if form := b.formOwner(n); form != nil {
					b.implicitSubmit(form)
				}
			}
		}
	case info.printable && !mods.suppressesText():
		if b.dispatchOnNode(n, b.keyEvent("keypress", info, n, mods)) {
			switch {
			case text:
				if !b.numberRejects(n, info.char) { // a number field takes no letters: nothing is inserted, no input fires
					b.insertText(n, info.char, "insertText")
				}
			case info.char == " " && spaceActivates(n):
				spaceClick = true
			}
		}
	}
	if b.dispatchOnNode(n, b.keyEvent("keyup", info, n, mods)) && spaceClick && b.isConnected(n) {
		b.syntheticClick(n)
	}
}

// enterActivates reports whether Enter on n clicks it: a button (any type) or
// a link.
func enterActivates(n *html.Node) bool {
	switch n.Data {
	case "button":
		return true
	case "a", "area":
		return hasAttr(n, "href")
	case "input":
		switch strings.ToLower(getAttr(n, "type")) {
		case "submit", "reset", "button", "image":
			return true
		}
	}
	return false
}

// spaceActivates reports whether Space on n clicks it: a button, or a
// checkbox or radio button (which Space toggles). Space on a link scrolls.
func spaceActivates(n *html.Node) bool {
	switch n.Data {
	case "button":
		return true
	case "input":
		switch strings.ToLower(getAttr(n, "type")) {
		case "submit", "reset", "button", "image", "checkbox", "radio":
			return true
		}
	}
	return false
}

// syntheticClick is the click a key press activates an element with: a click
// event with detail 0 (no pointer was pressed) carrying the element's
// activation behaviour. A disabled control is not clicked.
func (b *bridge) syntheticClick(n *html.Node) {
	if disabledControlAt(n) != nil {
		return
	}
	b.clickActivate(n, func() bool { return b.dispatchOnNode(n, b.mouseEvent("click", true, true, n, pointerInit{})) })
}

// numberRejects reports whether typing ch into n is refused because n is an
// <input type=number>: it takes digits, a minus sign at the start or after
// the exponent, one decimal point, one exponent marker and a plus sign after
// it — what Chromium lets through. The selection being replaced is ignored.
func (b *bridge) numberRejects(n *html.Node, ch string) bool {
	if n.Data != "input" || !strings.EqualFold(getAttr(n, "type"), "number") {
		return false
	}
	cur := utf16.Encode([]rune(controlText(n)))
	start, end := b.caret(n, len(cur))
	before := string(utf16.Decode(cur[:start]))
	kept := before + string(utf16.Decode(cur[end:])) // the value minus the selection
	afterExp := strings.HasSuffix(before, "e") || strings.HasSuffix(before, "E")
	switch ch {
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return false
	case "-":
		leading := start == 0 && !strings.HasPrefix(kept, "-")
		return !leading && !afterExp
	case "+":
		return !afterExp
	case ".":
		return strings.Contains(kept, ".")
	case "e", "E":
		return strings.ContainsAny(kept, "eE")
	}
	return true
}

// inputEvent builds a beforeinput/input InputEvent carrying the edit.
func (b *bridge) inputEvent(typ string, n *html.Node, inputType, data string) *domEvent {
	ev := b.newEvent(typ, true, typ == "beforeinput", b.wrap(n))
	_ = ev.js.Set("isTrusted", true)
	_ = ev.js.Set("inputType", inputType)
	if data == "" {
		_ = ev.js.Set("data", goja.Null())
	} else {
		_ = ev.js.Set("data", data)
	}
	_ = ev.js.Set("isComposing", false)
	return ev
}

// caret returns the control's selection in UTF-16 units: the one the selection
// API holds, else collapsed at the end of the value (as after a value write).
func (b *bridge) caret(n *html.Node, units int) (start, end int) {
	start, end = units, units
	if s, ok := b.textSelections[n]; ok {
		start, end = min(s.start, units), min(s.end, units)
	}
	return start, end
}

// setCaret collapses the selection at pos. A caret at the end is the default,
// so it is dropped rather than stored — a later script write to .value then
// leaves the caret at the new end, as a browser does.
func (b *bridge) setCaret(n *html.Node, pos, units int) {
	if pos >= units {
		delete(b.textSelections, n)
		return
	}
	if b.textSelections == nil {
		b.textSelections = make(map[*html.Node]*textSelection)
	}
	b.textSelections[n] = &textSelection{start: pos, end: pos, dir: "none"}
	trimNodeState(b, b.textSelections, &b.textSelectionsBound)
}

// insertText types s at n's caret, replacing any selection: beforeinput
// (cancelable), the value edit, then input. maxlength bounds what a user can
// type, as in a browser; an insertion with no room left changes nothing.
func (b *bridge) insertText(n *html.Node, s, inputType string) {
	if !b.dispatchOnNode(n, b.inputEvent("beforeinput", n, inputType, s)) {
		return
	}
	cur := utf16.Encode([]rune(controlText(n)))
	start, end := b.caret(n, len(cur))
	ins := utf16.Encode([]rune(s))
	if ml, err := strconv.Atoi(getAttr(n, "maxlength")); err == nil && ml >= 0 {
		room := ml - (len(cur) - (end - start))
		if room <= 0 {
			return
		}
		if len(ins) > room {
			ins = ins[:room]
		}
	}
	b.noteEdit(n)
	out := make([]uint16, 0, len(cur)+len(ins))
	out = append(append(append(out, cur[:start]...), ins...), cur[end:]...)
	b.setControlValue(n, string(utf16.Decode(out)))
	b.setCaret(n, start+len(ins), len(out))
	b.dispatchOnNode(n, b.inputEvent("input", n, inputType, s))
}

// deleteText is Backspace (backward) or Delete at n's caret: the selection if
// there is one, else one character before or after the caret. Nothing to
// delete fires nothing.
func (b *bridge) deleteText(n *html.Node, backward bool) {
	runes := []rune(controlText(n))
	cur := utf16.Encode(runes)
	start, end := b.caret(n, len(cur))
	if start == end {
		// One character, not one code unit: step over a surrogate pair whole.
		if backward {
			if start == 0 {
				return
			}
			start--
			if start > 0 && utf16.IsSurrogate(rune(cur[start])) {
				start--
			}
		} else {
			if end == len(cur) {
				return
			}
			end++
			if end < len(cur) && utf16.IsSurrogate(rune(cur[end-1])) {
				end++
			}
		}
	}
	inputType := "deleteContentForward"
	if backward {
		inputType = "deleteContentBackward"
	}
	if !b.dispatchOnNode(n, b.inputEvent("beforeinput", n, inputType, "")) {
		return
	}
	b.noteEdit(n)
	out := append(append([]uint16{}, cur[:start]...), cur[end:]...)
	b.setControlValue(n, string(utf16.Decode(out)))
	b.setCaret(n, start, len(out))
	b.dispatchOnNode(n, b.inputEvent("input", n, inputType, ""))
}

// selectAllText selects the control's whole value (Control+A in a text field).
func (b *bridge) selectAllText(n *html.Node) {
	units := len(utf16.Encode([]rune(controlText(n))))
	if b.textSelections == nil {
		b.textSelections = make(map[*html.Node]*textSelection)
	}
	b.textSelections[n] = &textSelection{start: 0, end: units, dir: "none"}
	trimNodeState(b, b.textSelections, &b.textSelectionsBound)
}

// noteEdit records the value a control had before the user's first edit since
// its last change event, so commitChange can tell whether the edit changed it.
func (b *bridge) noteEdit(n *html.Node) {
	if b.editStart == nil {
		b.editStart = make(map[*html.Node]string)
	}
	if _, ok := b.editStart[n]; !ok {
		b.editStart[n] = controlText(n)
		trimNodeState(b, b.editStart, &b.editStartBound)
	}
}

// commitChange fires change on a control the user edited, if its value now
// differs from before the edit — a text field's change fires when the edit is
// committed (focus leaves it, or Enter), not per keystroke.
func (b *bridge) commitChange(n *html.Node) {
	was, ok := b.editStart[n]
	if !ok {
		return
	}
	delete(b.editStart, n)
	if controlText(n) != was {
		b.dispatchOnNode(n, b.newEvent("change", true, false, b.wrap(n)))
	}
}

// typeText is interact's event=type: focus n, optionally clear it (select all,
// then Backspace), type text one character at a time through pressKey ("\n"
// presses Enter), then optionally press Enter. change follows the browser rule
// (commitChange), so it fires on Enter or when focus later leaves the field.
// Typing stops if a handler removes n from the document.
func (b *bridge) typeText(n *html.Node, text string, clear, enter bool, mods Modifiers) {
	if ft := focusableTarget(n); ft != nil {
		b.focusNode(ft)
	}
	if clear && isTextEntry(n) && controlText(n) != "" {
		b.selectAllText(n)
		b.pressKey(n, resolveKey("Backspace"), mods)
	}
	for _, r := range text {
		if !b.isConnected(n) {
			return
		}
		switch r {
		case '\r':
			continue
		case '\n':
			b.pressKey(n, resolveKey("Enter"), mods)
		default:
			b.pressKey(n, charKey(string(r)), mods)
		}
	}
	if enter && b.isConnected(n) {
		b.pressKey(n, resolveKey("Enter"), mods)
	}
}

// selectOptionsFor picks the options of sel that interact's value(s) name: for
// each wanted entry the first option whose value matches exactly, else whose
// label/text matches exactly, else whose trimmed text matches case-insensitively.
// It reports an error (and selects nothing) when an entry matches no option, a
// matching option is disabled, or a single-choice select is given several.
func (b *bridge) selectOptionsFor(sel *html.Node, wanted []string) error {
	if len(wanted) > 1 && !hasAttr(sel, "multiple") {
		return fmt.Errorf("the select takes one value, got %d (values applies to <select multiple>)", len(wanted))
	}
	opts := selectOptions(sel)
	pick := make(map[*html.Node]bool, len(wanted))
	for _, w := range wanted {
		o := matchOption(opts, w)
		if o == nil {
			return fmt.Errorf("no option of the select matches %q by value or text", w)
		}
		if hasAttr(o, "disabled") || (o.Parent != nil && o.Parent.Data == "optgroup" && hasAttr(o.Parent, "disabled")) {
			return fmt.Errorf("option %q is disabled", w)
		}
		pick[o] = true
	}
	b.setSelected(sel, func(_ int, o *html.Node) bool { return pick[o] })
	if hasAttr(sel, "value") {
		b.removeAttrMut(sel, "value")
	}
	return nil
}

// matchOption finds the option w names: by value, then exact label, then
// trimmed case-insensitive label.
func matchOption(opts []*html.Node, w string) *html.Node {
	for _, o := range opts {
		if optionValue(o) == w {
			return o
		}
	}
	for _, o := range opts {
		if optionLabel(o) == w {
			return o
		}
	}
	tw := strings.Join(strings.Fields(w), " ")
	for _, o := range opts {
		if strings.EqualFold(optionLabel(o), tw) {
			return o
		}
	}
	return nil
}

// optionLabel is what a user sees for an option: its label attribute, else its
// whitespace-collapsed text.
func optionLabel(o *html.Node) string {
	if l := getAttr(o, "label"); l != "" {
		return l
	}
	return strings.Join(strings.Fields(textContent(o)), " ")
}
