package browser_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// pollPage serves a page whose #go button starts polling /status every 150ms
// (and, with autostart, starts on load). The status reports "done" from the
// fourth poll on, and the page then adds <h2 id="done">. The gaps between polls
// outlast the settle's quiet window, so an unwaited settle ends before the
// heading exists: only a wait can deliver it.
func pollPage(t *testing.T, autostart bool) *httptest.Server {
	t.Helper()
	var polls atomic.Int32
	start := ""
	if autostart {
		start = "poll();"
	}
	body := `<!doctype html><html><head><title>Poll</title></head><body>
		<h1>Job</h1><button id="go">Start</button>
		<script>
		  function poll() {
		    var id = setInterval(function () {
		      fetch('/status').then(function (r) { return r.text(); }).then(function (s) {
		        if (s !== 'done' || document.getElementById('done')) return;
		        clearInterval(id);
		        var h = document.createElement('h2');
		        h.id = 'done';
		        h.textContent = 'statusdone';
		        document.body.appendChild(h);
		      });
		    }, 150);
		  }
		  document.getElementById('go').addEventListener('click', poll);
		  ` + start + `
		</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, body)
		case "/status":
			if polls.Add(1) >= 4 {
				_, _ = io.WriteString(w, "done")
			} else {
				_, _ = io.WriteString(w, "pending")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newWaitBrowser(t *testing.T) *browser.Browser {
	t.Helper()
	b, err := browser.New(browser.WithJS(3*time.Second), browser.WithJSAllowPrivate(true), browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func hasHeading(r *browser.BrowseResult, text string) bool {
	for _, h := range r.Headings {
		if h.Text == text {
			return true
		}
	}
	return false
}

// Without a wait the interact settle ends between polls and the summary lacks the
// result; with wait_for it holds until the result exists, and says so.
func TestInteractWaitForLateContent(t *testing.T) {
	ctx := context.Background()
	b := newWaitBrowser(t)

	seedSession(t, b, "nowait", pollPage(t, false).URL)
	r, err := b.Interact(ctx, browser.InteractRequest{Session: "nowait", Selector: "#go"})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if hasHeading(r.Summary, "statusdone") {
		t.Fatal("the result arrived inside an unwaited settle; the fixture no longer needs a wait")
	}
	if r.WaitMet != nil {
		t.Errorf("wait_met = %v on a call without a wait, want absent", *r.WaitMet)
	}

	for _, tc := range []struct {
		name string
		req  browser.InteractRequest
	}{
		{"wait_for", browser.InteractRequest{Selector: "#go", WaitFor: "#done"}},
		{"wait_text", browser.InteractRequest{Selector: "#go", WaitText: "statusdone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedSession(t, b, tc.name, pollPage(t, false).URL)
			tc.req.Session = tc.name
			r, err := b.Interact(ctx, tc.req)
			if err != nil {
				t.Fatalf("interact: %v", err)
			}
			if r.WaitMet == nil || !*r.WaitMet {
				t.Errorf("wait_met = %v, want true", r.WaitMet)
			}
			if !hasHeading(r.Summary, "statusdone") {
				t.Errorf("summary headings = %+v, want the polled result", r.Summary.Headings)
			}
		})
	}
}

// A condition that never holds ends at wait_timeout, not the default budget, and
// reports wait_met=false.
func TestInteractWaitNeverMetReturnsWithinBudget(t *testing.T) {
	ctx := context.Background()
	b := newWaitBrowser(t)
	seedSession(t, b, "s", pollPage(t, false).URL)

	const budget = 400 * time.Millisecond
	t0 := time.Now()
	r, err := b.Interact(ctx, browser.InteractRequest{Session: "s", Selector: "#go", WaitFor: "#never", WaitTimeout: budget})
	took := time.Since(t0)
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if r.WaitMet == nil || *r.WaitMet {
		t.Errorf("wait_met = %v, want false", r.WaitMet)
	}
	if !r.Matched {
		t.Error("the action itself should still have run")
	}
	// The first interact also opens the runtime (page scripts), so allow slack
	// above the budget, but stay well under the 3s default.
	if took < budget || took > budget+1500*time.Millisecond {
		t.Errorf("interact took %v, want about the %v wait_timeout", took, budget)
	}
}

// read with a session, no url and wait_for waits on the session's live page:
// both when interact already opened its runtime and when none was open yet.
func TestReadCurrentWaitsOnLivePage(t *testing.T) {
	ctx := context.Background()
	b := newWaitBrowser(t)

	check := func(t *testing.T, sid string) {
		t.Helper()
		r, err := b.Read(ctx, browser.Request{SessionID: sid, UseCurrent: true, WaitFor: "#done"}, "full", 0, "")
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !strings.Contains(r.Markdown, "statusdone") {
			t.Errorf("read did not wait for the live page's result:\n%s", r.Markdown)
		}
		if r.WaitMet == nil || !*r.WaitMet {
			t.Errorf("wait_met = %v, want true", r.WaitMet)
		}
		// The wait belongs to that call: a plain read of the page reports none.
		plain, err := b.Read(ctx, browser.Request{SessionID: sid, UseCurrent: true}, "full", 0, "")
		if err != nil {
			t.Fatalf("plain read: %v", err)
		}
		if plain.WaitMet != nil {
			t.Errorf("plain read wait_met = %v, want absent", *plain.WaitMet)
		}
	}

	t.Run("after_interact", func(t *testing.T) {
		seedSession(t, b, "live", pollPage(t, false).URL)
		if _, err := b.Interact(ctx, browser.InteractRequest{Session: "live", Selector: "#go"}); err != nil {
			t.Fatalf("interact: %v", err)
		}
		check(t, "live")
	})
	t.Run("no_runtime_yet", func(t *testing.T) {
		seedSession(t, b, "fresh", pollPage(t, true).URL)
		check(t, "fresh")
	})
	t.Run("never_met", func(t *testing.T) {
		seedSession(t, b, "never", pollPage(t, true).URL)
		r, err := b.Read(ctx, browser.Request{SessionID: "never", UseCurrent: true, WaitFor: "#never", WaitTimeout: 300 * time.Millisecond}, "full", 0, "")
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if r.WaitMet == nil || *r.WaitMet {
			t.Errorf("wait_met = %v, want false", r.WaitMet)
		}
	})
}
