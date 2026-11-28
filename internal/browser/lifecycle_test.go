package browser_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/browser"
	"github.com/christopherdavenport/unblink/internal/fetch"
	"github.com/christopherdavenport/unblink/internal/session"
)

func serveDynamicHTML(t *testing.T, body func(r *http.Request) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" || r.URL.Path == "/llms.txt" || r.URL.Path == "/llms-full.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body(r)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// An evicted credentialed session must surface a session_expired error telling
// the agent to re-create and re-authenticate — never be silently rebuilt as an
// anonymous session that then fetches gated pages unauthenticated.
func TestExpiredSessionSurfacesTypedError(t *testing.T) {
	srv := serveDynamicHTML(t, func(*http.Request) string {
		return "<html><body><h1>Hi</h1><p>content here</p></body></html>"
	})
	b, err := browser.New(browser.WithAllowPrivate(true), browser.WithSessionLimits(10*time.Millisecond, 0))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()

	if _, err := b.NewSession("auth", session.Config{Bearer: "tok", Origin: srv.URL}); err != nil {
		t.Fatalf("new session: %v", err)
	}
	if _, err := b.Read(ctx, browser.Request{SessionID: "auth", URL: srv.URL}, "", 0, ""); err != nil {
		t.Fatalf("first read: %v", err)
	}
	time.Sleep(30 * time.Millisecond) // exceed the idle TTL

	_, err = b.Read(ctx, browser.Request{SessionID: "auth", URL: srv.URL}, "", 0, "")
	be := browser.Classify(err)
	if err == nil || be.Code != browser.ErrSessionExpired {
		t.Fatalf("read after eviction: err=%v code=%v, want session_expired", err, be.Code)
	}
	if !strings.Contains(be.Message, "re-attach its credentials") {
		t.Errorf("expired-credentialed message should tell the agent to re-authenticate: %q", be.Message)
	}

	// The session tool paths report the same code for the same id...
	if _, err := b.SessionState("auth"); browser.Classify(err).Code != browser.ErrSessionExpired {
		t.Errorf("SessionState after eviction = %v, want session_expired", err)
	}
	// ...and a never-seen id is distinct.
	if _, err := b.SessionState("never-seen"); browser.Classify(err).Code != browser.ErrUnknownSession {
		t.Errorf("SessionState(unknown) = %v, want unknown_session", err)
	}

	// Deliberate re-creation works and clears the tombstone.
	if _, err := b.NewSession("auth", session.Config{Bearer: "tok", Origin: srv.URL}); err != nil {
		t.Fatalf("re-create: %v", err)
	}
	if _, err := b.Read(ctx, browser.Request{SessionID: "auth", URL: srv.URL}, "", 0, ""); err != nil {
		t.Errorf("read after re-create: %v", err)
	}
}

// Re-creating a live session with new credentials must error, not silently keep
// the old config.
func TestRecreateLiveSessionWithAuthErrors(t *testing.T) {
	b, err := browser.New()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.NewSession("dup", session.Config{}); err != nil {
		t.Fatal(err)
	}
	_, err = b.NewSession("dup", session.Config{Bearer: "tok", Origin: "https://example.com"})
	if browser.Classify(err).Code != browser.ErrBadInput {
		t.Errorf("credentialed re-create = %v, want bad_input", err)
	}
}

// A page with no distinct article body — e.g. an unhydrated SPA shell — must
// report the article→full fallback, not claim mode=article ran.
func TestArticleFallbackReported(t *testing.T) {
	srv := serveDynamicHTML(t, func(*http.Request) string {
		return `<html><head><title>app</title></head><body><div id="app"></div><script src="/x.js"></script></body></html>`
	})
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	r, err := b.Read(context.Background(), browser.Request{URL: srv.URL}, "article", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if !r.ArticleFallback || r.Mode != "full" {
		t.Errorf("mode=%q fallback=%v, want full/true for an article-less page", r.Mode, r.ArticleFallback)
	}
}

// A cursor issued for one version of a page must error with cursor_expired when
// the content changes, never silently serve page 1 (or a wrong page).
func TestStaleCursorReported(t *testing.T) {
	var version atomic.Int32
	srv := serveDynamicHTML(t, func(*http.Request) string {
		var sb strings.Builder
		sb.WriteString("<html><body>")
		for i := 0; i < 40; i++ {
			fmt.Fprintf(&sb, "<p>version %d paragraph %d with some padding text to fill the token budget.</p>", version.Load(), i)
		}
		sb.WriteString("</body></html>")
		return sb.String()
	})
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()

	// Session reads bypass the shared URL cache, so the second read re-fetches.
	req := browser.Request{SessionID: "cur", URL: srv.URL}
	r1, err := b.Read(ctx, req, "full", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if r1.NextCursor == "" {
		t.Fatal("fixture did not paginate; enlarge it")
	}

	version.Store(1) // the page changes under the agent
	_, err = b.Read(ctx, req, "full", 100, r1.NextCursor)
	if browser.Classify(err).Code != browser.ErrCursorExpired {
		t.Errorf("read with stale cursor = %v, want cursor_expired", err)
	}
}

// An uncaught script error during a JS render must be visible in the result.
func TestReadSurfacesJSErrors(t *testing.T) {
	srv := serveDynamicHTML(t, func(*http.Request) string {
		return `<html><body><p>static content</p><script>throw new Error("boom: hydration failed")</script></body></html>`
	})
	b, err := browser.New(browser.WithJS(2*time.Second), browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	r, err := b.Read(context.Background(), browser.Request{URL: srv.URL, Render: true}, "full", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.JSErrors) == 0 {
		t.Fatal("expected js_errors for a throwing script")
	}
	if !strings.Contains(strings.Join(r.JSErrors, " "), "boom") {
		t.Errorf("js_errors = %q, want the thrown message", r.JSErrors)
	}
}

func TestCookies(t *testing.T) {
	b := newBrowser(t)
	if _, err := b.NewSession("s", session.Config{}); err != nil {
		t.Fatalf("new session: %v", err)
	}
	const origin = "https://example.com/"

	// A fresh jar has no cookies for the origin.
	res, err := b.Cookies("s", "list", origin, nil, nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(res.Cookies) != 0 {
		t.Errorf("fresh jar = %+v, want empty", res.Cookies)
	}

	// Set two, then list them back.
	if _, err := b.Cookies("s", "set", origin, []browser.CookieInput{
		{Name: "sid", Value: "abc"}, {Name: "theme", Value: "dark"},
	}, nil); err != nil {
		t.Fatalf("set: %v", err)
	}
	res, _ = b.Cookies("s", "list", origin, nil, nil)
	got := map[string]string{}
	for _, c := range res.Cookies {
		got[c.Name] = c.Value
	}
	if got["sid"] != "abc" || got["theme"] != "dark" {
		t.Errorf("cookies after set = %+v", res.Cookies)
	}

	// Clear expires them; the jar is then empty for the origin.
	cr, err := b.Cookies("s", "clear", origin, nil, nil)
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if cr.Cleared != 2 {
		t.Errorf("cleared = %d, want 2", cr.Cleared)
	}
	res, _ = b.Cookies("s", "list", origin, nil, nil)
	if len(res.Cookies) != 0 {
		t.Errorf("after clear = %+v, want empty", res.Cookies)
	}

	// An unknown session and a missing scope both error cleanly.
	if _, err := b.Cookies("nope", "list", origin, nil, nil); err == nil {
		t.Error("expected error for unknown session")
	}
	if _, err := b.Cookies("s", "list", "", nil, nil); err == nil {
		t.Error("expected error when no url and no current page")
	}
}

// cookieSite answers every request in-process, so a test can use real hostnames
// (a domain cookie needs one; an httptest IP host cannot carry Domain=). Each
// path's Set-Cookie headers are whatever the handler writes.
type cookieSite func(w http.ResponseWriter, r *http.Request)

func (h cookieSite) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	if r.URL.Path == "/robots.txt" || strings.HasPrefix(r.URL.Path, "/llms") {
		http.NotFound(rec, r)
	} else {
		rec.Header().Set("Content-Type", "text/html; charset=utf-8")
		h(rec, r)
		_, _ = rec.WriteString("<html><body><p>cookie page</p></body></html>")
	}
	res := rec.Result()
	res.Request = r
	return res, nil
}

// Clearing from a URL removes every cookie that URL sees — including one stored
// under a narrower Path and a domain cookie set for the parent domain, which are
// separate jar entries from a Path=/ host cookie of the same name — and leaves
// cookies it cannot see (another path, the parent's own host-only cookie) alone.
func TestCookiesClearRemovesEveryVisibleEntry(t *testing.T) {
	site := cookieSite(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "example.test":
			// The parent's own host-only cookie shares a name with one www sets;
			// www cannot see it, so clearing www must not delete it.
			w.Header().Add("Set-Cookie", "sid=parent; Path=/")
		case "www.example.test":
			w.Header().Add("Set-Cookie", "narrow=1; Path=/app")
			w.Header().Add("Set-Cookie", "dflt=2") // default path: /app
			w.Header().Add("Set-Cookie", "wide=3; Path=/; Domain=example.test")
			w.Header().Add("Set-Cookie", "sid=www; Path=/")
			w.Header().Add("Set-Cookie", "secret=4; Path=/app; HttpOnly")
			w.Header().Add("Set-Cookie", "other=5; Path=/other")
		}
	})
	b, err := browser.New(browser.WithFetchOptions(fetch.WithSharedTransport(site)))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.NewSession("s", session.Config{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, u := range []string{"https://example.test/", "https://www.example.test/app/page"} {
		if _, err := b.Read(ctx, browser.Request{SessionID: "s", URL: u}, "full", 0, ""); err != nil {
			t.Fatalf("read %s: %v", u, err)
		}
	}

	const app = "https://www.example.test/app/page"
	names := func(u string) []string {
		t.Helper()
		res, err := b.Cookies("s", "list", u, nil, nil)
		if err != nil {
			t.Fatalf("list %s: %v", u, err)
		}
		var out []string
		for _, c := range res.Cookies {
			out = append(out, c.Name+"="+c.Value)
		}
		sort.Strings(out)
		return out
	}
	if got, want := names(app), []string{"dflt=2", "narrow=1", "secret=4", "sid=www", "wide=3"}; !slices.Equal(got, want) {
		t.Fatalf("before clear = %v, want %v", got, want)
	}

	cr, err := b.Cookies("s", "clear", app, nil, nil)
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if cr.Cleared != 5 {
		t.Errorf("cleared = %d, want 5", cr.Cleared)
	}
	if got := names(app); len(got) != 0 {
		t.Errorf("after clear %s still sees %v", app, got)
	}
	if got, want := names("https://www.example.test/other/x"), []string{"other=5"}; !slices.Equal(got, want) {
		t.Errorf("www /other after clear = %v, want %v (not visible from /app, must survive)", got, want)
	}
	if got, want := names("https://example.test/"), []string{"sid=parent"}; !slices.Equal(got, want) {
		t.Errorf("parent after clear = %v, want %v (its host-only cookie is not visible from www)", got, want)
	}
}
