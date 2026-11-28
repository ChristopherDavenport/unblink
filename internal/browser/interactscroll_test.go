package browser_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// feedPage serves an infinite list: the page fetches /items?page=N and appends
// each page as a heading, the next page when a window scroll reaches the end.
func feedPage(t *testing.T) string {
	t.Helper()
	body := `<!doctype html><html><head><title>Feed</title></head><body><main id="feed"></main>
		<script>
		  var feed = document.getElementById('feed'), page = 0, loading = false;
		  function load() {
		    if (loading) return;
		    loading = true; page++;
		    fetch('/items?page=' + page).then(function (r) { return r.text(); }).then(function (t) {
		      var h = document.createElement('h2'); h.textContent = t; feed.appendChild(h);
		      loading = false;
		    });
		  }
		  load();
		  window.addEventListener('scroll', function () {
		    if (window.innerHeight + window.scrollY >= document.body.offsetHeight - 300) load();
		  });
		</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/items" {
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintf(w, "Page %s", r.URL.Query().Get("page"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestInteractScrollLoadsMore(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", feedPage(t))
	r, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Event: "scroll", Times: 3})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	for _, h := range []string{"Page 1", "Page 2", "Page 3", "Page 4"} {
		if !hasHeading(r.Summary, h) {
			t.Errorf("missing %q; headings = %+v", h, r.Summary.Headings)
		}
	}
	if !r.Matched || !r.Changed || r.Scrolled != 3 || r.Event != "scroll" || r.Selector != "" {
		t.Errorf("result = matched %v changed %v scrolled %d event %q selector %q", r.Matched, r.Changed, r.Scrolled, r.Event, r.Selector)
	}
	if r.Diff == nil || len(r.Diff.Added.Headings) != 3 {
		t.Errorf("diff = %+v, want the three loaded pages added", r.Diff)
	}
}

// In a batch, a scroll is one action whatever its times, and reports its steps.
func TestInteractScrollInBatch(t *testing.T) {
	b := newWaitBrowser(t)
	seedSession(t, b, "s", feedPage(t))
	r, err := b.Interact(context.Background(), browser.InteractRequest{Session: "s", Actions: []browser.InteractAction{
		{Event: "scroll", Times: 2},
		{Selector: "main", Event: "scroll"},
	}})
	if err != nil {
		t.Fatalf("interact: %v", err)
	}
	if len(r.Actions) != 2 || r.Actions[0].Scrolled != 2 || r.Actions[1].Scrolled != 1 || r.Scrolled != 3 || !r.Matched {
		t.Errorf("scrolled %d, actions %+v", r.Scrolled, r.Actions)
	}
	// The container scroll does not reach the window's listener.
	if !hasHeading(r.Summary, "Page 3") || hasHeading(r.Summary, "Page 4") {
		t.Errorf("headings = %+v, want pages 1-3", r.Summary.Headings)
	}
}

func TestInteractScrollValidation(t *testing.T) {
	b := newWaitBrowser(t)
	for _, tc := range []struct {
		name string
		req  browser.InteractRequest
		want string
	}{
		{"times on click", browser.InteractRequest{Selector: "#a", Times: 2}, "times applies to event=scroll"},
		{"too many", browser.InteractRequest{Event: "scroll", Times: 21}, "times must be 1 to 20"},
		{"negative", browser.InteractRequest{Event: "scroll", Times: -1}, "times must be 1 to 20"},
		{"value", browser.InteractRequest{Event: "scroll", Value: "x"}, "selector and times only"},
		{"times with actions", browser.InteractRequest{Times: 2, Actions: []browser.InteractAction{{Event: "scroll"}}}, "not both"},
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
