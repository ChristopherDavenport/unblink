package js_test

import (
	"context"
	"html"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// recorderPage wraps body with a window-capture recorder: every listed event
// type is appended to <pre id="log"> as fmt(e), so a test reads the exact
// sequence a page observed, in order, from one snapshot.
func recorderPage(body, fmtFn string, types ...string) string {
	return `<html><body>` + body + `<pre id="log"></pre>
		<script>
		  var __log = [];
		  var __fmt = ` + fmtFn + `;
		  ['` + strings.Join(types, `','`) + `'].forEach(function (t) {
		    window.addEventListener(t, function (e) {
		      __log.push(__fmt(e));
		      document.getElementById('log').textContent = __log.join(' ');
		    }, true);
		  });
		</script></body></html>`
}

var logRe = regexp.MustCompile(`(?s)<pre id="log">(.*?)</pre>`)

// eventLog reads the recorder's log from a live snapshot.
func eventLog(t *testing.T, lc js.LiveContext) string {
	t.Helper()
	m := logRe.FindStringSubmatch(snapshot(t, lc))
	if m == nil {
		t.Fatal("no log element in snapshot")
	}
	return html.UnescapeString(m[1])
}

func act(t *testing.T, lc js.LiveContext, a js.Action) js.DispatchResult {
	t.Helper()
	res, err := lc.Dispatch(context.Background(), a)
	if err != nil {
		t.Fatalf("dispatch %+v: %v", a, err)
	}
	return res
}

// valueOf reads a control's live value through page JS (echoed into #val).
func valueOf(t *testing.T, lc js.LiveContext, sel string) string {
	t.Helper()
	act(t, lc, js.Action{Selector: "#__read", Type: "__read", Value: sel})
	m := regexp.MustCompile(`(?s)<output id="__val">(.*?)</output>`).FindStringSubmatch(snapshot(t, lc))
	if m == nil {
		t.Fatal("no value echo in snapshot")
	}
	return html.UnescapeString(m[1])
}

// valueReader is markup + script that echo a control's .value on demand
// (dispatching the custom "__read" event at #__read with value=selector).
const valueReader = `<input id="__read"><output id="__val"></output>
	<script>
	  document.getElementById('__read').addEventListener('__read', function () {
	    var el = document.querySelector(document.getElementById('__read').value);
	    document.getElementById('__val').textContent = '[' + el.value + ']';
	  });
	</script>`

const mouseFmt = `function (e) { return e.type + ':' + e.button + '/' + e.buttons + '/' + e.detail + (e instanceof MouseEvent ? '' : '!notMouse') + (e.type.indexOf('pointer') === 0 && !(e instanceof PointerEvent) ? '!notPointer' : ''); }`

// A double-click is two full presses — detail 1, then 2 — followed by dblclick
// (detail 2), each a real MouseEvent/PointerEvent.
func TestInteractDblClickSequence(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<button id="b">x</button>`, mouseFmt,
		"pointerdown", "mousedown", "pointerup", "mouseup", "click", "dblclick", "contextmenu"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#b", Type: "dblclick"})
	want := "pointerdown:0/1/0 mousedown:0/1/1 pointerup:0/0/0 mouseup:0/0/1 click:0/0/1 " +
		"pointerdown:0/1/0 mousedown:0/1/2 pointerup:0/0/0 mouseup:0/0/2 click:0/0/2 dblclick:0/0/2"
	if got := eventLog(t, lc); got != want {
		t.Errorf("dblclick sequence:\n got %s\nwant %s", got, want)
	}
}

// contextmenu is a secondary-button press: button 2 with buttons 2 held on the
// down events, then contextmenu — and never a click.
func TestInteractContextMenuSequence(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<button id="b">x</button>`, mouseFmt,
		"pointerdown", "mousedown", "pointerup", "mouseup", "click", "auxclick", "contextmenu"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#b", Type: "contextmenu"})
	want := "pointerdown:2/2/0 mousedown:2/2/1 pointerup:2/0/0 mouseup:2/0/1 contextmenu:2/0/0"
	if got := eventLog(t, lc); got != want {
		t.Errorf("contextmenu sequence:\n got %s\nwant %s", got, want)
	}
}

const modsFmt = `function (e) { return e.type + ':' + (e.ctrlKey ? 'C' : '') + (e.shiftKey ? 'S' : '') + (e.altKey ? 'A' : '') + (e.metaKey ? 'M' : '') + ':' + e.getModifierState('Control') + e.getModifierState('Alt'); }`

// Modifiers held for a click reach every mouse event of the gesture, and
// getModifierState agrees with the flags.
func TestInteractClickModifiers(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<button id="b">x</button>`, modsFmt, "mousedown", "click"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#b", Modifiers: js.Modifiers{Ctrl: true, Shift: true}})
	if got, want := eventLog(t, lc), "mousedown:CS:truefalse click:CS:truefalse"; got != want {
		t.Errorf("click modifiers: got %q, want %q", got, want)
	}
}

const keyFmt = `function (e) { var s = e.type + ':' + (e.key !== undefined ? e.key : (e.inputType + '=' + e.data)); if (e.ctrlKey) s += '^'; if (e.shiftKey) s += '+'; return s; }`

var keyTypes = []string{"keydown", "keypress", "beforeinput", "input", "keyup", "change"}

// A printable key fires keydown → keypress → beforeinput → (edit) → input →
// keyup, as Chromium does; Backspace has no keypress.
func TestInteractKeysSequence(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="q">`+valueReader, keyFmt, keyTypes...), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Keys: []string{"a", "b", "Backspace", "c"}, Type: "keydown"})
	want := "keydown:a keypress:a beforeinput:insertText=a input:insertText=a keyup:a " +
		"keydown:b keypress:b beforeinput:insertText=b input:insertText=b keyup:b " +
		"keydown:Backspace beforeinput:deleteContentBackward=null input:deleteContentBackward=null keyup:Backspace " +
		"keydown:c keypress:c beforeinput:insertText=c input:insertText=c keyup:c"
	if got := eventLog(t, lc); got != want {
		t.Errorf("key sequence:\n got %s\nwant %s", got, want)
	}
	if v := valueOf(t, lc, "#q"); v != "[ac]" {
		t.Errorf("value = %s, want [ac]", v)
	}
}

// A chord presses its modifiers around the key: Control down (ctrlKey set),
// a down/up with ctrlKey, Control up (ctrlKey clear). Control+a selects the
// field's text without typing, so the Backspace after it empties the field.
func TestInteractKeysChordSelectAll(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="q" value="hello">`+valueReader, keyFmt, keyTypes...), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "keydown", Keys: []string{"Control+a", "Backspace", "Shift+x", "Shift+1"}})
	want := "keydown:Control^ keydown:a^ keyup:a^ keyup:Control " +
		"keydown:Backspace beforeinput:deleteContentBackward=null input:deleteContentBackward=null keyup:Backspace " +
		"keydown:Shift+ keydown:X+ keypress:X+ beforeinput:insertText=X input:insertText=X keyup:X+ keyup:Shift " +
		"keydown:Shift+ keydown:!+ keypress:!+ beforeinput:insertText=! input:insertText=! keyup:!+ keyup:Shift"
	if got := eventLog(t, lc); got != want {
		t.Errorf("chord sequence:\n got %s\nwant %s", got, want)
	}
	if v := valueOf(t, lc, "#q"); v != "[X!]" {
		t.Errorf("value = %s, want [X!]", v)
	}
}

// A canceled keydown suppresses keypress and the edit; a canceled beforeinput
// suppresses the edit and input.
func TestInteractKeyPreventDefault(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><input id="q">`+valueReader+`
		<script>
		  var q = document.getElementById('q');
		  q.addEventListener('keydown', function (e) { if (e.key === 'x') e.preventDefault(); });
		  q.addEventListener('beforeinput', function (e) { if (e.data === 'y') e.preventDefault(); });
		</script></body></html>`, 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "keydown", Keys: []string{"x", "y", "z"}})
	if v := valueOf(t, lc, "#q"); v != "[z]" {
		t.Errorf("value = %s, want [z] (x canceled at keydown, y at beforeinput)", v)
	}
}

// Typing inserts at the control's real selection, not always at the end.
func TestInteractKeysRespectCaret(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><input id="q" value="ac">`+valueReader+`
		<script>document.getElementById('q').setSelectionRange(1, 1);</script></body></html>`, 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "keydown", Keys: []string{"b", "ArrowRight"}})
	if v := valueOf(t, lc, "#q"); v != "[abc]" {
		t.Errorf("value = %s, want [abc]", v)
	}
}

// maxlength caps what a user can type.
func TestInteractTypeMaxLength(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><input id="q" maxlength="3">`+valueReader+`</body></html>`, 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "type", Value: "abcdef"})
	if v := valueOf(t, lc, "#q"); v != "[abc]" {
		t.Errorf("value = %s, want [abc]", v)
	}
}

// event=type focuses the field, clears it, types per key (one input each) and
// leaves change for the commit: it fires once when focus leaves.
func TestInteractTypeClearAndChangeOnBlur(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="q" value="old"><button id="other">o</button>`+valueReader,
		`function (e) { return e.type + (e.target.id ? '@' + e.target.id : ''); }`, "focus", "input", "change", "blur"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "type", Value: "hi", Clear: true})
	if got, want := eventLog(t, lc), "focus@q input@q input@q input@q"; got != want {
		t.Errorf("after type: got %q, want %q (clear + one input per key, no change yet)", got, want)
	}
	if v := valueOf(t, lc, "#q"); v != "[hi]" {
		t.Errorf("value = %s, want [hi]", v)
	}
	act(t, lc, js.Action{Selector: "#other", Type: "click"})
	if got, want := eventLog(t, lc), "focus@q input@q input@q input@q change@q blur@q focus@other"; got != want {
		t.Errorf("after blur: got %q, want %q (change once, before blur)", got, want)
	}
}

// An edit that ends where it began commits no change.
func TestInteractTypeNoChangeWhenUnchanged(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="q" value="same"><button id="other">o</button>`,
		`function (e) { return e.type; }`, "change"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "type", Value: "same", Clear: true})
	act(t, lc, js.Action{Selector: "#other"})
	if got := eventLog(t, lc); got != "" {
		t.Errorf("unchanged value fired %q", got)
	}
}

// press_enter commits the edit (change) and submits the input's form.
func TestInteractTypePressEnterSubmits(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<form action="/search"><input id="q" name="term"></form>`,
		`function (e) { return e.type; }`, "change", "submit"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "type", Value: "kiwi", PressEnter: true})
	if got, want := eventLog(t, lc), "change submit"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
	nav, err := lc.PendingNavigation(context.Background())
	if err != nil || !strings.Contains(nav, "term=kiwi") {
		t.Errorf("Enter did not submit the typed value: nav=%q err=%v", nav, err)
	}
}

// Enter in a textarea inserts a line break and does not submit the form.
func TestInteractEnterInTextarea(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><form action="/post"><textarea id="t">a</textarea></form>`+valueReader+`</body></html>`, 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#t", Type: "type", Value: "\nb"})
	if v := valueOf(t, lc, "#t"); v != "[a\nb]" {
		t.Errorf("value = %q, want [a\\nb]", v)
	}
	if nav, _ := lc.PendingNavigation(context.Background()); nav != "" {
		t.Errorf("Enter in a textarea submitted: %q", nav)
	}
}

// With no selector, keys go to the focused element; with nothing focused the
// action reports why and dispatches nothing.
func TestInteractKeysToFocusedElement(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><input id="q">`+valueReader+`</body></html>`, 2*time.Second)
	defer cleanup()
	res := act(t, lc, js.Action{Type: "keydown", Keys: []string{"a"}})
	if res.ActionErr == "" || res.Matched {
		t.Errorf("no focus: want an ActionErr and Matched=false, got %+v", res)
	}
	act(t, lc, js.Action{Selector: "#q", Type: "focus"})
	res = act(t, lc, js.Action{Type: "type", Value: "zz"})
	if res.ActionErr != "" || !res.Matched {
		t.Fatalf("focused: %+v", res)
	}
	if v := valueOf(t, lc, "#q"); v != "[zz]" {
		t.Errorf("value = %s, want [zz]", v)
	}
}

// Modifiers apply to keyboard events too.
func TestInteractKeyModifiers(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="q">`, keyFmt, "keydown"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#q", Type: "keydown", Key: "Tab", Modifiers: js.Modifiers{Shift: true}})
	if got := eventLog(t, lc); got != "keydown:Tab+" {
		t.Errorf("got %q, want keydown:Tab+", got)
	}
}

const selectPage = `<select id="s">
	<option value="">Choose</option>
	<option value="us">United States</option>
	<option value="ca" label="Canada (CA)">Canada</option>
	<option value="mx" disabled>Mexico</option>
</select>
<select id="m" multiple><option value="r">Red</option><option value="g">Green</option><option value="b" selected>Blue</option></select>`

// A select's value is chosen by option value, else exact label, else trimmed
// case-insensitive text; no match or a disabled option is an error that leaves
// the selection alone.
func TestInteractSelectByText(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body>`+selectPage+valueReader+`</body></html>`, 2*time.Second)
	defer cleanup()
	for _, tc := range []struct{ value, want string }{
		{"us", "[us]"},
		{"Canada (CA)", "[ca]"},
		{"  united   STATES ", "[us]"},
	} {
		if res := act(t, lc, js.Action{Selector: "#s", Type: "change", Value: tc.value}); res.ActionErr != "" {
			t.Fatalf("%q: %s", tc.value, res.ActionErr)
		}
		if v := valueOf(t, lc, "#s"); v != tc.want {
			t.Errorf("value %q selected %s, want %s", tc.value, v, tc.want)
		}
	}
	for _, bad := range []string{"Atlantis", "Mexico"} {
		if res := act(t, lc, js.Action{Selector: "#s", Type: "change", Value: bad}); res.ActionErr == "" {
			t.Errorf("%q: want an error", bad)
		}
		if v := valueOf(t, lc, "#s"); v != "[us]" {
			t.Errorf("%q changed the selection to %s", bad, v)
		}
	}
	if res := act(t, lc, js.Action{Selector: "#s", Type: "change", Values: []string{"us", "ca"}}); res.ActionErr == "" {
		t.Error("several values on a single select: want an error")
	}
}

// values replaces a multi-select's selection.
func TestInteractSelectMultipleValues(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body>`+selectPage+`<output id="o"></output>
		<script>
		  document.getElementById('m').addEventListener('change', function (e) {
		    document.getElementById('o').textContent = Array.from(e.target.selectedOptions).map(function (o) { return o.value; }).join(',');
		  });
		</script></body></html>`, 2*time.Second)
	defer cleanup()
	if res := act(t, lc, js.Action{Selector: "#m", Type: "change", Values: []string{"Red", "g"}}); res.ActionErr != "" {
		t.Fatal(res.ActionErr)
	}
	if out := snapshot(t, lc); !strings.Contains(out, `<output id="o">r,g</output>`) {
		t.Errorf("multi-select selection wrong:\n%s", out)
	}
	if res := act(t, lc, js.Action{Selector: "#q", Type: "change", Values: []string{"x"}}); res.Matched {
		t.Errorf("no such element should not match: %+v", res)
	}
}

func TestParseKeyChord(t *testing.T) {
	for _, ok := range []string{"a", "Enter", "Control+a", "Shift+Tab", "Control+Shift+K", "Control++", "+", "F5", "Space", "é", "Meta+ArrowLeft"} {
		if err := js.ParseKeyChord(ok); err != nil {
			t.Errorf("%q: unexpected error %v", ok, err)
		}
	}
	for _, bad := range []string{"", "hello", "Hyper+a", "Control+", "F13"} {
		if err := js.ParseKeyChord(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
