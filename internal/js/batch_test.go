package js_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// spaForm reveals each next field 50ms after the previous one gets input — a
// re-render on a timer, like a framework's — and greets the user on submit.
const spaForm = `<html><body>
	<div id="app"><input id="email"></div><output id="done"></output>
	<script>
	  var app = document.getElementById('app');
	  function add(html, after) { var d = document.createElement('div'); d.innerHTML = html; app.appendChild(d.firstChild); if (after) after(); }
	  document.getElementById('email').addEventListener('input', function once() {
	    this.removeEventListener('input', once);
	    setTimeout(function () {
	      add('<input id="password" type="password">', function () {
	        document.getElementById('password').addEventListener('input', function again() {
	          this.removeEventListener('input', again);
	          setTimeout(function () {
	            add('<button id="go">Sign up</button>', function () {
	              document.getElementById('go').addEventListener('click', function () {
	                document.getElementById('done').textContent = 'welcome ' + document.getElementById('email').value +
	                  ' pw=' + document.getElementById('password').value.length;
	              });
	            });
	          }, 50);
	        });
	      });
	    }, 50);
	  });
	</script></body></html>`

func batch(t *testing.T, lc js.LiveContext, cond *js.WaitCondition, acts ...js.Action) js.BatchResult {
	t.Helper()
	res, err := lc.DispatchBatch(context.Background(), acts, cond, 0)
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	return res
}

// A batch settles after each action, so a field a re-render adds is there for
// the next action: a form that grows as it is filled is completed in one call.
func TestBatchFillsGrowingForm(t *testing.T) {
	lc, cleanup := openContext(t, spaForm, 2*time.Second)
	defer cleanup()
	res := batch(t, lc, nil,
		js.Action{Selector: "#email", Type: "type", Value: "a@b.c"},
		js.Action{Selector: "#password", Type: "type", Value: "secret"},
		js.Action{Selector: "#go"},
	)
	if len(res.Steps) != 3 {
		t.Fatalf("steps = %+v, want 3", res.Steps)
	}
	for i, st := range res.Steps {
		if !st.Matched || st.Err != "" || st.Navigated {
			t.Errorf("step %d = %+v", i, st)
		}
	}
	if out := snapshot(t, lc); !strings.Contains(out, "welcome a@b.c pw=6") {
		t.Errorf("form not completed:\n%s", out)
	}
}

// The batch stops at the first selector that matches nothing; later actions do
// not run.
func TestBatchStopsAtMissingSelector(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><button id="a">a</button><button id="b">b</button><output id="o"></output>
		<script>
		  ['a', 'b'].forEach(function (id) {
		    document.getElementById(id).addEventListener('click', function () { document.getElementById('o').textContent += id; });
		  });
		</script></body></html>`, 2*time.Second)
	defer cleanup()
	res := batch(t, lc, &js.WaitCondition{Selector: "#a"},
		js.Action{Selector: "#a"}, js.Action{Selector: "#missing"}, js.Action{Selector: "#b"})
	if len(res.Steps) != 2 || !res.Steps[0].Matched || res.Steps[1].Matched {
		t.Fatalf("steps = %+v, want [matched, unmatched]", res.Steps)
	}
	if res.WaitMet {
		t.Error("wait_met should be false when the batch stopped before its last action")
	}
	if out := snapshot(t, lc); !strings.Contains(out, `<output id="o">a</output>`) {
		t.Errorf("only #a should have been clicked:\n%s", out)
	}
}

// An action that cannot run (no option matches) stops the batch with its reason.
func TestBatchStopsAtActionError(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><select id="s"><option>One</option></select><button id="b">b</button>
		<output id="o"></output>
		<script>document.getElementById('b').addEventListener('click', function () { document.getElementById('o').textContent = 'clicked'; });</script>
		</body></html>`, 2*time.Second)
	defer cleanup()
	res := batch(t, lc, nil, js.Action{Selector: "#s", Type: "change", Value: "Two"}, js.Action{Selector: "#b"})
	if len(res.Steps) != 1 || res.Steps[0].Err == "" {
		t.Fatalf("steps = %+v, want one step with an error", res.Steps)
	}
	if out := snapshot(t, lc); strings.Contains(out, `<output id="o">clicked</output>`) {
		t.Error("the action after the failed one ran")
	}
}

// An action that requests a navigation (Enter submits the form) ends the batch
// after its settle; the navigation is left pending for the caller.
func TestBatchStopsAfterNavigation(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><form action="/search"><input id="q" name="q"></form>
		<button id="after">x</button><output id="o"></output>
		<script>document.getElementById('after').addEventListener('click', function () { document.getElementById('o').textContent = 'ran'; });</script>
		</body></html>`, 2*time.Second)
	defer cleanup()
	res := batch(t, lc, nil,
		js.Action{Selector: "#q", Type: "type", Value: "figs"},
		js.Action{Selector: "#q", Type: "keydown", Key: "Enter"},
		js.Action{Selector: "#after"},
	)
	if len(res.Steps) != 2 || !res.Steps[1].Navigated || res.Steps[0].Navigated {
		t.Fatalf("steps = %+v, want the second to navigate and the batch to stop", res.Steps)
	}
	nav, err := lc.PendingNavigation(context.Background())
	if err != nil || !strings.Contains(nav, "q=figs") {
		t.Errorf("pending navigation = %q (%v)", nav, err)
	}
	if out := snapshot(t, lc); strings.Contains(out, ">ran<") {
		t.Error("the action after the navigation ran")
	}
}

// The wait condition applies after the last action, and holds for content its
// handler renders later.
func TestBatchWaitsAfterLastAction(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><input id="q"><button id="go">go</button>
		<script>
		  document.getElementById('go').addEventListener('click', function () {
		    setTimeout(function () { var p = document.createElement('p'); p.id = 'late'; p.textContent = 'late'; document.body.appendChild(p); }, 300);
		  });
		</script></body></html>`, 2*time.Second)
	defer cleanup()
	res := batch(t, lc, &js.WaitCondition{Selector: "#late"},
		js.Action{Selector: "#q", Type: "type", Value: "x"}, js.Action{Selector: "#go"})
	if len(res.Steps) != 2 || !res.WaitMet {
		t.Fatalf("res = %+v, want both steps and wait_met", res)
	}
	if out := snapshot(t, lc); !strings.Contains(out, `id="late"`) {
		t.Error("the late content is missing")
	}
}
