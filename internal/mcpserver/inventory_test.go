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

// toolCaller connects an in-memory MCP client to a server over b and returns a
// function that calls a tool and decodes its structured result.
func toolCaller(t *testing.T, b *browser.Browser, cfg Config) func(name string, args map[string]any) map[string]any {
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
	return func(name string, args map[string]any) map[string]any {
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
