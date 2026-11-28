package js_test

import (
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// Each requested navigation is reported, even to the URL a previous request
// named or to the document's own URL; only a fragment navigation stays on the
// document. location keeps describing the loaded document meanwhile.
func TestRepeatNavigationIsReported(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body>
		<form id="f" action="/search"><input name="q" value="figs"><button id="go">Go</button></form>
		<button id="self">self</button><button id="hash">hash</button><output id="o"></output>
		<script>
		  var o = document.getElementById('o');
		  document.getElementById('self').addEventListener('click', function () { location.href = location.href; });
		  document.getElementById('hash').addEventListener('click', function () { location.href = '#top'; });
		  window.addEventListener('hashchange', function () { o.textContent += 'hash;'; });
		</script></body></html>`, 2*time.Second)
	defer cleanup()
	for i := 0; i < 3; i++ {
		act(t, lc, js.Action{Selector: "#go"})
		if nav := pendingNav(t, lc); !strings.HasSuffix(nav, "/search?q=figs") {
			t.Fatalf("submission %d: pending navigation = %q", i+1, nav)
		}
	}
	act(t, lc, js.Action{Selector: "#self"})
	if nav := pendingNav(t, lc); nav != "https://example.com/page" {
		t.Errorf("location.href = location.href: pending navigation = %q, want the page's own URL", nav)
	}
	act(t, lc, js.Action{Selector: "#hash"})
	act(t, lc, js.Action{Selector: "#hash"})
	if nav := pendingNav(t, lc); nav != "" {
		t.Errorf("a fragment navigation was reported as %q", nav)
	}
	if out := snapshot(t, lc); !strings.Contains(out, `<output id="o">hash;</output>`) {
		t.Errorf("want one hashchange (the second set the same fragment):\n%s", out)
	}
}

// Enter in a field of a form with no submit button submits it only when the
// form has at most one field that blocks implicit submission.
func TestImplicitSubmissionWithoutButton(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		submits      bool
	}{
		{"one text field", `<input id="a" name="a">`, true},
		{"text and checkbox", `<input id="a" name="a"><input type="checkbox" name="c"><input type="hidden" name="h">`, true},
		{"two text fields", `<input id="a" name="a"><input name="b">`, false},
		{"text and email", `<input id="a" name="a"><input type="email" name="e">`, false},
		{"unknown type is text", `<input id="a" name="a"><input type="bogus" name="b">`, false},
		{"select does not block", `<input id="a" name="a"><select name="s"><option>x</option></select>`, true},
		{"two fields with a button", `<input id="a" name="a"><input name="b"><button>Go</button>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc, cleanup := openContext(t, `<html><body><form action="/s">`+tc.fields+`</form></body></html>`, 2*time.Second)
			defer cleanup()
			act(t, lc, js.Action{Selector: "#a", Type: "keydown", Key: "Enter"})
			if nav := pendingNav(t, lc); (nav != "") != tc.submits {
				t.Errorf("pending navigation = %q, want submitted=%v", nav, tc.submits)
			}
		})
	}
}
