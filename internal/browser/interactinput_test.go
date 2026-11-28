package browser_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// inputPage serves a page that mirrors its controls into an <h2 id="state">
// after every input/change/keyup/contextmenu/dblclick, so a test reads what the
// page observed from the interact summary's headings.
func inputPage(t *testing.T) string {
	t.Helper()
	body := `<!doctype html><html><head><title>Input</title></head><body>
		<h1>Form</h1>
		<input id="q"><select id="country"><option value="">Pick</option><option value="nz">New Zealand</option></select>
		<button id="b">B</button><h2 id="state">init</h2>
		<script>
		  var last = '';
		  function show() {
		    document.getElementById('state').textContent = 'q=' + document.getElementById('q').value +
		      ' country=' + document.getElementById('country').value + ' last=' + last;
		  }
		  ['input', 'change', 'keyup'].forEach(function (t) { document.addEventListener(t, show); });
		  document.getElementById('b').addEventListener('contextmenu', function (e) { last = 'ctx' + e.button; show(); });
		  document.getElementById('b').addEventListener('dblclick', function (e) { last = 'dbl' + (e.shiftKey ? '+shift' : ''); show(); });
		</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func stateHeading(r *browser.BrowseResult) string {
	for _, h := range r.Headings {
		if strings.HasPrefix(h.Text, "q=") {
			return h.Text
		}
	}
	return ""
}

// The new action fields reach the engine: type, keys to the focused element,
// select by visible text, contextmenu, and a modified dblclick.
func TestInteractInputFidelity(t *testing.T) {
	ctx := context.Background()
	b := newWaitBrowser(t)
	seedSession(t, b, "s", inputPage(t))

	steps := []struct {
		req  browser.InteractRequest
		want string
	}{
		{browser.InteractRequest{Selector: "#q", Event: "type", Value: "abd"}, "q=abd country= last="},
		{browser.InteractRequest{Keys: []string{"Backspace", "c"}}, "q=abc country= last="}, // no selector: the focused #q
		{browser.InteractRequest{Selector: "#country", Event: "change", Value: "new zealand"}, "q=abc country=nz last="},
		{browser.InteractRequest{Selector: "#b", Event: "contextmenu"}, "q=abc country=nz last=ctx2"},
		{browser.InteractRequest{Selector: "#b", Event: "dblclick", Modifiers: []string{"Shift"}}, "q=abc country=nz last=dbl+shift"},
	}
	for i, st := range steps {
		st.req.Session = "s"
		r, err := b.Interact(ctx, st.req)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if got := stateHeading(r.Summary); got != st.want {
			t.Errorf("step %d: state %q, want %q", i, got, st.want)
		}
	}

	// An option no value or text names is a bad_input error, not a silent no-op.
	_, err := b.Interact(ctx, browser.InteractRequest{Session: "s", Selector: "#country", Event: "change", Value: "Atlantis"})
	if got := browser.Classify(err).Code; got != browser.ErrBadInput {
		t.Errorf("unknown option: code %q (%v), want bad_input", got, err)
	}
}

// Keyboard actions with no selector need a focused element.
func TestInteractNoFocusIsBadInput(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", inputPage(t))
	_, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Keys: []string{"a"}})
	if got := browser.Classify(err).Code; got != browser.ErrBadInput || !strings.Contains(err.Error(), "focus") {
		t.Errorf("got %q (%v), want bad_input about focus", got, err)
	}
}

func TestInteractInputValidation(t *testing.T) {
	b := newWaitBrowser(t)
	for _, tc := range []struct {
		name string
		req  browser.InteractRequest
		want string
	}{
		{"click needs selector", browser.InteractRequest{Event: "click"}, "selector is required"},
		{"key and keys", browser.InteractRequest{Selector: "#q", Key: "a", Keys: []string{"b"}}, "not both"},
		{"keys with keyup", browser.InteractRequest{Selector: "#q", Event: "keyup", Keys: []string{"b"}}, "event=keydown"},
		{"unknown key", browser.InteractRequest{Selector: "#q", Keys: []string{"hello"}}, "unknown key"},
		{"unknown chord modifier", browser.InteractRequest{Selector: "#q", Keys: []string{"Hyper+a"}}, "unknown modifier"},
		{"too many keys", browser.InteractRequest{Selector: "#q", Keys: make([]string, 257)}, "at most 256"},
		{"unknown modifier", browser.InteractRequest{Selector: "#q", Modifiers: []string{"Super"}}, "unknown modifier"},
		{"value and values", browser.InteractRequest{Selector: "#q", Event: "change", Value: "a", Values: []string{"b"}}, "not both"},
		{"clear without type", browser.InteractRequest{Selector: "#q", Clear: true}, "event=type"},
		{"press_enter without type", browser.InteractRequest{Selector: "#q", Event: "input", PressEnter: true}, "event=type"},
		{"type too long", browser.InteractRequest{Selector: "#q", Event: "type", Value: strings.Repeat("x", 2049)}, "at most 2048"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Session = "v"
			_, err := b.Interact(context.Background(), tc.req)
			if got := browser.Classify(err).Code; got != browser.ErrBadInput || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q (%v), want bad_input containing %q", got, err, tc.want)
			}
		})
	}
}
