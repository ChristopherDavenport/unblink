package browser_test

import (
	"context"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

const dialogPage = `<html><body><main><h1>Items</h1><ul><li id="item">Old report</li></ul><p id="name"></p>
	<button id="del" onclick="if (confirm('Delete Old report?')) document.getElementById('item').remove();">Delete</button>
	<button id="ask" onclick="document.getElementById('name').textContent = 'Hi ' + prompt('Name?', 'guest');">Ask</button>
	</main><script>alert('Welcome back');</script></body></html>`

// read reports the dialogs a page raised while it loaded; interact reports its
// own, answered by its dialog policy, and does not repeat the load's.
func TestDialogsReadAndInteract(t *testing.T) {
	srv := serveHTML(t, dialogPage)
	b := newJSBrowser(t)
	ctx := context.Background()
	r, err := b.Read(ctx, browser.Request{SessionID: "s", URL: srv.URL, Render: true}, "full", 0, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(r.Dialogs) != 1 || r.Dialogs[0].Type != "alert" || r.Dialogs[0].Message != "Welcome back" {
		t.Fatalf("read dialogs = %+v (framework %q errs %v md %q)", r.Dialogs, r.Framework, r.JSErrors, r.Markdown)
	}

	res, err := b.Interact(ctx, browser.InteractRequest{Session: "s", Selector: "#del", Dialog: "dismiss"})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if len(res.Dialogs) != 1 || res.Dialogs[0].Type != "confirm" || res.Dialogs[0].Accepted {
		t.Errorf("dismiss: dialogs = %+v", res.Dialogs)
	}
	if len(res.Summary.Dialogs) != 0 {
		t.Errorf("the summary repeats the load's dialogs: %+v", res.Summary.Dialogs)
	}
	if !hasText(t, b, "Old report") {
		t.Error("a dismissed confirm deleted the item")
	}
	if _, err := b.Interact(ctx, browser.InteractRequest{Session: "s", Selector: "#del"}); err != nil {
		t.Fatalf("interact: %v", err)
	}
	if hasText(t, b, "Old report") {
		t.Error("a confirm with no dialog policy was not accepted")
	}

	text := "Grace"
	res, err = b.Interact(ctx, browser.InteractRequest{Session: "s", Actions: []browser.InteractAction{{Selector: "#ask"}}, PromptText: &text})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if len(res.Dialogs) != 1 || res.Dialogs[0].Default == nil || *res.Dialogs[0].Default != "guest" ||
		res.Dialogs[0].Response == nil || *res.Dialogs[0].Response != "Grace" || !hasText(t, b, "Hi Grace") {
		t.Errorf("prompt_text: dialogs = %+v", res.Dialogs)
	}
}

// An unknown dialog policy, or prompt_text with dismiss, is bad input.
func TestDialogPolicyValidation(t *testing.T) {
	srv := serveHTML(t, dialogPage)
	b := newJSBrowser(t)
	seedSession(t, b, "s", srv.URL)
	text := "x"
	for _, req := range []browser.InteractRequest{
		{Session: "s", Selector: "#del", Dialog: "maybe"},
		{Session: "s", Selector: "#ask", Dialog: "dismiss", PromptText: &text},
	} {
		_, err := b.Interact(context.Background(), req)
		if err == nil || browser.Classify(err).Code != browser.ErrBadInput {
			t.Errorf("%+v: err = %v, want bad input", req, err)
		}
	}
}

func hasText(t *testing.T, b *browser.Browser, s string) bool {
	t.Helper()
	r, err := b.Read(context.Background(), browser.Request{SessionID: "s", UseCurrent: true}, "full", 0, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return strings.Contains(r.Markdown, s)
}
