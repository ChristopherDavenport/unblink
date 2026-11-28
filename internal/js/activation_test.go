package js_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

const submitFmt = `function (e) { return e.type + (e.type === 'submit' ? ':' + (e.submitter ? e.submitter.id : 'none') : '') + '@' + (e.target.id || e.target.nodeName); }`

func pendingNav(t *testing.T, lc js.LiveContext) string {
	t.Helper()
	nav, err := lc.PendingNavigation(context.Background())
	if err != nil {
		t.Fatalf("pending navigation: %v", err)
	}
	return nav
}

// A click on a submit button submits its form with the button as submitter:
// the submit event names it and its name=value is in the submitted data. A
// click on an element inside the button activates the button.
func TestClickSubmitButtonSubmits(t *testing.T) {
	for _, sel := range []string{"#go", "#icon"} {
		t.Run(sel, func(t *testing.T) {
			lc, cleanup := openContext(t, recorderPage(`<form id="f" action="/search">
				<input name="q" value="kiwi"><button id="go" name="op" value="find"><span id="icon">Go</span></button></form>`,
				submitFmt, "click", "submit"), 2*time.Second)
			defer cleanup()
			act(t, lc, js.Action{Selector: sel})
			if got, want := eventLog(t, lc), "click@"+strings.TrimPrefix(sel, "#")+" submit:go@f"; got != want {
				t.Errorf("events = %q, want %q", got, want)
			}
			nav := pendingNav(t, lc)
			if !strings.Contains(nav, "/search?") || !strings.Contains(nav, "q=kiwi") || !strings.Contains(nav, "op=find") {
				t.Errorf("navigation = %q, want /search with q=kiwi and op=find", nav)
			}
		})
	}
}

// A page that cancels the click or the submit event keeps the form from
// submitting; a plain button, a disabled submit button and a submit button
// with no form never submit.
func TestClickSubmitCanceledOrInert(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`
		<form id="f1" action="/a"><button id="c1">a</button></form>
		<form id="f2" action="/b"><button id="c2">b</button></form>
		<form id="f3" action="/c"><button id="plain" type="button">c</button>
		  <button id="off" disabled><span id="offIcon">x</span></button></form>
		<button id="orphan">d</button>
		<script>
		  document.getElementById('c1').addEventListener('click', function (e) { e.preventDefault(); });
		  document.getElementById('f2').addEventListener('submit', function (e) { e.preventDefault(); });
		</script>`, submitFmt, "click", "submit"), 2*time.Second)
	defer cleanup()
	for _, sel := range []string{"#c1", "#c2", "#plain", "#off", "#offIcon", "#orphan"} {
		res := act(t, lc, js.Action{Selector: sel})
		if !res.Matched || res.ActionErr != "" {
			t.Errorf("%s: result %+v", sel, res)
		}
		if nav := pendingNav(t, lc); nav != "" {
			t.Errorf("%s submitted: %q", sel, nav)
		}
	}
	if got, want := eventLog(t, lc), "click@c1 click@c2 submit:c2@f2 click@plain click@orphan"; got != want {
		t.Errorf("events = %q, want %q (a disabled button gets no click)", got, want)
	}
}

// A submit button outside its form names the form with form="id"; formaction
// and formmethod on the button override the form's.
func TestClickSubmitFormAttribute(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<form id="f" action="/default"><input name="q" value="x"></form>
		<button id="ext" form="f" formaction="/override">send</button>`, submitFmt, "submit"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#ext"})
	if got, want := eventLog(t, lc), "submit:ext@f"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
	if nav := pendingNav(t, lc); !strings.Contains(nav, "/override?q=x") {
		t.Errorf("navigation = %q, want /override?q=x", nav)
	}
}

// A reset button fires reset and puts every control back to its default; a
// canceled reset changes nothing.
func TestClickResetButton(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<form id="f">
		<input id="t" value="orig"><input id="c" type="checkbox" checked>
		<select id="s"><option value="a">A</option><option value="b">B</option></select>
		<textarea id="ta">note</textarea><input type="reset" id="r"></form>
		<form id="g"><input id="t2" value="keep"><button type="reset" id="r2">r</button></form>
		<script>document.getElementById('g').addEventListener('reset', function (e) { e.preventDefault(); });</script>`+valueReader,
		submitFmt, "reset"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#t", Type: "type", Value: "changed", Clear: true})
	act(t, lc, js.Action{Selector: "#c"})
	act(t, lc, js.Action{Selector: "#s", Type: "change", Value: "b"})
	act(t, lc, js.Action{Selector: "#ta", Type: "type", Value: "!"})
	act(t, lc, js.Action{Selector: "#t2", Type: "type", Value: "!"})
	act(t, lc, js.Action{Selector: "#r"})
	act(t, lc, js.Action{Selector: "#r2"})
	for sel, want := range map[string]string{"#t": "[orig]", "#s": "[a]", "#ta": "[note]", "#t2": "[keep!]"} {
		if v := valueOf(t, lc, sel); v != want {
			t.Errorf("%s = %q, want %q", sel, v, want)
		}
	}
	if snap := snapshot(t, lc); !strings.Contains(snap, `id="c" type="checkbox" checked=""`) {
		t.Errorf("checkbox not restored to checked:\n%s", snap)
	}
	if got, want := eventLog(t, lc), "reset@f reset@g"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// A click on a details' summary toggles it and fires toggle; a canceled click
// does not.
func TestClickSummaryTogglesDetails(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<details id="d"><summary id="s"><b id="sb">More</b></summary><p>Body</p></details>
		<details id="d2"><summary id="s2">X</summary></details>
		<script>document.getElementById('s2').addEventListener('click', function (e) { e.preventDefault(); });</script>`,
		`function (e) { return e.type + ':' + e.oldState + '>' + e.newState + '@' + e.target.id; }`, "toggle"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#sb"})
	if !strings.Contains(snapshot(t, lc), `<details id="d" open="">`) {
		t.Error("summary click did not open the details")
	}
	act(t, lc, js.Action{Selector: "#s"})
	act(t, lc, js.Action{Selector: "#s2"})
	snap := snapshot(t, lc)
	if strings.Contains(snap, `id="d" open`) || strings.Contains(snap, `id="d2" open`) {
		t.Errorf("details state wrong after second/canceled clicks:\n%s", snap)
	}
	if got, want := eventLog(t, lc), "toggle:closed>open@d toggle:open>closed@d"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// Enter on a focused button clicks it (submitting its form); Space clicks it
// on keyup, and a canceled keyup keeps the click from happening. Enter in a
// text field clicks the form's default button.
func TestKeyboardActivatesButtons(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<form id="f" action="/s"><input id="q" name="q" value="v">
		<button id="b1" name="which" value="one">one</button><button id="b2" type="button">two</button>
		<input type="checkbox" id="cb"></form>
		<button id="b3" type="button">three</button>
		<script>document.getElementById('b3').addEventListener('keyup', function (e) { e.preventDefault(); });</script>`,
		`function (e) { return e.type + (e.type === 'submit' ? ':' + (e.submitter ? e.submitter.id : 'none') : '') + '/' + e.detail + '@' + e.target.id; }`,
		"click", "submit"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#b1", Type: "keydown", Key: "Enter"})
	if nav := pendingNav(t, lc); !strings.Contains(nav, "which=one") {
		t.Errorf("Enter on the submit button: navigation = %q", nav)
	}
	act(t, lc, js.Action{Selector: "#b2", Type: "keydown", Keys: []string{"Space"}})
	act(t, lc, js.Action{Selector: "#b3", Type: "keydown", Keys: []string{"Space"}})
	act(t, lc, js.Action{Selector: "#cb", Type: "keydown", Keys: []string{"Space"}})
	// A new value, so the submission is not to the URL the first one recorded.
	act(t, lc, js.Action{Selector: "#q", Type: "input", Value: "w"})
	act(t, lc, js.Action{Selector: "#q", Type: "keydown", Key: "Enter"})
	if nav := pendingNav(t, lc); !strings.Contains(nav, "q=w&which=one") {
		t.Errorf("Enter in the field did not submit through the default button: %q", nav)
	}
	want := "click/0@b1 submit:b1/undefined@f click/0@b2 click/0@cb click/0@b1 submit:b1/undefined@f"
	if got := eventLog(t, lc); got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
	if !strings.Contains(snapshot(t, lc), `id="cb" checked=""`) {
		t.Error("Space did not check the checkbox")
	}
}

// Tab walks the focus order — positive tabindex ascending, then tabindex 0 and
// natively focusable elements in tree order — skipping tabindex=-1, disabled,
// hidden and closed-details content, one stop per radio group; past the end
// focus leaves the document, and Shift+Tab goes back. Leaving an edited field
// commits it (change).
func TestTabFocusOrder(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`
		<input id="a"><a id="nolink">x</a><a id="link" href="/x">l</a>
		<div id="neg" tabindex="-1">n</div><button id="dis" disabled>d</button>
		<div hidden><input id="hid"></div><input id="none" style="display: none">
		<details><summary id="sum">s</summary><input id="inside"></details>
		<input type="radio" name="r" id="r1"><input type="radio" name="r" id="r2" checked>
		<span id="two" tabindex="2">2</span><span id="one" tabindex="1">1</span>
		<input type="hidden" id="h"><textarea id="ta"></textarea>`,
		`function (e) { return e.type + '@' + e.target.id; }`, "focus", "change"), 2*time.Second)
	defer cleanup()
	tab := func(key string) js.DispatchResult {
		t.Helper()
		return act(t, lc, js.Action{Type: "keydown", Key: key})
	}
	// From #neg (tabindex -1, so only a position in the tree) the order goes on
	// with what follows it: #sum, the checked radio, #ta; then focus leaves.
	act(t, lc, js.Action{Selector: "#neg", Type: "focus"})
	for range 4 {
		tab("Tab")
	}
	if res := tab("Tab"); res.ActionErr == "" {
		t.Errorf("focus should have left the document, got %+v", res)
	}
	// Typing into #a focuses it; Tab commits the edit (change) and moves on.
	act(t, lc, js.Action{Selector: "#a", Type: "type", Value: "typed"})
	tab("Tab")
	tab("Tab")
	tab("Shift+Tab")
	want := "focus@neg focus@sum focus@r2 focus@ta focus@a change@a focus@link focus@sum focus@link"
	if got := eventLog(t, lc); got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// From the document start the positive tabindex elements come first.
func TestTabPositiveTabindexFirst(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="a"><span id="two" tabindex="2">2</span><span id="one" tabindex="1">1</span><button id="b">b</button>`,
		`function (e) { return e.target.id; }`, "focus"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "body", Type: "keydown", Key: "Tab"})
	for range 3 {
		act(t, lc, js.Action{Type: "keydown", Key: "Tab"})
	}
	if got, want := eventLog(t, lc), "one two a b"; got != want {
		t.Errorf("order = %q, want %q", got, want)
	}
	act(t, lc, js.Action{Type: "keydown", Key: "Tab"}) // past the end
	if res := act(t, lc, js.Action{Type: "keydown", Key: "Tab"}); res.ActionErr == "" {
		t.Errorf("after tabbing past the end nothing should have focus, got %+v", res)
	}
	act(t, lc, js.Action{Selector: "body", Type: "keydown", Key: "Shift+Tab"})
	if got := eventLog(t, lc); !strings.HasSuffix(got, " b") {
		t.Errorf("Shift+Tab from the document start should reach the last stop: %q", got)
	}
}

// A number field takes digits, one leading minus, one decimal point and one
// exponent (with its own sign); other characters are refused without input.
func TestTypeIntoNumberField(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<input id="n" type="number"><input id="m" type="number">`+valueReader,
		`function (e) { return e.type + ':' + e.data; }`, "input"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#n", Type: "type", Value: "1a2.3.e-5x"})
	if v := valueOf(t, lc, "#n"); v != "[12.3e-5]" {
		t.Errorf("value = %q, want [12.3e-5]", v)
	}
	act(t, lc, js.Action{Selector: "#m", Type: "type", Value: "-4-+"})
	if v := valueOf(t, lc, "#m"); v != "[-4]" {
		t.Errorf("value = %q, want [-4]", v)
	}
	if got := eventLog(t, lc); strings.Contains(got, "input:a") || strings.Contains(got, "input:x") {
		t.Errorf("a refused character fired input: %q", got)
	}
}

// requestSubmit(submitter) carries the submitter; one that is not a submit
// button of the form throws.
func TestRequestSubmitSubmitter(t *testing.T) {
	lc, cleanup := openContext(t, recorderPage(`<form id="f" action="/x"><button id="s" name="k" value="v">s</button><button id="p" type="button">p</button></form>
		<form id="g"><button id="other">o</button></form>
		<button id="run" type="button" onclick="
		  var f = document.getElementById('f'), out = [];
		  f.requestSubmit(document.getElementById('s'));
		  try { f.requestSubmit(document.getElementById('p')); } catch (e) { out.push(e.name); }
		  try { f.requestSubmit(document.getElementById('other')); } catch (e) { out.push(e.name); }
		  document.title = out.join(',');
		">run</button>`, submitFmt, "submit"), 2*time.Second)
	defer cleanup()
	act(t, lc, js.Action{Selector: "#run"})
	if got, want := eventLog(t, lc), "submit:s@f"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
	if nav := pendingNav(t, lc); !strings.Contains(nav, "k=v") {
		t.Errorf("navigation = %q, want the submitter's k=v", nav)
	}
	if snap := snapshot(t, lc); !strings.Contains(snap, "<title>TypeError,NotFoundError</title>") {
		t.Errorf("want TypeError,NotFoundError in title:\n%s", snap)
	}
}
