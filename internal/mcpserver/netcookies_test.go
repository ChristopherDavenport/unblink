package mcpserver

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/christopherdavenport/unblink/internal/browser"
)

// The requests tool's filters reach the browser's, and the list it returns is
// capped with the number that matched.
func TestRequestsToolFiltersAndCap(t *testing.T) {
	n := maxRequestsOut + 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<html><body><p>x</p><script>
				for (var i = 0; i < %d; i++) fetch('/ok?i=' + i);
				fetch('/api/broken');
			</script></body></html>`, n)
		case "/api/broken":
			http.Error(w, "no", http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, "ok")
		}
	}))
	t.Cleanup(srv.Close)
	b, err := browser.New(browser.WithJS(5*time.Second), browser.WithAllowPrivate(true), browser.WithJSAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	call := toolCaller(t, b, Config{JSEnabled: true})

	all := call("requests", map[string]any{"url": srv.URL})
	if all["count"] != float64(maxRequestsOut) || all["matched"] != float64(n+1) {
		t.Errorf("count %v matched %v total %v; want %d of %d", all["count"], all["matched"], all["total"], maxRequestsOut, n+1)
	}
	bad := call("requests", map[string]any{"url": srv.URL, "url_contains": "/API/", "status_min": 400})
	reqs, _ := bad["requests"].([]any)
	if bad["count"] != float64(1) || len(reqs) != 1 || bad["matched"] != nil {
		t.Fatalf("filtered = %v", bad)
	}
	if r, _ := reqs[0].(map[string]any); r["status"] != float64(http.StatusNotFound) {
		t.Errorf("request = %v", r)
	}
}

func TestCookiesToolAttributes(t *testing.T) {
	b, err := browser.New()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	call := toolCaller(t, b, Config{})
	call("session", map[string]any{"action": "new", "session": "c"})
	const u = "https://www.example.com/"
	call("cookies", map[string]any{"session": "c", "action": "set", "url": u, "cookies": []map[string]any{
		{"name": "sid", "value": "s", "domain": "example.com", "path": "/", "secure": true, "http_only": true, "same_site": "Strict", "max_age": 600},
		{"name": "theme", "value": "dark"},
	}})
	list := call("cookies", map[string]any{"session": "c", "url": u})
	cks, _ := list["cookies"].([]any)
	var sid map[string]any
	for _, c := range cks {
		if m, _ := c.(map[string]any); m["name"] == "sid" {
			sid = m
		}
	}
	if sid == nil || sid["domain"] != "example.com" || sid["http_only"] != true || sid["secure"] != true || sid["same_site"] != "Strict" || sid["expires"] == nil {
		t.Errorf("sid = %v (all: %v)", sid, cks)
	}
	cleared := call("cookies", map[string]any{"session": "c", "action": "clear", "url": u, "names": []string{"theme"}})
	if cleared["cleared"] != float64(1) {
		t.Errorf("clear = %v", cleared)
	}

	cs := toolClient(t, b, Config{})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "cookies", Arguments: map[string]any{"session": "c", "action": "set", "url": u,
		"cookies": []map[string]any{{"name": "x", "value": "1", "domain": "com"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || !strings.Contains(text, "public suffix") {
		t.Errorf("public-suffix set: %v", text)
	}
}
