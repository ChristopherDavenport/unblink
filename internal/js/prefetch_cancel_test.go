package js_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// stallTransport never answers: a request ends only when its context does.
type stallTransport struct{ started, ended atomic.Int32 }

func (s *stallTransport) Do(ctx context.Context, _, _ string, _ map[string]string, _ []byte) (*js.Response, error) {
	s.started.Add(1)
	defer s.ended.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// Preloads the page never imports do not outlive its render: the ones in flight
// are cancelled when it returns and the queued ones are never requested, even
// though the caller's own context lives on.
func TestUnusedPreloadsEndWithTheRender(t *testing.T) {
	const hints = 200
	var sb strings.Builder
	sb.WriteString("<html><head>")
	for i := range hints {
		fmt.Fprintf(&sb, `<link rel="modulepreload" href="/chunk-%d.mjs">`, i)
	}
	sb.WriteString(`</head><body><div id="out"></div><script>document.getElementById('out').textContent = 'done';</script></body></html>`)
	tr := &stallTransport{}
	if out := renderWithEnv(t, sb.String(), js.Env{Transport: tr}); !strings.Contains(out, ">done<") {
		t.Fatalf("page did not render:\n%s", out)
	}
	deadline := time.Now().Add(2 * time.Second)
	for tr.ended.Load() != tr.started.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // a worker that kept draining the queue would show here
	if s, e := tr.started.Load(), tr.ended.Load(); s != e || s >= hints {
		t.Errorf("%d of %d preloads requested, %d ended after the render returned", s, hints, e)
	}
}
