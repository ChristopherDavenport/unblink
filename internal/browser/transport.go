package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/christopherdavenport/unblink/internal/fetch"
	"github.com/christopherdavenport/unblink/internal/js"
)

// guardedTransport implements js.Transport for in-page JavaScript requests
// (external scripts, fetch, XHR). It shares the page client's cookie jar, blocks
// requests to private/loopback/metadata addresses (SSRF guard, via the underlying
// client's dial control), and enforces the per-render/per-dispatch download budget.
type guardedTransport struct {
	client *fetch.Client

	// maxBytes is the cumulative downloaded-bytes budget — per render for a
	// one-shot, per dispatch for a live session (reset by ResetBudget). 0 = off.
	// This is the real per-render network bound; the wall-clock render budget is
	// the time bound.
	maxBytes int64
	bytes    atomic.Int64

	// max is an optional monotonic request-count cap — a runaway backstop for a
	// page firing many tiny/zero-byte requests the byte budget can't see. 0 = off
	// (the default); the byte budget + wall-clock are the primary bounds.
	max   int32
	count atomic.Int32

	denied atomic.Int32 // requests rejected by the caps, for render diagnostics
}

// Do enforces the download/count budget and forwards to the guarded fetch client.
func (g *guardedTransport) Do(ctx context.Context, method, url string, headers map[string]string, body []byte) (*js.Response, error) {
	if g.maxBytes > 0 && g.bytes.Load() >= g.maxBytes {
		g.denied.Add(1)
		return nil, fmt.Errorf("unblink: JavaScript download budget exceeded (max %d bytes)", g.maxBytes)
	}
	if g.max > 0 && g.count.Add(1) > g.max {
		g.denied.Add(1)
		return nil, fmt.Errorf("unblink: JavaScript request count budget exceeded (max %d)", g.max)
	}
	res, err := g.client.Fetch(ctx, method, url, headers, body)
	if err != nil {
		return nil, err
	}
	// Size isn't knowable before the fetch, so the request that crosses the budget
	// still completes; with concurrent warmers the overshoot is bounded by the
	// in-flight batch. Deny kicks in on the next request.
	if g.maxBytes > 0 {
		g.bytes.Add(int64(len(res.Body)))
	}
	hdr := make(map[string]string, len(res.Header))
	for k := range res.Header {
		hdr[strings.ToLower(k)] = res.Header.Get(k)
	}
	return &js.Response{Status: res.Status, StatusText: res.StatusText, Headers: hdr, Body: res.Body, Raw: res.Raw, FinalURL: res.FinalURL}, nil
}

// ChargeBytes charges n bytes that page JavaScript loaded without a network
// request — a data: URL script, decoded in place — to the same download budget,
// so inline payloads cannot be used to run more script than --js-max-bytes
// allows. Like Do, it refuses once the budget is already spent and lets the
// load that crosses it complete.
func (g *guardedTransport) ChargeBytes(n int64) error {
	if g.maxBytes <= 0 {
		return nil
	}
	if g.bytes.Load() >= g.maxBytes {
		g.denied.Add(1)
		return fmt.Errorf("unblink: JavaScript download budget exceeded (max %d bytes)", g.maxBytes)
	}
	g.bytes.Add(n)
	return nil
}

// Denied reports how many requests the budget caps rejected, for render
// diagnostics ("the page wanted more network than the per-render budget allows").
func (g *guardedTransport) Denied() int {
	return int(g.denied.Load())
}

// ResetBudget clears the per-render/per-dispatch counters. A live session's
// transport is built once (newLiveTransport) but each agent action gets a fresh
// budget, so a long session isn't starved — see Context.Dispatch.
func (g *guardedTransport) ResetBudget() {
	g.bytes.Store(0)
	g.count.Store(0)
	g.denied.Store(0)
}

// newRenderTransport builds the guarded transport for one render, sharing the
// active page client's cookie jar so JS requests carry session cookies. reqTimeout is
// the per-request HTTP timeout: normally b.jsReqTimeout, but a wait_timeout override
// raises it so a slow in-page fetch the render is waiting for isn't cut short.
func (b *Browser) newRenderTransport(client *fetch.Client, reqTimeout time.Duration) js.Transport {
	if reqTimeout < b.jsReqTimeout {
		reqTimeout = b.jsReqTimeout
	}
	opts := []fetch.Option{
		fetch.WithJar(client.Jar()),
		fetch.WithTimeout(reqTimeout),
		fetch.WithRateLimiter(b.limiter),
		fetch.WithRetries(b.retries),
		// The shared pool carries the SSRF dial guard and keeps subrequest
		// connections reusable across renders (a fresh client per render used
		// to mean a fresh pool and a TCP+TLS handshake per script).
		fetch.WithSharedTransport(b.jsRT),
	}
	// Carry the page client's origin-scoped credentials so same-origin in-page
	// fetch/XHR authenticate (cross-origin subrequests are excluded by the scope).
	opts = append(opts, client.CredentialOptions()...)
	gc, err := fetch.New(opts...)
	if err != nil {
		return nil
	}
	return &guardedTransport{client: gc, maxBytes: b.jsMaxBytes, max: int32(b.jsMaxRequests)}
}

// newLiveTransport builds the guarded transport for a persistent per-session
// runtime. A live page runs for the session's lifetime, so the byte budget is
// reset per dispatch (ResetBudget, called in Context.Dispatch) — each agent action
// gets a fresh budget. Beyond that, abuse is bounded by the SSRF dial guard, the
// session idle TTL/cap and live-runtime LRU, the process memory guard, and the
// per-host rate limiter when one is configured (--rate-limit, default off).
func (b *Browser) newLiveTransport(client *fetch.Client) js.Transport {
	opts := []fetch.Option{
		fetch.WithJar(client.Jar()),
		fetch.WithTimeout(b.jsReqTimeout),
		fetch.WithRateLimiter(b.limiter),
		fetch.WithRetries(b.retries),
		fetch.WithSharedTransport(b.jsRT), // SSRF-guarded shared pool (see newRenderTransport)
	}
	// Carry the page client's origin-scoped credentials so same-origin in-page
	// fetch/XHR authenticate (cross-origin subrequests are excluded by the scope).
	opts = append(opts, client.CredentialOptions()...)
	gc, err := fetch.New(opts...)
	if err != nil {
		return nil
	}
	// The byte budget is per-dispatch (reset in Context.Dispatch), so it bounds each
	// agent action without capping a long legitimate session.
	return &guardedTransport{client: gc, maxBytes: b.jsMaxBytes, max: int32(b.jsMaxRequests)}
}

// cookieStripper wraps the shared JS RoundTripper to drop the Cookie header on
// requests marked by js.WithOmitCredentials — a non-credentialed cross-origin
// fetch/XHR must not carry the session's cookies (the CORS credentials-mode
// default; see internal/js/cors.go). net/http materializes jar cookies into the
// Cookie header before calling RoundTrip, so stripping here removes them just
// before the wire while leaving same-origin (and credentialed) requests untouched.
type cookieStripper struct{ inner http.RoundTripper }

func (c cookieStripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if js.OmitCredentials(req.Context()) && req.Header.Get("Cookie") != "" {
		req = req.Clone(req.Context()) // don't mutate the caller's request
		req.Header.Del("Cookie")
	}
	return c.inner.RoundTrip(req)
}

// errBlockedAddr is the SSRF guard's sentinel, wrapped into every dial rejection
// so error classification can identify a blocked private/metadata target through
// the net/http error chain.
var errBlockedAddr = errors.New("blocked non-public address")

// ssrfControl returns a dial-control hook that rejects connections to
// private/loopback/link-local/metadata addresses, or nil when private addresses
// are explicitly allowed.
func ssrfControl(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	if allowPrivate {
		return nil
	}
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			host = address
		}
		if ip := net.ParseIP(host); ip != nil && isBlockedIP(ip) {
			return fmt.Errorf("unblink: %w: %s", errBlockedAddr, ip)
		}
		return nil
	}
}

// cookieAdapter implements js.CookieJar over an http.CookieJar, so document.cookie
// reads and writes the same cookies the page's HTTP requests use.
type cookieAdapter struct{ jar http.CookieJar }

// scriptJar is satisfied by the fetch package's tracking jar, which knows each
// entry's HttpOnly flag; it lets the adapter apply the non-HTTP API rules without
// importing fetch.
type scriptJar interface {
	ScriptCookies(u *url.URL) []*http.Cookie
	SetCookiesFromScript(u *url.URL, cookies []*http.Cookie)
}

func (c cookieAdapter) Cookies(pageURL string) string {
	if c.jar == nil {
		return ""
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	// HttpOnly cookies are hidden from page JS, as a real browser does — otherwise
	// an HttpOnly session token is readable via document.cookie and exfiltratable.
	var cs []*http.Cookie
	if sj, ok := c.jar.(scriptJar); ok {
		cs = sj.ScriptCookies(u)
	} else {
		cs = c.jar.Cookies(u)
	}
	parts := make([]string, 0, len(cs))
	for _, ck := range cs {
		parts = append(parts, ck.Name+"="+ck.Value)
	}
	return strings.Join(parts, "; ")
}

func (c cookieAdapter) SetCookie(pageURL, cookie string) {
	if c.jar == nil {
		return
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return
	}
	ck, err := http.ParseSetCookie(cookie)
	if err != nil || ck == nil || ck.HttpOnly {
		return // a browser ignores a document.cookie write that asks for HttpOnly
	}
	if sj, ok := c.jar.(scriptJar); ok {
		sj.SetCookiesFromScript(u, []*http.Cookie{ck})
		return
	}
	c.jar.SetCookies(u, []*http.Cookie{ck})
}

// cgnatRange is the RFC 6598 carrier-grade-NAT / shared address space. net.IP's
// IsPrivate does not cover it, yet it commonly reaches provider infrastructure —
// notably Alibaba Cloud's metadata service at 100.100.100.200.
var cgnatRange = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n
}()

// isBlockedIP reports whether an IP is in a range fetches (page or JavaScript) must
// not reach: loopback, RFC1918/ULA private, link-local incl. 169.254.169.254
// metadata, unspecified, multicast, plus CGNAT (Alibaba metadata) and the limited
// broadcast address.
func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.Equal(net.IPv4bcast) ||
		(cgnatRange != nil && cgnatRange.Contains(ip))
}
