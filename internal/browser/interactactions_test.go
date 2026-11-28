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

// signupPage is a script-rendered signup form: the plan <select> appears only
// after the email field gets input (on a timer, as a framework re-render
// would), and submitting renders a confirmation heading.
func signupPage(t *testing.T) string {
	t.Helper()
	body := `<!doctype html><html><head><title>Signup</title></head><body>
		<h1>Join</h1><div id="app"><input id="email"><input id="name"></div>
		<form id="nav" action="/next"><input id="q" name="q"></form>
		<script>
		  var app = document.getElementById('app');
		  document.getElementById('email').addEventListener('input', function once() {
		    this.removeEventListener('input', once);
		    setTimeout(function () {
		      app.insertAdjacentHTML('beforeend', '<select id="plan"><option value="">Plan</option><option value="pro">Pro plan</option></select><button id="go">Create</button>');
		      document.getElementById('go').addEventListener('click', function () {
		        var h = document.createElement('h2');
		        h.textContent = 'created ' + document.getElementById('email').value + ' ' + document.getElementById('name').value +
		          ' ' + document.getElementById('plan').value;
		        document.body.appendChild(h);
		      });
		    }, 50);
		  });
		</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// One interact call fills a form that grows as it is filled and submits it.
func TestInteractActionsFillAndSubmit(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", signupPage(t))
	r, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Actions: []browser.InteractAction{
		{Selector: "#email", Event: "type", Value: "kim@example.com"},
		{Selector: "#name", Event: "type", Value: "Kim"},
		{Selector: "#plan", Event: "change", Value: "Pro plan"},
		{Selector: "#go"},
	}})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if !hasHeading(r.Summary, "created kim@example.com Kim pro") {
		t.Errorf("headings = %+v, want the confirmation", r.Summary.Headings)
	}
	if len(r.Actions) != 4 || !r.Matched || !r.Changed || r.Selector != "#go" || r.Event != "click" {
		t.Errorf("result = matched %v changed %v selector %q event %q actions %+v", r.Matched, r.Changed, r.Selector, r.Event, r.Actions)
	}
	for i, a := range r.Actions {
		if a.Index != i || !a.Matched || a.Error != "" {
			t.Errorf("actions[%d] = %+v", i, a)
		}
	}
}

// A missing selector stops the batch and is reported on its entry; the result
// still carries the page as the earlier actions left it.
func TestInteractActionsStopAtMissing(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", signupPage(t))
	r, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Actions: []browser.InteractAction{
		{Selector: "#name", Event: "type", Value: "Kim"},
		{Selector: "#go"}, // not rendered: #email never got input
		{Selector: "#email", Event: "type", Value: "x"},
	}})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if len(r.Actions) != 2 || r.Matched || r.Actions[1].Matched || r.Actions[1].Error == "" || r.Actions[1].Index != 1 {
		t.Fatalf("matched %v, actions %+v; want a stop at index 1", r.Matched, r.Actions)
	}
	if !r.Changed {
		t.Error("the first action's typing should count as a change")
	}
}

// A navigation mid-batch ends it and surfaces as pending_navigation.
func TestInteractActionsStopAtNavigation(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", signupPage(t))
	r, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Actions: []browser.InteractAction{
		{Selector: "#q", Event: "type", Value: "plums", PressEnter: true},
		{Selector: "#name", Event: "type", Value: "never"},
	}})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if len(r.Actions) != 1 || !r.Actions[0].Navigated || !strings.Contains(r.PendingNavigation, "q=plums") {
		t.Errorf("actions %+v, pending_navigation %q; want a stop after the submit", r.Actions, r.PendingNavigation)
	}
}

func TestInteractActionsValidation(t *testing.T) {
	b := newWaitBrowser(t)
	click := browser.InteractAction{Selector: "#go"}
	for _, tc := range []struct {
		name string
		req  browser.InteractRequest
		want string
	}{
		{"both forms", browser.InteractRequest{Selector: "#go", Actions: []browser.InteractAction{click}}, "not both"},
		{"too many", browser.InteractRequest{Actions: make([]browser.InteractAction, 21)}, "at most 20"},
		{"bad entry", browser.InteractRequest{Actions: []browser.InteractAction{click, {Event: "click"}}}, "actions[1]: selector is required"},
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
