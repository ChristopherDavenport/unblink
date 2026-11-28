package mcpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// interact's wait_for/wait_text/wait_timeout reach the browser, and wait_met
// comes back in the structured result: true once the polled result renders,
// false when wait_timeout ends a wait that never held, absent without a wait.
func TestInteractWaitWiring(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><body><h1>Job</h1><button id="go">Start</button><script>
				document.getElementById('go').addEventListener('click', function () {
				  var id = setInterval(function () {
				    fetch('/status').then(function (r) { return r.text(); }).then(function (s) {
				      if (s !== 'done' || document.getElementById('done')) return;
				      clearInterval(id);
				      var h = document.createElement('h2'); h.id = 'done'; h.textContent = 'statusdone';
				      document.body.appendChild(h);
				    });
				  }, 150);
				});</script></body></html>`)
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
	defer srv.Close()

	b, err := browser.New(browser.WithAllowPrivate(true), browser.WithJSAllowPrivate(true), browser.WithJS(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := New(b, Config{SafeOutput: true, JSEnabled: true})
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s error: %v", name, res.Content[0].(*mcp.TextContent).Text)
		}
		m, _ := res.StructuredContent.(map[string]any)
		return m
	}
	headings := func(m map[string]any) string {
		sum, _ := m["summary"].(map[string]any)
		hs, _ := sum["headings"].([]any)
		var out []string
		for _, h := range hs {
			if hm, ok := h.(map[string]any); ok {
				out = append(out, hm["text"].(string))
			}
		}
		return strings.Join(out, ",")
	}

	call("read", map[string]any{"url": srv.URL, "session": "s"})
	r := call("interact", map[string]any{"session": "s", "selector": "#go", "wait_for": "#never", "wait_timeout": 1})
	if r["wait_met"] != false {
		t.Errorf("never-met wait: wait_met = %v, want false", r["wait_met"])
	}

	call("read", map[string]any{"url": srv.URL, "session": "s2"})
	polls.Store(0)
	r = call("interact", map[string]any{"session": "s2", "selector": "#go", "wait_text": "statusdone"})
	if r["wait_met"] != true || !strings.Contains(headings(r), "statusdone") {
		t.Errorf("wait_text: wait_met = %v, headings = %q; want true and the polled result", r["wait_met"], headings(r))
	}

	r = call("interact", map[string]any{"session": "s2", "selector": "h1"})
	if _, ok := r["wait_met"]; ok {
		t.Errorf("wait_met = %v on an interact without a wait, want absent", r["wait_met"])
	}
}
