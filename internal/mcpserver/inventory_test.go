package mcpserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// toolClient connects an in-memory MCP client to a server over b.
func toolClient(t *testing.T, b *browser.Browser, cfg Config) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(b, cfg).Connect(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// toolCaller returns a function that calls a tool on a server over b and decodes
// its structured result, failing the test on a tool error.
func toolCaller(t *testing.T, b *browser.Browser, cfg Config) func(name string, args map[string]any) map[string]any {
	t.Helper()
	cs := toolClient(t, b, cfg)
	return func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s error: %v", name, res.Content[0].(*mcp.TextContent).Text)
		}
		m, _ := res.StructuredContent.(map[string]any)
		return m
	}
}

func htmlServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The forms tool lists fields outside any form beside the forms, each with its
// label and selector, and caps that list with a total.
func TestFormsToolFormlessFields(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<html><body><form id="f"><input name="in-form"></form><label for="q">Search</label><input id="q" name="q">`)
	for i := 0; i < maxFormlessOut+50; i++ {
		fmt.Fprintf(&sb, `<input name="extra%d">`, i)
	}
	srv := htmlServer(t, sb.String()+`</body></html>`)
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	call := toolCaller(t, b, Config{})

	r := call("forms", map[string]any{"url": srv.URL})
	if r["count"] != float64(1) {
		t.Errorf("count = %v, want the one real form", r["count"])
	}
	fl, _ := r["formless_fields"].([]any)
	if len(fl) != maxFormlessOut || r["formless_total"] != float64(maxFormlessOut+51) || r["formless_truncated"] != true {
		t.Errorf("formless: %d listed, total %v, truncated %v; want %d of %d, truncated",
			len(fl), r["formless_total"], r["formless_truncated"], maxFormlessOut, maxFormlessOut+51)
	}
	if len(fl) > 0 {
		q, _ := fl[0].(map[string]any)
		if q["label"] != "Search" || q["selector"] != "#q" || q["name"] != "q" {
			t.Errorf("first formless field = %v, want label Search and selector #q", q)
		}
	}

	r = call("forms", map[string]any{"url": htmlServer(t, `<html><body><form><input name="a"></form></body></html>`).URL})
	for _, k := range []string{"formless_fields", "formless_total", "formless_truncated"} {
		if _, ok := r[k]; ok {
			t.Errorf("%s present on a page with no formless fields", k)
		}
	}
}

// controls' text/role/kind filters reach the browser; total counts every match
// when the cap truncates, and an unknown kind is a tool error.
func TestControlsToolFilters(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<html><body><button id="menu">Menu</button><div role="tab" id="t">Tab</div>`)
	for i := 0; i < maxControlsOut+20; i++ {
		fmt.Fprintf(&sb, `<button id="s%d">Sign in %d</button>`, i, i)
	}
	srv := htmlServer(t, sb.String()+`</body></html>`)
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	cs := toolClient(t, b, Config{})
	call := toolCaller(t, b, Config{})

	r := call("controls", map[string]any{"url": srv.URL, "text": "sign IN"})
	list, _ := r["controls"].([]any)
	if len(list) != maxControlsOut || r["count"] != float64(maxControlsOut) || r["total"] != float64(maxControlsOut+20) || r["truncated"] != true {
		t.Errorf("text filter: %d listed, count %v, total %v, truncated %v; want %d of %d",
			len(list), r["count"], r["total"], r["truncated"], maxControlsOut, maxControlsOut+20)
	}
	r = call("controls", map[string]any{"url": srv.URL, "role": "tab"})
	if list, _ := r["controls"].([]any); len(list) != 1 || list[0].(map[string]any)["selector"] != "#t" || r["truncated"] != nil {
		t.Errorf("role filter = %v", r)
	}
	r = call("controls", map[string]any{"url": srv.URL, "text": "menu", "kind": "button"})
	if r["total"] != float64(1) {
		t.Errorf("text+kind filter total = %v, want 1", r["total"])
	}

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "controls", Arguments: map[string]any{"url": srv.URL, "kind": "textbox"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "unknown kind") {
		t.Errorf("unknown kind: IsError %v, content %v", res.IsError, res.Content)
	}
}
