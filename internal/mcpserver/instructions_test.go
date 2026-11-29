package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The server says what it is at initialisation: an engine without layout,
// with nominal geometry and virtual time, so a client does not read its output
// as a full browser's.
func TestServerInstructionsDiscloseTheEngine(t *testing.T) {
	b, err := browser.New()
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
	// serverInfo carries the same version as --version: a go install build
	// has no ldflags override, only the module version in its build info.
	if v := cs.InitializeResult().ServerInfo.Version; v == "" || v != Version() {
		t.Errorf("serverInfo.version = %q, want %q", v, Version())
	}
	got := cs.InitializeResult().Instructions
	for _, want := range []string{"not Chromium", "no layout engine", "no height", "virtual time", "WebAssembly"} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions missing %q: %q", want, got)
		}
	}
}
