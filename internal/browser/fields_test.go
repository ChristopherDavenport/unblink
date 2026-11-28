package browser_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
	"github.com/christopherdavenport/unblink/internal/page"
)

// spaLoginPage renders its login box from script, with no <form>: the button's
// handler reads the fields and replaces the box with a greeting.
const spaLoginPage = `<!doctype html><html><head><title>App</title></head><body>
<main><h1>Welcome back</h1><div id="app">loading</div></main>
<script>
document.getElementById('app').innerHTML =
  '<label for="u">Email address</label><input id="u" type="email" autocomplete="username">' +
  '<input type="password" aria-label="Password" class="pw">' +
  '<input type="hidden" name="nonce" value="n1">' +
  '<button id="go">Sign in</button>';
document.getElementById('go').addEventListener('click', function () {
  var user = document.getElementById('u').value, pass = document.querySelector('.pw').value;
  document.getElementById('app').innerHTML = '<p>signed-in-sentinel for ' + user + ' with a ' +
    pass.length + '-character password, rendered with enough prose to survive reduction.</p>';
});
</script></body></html>`

func formlessByLabel(fields []page.Field) map[string]page.Field {
	out := map[string]page.Field{}
	for _, f := range fields {
		out[f.Label] = f
	}
	return out
}

// TestFormlessFieldsDriveSPALogin: a script-rendered login box outside any form is
// listed with labels and selectors, counted by browse, refused by submit_form with
// a pointer to interact, and filled and submitted through interact by those
// selectors.
func TestFormlessFieldsDriveSPALogin(t *testing.T) {
	srv := liveServer(t, spaLoginPage)
	b := newJSBrowser(t)
	ctx := context.Background()

	forms, fields, err := b.FormsAndFields(ctx, browser.Request{URL: srv.URL, Render: true})
	if err != nil {
		t.Fatalf("forms: %v", err)
	}
	if len(forms) != 0 {
		t.Errorf("forms = %+v, want none", forms)
	}
	byLabel := formlessByLabel(fields)
	email, pw := byLabel["Email address"], byLabel["Password"]
	if len(fields) != 2 || email.Selector != "#u" || email.Type != "email" || pw.Selector == "" || pw.Type != "password" {
		t.Fatalf("formless fields = %+v, want the email and password boxes with selectors (no hidden nonce)", fields)
	}

	sum, err := b.Browse(ctx, browser.Request{SessionID: "s", URL: srv.URL, Render: true})
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	if sum.Counts.FormlessFields != 2 || sum.Counts.Forms != 0 {
		t.Errorf("counts = %+v, want 2 formless fields and no forms", sum.Counts)
	}

	_, err = b.Submit(ctx, "s", "", nil, nil, false)
	var be *browser.Error
	if !errors.As(err, &be) || be.Code != browser.ErrBadInput || !strings.Contains(be.Message, "interact") {
		t.Errorf("submit_form on a formless page = %v, want a bad-input error pointing at interact", err)
	}

	for _, step := range []browser.InteractRequest{
		{Session: "s", Selector: email.Selector, Event: "input", Value: "ada@example.com"},
		{Session: "s", Selector: pw.Selector, Event: "input", Value: "hunter22"},
		{Session: "s", Selector: "#go"},
	} {
		r, err := b.Interact(ctx, step)
		if err != nil {
			t.Fatalf("interact %s: %v", step.Selector, err)
		}
		if !r.Matched {
			t.Fatalf("interact %s: selector did not match", step.Selector)
		}
	}
	r, err := b.Read(ctx, browser.Request{SessionID: "s", UseCurrent: true}, "full", 4000, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(r.Markdown, "signed-in-sentinel for ada@example.com with a 8-character password") {
		t.Errorf("login did not go through the filled fields:\n%s", r.Markdown)
	}
}
