package js_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

func strp(s string) *string { return &s }

// confirmPage removes #item when its delete button's confirm is accepted, and
// writes what prompt returned into #name.
const confirmPage = `<html><body><ul><li id="item">Item</li></ul><output id="name"></output>
	<button id="del" onclick="if (confirm('Delete the item?')) document.getElementById('item').remove();">Delete</button>
	<button id="ask" onclick="document.getElementById('name').textContent = '[' + prompt('Your name?', 'anon') + ']';">Ask</button>
	</body></html>`

// confirm is accepted unless the operation dismisses dialogs, and the result
// says what the page asked and how it was answered.
func TestConfirmAcceptedOrDismissed(t *testing.T) {
	lc, cleanup := openContext(t, confirmPage, 2*time.Second)
	defer cleanup()
	res := act(t, lc, js.Action{Selector: "#del", Dialogs: js.DialogPolicy{Dismiss: true}})
	if !strings.Contains(snapshot(t, lc), `id="item"`) {
		t.Error("a dismissed confirm still deleted the item")
	}
	if len(res.Dialogs) != 1 || res.Dialogs[0].Type != "confirm" || res.Dialogs[0].Message != "Delete the item?" || res.Dialogs[0].Accepted {
		t.Errorf("dismissed: dialogs = %+v", res.Dialogs)
	}
	res = act(t, lc, js.Action{Selector: "#del"})
	if strings.Contains(snapshot(t, lc), `id="item"`) {
		t.Error("an accepted confirm did not delete the item")
	}
	if len(res.Dialogs) != 1 || !res.Dialogs[0].Accepted {
		t.Errorf("accepted: dialogs = %+v", res.Dialogs)
	}
}

// A prompt returns prompt_text when given; accepting without it returns the
// default value; by default, or dismissed, it returns null.
func TestPromptAnswers(t *testing.T) {
	lc, cleanup := openContext(t, confirmPage, 2*time.Second)
	defer cleanup()
	for _, tc := range []struct {
		policy js.DialogPolicy
		want   string
		resp   *string
	}{
		{js.DialogPolicy{PromptText: strp("Ada")}, "[Ada]", strp("Ada")},
		{js.DialogPolicy{Accept: true}, "[anon]", strp("anon")},
		{js.DialogPolicy{}, "[null]", nil},
		{js.DialogPolicy{Dismiss: true}, "[null]", nil},
	} {
		res := act(t, lc, js.Action{Selector: "#ask", Dialogs: tc.policy})
		if !strings.Contains(snapshot(t, lc), `<output id="name">`+tc.want+`</output>`) {
			t.Errorf("policy %+v: page did not get %s", tc.policy, tc.want)
		}
		if len(res.Dialogs) != 1 {
			t.Fatalf("policy %+v: dialogs = %+v", tc.policy, res.Dialogs)
		}
		d := res.Dialogs[0]
		if d.Type != "prompt" || d.Message != "Your name?" || d.Default != "anon" || (d.Response == nil) != (tc.resp == nil) ||
			(d.Response != nil && *d.Response != *tc.resp) {
			t.Errorf("policy %+v: dialog = %+v", tc.policy, d)
		}
	}
}

// Dialogs are reported in order and capped, with the overflow counted; the
// policy holds through the settle (a confirm from a timer the click set) and
// ends with the operation.
func TestDialogsOrderedAndCapped(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><output id="o"></output>
		<button id="many" onclick="for (var i = 0; i < 25; i++) alert('m' + i);">many</button>
		<button id="later" onclick="setTimeout(function () { document.getElementById('o').textContent = String(confirm('later?')); }, 20);">later</button>
		</body></html>`, 2*time.Second)
	defer cleanup()
	res := act(t, lc, js.Action{Selector: "#many"})
	if len(res.Dialogs) != 20 || res.DialogsDropped != 5 {
		t.Fatalf("got %d dialogs, %d dropped; want 20 and 5", len(res.Dialogs), res.DialogsDropped)
	}
	for i, d := range res.Dialogs {
		if d.Type != "alert" || d.Message != fmt.Sprintf("m%d", i) {
			t.Errorf("dialog %d = %+v", i, d)
		}
	}
	res = act(t, lc, js.Action{Selector: "#later", Dialogs: js.DialogPolicy{Dismiss: true}})
	if !strings.Contains(snapshot(t, lc), `<output id="o">false</output>`) || len(res.Dialogs) != 1 || res.Dialogs[0].Accepted {
		t.Errorf("a confirm during the settle was not dismissed: %+v", res.Dialogs)
	}
	// The next operation reports only its own dialogs, under the default policy.
	if res = act(t, lc, js.Action{Selector: "#later", Type: "focus"}); len(res.Dialogs) != 0 {
		t.Errorf("dialogs leaked into the next operation: %+v", res.Dialogs)
	}
}

// A batch reports the dialogs of all its actions, answered by its policy.
func TestBatchDialogs(t *testing.T) {
	lc, cleanup := openContext(t, confirmPage, 2*time.Second)
	defer cleanup()
	p := js.DialogPolicy{PromptText: strp("Bo")}
	res, err := lc.DispatchBatch(context.Background(), []js.Action{{Selector: "#ask", Dialogs: p}, {Selector: "#del", Dialogs: p}}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Dialogs) != 2 || res.Dialogs[0].Type != "prompt" || *res.Dialogs[0].Response != "Bo" || res.Dialogs[1].Type != "confirm" {
		t.Errorf("dialogs = %+v", res.Dialogs)
	}
}

// Dialogs raised while the page loads are in the render diagnostics; a live
// context's first operation does not report them again.
func TestDialogsDuringLoad(t *testing.T) {
	const pg = `<html><body><script>alert('welcome'); var ok = confirm('cookies?');</script></body></html>`
	diag := renderDiag(t, pg)
	if len(diag.Dialogs) != 2 || diag.Dialogs[0].Message != "welcome" || diag.Dialogs[1].Type != "confirm" || !diag.Dialogs[1].Accepted {
		t.Errorf("render dialogs = %+v", diag.Dialogs)
	}
	lc, cleanup := openContext(t, pg, 2*time.Second)
	defer cleanup()
	if res := act(t, lc, js.Action{Selector: "body", Type: "focus"}); len(res.Dialogs) != 0 {
		t.Errorf("load dialogs reported by the first operation: %+v", res.Dialogs)
	}
}

// The hook behind the dialogs is not left on the page's window, and the
// functions keep their names.
func TestDialogHookHidden(t *testing.T) {
	diag := renderDiag(t, `<html><body><script>
		if (typeof window.__unblinkDialog !== 'undefined') throw new Error('hook visible');
		if (alert.name !== 'alert' || confirm.name !== 'confirm' || prompt.name !== 'prompt') throw new Error('names');
	</script></body></html>`)
	if len(diag.Errors) != 0 {
		t.Errorf("errors = %v", diag.Errors)
	}
}
