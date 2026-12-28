package fetch

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A body served without a charset is judged as a whole, not by its first 1024
// bytes: a minified bundle is ASCII for far longer than that, and reading it as
// windows-1252 turned its strings to mojibake and its non-ASCII identifiers into
// syntax errors.
func TestUndeclaredCharset(t *testing.T) {
	pad := strings.Repeat("a", 4096)
	cases := []struct{ name, contentType, body, want string }{
		{"late UTF-8 script", "text/javascript", pad + "é‘𝑑", pad + "é‘𝑑"},
		{"late UTF-8 JSON", "application/json", pad + "日本", pad + "日本"},
		{"late UTF-8 HTML", "text/html", pad + "ü", pad + "ü"},
		{"early UTF-8", "text/javascript", "é" + pad, "é" + pad},
		{"rune across the 1024-byte window", "text/javascript", pad[:1023] + "é" + pad, pad[:1023] + "é" + pad},
		{"legacy bytes still fall back to windows-1252", "text/html", pad + "caf\xe9", pad + "café"},
		{"a declared charset wins", "text/javascript; charset=windows-1252", pad + "\xc3\xa9", pad + "Ã©"},
		{"a meta charset wins", "text/html", `<meta charset="shift_jis">` + pad + "\x93\xfa", `<meta charset="shift_jis">` + pad + "日"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", c.contentType)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			cl, _ := New()
			res, err := cl.Fetch(context.Background(), http.MethodGet, srv.URL, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(res.Body); got != c.want {
				t.Errorf("decoded tail = %q, want %q", got[max(0, len(got)-16):], c.want[max(0, len(c.want)-16):])
			}
			if string(res.Raw) != c.body {
				t.Errorf("Raw is not the bytes the server sent")
			}
		})
	}
}

// A request its caller cancelled is not a warning; one that failed is.
func TestCancelledFetchIsNotAWarning(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	cl, _ := New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cl.Fetch(ctx, http.MethodGet, "http://127.0.0.1:1/x", nil, nil); err == nil {
		t.Fatal("a cancelled fetch returned no error")
	}
	if logs.Len() != 0 {
		t.Errorf("cancellation was logged as a warning:\n%s", logs.String())
	}
	if _, err := cl.Fetch(context.Background(), http.MethodGet, "http://127.0.0.1:1/x", nil, nil); err == nil {
		t.Fatal("a refused connection returned no error")
	}
	if !strings.Contains(logs.String(), "fetch error") {
		t.Errorf("a real failure was not logged: %q", logs.String())
	}
}
