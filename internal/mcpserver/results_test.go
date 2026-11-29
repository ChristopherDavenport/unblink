package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// resultOf decodes the typed tool result a call carries in _meta.
func resultOf(t testing.TB, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	raw, ok := res.Meta[ResultMetaKey]
	if !ok {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("re-marshal _meta result: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode _meta result: %v", err)
	}
	return m
}

// A host shows the model a result's structuredContent in place of its text when
// it has one (Claude Code does), so a tool result carries none: the model reads
// the fenced text, and the typed value rides in _meta for programmatic clients.
func TestToolResultsAreTextWithTypedMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><title>T</title></head><body><main><h1>Heading</h1><p>BODY-TEXT of the page, a sentence long enough to be an article paragraph.</p><a href="/x">link</a></main></body></html>`)
	}))
	defer srv.Close()

	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := New(b, Config{SafeOutput: true})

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

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.OutputSchema != nil {
			t.Errorf("tool %s declares an output schema; its results would need structuredContent", tool.Name)
		}
	}

	for _, name := range []string{"read", "browse", "links"} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{"url": srv.URL, "render": false}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s error: %v", name, res.Content[0].(*mcp.TextContent).Text)
		}
		if res.StructuredContent != nil {
			t.Errorf("%s result carries structuredContent: %v", name, res.StructuredContent)
		}
		var text strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text.WriteString(tc.Text)
			}
		}
		if !strings.Contains(text.String(), "UNTRUSTED WEB CONTENT") {
			t.Errorf("%s text is not fenced:\n%s", name, text.String())
		}
		if resultOf(t, res) == nil {
			t.Errorf("%s result has no typed value under _meta[%q]", name, ResultMetaKey)
		}
		if name == "read" {
			if !strings.Contains(text.String(), "BODY-TEXT") {
				t.Errorf("read text lacks the page content:\n%s", text.String())
			}
			if !strings.Contains(text.String(), "result metadata: {") || !strings.Contains(text.String(), `"kind":"html"`) {
				t.Errorf("read text lacks the metadata block:\n%s", text.String())
			}
			if resultOf(t, res)["kind"] != "html" {
				t.Errorf("read _meta result = %v", resultOf(t, res))
			}
		}
	}
}
