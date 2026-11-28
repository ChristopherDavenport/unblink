package mcpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// mcpClient serves body over HTTP and returns a tool caller connected to a JS
// server, plus the page URL. call returns the structured result and the error
// text (empty on success).
func mcpClient(t *testing.T, body string) (call func(string, map[string]any) (map[string]any, string), pageURL string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	b, err := browser.New(browser.WithAllowPrivate(true), browser.WithJSAllowPrivate(true), browser.WithJS(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	s := New(b, Config{SafeOutput: true, JSEnabled: true})
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return func(name string, args map[string]any) (map[string]any, string) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			return nil, res.Content[0].(*mcp.TextContent).Text
		}
		m, _ := res.StructuredContent.(map[string]any)
		return m, ""
	}, srv.URL
}

func summaryHeadings(m map[string]any) string {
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

// keys, modifiers, values, clear and press_enter reach the browser, and an
// omitted selector acts on the focused element.
func TestInteractInputWiring(t *testing.T) {
	call, u := mcpClient(t, `<html><body><h1>F</h1>
		<form action="/go"><input id="q" name="q" value="old"></form>
		<select id="m" multiple><option value="r">Red</option><option value="g">Green</option></select>
		<h2 id="out">-</h2>
		<script>
		  var q = document.getElementById('q'), m = document.getElementById('m'), mods = '';
		  q.addEventListener('keydown', function (e) { if (e.ctrlKey) mods = 'ctrl'; });
		  function show() {
		    document.getElementById('out').textContent = 'q=' + q.value + ' m=' +
		      Array.from(m.selectedOptions).map(function (o) { return o.value; }).join('+') + ' mods=' + mods;
		  }
		  document.addEventListener('input', show);
		  document.addEventListener('change', show);
		</script></body></html>`)

	if _, e := call("read", map[string]any{"url": u, "session": "s"}); e != "" {
		t.Fatal(e)
	}
	steps := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"selector": "#q", "event": "type", "value": "ab", "clear": true}, "q=ab m= mods="},
		{map[string]any{"keys": []string{"Control+a", "x"}}, "q=x m= mods=ctrl"},
		{map[string]any{"selector": "#m", "event": "change", "values": []string{"Green", "r"}}, "q=x m=r+g mods=ctrl"},
	}
	for i, st := range steps {
		st.args["session"] = "s"
		r, e := call("interact", st.args)
		if e != "" {
			t.Fatalf("step %d: %s", i, e)
		}
		if got := summaryHeadings(r); !strings.Contains(got, st.want) {
			t.Errorf("step %d: headings %q, want %q", i, got, st.want)
		}
	}
	r, e := call("interact", map[string]any{"session": "s", "selector": "#q", "event": "type", "value": "y", "press_enter": true})
	if e != "" {
		t.Fatal(e)
	}
	if nav, _ := r["pending_navigation"].(string); !strings.Contains(nav, "q=xy") {
		t.Errorf("press_enter: pending_navigation = %q, want the form submitted with q=xy", nav)
	}

	if _, e := call("interact", map[string]any{"session": "s", "selector": "#q", "modifiers": []string{"Hyper"}}); !strings.Contains(e, "unknown modifier") {
		t.Errorf("bad modifier: error %q", e)
	}
}

// actions reaches the browser as a batch and the result lists each attempted
// action; mixing actions with the single-action fields is an error.
func TestInteractActionsWiring(t *testing.T) {
	call, u := mcpClient(t, `<html><body><h1>F</h1><input id="a"><input id="b"><button id="go">Go</button>
		<script>
		  document.getElementById('go').addEventListener('click', function () {
		    var h = document.createElement('h2');
		    h.textContent = 'sent ' + document.getElementById('a').value + '/' + document.getElementById('b').value;
		    document.body.appendChild(h);
		  });
		</script></body></html>`)
	if _, e := call("read", map[string]any{"url": u, "session": "s"}); e != "" {
		t.Fatal(e)
	}
	r, e := call("interact", map[string]any{"session": "s", "actions": []map[string]any{
		{"selector": "#a", "event": "type", "value": "one"},
		{"selector": "#b", "event": "input", "value": "two"},
		{"selector": "#go"},
		{"selector": "#nope"},
	}})
	if e != "" {
		t.Fatal(e)
	}
	if got := summaryHeadings(r); !strings.Contains(got, "sent one/two") {
		t.Errorf("headings %q, want the submitted values", got)
	}
	acts, _ := r["actions"].([]any)
	if len(acts) != 4 || r["matched"] != false {
		t.Fatalf("matched %v, actions %v; want 4 entries and matched=false", r["matched"], acts)
	}
	last, _ := acts[3].(map[string]any)
	if last["index"] != float64(3) || last["matched"] != false || last["error"] == nil {
		t.Errorf("last entry %v, want index 3 unmatched with an error", last)
	}
	if _, e := call("interact", map[string]any{"session": "s", "selector": "#go", "actions": []map[string]any{{"selector": "#go"}}}); !strings.Contains(e, "not both") {
		t.Errorf("mixed: error %q", e)
	}
}

// dialog and prompt_text reach the browser; read and interact report the
// page's dialogs.
func TestInteractDialogWiring(t *testing.T) {
	call, u := mcpClient(t, `<html><body><h1>D</h1><h2 id="out">-</h2>
		<button id="b" onclick="document.getElementById('out').textContent = confirm('sure?') + '/' + prompt('name?', 'def');">go</button>
		<script>alert('hello');</script></body></html>`)
	r, e := call("read", map[string]any{"url": u, "session": "s"})
	if e != "" {
		t.Fatal(e)
	}
	if ds, _ := r["dialogs"].([]any); len(ds) != 1 {
		t.Errorf("read dialogs = %v", r["dialogs"])
	}
	for _, st := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"dialog": "dismiss"}, "false/null"},
		{map[string]any{"prompt_text": "Zed"}, "true/Zed"},
		{map[string]any{"dialog": "accept"}, "true/def"},
	} {
		st.args["session"], st.args["selector"] = "s", "#b"
		r, e := call("interact", st.args)
		if e != "" {
			t.Fatalf("%v: %s", st.args, e)
		}
		if got := summaryHeadings(r); !strings.Contains(got, st.want) {
			t.Errorf("%v: headings %q, want %q", st.args, got, st.want)
		}
		if ds, _ := r["dialogs"].([]any); len(ds) != 2 {
			t.Errorf("%v: dialogs = %v", st.args, r["dialogs"])
		}
	}
	if _, e := call("interact", map[string]any{"session": "s", "selector": "#b", "dialog": "later"}); !strings.Contains(e, "dialog must be accept or dismiss") {
		t.Errorf("bad dialog: error %q", e)
	}
}
