// Package browser is unblink's orchestrator. It wires the pipeline stages
// (fetch -> parse -> extract -> reduce -> emit) together behind a small Go API
// and is the only package the MCP layer talks to. No MCP types appear below this
// package, keeping the engine transport-agnostic and unit-testable on its own.
package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/christopherdavenport/unblink/internal/content"
	"github.com/christopherdavenport/unblink/internal/dom"
	"github.com/christopherdavenport/unblink/internal/emit"
	"github.com/christopherdavenport/unblink/internal/fetch"
	"github.com/christopherdavenport/unblink/internal/js"
	"github.com/christopherdavenport/unblink/internal/page"
	"github.com/christopherdavenport/unblink/internal/ratelimit"
	"github.com/christopherdavenport/unblink/internal/reduce"
	"github.com/christopherdavenport/unblink/internal/search"
	"github.com/christopherdavenport/unblink/internal/session"
	"github.com/christopherdavenport/unblink/internal/tokens"
)

// Defaults for the orchestrator.
const (
	DefaultCacheTTL      = 60 * time.Second
	DefaultCacheCap      = 64
	DefaultSiteCacheTTL  = 10 * time.Minute // robots.txt/llms.txt change rarely
	DefaultSiteCacheCap  = 128
	DefaultLLMsMaxTokens = 4000 // cap on inline llms.txt content
	DefaultMaxTokens     = 6000
	MaxReadTokens        = 24000 // ceiling on a read chunk: max_tokens cannot defeat pagination

	maxJSErrors      = 5   // uncaught JS errors surfaced per result
	maxJSErrorLen    = 300 // runes per surfaced JS error
	DefaultJSTimeout = 5 * time.Second
	// DefaultJSMaxBytes is the per-render/per-dispatch cumulative download budget for
	// page JS — the real network bound (with the wall-clock render budget as the time
	// bound). 64 MiB comfortably holds a heavy code-split SPA's module graph plus its
	// data fetches, well under the 1 GiB heap guard. --js-max-bytes tunes it, 0 disables.
	DefaultJSMaxBytes = 64 << 20
	// DefaultJSMaxRequests is an optional monotonic request-count backstop for a page
	// firing many tiny/zero-byte requests the byte budget can't see. 0 = off (the
	// default); --js-max-bytes + the wall-clock budget are the primary bounds.
	DefaultJSMaxRequests = 0
	// DefaultJSMaxLive caps concurrent live (persistent) JS runtimes. Each is a full
	// goja heap plus an event-loop goroutine; without this cap the only bound was the
	// 256-session cap — far too much memory. LRU runtimes are torn down (the session
	// keeps its page; a later interact reopens).
	DefaultJSMaxLive = 16
	// DefaultJSMemLimit caps the Go heap running page JS may grow before every
	// live runtime is interrupted (ADR-0003). 1 GiB is generous for legitimate
	// SPA hydration while containing an allocation-bomb page; --js-memory-limit
	// tunes it, 0 disables.
	DefaultJSMemLimit = 1024 * 1024 * 1024
	DefaultJSPrewarm  = js.DefaultMaxConcurrent
	// DefaultRateRPS is 0: the per-host politeness limiter is opt-in
	// (--rate-limit N), so out of the box unblink runs like-for-like with other
	// tools, none of which ship a crawl limiter. Live-session JS subrequests stay
	// bounded regardless by the per-dispatch download budget (transport.go), the
	// SSRF guard, the session TTL/cap, and the process memory guard.
	DefaultRateRPS   = 0.0
	DefaultRateBurst = 10 // burst when a rate is set
	DefaultRetries   = fetch.DefaultRetries
)

// Renderer executes a page's scripts against its DOM, mutating doc in place. env
// supplies the page's JS network transport and cookie jar (both may be nil).
// internal/js provides the default implementation; the interface keeps the JS
// engine optional and swappable.
type Renderer interface {
	Render(ctx context.Context, doc *html.Node, base *url.URL, env js.Env) error
}

// liveRenderer is an optional Renderer capability: opening a persistent per-session
// JavaScript runtime (a "true session") instead of a one-shot render. The built-in
// js.Engine implements it; when absent, sessions degrade to stateless renders.
type liveRenderer interface {
	Open(ctx context.Context, doc *html.Node, base *url.URL, env js.Env) (js.LiveContext, error)
}

// Browser runs the read/navigation pipeline. It is safe for concurrent use.
type Browser struct {
	client        *fetch.Client                               // default client for stateless calls
	newPageClient func(session.Config) (*fetch.Client, error) // builds a credentialed page client (session + one-shot)
	cache         *cache                                      // stateless URL cache
	siteCache     *siteCache                                  // per-origin robots.txt/llms.txt cache
	sessions      *session.Manager

	siteHints bool // fold robots.txt/llms.txt presence hints into Browse output
	// respectRobots refuses agent-directed navigations the target origin's
	// robots.txt disallows (--respect-robots, ADR 0020; see robotsgate.go). Off by
	// default: robots.txt is then context only.
	respectRobots bool
	// preferMarkdown is what a stateless read that does not say gets: ask the
	// origin for its Markdown representation, or not (--prefer-markdown, default
	// DefaultPreferMarkdown; ADR 0021, see markdownneg.go).
	preferMarkdown bool
	safeOutput     bool // strip hidden content + defang image beacons in emitted content
	// noCollapseGuard turns off the render-collapse guard (ADR 0023, collapse.go).
	noCollapseGuard bool

	renderer       Renderer     // nil when JavaScript rendering is disabled
	liveEngine     liveRenderer // non-nil when the renderer supports persistent per-session runtimes
	jsNetwork      bool         // allow page JS to make network requests
	jsMaxBytes     int64        // per-render/per-dispatch JS download budget (bytes; 0 = off)
	jsMaxRequests  int          // optional JS request-count backstop (0 = off)
	jsAllowPrivate bool         // permit JS requests to private/loopback IPs
	// jsAllowCrossOrigin disables page-JS CORS enforcement; jsDisableSRI disables
	// Subresource Integrity checks; jsDisableCSP disables Content-Security-Policy
	// enforcement. All default false (secure): CORS enforced, SRI verified, CSP
	// enforced. See internal/js/cors.go, sri.go, csp.go and ADRs 0011/0012/0014.
	jsAllowCrossOrigin bool
	jsDisableSRI       bool
	jsDisableCSP       bool
	jsReqTimeout       time.Duration
	jsMaxLive          int               // cap on concurrent live JS runtimes (LRU torn down)
	jsRT               http.RoundTripper // shared conn pool for all JS subrequest clients (SSRF guard baked in)
	pageClock          time.Time         // pinned page-visible clock for replay harnesses (WithPageClock); zero = real time

	limiter *ratelimit.Limiter // shared per-host rate limiter (nil = disabled)
	retries int                // fetch retries, threaded into JS subrequest clients

	search search.Provider // optional web-search backend (nil = search tool disabled)
}

// Option configures a Browser.
type Option func(*options)

type options struct {
	fetchOpts          []fetch.Option
	renderer           Renderer
	js                 bool
	jsNetwork          bool
	jsMaxBytes         int64
	jsMaxRequests      int
	jsAllowPrivate     bool
	jsAllowCrossOrigin bool
	jsDisableSRI       bool
	jsDisableCSP       bool
	jsTimeout          time.Duration
	jsPrewarm          int
	jsConcurrency      int
	jsMaxLive          int
	jsMemLimit         uint64
	jsLiveTaskBudget   time.Duration // see WithJSLiveTaskBudget
	jsAssetCache       bool
	rateRPS            float64
	rateBurst          int
	retries            int
	tlsMimic           bool
	siteHints          bool
	respectRobots      bool
	preferMarkdown     bool
	safeOutput         bool
	noCollapseGuard    bool // see WithRenderCollapseGuard (collapse.go)
	allowPrivate       bool
	search             search.Provider
	sessionTTL         time.Duration
	sessionCap         int
	extensionPaths     []string
	extensionDirs      []string
	jsRoundTripper     http.RoundTripper // see WithJSRoundTripper (replay.go)
	pageClock          time.Time         // see WithPageClock (replay.go)
}

// WithFetchOptions forwards options to the underlying fetch clients (default and
// per-session).
func WithFetchOptions(fo ...fetch.Option) Option {
	return func(o *options) { o.fetchOpts = append(o.fetchOpts, fo...) }
}

// WithRenderer sets a custom JavaScript renderer.
func WithRenderer(r Renderer) Option { return func(o *options) { o.renderer = r } }

// WithSearchProvider enables the search tool with the given provider. Off by
// default (nil provider): the search tool then errors cleanly until configured.
func WithSearchProvider(p search.Provider) Option { return func(o *options) { o.search = p } }

// WithExtension loads a WebExtension from an unpacked directory or a .xpi/.crx/.zip
// archive. Repeatable. Extensions require the built-in JavaScript engine (they are
// ignored under --disable-js, which New rejects as a misconfiguration). See ADR 0010:
// unblink ships no extension code; the operator supplies it.
func WithExtension(path string) Option {
	return func(o *options) { o.extensionPaths = append(o.extensionPaths, path) }
}

// WithExtensionsDir loads every WebExtension found in dir (each subdirectory with a
// manifest.json and each .zip/.xpi/.crx archive). Repeatable.
func WithExtensionsDir(dir string) Option {
	return func(o *options) { o.extensionDirs = append(o.extensionDirs, dir) }
}

// WithJS enables JavaScript rendering using the built-in engine with the given
// per-render wall-clock timeout (0 = default). The engine is constructed in New
// so it composes with WithJSPrewarm regardless of option order.
func WithJS(timeout time.Duration) Option {
	if timeout <= 0 {
		timeout = DefaultJSTimeout
	}
	return func(o *options) {
		o.js = true
		o.jsTimeout = timeout
	}
}

// WithJSPrewarm sets how many fresh JS runtimes are kept ready in the background
// (0 disables the pool). Stays at its own small default rather than tracking
// WithJSConcurrency: an idle prewarmed loop is a live goja runtime's worth of
// heap, and a burst past the pool only pays ~1.5ms of inline loop creation.
func WithJSPrewarm(n int) Option { return func(o *options) { o.jsPrewarm = n } }

// WithJSConcurrency caps how many one-shot JS renders may run at once (each holds
// a runtime's worth of memory while it runs). n <= 0 selects the auto default:
// GOMAXPROCS clamped to [4, 16] — renders are CPU-bound goja interpretation, so
// scale with cores; the ceiling bounds worst-case transient heap (the ADR-0003
// memory guard bounds the total regardless). Same-host fetch pacing is governed
// separately by the politeness rate limit (--rate-limit).
func WithJSConcurrency(n int) Option { return func(o *options) { o.jsConcurrency = n } }

// DefaultJSConcurrency is the auto value WithJSConcurrency(0) resolves to.
func DefaultJSConcurrency() int {
	n := runtime.GOMAXPROCS(0)
	if n < 4 {
		n = 4
	}
	if n > 16 {
		n = 16
	}
	return n
}

// WithJSNetwork enables/disables page-JS network requests (default enabled).
func WithJSNetwork(enabled bool) Option { return func(o *options) { o.jsNetwork = enabled } }

// WithJSMaxBytes sets the per-render/per-dispatch cumulative download budget for
// page-JS requests, in bytes. 0 disables the byte budget. This is the primary
// network bound; the wall-clock render budget is the time bound.
func WithJSMaxBytes(n int64) Option { return func(o *options) { o.jsMaxBytes = n } }

// WithJSMaxRequests sets an optional monotonic request-count backstop per render
// (a runaway guard for many tiny/zero-byte requests). 0 disables it — the byte
// budget (WithJSMaxBytes) is the real bound.
func WithJSMaxRequests(n int) Option { return func(o *options) { o.jsMaxRequests = n } }

// WithJSAllowPrivate permits JS requests to private/loopback addresses (off by
// default; for internal/dev targets and testing).
func WithJSAllowPrivate(allow bool) Option { return func(o *options) { o.jsAllowPrivate = allow } }

// WithJSAllowCrossOrigin disables the browser-parity CORS enforcement over page
// JS (off by default = enforce). An escape hatch for extraction flows that need
// the page's cross-origin fetch/XHR reads to succeed regardless. See ADR 0011.
func WithJSAllowCrossOrigin(allow bool) Option {
	return func(o *options) { o.jsAllowCrossOrigin = allow }
}

// WithoutSRI disables Subresource Integrity verification (off by default =
// verify). An escape hatch; leaving it on blocks integrity-mismatched scripts as
// a browser does. See ADR 0012.
func WithoutSRI(disable bool) Option { return func(o *options) { o.jsDisableSRI = disable } }

// WithoutCSP disables Content-Security-Policy enforcement over page JS (off by
// default = enforce). An escape hatch for renders where a page's own CSP would
// suppress scripts/eval the extraction needs. See ADR 0014.
func WithoutCSP(disable bool) Option { return func(o *options) { o.jsDisableCSP = disable } }

// WithJSMaxLive caps how many live (persistent, per-session) JS runtimes may
// exist at once; the least-recently-used runtime is torn down to make room (its
// session and page survive — the next interact reopens it). 0 keeps the default.
func WithJSMaxLive(n int) Option { return func(o *options) { o.jsMaxLive = n } }

// WithJSLiveTaskBudget sets how long one page task may run on a session's live
// runtime while no tool call is in flight before it is interrupted; a page whose
// tasks keep exceeding it has its runtime shut down (js.ErrRunaway, reported as
// live_js_stopped). 0 keeps js.DefaultLiveTaskBudget. Not wired to a flag.
func WithJSLiveTaskBudget(d time.Duration) Option {
	return func(o *options) { o.jsLiveTaskBudget = d }
}

// WithJSMemoryLimit caps the Go heap running page JS may grow before every live
// runtime is interrupted (ADR-0003). 0 disables the guard. Negative is treated
// as 0 by the flag layer.
func WithJSMemoryLimit(bytes uint64) Option { return func(o *options) { o.jsMemLimit = bytes } }

// WithJSAssetCache enables/disables the cross-render cache of page-JS asset
// downloads (external scripts, module sources) and esbuild bundle outputs,
// TTL'd to the page cache's 60s (default enabled — the same staleness posture
// as the whole-page cache). Page data requests (fetch/XHR) are never cached.
func WithJSAssetCache(enabled bool) Option { return func(o *options) { o.jsAssetCache = enabled } }

// WithAllowPrivate permits page fetches (the default + per-session + one-shot
// clients) to reach private/loopback/metadata addresses. Off by default: direct
// fetches to localhost/private IPs are blocked by the SSRF dial guard. Enable for
// internal/dev targets. Independent of WithJSAllowPrivate (in-page JS subrequests).
func WithAllowPrivate(allow bool) Option { return func(o *options) { o.allowPrivate = allow } }

// WithRateLimit sets the per-host request rate (requests/sec) and burst (rps 0
// disables rate limiting).
func WithRateLimit(rps float64, burst int) Option {
	return func(o *options) { o.rateRPS, o.rateBurst = rps, burst }
}

// WithRetries sets the number of retries for transient fetch failures.
func WithRetries(n int) Option { return func(o *options) { o.retries = n } }

// WithTLSMimic enables browser-like TLS fingerprinting (utls) on page fetches.
func WithTLSMimic(enabled bool) Option { return func(o *options) { o.tlsMimic = enabled } }

// WithSessionLimits tunes the session manager: how long an idle session lives
// before eviction, and the maximum number of concurrent sessions (oldest evicted
// on overflow). Zero values keep the defaults (30m / 256).
func WithSessionLimits(ttl time.Duration, capacity int) Option {
	return func(o *options) { o.sessionTTL, o.sessionCap = ttl, capacity }
}

// WithSiteHints controls whether Browse folds robots.txt/llms.txt presence hints
// into its output (default enabled). Disabling it avoids the per-host origin-root
// probe on the first browse of each host. The site tool is unaffected.
func WithSiteHints(enabled bool) Option { return func(o *options) { o.siteHints = enabled } }

// WithRespectRobots makes the browser obey robots.txt (off by default): every
// agent-directed navigation — a page tool's fetch, a click, a form submission,
// each URL the map tool fetches, and every redirect hop of those — is checked
// against the target origin's robots.txt "*" group first and refused with a
// *RobotsError (errors.Is ErrRobotsDisallowed) when disallowed. A page's own
// subresources, page-JS subrequests, and the robots.txt/llms.txt probes are not
// gated; Crawl-delay is not enforced. Independent of WithSiteHints. See ADR 0020.
func WithRespectRobots(enabled bool) Option { return func(o *options) { o.respectRobots = enabled } }

// WithPreferMarkdown sets what a Read that does not say (Request.PreferMarkdown
// nil) does: ask origins for a Markdown representation of the page, or not. The
// default is DefaultPreferMarkdown. When negotiating, a stateless read's document
// request sends "Accept: text/markdown, text/html;q=0.9, …", and an origin that
// answers with text/markdown is returned as-is, with no parse, JavaScript render
// or reduction. Only that one request negotiates — never a session navigation
// (unless the call asks), another tool's fetch, a subresource, a page-JS
// subrequest, a form submit, or a metadata probe. A text/markdown response is
// passed through whatever this is set to. See ADR 0021.
func WithPreferMarkdown(enabled bool) Option {
	return func(o *options) { o.preferMarkdown = enabled }
}

// WithSafeOutput toggles the untrusted-content safety pass on emitted content:
// stripping human-hidden text and defanging Markdown image beacons. On by default;
// disable to get the raw, unmodified reduction.
func WithSafeOutput(enabled bool) Option { return func(o *options) { o.safeOutput = enabled } }

// New returns a Browser with a default fetch client, a short-TTL page cache, and
// a session manager. Session clients are built with the same fetch options.
func New(opts ...Option) (*Browser, error) {
	o := options{
		jsNetwork: true, jsMaxBytes: DefaultJSMaxBytes, jsMaxRequests: DefaultJSMaxRequests, jsTimeout: DefaultJSTimeout,
		jsPrewarm: js.DefaultMaxConcurrent, jsMaxLive: DefaultJSMaxLive, jsMemLimit: DefaultJSMemLimit, jsAssetCache: true,
		rateRPS: DefaultRateRPS, rateBurst: DefaultRateBurst, retries: DefaultRetries,
		siteHints: true, safeOutput: true, preferMarkdown: DefaultPreferMarkdown,
	}
	for _, opt := range opts {
		opt(&o)
	}
	// Load any configured WebExtensions up front so a misconfigured one fails startup
	// loudly rather than silently doing nothing. They attach only to the built-in JS
	// engine (see ADR 0010).
	bundles, err := loadExtensions(o.extensionPaths, o.extensionDirs)
	if err != nil {
		return nil, err
	}
	if len(bundles) > 0 && (!o.js || o.renderer != nil) {
		return nil, fmt.Errorf("browser: extensions require the built-in JavaScript engine (enable JS, no custom renderer)")
	}
	if o.renderer == nil && o.js {
		// navigator.webdriver is true (honest) by default; --tls-mimic is the
		// operator's opt-in to fingerprint parity, so it extends to the JS env.
		conc := o.jsConcurrency
		if conc <= 0 {
			conc = DefaultJSConcurrency()
		}
		jsOpts := []js.Option{js.WithTimeout(o.jsTimeout), js.WithConcurrency(conc), js.WithPrewarm(o.jsPrewarm), js.WithWebdriver(!o.tlsMimic), js.WithMemoryLimit(o.jsMemLimit), js.WithLiveTaskBudget(o.jsLiveTaskBudget)}
		if o.jsAssetCache {
			jsOpts = append(jsOpts, js.WithAssetCache(DefaultCacheTTL))
		}
		if len(bundles) > 0 {
			jsOpts = append(jsOpts, js.WithExtensions(bundles))
		}
		o.renderer = js.New(jsOpts...)
	}

	var limiter *ratelimit.Limiter
	if o.rateRPS > 0 {
		limiter = ratelimit.New(o.rateRPS, o.rateBurst)
	}
	// Robustness options shared by the default + per-session page clients (the
	// limiter pointer is shared so throttling is per-host across all of them). The
	// SSRF dial guard covers every page-fetch client (default, per-session,
	// one-shot); page JS subrequests are guarded separately (see transport.go).
	base := append([]fetch.Option{
		fetch.WithRetries(o.retries),
		fetch.WithTLSMimic(o.tlsMimic),
		fetch.WithRateLimiter(limiter),
	}, o.fetchOpts...)
	if ctrl := ssrfControl(o.allowPrivate); ctrl != nil {
		base = append(base, fetch.WithDialControl(ctrl))
	}

	// newPageClient builds a page-fetch client carrying cfg's origin-scoped
	// credentials (empty cfg → an anonymous client). Cookies are seeded into the
	// jar for the credential origin. Used for the default client, every session,
	// and one-shot authed reads — so all share the same robustness + SSRF guard.
	newPageClient := func(cfg session.Config) (*fetch.Client, error) {
		opts := append(append([]fetch.Option{}, base...), authOptions(cfg)...)
		c, err := fetch.New(opts...)
		if err != nil {
			return nil, err
		}
		seedCookies(c, cfg)
		return c, nil
	}

	client, err := newPageClient(session.Config{})
	if err != nil {
		return nil, err
	}
	// Tear down a session's live JS runtime when the manager evicts/closes it.
	mgr := session.NewManager(o.sessionTTL, o.sessionCap, newPageClient,
		func(s *session.Session) { s.Close() })

	b := &Browser{
		client:             client,
		newPageClient:      newPageClient,
		cache:              newCache(DefaultCacheTTL, DefaultCacheCap),
		siteCache:          newSiteCache(DefaultSiteCacheTTL, DefaultSiteCacheCap),
		sessions:           mgr,
		siteHints:          o.siteHints,
		respectRobots:      o.respectRobots,
		preferMarkdown:     o.preferMarkdown,
		safeOutput:         o.safeOutput,
		noCollapseGuard:    o.noCollapseGuard,
		renderer:           o.renderer,
		jsNetwork:          o.jsNetwork,
		jsMaxBytes:         o.jsMaxBytes,
		jsMaxRequests:      o.jsMaxRequests,
		jsAllowPrivate:     o.jsAllowPrivate,
		jsAllowCrossOrigin: o.jsAllowCrossOrigin,
		jsDisableSRI:       o.jsDisableSRI,
		jsDisableCSP:       o.jsDisableCSP,
		jsReqTimeout:       o.jsTimeout,
		jsMaxLive:          o.jsMaxLive,
		// One pool for every render's and live session's subrequest client:
		// repeat renders reuse keep-alive connections instead of re-dialing.
		// The SSRF posture is global config, so a single guarded pool is safe.
		// The cookieStripper honors CORS cookie suppression (js.WithOmitCredentials).
		jsRT:    cookieStripper{inner: fetch.NewSharedTransport(ssrfControl(o.jsAllowPrivate))},
		limiter: limiter,
		retries: o.retries,
		search:  o.search,
	}
	b.pageClock = o.pageClock
	if o.jsRoundTripper != nil {
		b.jsRT = cookieStripper{inner: o.jsRoundTripper}
	}
	if lr, ok := o.renderer.(liveRenderer); ok {
		b.liveEngine = lr
	}
	return b, nil
}

// Close releases background resources, notably the JS engine's pre-warm pool. It
// is safe to call once at shutdown and a no-op when JS rendering is disabled.
func (b *Browser) Close() {
	b.sessions.CloseAll() // terminate every session's live JS runtime
	if c, ok := b.renderer.(interface{ Close() }); ok {
		c.Close()
	}
}

// Request describes which page a tool should act on: a stateless URL, or a
// session (optionally reusing its current page instead of navigating).
type Request struct {
	SessionID  string
	URL        string
	UseCurrent bool
	Render     bool // run the page's JavaScript before extracting (requires WithJS)
	// IncludeBytes is read-only by Read: for an image page it also surfaces the raw
	// image bytes (the MCP layer turns them into base64 ImageContent). Ignored by
	// every other tool and for non-image content.
	IncludeBytes bool

	// Format selects Read's output: "" / "markdown" (reduced, the default),
	// "raw_html" (unreduced page source), or "text" (visible plain text).
	Format string
	// Selector is an optional CSS selector applied when Format == "raw_html":
	// only the matching elements are serialized. Ignored by other formats.
	Selector string

	// PreferMarkdown is Read's per-call override of the operator's
	// --prefer-markdown default: true asks the origin for text/markdown on this
	// navigation, false sends the browser-like Accept, nil follows the default
	// (which applies to stateless reads only). Ignored by every other tool. See
	// negotiatesMarkdown for the calls that never negotiate.
	PreferMarkdown *bool
	// negotiateMarkdown is the resolved decision, set by Read alone, so no other
	// tool's navigation can carry the Markdown Accept.
	negotiateMarkdown bool

	// WaitFor/WaitText/WaitTimeout gate a JavaScript render: keep it alive until the
	// selector resolves and/or the text appears (or WaitTimeout elapses). Setting
	// either WaitFor or WaitText implies Render and requires the server's --js engine.
	WaitFor     string
	WaitText    string
	WaitTimeout time.Duration

	// Headers and Auth are one-shot credentials for a stateless fetch (no
	// SessionID). They are scoped to the request URL's origin and ignored when a
	// SessionID is given (the session's own config governs). Auth is already
	// env-resolved by the MCP layer.
	Headers map[string]string
	Auth    *RequestAuth
}

// RequestAuth is env-resolved one-shot credentials for a stateless fetch.
type RequestAuth struct {
	Bearer    string
	BasicUser string
	BasicPass string
}

// authOptions turns a session credential config into fetch options.
func authOptions(cfg session.Config) []fetch.Option {
	var opts []fetch.Option
	if cfg.Origin != "" {
		opts = append(opts, fetch.WithCredentialScope(cfg.Origin))
	}
	if len(cfg.Headers) > 0 {
		opts = append(opts, fetch.WithHeaders(cfg.Headers))
	}
	switch {
	case cfg.Bearer != "":
		opts = append(opts, fetch.WithBearer(cfg.Bearer))
	case cfg.BasicUser != "" || cfg.BasicPass != "":
		opts = append(opts, fetch.WithBasicAuth(cfg.BasicUser, cfg.BasicPass))
	}
	return opts
}

// seedCookies pre-populates a client's jar with cfg's cookies, scoped to the
// credential origin. A no-op without both cookies and an origin.
func seedCookies(c *fetch.Client, cfg session.Config) {
	if len(cfg.Cookies) == 0 || cfg.Origin == "" {
		return
	}
	if u, err := url.Parse(cfg.Origin); err == nil {
		c.Jar().SetCookies(u, cfg.Cookies)
	}
}

// originOfURL reduces rawURL to "scheme://host", or "" if it has no host.
func originOfURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// renderOpts carries a request's JavaScript-render intent down to fetchPage: whether
// to render at all, an optional wait condition, and a per-render budget override.
type renderOpts struct {
	render  bool
	wait    *js.WaitCondition
	timeout time.Duration
	// storageFor selects the origin-partitioned local/session storage for the
	// rendered page's origin (Same-Origin Policy, ADR 0015). nil for stateless
	// one-shot fetches — those get fresh per-render storage (single origin, so no
	// partitioning is needed). Resolved in processFetched with the final page origin.
	storageFor func(origin string) (local, session js.Storage)
	// markdown asks the origin for its Markdown representation on the document
	// request (ADR 0021). Only Read sets it.
	markdown bool
}

// renderOpts derives the render intent from a Request. A wait condition implies a
// render (there is nothing to wait for without running the page's JS).
func (r Request) renderOpts() renderOpts {
	ro := renderOpts{render: r.Render, timeout: r.WaitTimeout, markdown: r.negotiateMarkdown}
	if r.WaitFor != "" || r.WaitText != "" {
		ro.wait = &js.WaitCondition{Selector: r.WaitFor, Text: r.WaitText}
		ro.render = true
	}
	return ro
}

// withWaitResult returns a copy of p whose diagnostics report this call's wait,
// leaving the session's stored page (and any earlier navigation's wait) alone.
func withWaitResult(p *page.Page, met bool) *page.Page {
	np := *p
	var d page.RenderDiag
	if p.RenderDiag != nil {
		d = *p.RenderDiag
	}
	d.WaitRequested, d.WaitMet = true, met
	np.RenderDiag = &d
	return &np
}

// resolve produces the page a request targets, navigating and recording history
// when a session and URL are given.
func (b *Browser) resolve(ctx context.Context, req Request) (*page.Page, *session.Session, error) {
	if req.SessionID != "" {
		sess, err := b.sessions.GetOrCreate(req.SessionID)
		if err != nil {
			return nil, nil, err
		}
		if req.UseCurrent || req.URL == "" {
			cur := sess.Current()
			if cur == nil {
				return nil, sess, errNoCurrentPage(req.SessionID)
			}
			// A wait on the current page is a wait on its live runtime: without one
			// there is nothing running to deliver the content, so open it (as the
			// first interact would) rather than ignore the condition.
			lc := sess.Live()
			wait := req.renderOpts().wait
			if wait != nil && lc == nil && b.liveEngine != nil && cur.Kind == page.KindHTML {
				var err error
				if lc, err = b.ensureLive(ctx, sess); err != nil {
					return nil, sess, err
				}
			}
			// If a live runtime is driving this page, refresh from a fresh snapshot so
			// reads reflect interactions and background timer/fetch activity.
			if lc != nil {
				var met bool
				if wait != nil {
					var err error
					met, err = lc.Wait(ctx, *wait, req.WaitTimeout)
					if errors.Is(err, js.ErrRunaway) {
						return b.liveStopped(sess, lc), sess, nil
					}
					if err != nil {
						return nil, sess, err
					}
				}
				refreshed, err := b.refreshFromLive(ctx, sess, lc)
				if err != nil {
					return nil, sess, err
				}
				if wait != nil {
					refreshed = withWaitResult(refreshed, met)
				}
				return refreshed, sess, nil
			}
			return cur, sess, nil
		}
		ro := req.renderOpts()
		ro.storageFor = storageProviderFor(sess)
		p, err := b.fetchPage(ctx, sess.Client(), req.URL, ro)
		if err != nil {
			return nil, sess, err
		}
		sess.Visit(p)
		return p, sess, nil
	}

	if req.URL == "" {
		return nil, nil, errf(ErrBadInput, "a url is required when no session is given")
	}
	if req.Auth != nil || len(req.Headers) > 0 {
		// One-shot credentials: fetch through a throwaway client scoped to the URL's
		// origin and skip the shared URL cache (never cache a credentialed response).
		p, err := b.fetchStatelessAuthed(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		return p, nil, nil
	}
	p, err := b.fetchStateless(ctx, req.URL, req.renderOpts())
	if err != nil {
		return nil, nil, err
	}
	return p, nil, nil
}

// fetchStatelessAuthed fetches req.URL through an ephemeral client carrying the
// request's one-shot credentials, pinned to the URL's origin. It bypasses the URL
// cache so credentialed responses are never shared.
func (b *Browser) fetchStatelessAuthed(ctx context.Context, req Request) (*page.Page, error) {
	cfg := session.Config{Origin: originOfURL(req.URL), Headers: req.Headers}
	if a := req.Auth; a != nil {
		cfg.Bearer, cfg.BasicUser, cfg.BasicPass = a.Bearer, a.BasicUser, a.BasicPass
	}
	ec, err := b.newPageClient(cfg)
	if err != nil {
		return nil, err
	}
	return b.fetchPage(ctx, ec, req.URL, req.renderOpts())
}

// fetchStateless fetches via the default client, using the short-TTL URL cache.
// Rendered and non-rendered results are cached under distinct keys. A waited render
// is time-sensitive, so it bypasses the cache entirely (never served or stored).
// An expired entry whose response carried cache validators is revalidated with a
// conditional request first — a 304 reuses the parsed page for free.
func (b *Browser) fetchStateless(ctx context.Context, url string, ro renderOpts) (*page.Page, error) {
	if ro.wait != nil {
		return b.fetchPage(ctx, b.client, url, ro)
	}
	// Under --respect-robots a cached page is refused like a fresh fetch would
	// be: the request URL here (which also covers revalidation below), and on a
	// hit the URL the cached response finally came from.
	if err := b.gateURL(ctx, url); err != nil {
		return nil, err
	}
	key := cacheKeyFor(url, ro)
	if p, ok := b.cache.get(key); ok {
		if err := b.checkRobots(ctx, p.FinalURL); err != nil {
			return nil, err
		}
		return p, nil
	}
	if stale, ok := b.cache.getStale(key); ok {
		if p, ok, err := b.revalidate(ctx, key, url, stale, ro); ok {
			return p, err
		}
	}
	p, err := b.fetchPage(ctx, b.client, url, ro)
	if err != nil {
		return nil, err
	}
	b.cache.put(key, p)
	return p, nil
}

// revalidate refreshes an expired cache entry with an HTTP conditional request
// built from the stale page's validators. The bool reports whether the attempt
// was made (validators present): when true the (page, error) pair is the final
// outcome — a 304 re-dates and reuses the cached page; a full response replaces
// it. Without validators the caller performs the normal fetch.
func (b *Browser) revalidate(ctx context.Context, key, url string, stale *page.Page, ro renderOpts) (*page.Page, bool, error) {
	etag := stale.Header.Get("Etag")
	lastMod := stale.Header.Get("Last-Modified")
	if etag == "" && lastMod == "" {
		return nil, false, nil
	}
	// The stale entry's validators belong to the representation its key names, so
	// the conditional request must negotiate the same one.
	p, err := b.client.GetConditional(b.docContext(ctx, ro), url, etag, lastMod)
	if err != nil {
		// The conditional GET is a plain GET plus validator headers, so this is the
		// same failure a normal fetch would hit — report it rather than refetching.
		return nil, true, err
	}
	if p.StatusCode == http.StatusNotModified {
		b.cache.touch(key)
		slog.Debug("cache: revalidated not-modified", "url", url, "render", ro.render)
		return stale, true, nil
	}
	pp, err := b.processFetched(ctx, b.client, p, ro)
	if err != nil {
		return nil, true, err
	}
	b.cache.put(key, pp)
	return pp, true, nil
}

// cacheKey names a stateless cache entry for the default (HTML) representation;
// rendered and unrendered pages are distinct entries.
func cacheKey(url string, render bool) string {
	if render {
		return "render\x00" + url
	}
	return url
}

// cacheKeyFor is cacheKey for a navigation's full options. A Markdown-negotiated
// response is a different representation of the same URL, so it gets its own
// key: an HTML page is never served to a caller that negotiated Markdown, or the
// reverse (a cache-level Vary: Accept).
func cacheKeyFor(url string, ro renderOpts) string {
	key := cacheKey(url, ro.render)
	if ro.markdown {
		key = "markdown\x00" + key
	}
	return key
}

// fetchPage runs fetch -> parse -> [render] -> extract. When render is requested
// and a renderer is configured, the page's scripts mutate the canonical tree in
// place before extraction, so Meta/links/etc. reflect the post-script DOM.
//
// Every caller is an agent-directed navigation (a page tool's fetch, a click, a
// map crawl step), so this is the main robots.txt gate under --respect-robots:
// the URL is checked before the request and each redirect hop before it is
// followed. Only the document request carries the check — the render's
// subrequests run under the plain ctx.
func (b *Browser) fetchPage(ctx context.Context, client *fetch.Client, url string, ro renderOpts) (*page.Page, error) {
	if err := b.gateURL(ctx, url); err != nil {
		return nil, err
	}
	p, err := client.Get(b.docContext(ctx, ro), url)
	if err != nil {
		return nil, err
	}
	return b.processFetched(ctx, client, p, ro)
}

// processFetched runs the post-fetch stages over an already-fetched page:
// classify -> parse -> [render] -> extract. Shared by fetchPage and Submit (a
// form response is a fetched page too).
func (b *Browser) processFetched(ctx context.Context, client *fetch.Client, p *page.Page, ro renderOpts) (*page.Page, error) {
	p.Kind = classify(p.ContentType, p.Raw)
	if p.Kind != page.KindHTML {
		// Non-HTML: skip HTML parse/extract (Doc stays nil). Conversion to Markdown
		// happens lazily in Read, mirroring reduce/emit.
		deriveNonHTMLMeta(p)
		return p, nil
	}
	t0 := time.Now()
	if err := dom.Parse(p); err != nil {
		return nil, err
	}
	parseDur := time.Since(t0)
	var renderDur time.Duration
	if ro.render && b.renderer != nil {
		var diag js.RenderResult
		// Size the server-rendered document before its scripts run, so a render
		// that destroys it can be told from one that builds it (ADR 0023).
		textBefore := b.measureForCollapse(p)
		// Origin-partition session storage by the final page origin (SOP, ADR 0015).
		var localStore, sessStore js.Storage
		if ro.storageFor != nil {
			localStore, sessStore = ro.storageFor(originKey(renderPageURL(p)))
		}
		env := js.Env{Cookies: cookieAdapter{jar: client.Jar()}, Storage: localStore, SessionStorage: sessStore, Diag: &diag, Wait: ro.wait, Timeout: ro.timeout, AllowCrossOrigin: b.jsAllowCrossOrigin, DisableSRI: b.jsDisableSRI, DisableCSP: b.jsDisableCSP, ResponseHeaders: p.Header, ClockStart: b.pageClock}
		if b.jsNetwork {
			env.Transport = b.newRenderTransport(client, ro.timeout)
		}
		// Best-effort: a render failure other than cancellation keeps whatever the
		// scripts produced rather than failing the whole fetch.
		// The engine gets the page URL (it seeds location, so SPA routers see the
		// deep link); the engine reads <base href> from the DOM itself for
		// relative-URL resolution — dom.BaseURL would conflate the two.
		if err := b.renderer.Render(ctx, p.Doc, renderPageURL(p), env); err != nil && ctx.Err() != nil {
			return nil, err
		}
		p.Rendered = true
		applyRenderDiag(p, diag, pageURL(p))
		// The budget guard is browser-side, so the js layer counts its denials only
		// as generic failures; recover the precise count from the transport.
		if gt, ok := env.Transport.(*guardedTransport); ok && p.RenderDiag != nil {
			p.RenderDiag.NetDenied = gt.Denied()
		}
		renderDur = p.RenderDiag.TotalDur
		b.guardRenderCollapse(p, textBefore)
	} else {
		// No JS: flatten declarative Shadow DOM (<template shadowrootmode>) into composed
		// light content so SSR web components render and their links/forms/headings are
		// harvested correctly. Under --js the imperative attachShadow path owns shadow
		// composition, so this runs only here.
		dom.ComposeDeclarativeShadow(p.Doc)
	}
	t1 := time.Now()
	if err := dom.Extract(p); err != nil {
		return nil, err
	}
	slog.Debug("page: stage timings", "url", pageURL(p),
		"parse", parseDur, "render", renderDur, "extract", time.Since(t1))
	return p, nil
}

// pageURL is the page's best-known URL for logging.
func pageURL(p *page.Page) string {
	if p.FinalURL != nil {
		return p.FinalURL.String()
	}
	if p.RequestURL != nil {
		return p.RequestURL.String()
	}
	return ""
}

// renderPageURL is the page's best-known URL for the JS engine's location.
func renderPageURL(p *page.Page) *url.URL {
	if p.FinalURL != nil {
		return p.FinalURL
	}
	return p.RequestURL
}

// originKey is the storage-partition key for a document: its origin
// "scheme://host[:port]", lowercased (Same-Origin Policy, ADR 0015). A nil or
// non-web URL yields "null" so those share one opaque-origin bag.
func originKey(u *url.URL) string {
	if u == nil || u.Scheme == "" || u.Host == "" {
		return "null"
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// storageProviderFor returns a renderOpts.storageFor closure that resolves a
// session's origin-partitioned local/session storage for a document origin.
func storageProviderFor(sess *session.Session) func(string) (js.Storage, js.Storage) {
	return func(origin string) (js.Storage, js.Storage) {
		return sess.Storage(origin), sess.SessionStorage(origin)
	}
}

// applyRenderDiag records JS render diagnostics on the page and logs them at debug,
// so a framework that failed to render (uncaught error, unknown framework) is
// observable without changing the read output.
func applyRenderDiag(p *page.Page, diag js.RenderResult, url string) {
	p.RenderDiag = &page.RenderDiag{
		Framework:           diag.Framework,
		Errors:              diag.Errors,
		Upgrades:            diag.Upgrades,
		WaitRequested:       diag.WaitRequested,
		WaitMet:             diag.WaitMet,
		PendingNavigation:   diag.PendingNavigation,
		NetRequests:         diag.NetRequests,
		NetFailed:           diag.NetFailed,
		NetBytes:            diag.NetBytes,
		NetPending:          diag.NetPending,
		DeadlineHit:         diag.DeadlineHit,
		DOMBusy:             diag.DOMBusy,
		TimersPending:       diag.TimersPending,
		SettledIdle:         diag.SettledIdle,
		TasksHeld:           diag.TasksHeld,
		TimersFastForwarded: diag.TimersFastForwarded,
		RequestsTruncated:   diag.RequestsTruncated,
		ConsoleTruncated:    diag.ConsoleTruncated,
		SetupDur:            diag.SetupDur,
		ExecDur:             diag.ExecDur,
		SettleDur:           diag.SettleDur,
		TotalDur:            diag.TotalDur,
	}
	p.RenderDiag.Requests = make([]page.NetRequest, len(diag.Requests))
	for i, r := range diag.Requests {
		p.RenderDiag.Requests[i] = page.NetRequest{
			Method: r.Method, URL: r.URL, Status: r.Status, Failed: r.Failed, Err: r.Err, Type: r.Kind,
		}
	}
	p.RenderDiag.Dialogs, p.RenderDiag.DialogsTruncated = pageDialogs(diag.Dialogs), diag.DialogsDropped
	p.RenderDiag.Console = make([]page.ConsoleMessage, len(diag.Console))
	for i, m := range diag.Console {
		p.RenderDiag.Console[i] = page.ConsoleMessage{Level: m.Level, Text: m.Text}
	}
	slog.Debug("js: render diagnostics",
		"url", url, "framework", diag.Framework,
		"upgrades", diag.Upgrades, "errors", len(diag.Errors),
		"net_requests", diag.NetRequests, "net_pending", diag.NetPending,
		"deadline_hit", diag.DeadlineHit, "settled_idle", diag.SettledIdle,
		"setup", diag.SetupDur, "exec", diag.ExecDur,
		"settle", diag.SettleDur, "total", diag.TotalDur)
	for _, e := range diag.Errors {
		slog.Debug("js: uncaught script error", "url", url, "err", e)
	}
}

// deriveNonHTMLMeta sets a minimal Meta.Title for a non-HTML page — the URL's last
// path segment — so browse/read show a sensible name without parsing HTML.
func deriveNonHTMLMeta(p *page.Page) {
	if p.Meta.Title != "" {
		return
	}
	u := p.FinalURL
	if u == nil {
		u = p.RequestURL
	}
	if u == nil {
		return
	}
	name := path.Base(u.Path)
	if name == "" || name == "/" || name == "." {
		name = u.Host
	}
	// A Markdown document names itself; prefer that over the URL filename.
	if p.Kind == page.KindMarkdown {
		if t := content.MarkdownTitle(p.Raw); t != "" {
			name = t
		}
	}
	p.Meta.Title = name
}

// ReadResult is the paginated Markdown rendering of a page.
type ReadResult struct {
	Markdown   string `json:"-"`
	Mode       string `json:"mode"`
	Page       int    `json:"page"`
	TotalPages int    `json:"total_pages"`
	// TotalTokens estimates the whole document across every page, set when the
	// content is paginated, so the caller can see how much lies beyond this page
	// before deciding to follow the cursor.
	TotalTokens int    `json:"total_tokens,omitempty"`
	NextCursor  string `json:"next_cursor,omitempty"`
	Truncated   bool   `json:"truncated"`
	ContentType string `json:"content_type,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Bytes       int    `json:"bytes,omitempty"`

	// ArticleFallback is true when mode=article was requested but the page did not
	// yield one, so a wider reduction was returned instead. Mode then reports what
	// that was — "main" (the page's main landmark) or "full" (the whole reduced
	// page) — and ArticleFallbackReason why: "no_article" (readability found no
	// article body) or "partial_article" (it found one holding only a small part
	// of the page's content: a hub, listing or index). The agent asked for an
	// article and didn't get one.
	ArticleFallback       bool   `json:"article_fallback,omitempty"`
	ArticleFallbackReason string `json:"article_fallback_reason,omitempty"`
	// ArticleCoverage is set when mode=article returned a real article that
	// nevertheless holds only part of the page's main content: the share it holds
	// (under 0.85). The rest did not look like part of the article — a second
	// section, an index, briefs beside the lead — and mode=full returns it. Absent
	// when the article is essentially the page, and on any fallback.
	ArticleCoverage float64 `json:"article_coverage,omitempty"`
	// CollapsedSections counts the collapsed disclosures in the whole reduced
	// content (every page of it): accordion headers marked "▸ " whose panel the
	// page has closed, so only the label is here. interact on the control (from
	// controls, filtered by the label text) opens one.
	CollapsedSections int `json:"collapsed_sections,omitempty"`

	// WaitMet is set only when the request carried a wait_for/wait_text gate: true if
	// the condition appeared before the render returned, false if it never did (the
	// content the agent asked for is likely missing). PendingNavigation is a URL the
	// page's JS asked to navigate to but that the render did not follow.
	WaitMet           *bool  `json:"wait_met,omitempty"`
	PendingNavigation string `json:"pending_navigation,omitempty"`

	// Framework/JSErrors surface JavaScript render diagnostics: the SPA framework
	// detected (if any) and up to maxJSErrors uncaught script errors. A page that
	// failed to hydrate is visible here rather than silently thin.
	Framework string   `json:"framework,omitempty"`
	JSErrors  []string `json:"js_errors,omitempty"`
	// Dialogs are the alert/confirm/prompt calls the page made while it loaded,
	// in order (confirm was accepted, prompt dismissed);
	// DialogsTruncated counts the calls past the cap.
	Dialogs          []page.Dialog `json:"dialogs,omitempty"`
	DialogsTruncated int           `json:"dialogs_truncated,omitempty"`

	// Render saturation: whether the snapshot was taken while the page was still
	// working. NetPending > 0 means requests were still in flight; RenderBudgetHit
	// with DOMBusy means the JS budget elapsed while the page was still rendering —
	// either way the content may be incomplete and a larger wait_timeout (or a
	// wait_for gate) would capture more. NetDenied > 0 means the page wanted more
	// network than the per-render download budget (--js-max-bytes) allowed.
	NetRequests     int   `json:"net_requests,omitempty"`
	NetFailed       int   `json:"net_failed,omitempty"`
	NetBytes        int64 `json:"net_bytes,omitempty"`
	NetPending      int   `json:"net_pending,omitempty"`
	NetDenied       int   `json:"net_denied,omitempty"`
	RenderBudgetHit bool  `json:"render_budget_hit,omitempty"`
	DOMBusy         bool  `json:"dom_busy,omitempty"`
	TimersPending   int   `json:"timers_pending,omitempty"`

	// RenderDiscarded is true when the page's JavaScript ran but left almost none
	// of a substantial server-rendered page (a hydration crash, an error or
	// consent shell), so its DOM was discarded and this content comes from the
	// server's HTML, as with render=false (ADR 0023). The other render
	// diagnostics still describe the render that ran.
	RenderDiscarded bool `json:"render_discarded,omitempty"`

	// RenderTiming is where the JavaScript render's wall clock went. It is for
	// harnesses and benchmarks (the corpus latency breakdown); it is never part
	// of tool output. Nil when no render ran for this read.
	RenderTiming *RenderTiming `json:"-"`

	// ImageBytes/ImageMIME carry the raw image for the MCP layer to base64-encode,
	// set only when the page is an image and the request asked for include_bytes.
	// Kept out of the JSON structured output (the bytes go over MCP as ImageContent).
	ImageBytes []byte `json:"-"`
	ImageMIME  string `json:"-"`
}

// Read resolves req's page, reduces it (mode "article" — main content, the
// default — or "full" — the whole page), renders Markdown, and returns the chunk
// addressed by cursor within maxTokens. reduce/emit run on a copy so shared
// (cached or session) pages are never mutated.
func (b *Browser) Read(ctx context.Context, req Request, mode string, maxTokens int, cursor string) (*ReadResult, error) {
	if (req.WaitFor != "" || req.WaitText != "") && b.renderer == nil {
		return nil, errf(ErrJSRequired, "wait_for/wait_text require JavaScript, which this server was started without (--disable-js)")
	}
	// Reject unknown enum values before fetching anything: a silent fallback to
	// the default would hand the agent the wrong output with no signal that its
	// arguments were bad. The crossed-wire values get a redirecting hint.
	format := strings.ToLower(strings.TrimSpace(req.Format))
	switch format {
	case "", "markdown", "raw_html", "text":
	case "article", "full":
		return nil, errf(ErrBadInput, "invalid format %q: article/full select the reduction mode — pass mode=%q instead (format selects markdown, raw_html, or text)", req.Format, format)
	default:
		return nil, errf(ErrBadInput, "invalid format %q (valid: markdown, raw_html, text)", req.Format)
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "", "article", "full":
	case "markdown", "raw_html", "text":
		return nil, errf(ErrBadInput, "invalid mode %q: markdown/raw_html/text select the output format — pass format=%q instead (mode selects article or full)", mode, mode)
	default:
		return nil, errf(ErrBadInput, "invalid mode %q (valid: article, full)", mode)
	}
	req.negotiateMarkdown = b.negotiatesMarkdown(req, format)
	t0 := time.Now()
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := checkCurrentRepresentation(req, format, p); err != nil {
		return nil, err
	}
	resolveDur := time.Since(t0)
	var reduceDur, emitDur time.Duration

	// The markdown memo rides the stateless page cache: same lifetime, same
	// invalidation. Session pages (mutable via interact), waited renders, and
	// credentialed one-shots never touch that cache, so they get a nil memo and
	// today's compute-every-time path.
	var memo *pageMemo
	if req.SessionID == "" && req.URL != "" && req.Auth == nil && len(req.Headers) == 0 {
		if ro := req.renderOpts(); ro.wait == nil {
			memo = b.cache.memoFor(cacheKeyFor(req.URL, ro), p)
		}
	}

	articleFallback, fallbackReason := false, ""
	coverage := 0.0
	collapsed := 0
	pc := *p
	switch format {
	case "raw_html", "text":
		// Escape hatch past semantic reduction. Binary bodies have no text/DOM to
		// surface, so refuse them (the caller can use include_bytes instead).
		switch pc.Kind {
		case page.KindImage, page.KindPDF, page.KindBinary:
			return nil, errf(ErrBadInput, "format %q unavailable for %s content", format, kindString(pc.Kind))
		}
		var out string
		if format == "raw_html" {
			out, err = b.rawHTML(&pc, req.Selector)
		} else {
			out = b.rawText(&pc)
		}
		if err != nil {
			return nil, err
		}
		pc.Markdown, mode = out, format
	default:
		mkey := memoKey{mode: "article", safeOutput: b.safeOutput}
		if mode == "full" {
			mkey.mode = "full"
		}
		if v, ok := memo.lookup(mkey); ok {
			// Repeat read or pagination cursor page within the cache TTL: the
			// reduced+emitted Markdown is already known for this exact page.
			pc.Markdown, mode, articleFallback, fallbackReason = v.markdown, v.mode, v.articleFallback, v.fallbackReason
			coverage, collapsed = v.coverage, v.collapsed
		} else {
			switch pc.Kind {
			case "", page.KindHTML:
				tr := time.Now()
				switch mode {
				case "full":
					mode, err = "full", reduce.Full(&pc, b.safeOutput)
				default:
					mode, err = "article", reduce.Article(&pc, b.safeOutput)
				}
				if err != nil {
					return nil, fmt.Errorf("reduce: %w", err)
				}
				reduceDur = time.Since(tr)
				// Report what actually ran: an article request that fell back to the
				// main region or the full reduction (no article, or only a fragment of a
				// hub page) says so, since pretending otherwise misleads the agent.
				if mode == "article" && pc.Article != nil && pc.Article.Fallback != "" {
					mode, articleFallback, fallbackReason = pc.Article.Source, true, pc.Article.Fallback
				}
				if mode == "article" && pc.Article != nil {
					coverage = pc.Article.Coverage
				}
				if pc.Article != nil {
					collapsed = pc.Article.Collapsed
				}
				te := time.Now()
				if err := emit.Markdown(&pc); err != nil {
					return nil, fmt.Errorf("emit: %w", err)
				}
				emitDur = time.Since(te)
			default:
				// Non-HTML: convert to Markdown in place (lazily, on the copy) and report
				// the kind as the mode so the caller sees what happened.
				if err := content.Render(ctx, &pc); err != nil {
					return nil, fmt.Errorf("convert: %w", err)
				}
				mode = string(pc.Kind)
			}
			// Neutralize auto-rendering image-beacon exfiltration in emitted Markdown.
			if b.safeOutput {
				pc.Markdown = emit.DefangImages(pc.Markdown)
			}
			memo.store(mkey, memoVal{markdown: pc.Markdown, mode: mode, articleFallback: articleFallback, fallbackReason: fallbackReason, coverage: coverage, collapsed: collapsed})
		}
	}

	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}
	if maxTokens > MaxReadTokens {
		maxTokens = MaxReadTokens
	}
	tp := time.Now()
	chunks := tokens.Paginate(pc.Markdown, maxTokens)
	fp := tokens.Fingerprint(pc.Markdown)
	idx, err := tokens.DecodeCursor(cursor, fp)
	if err != nil {
		if errors.Is(err, tokens.ErrStaleCursor) {
			return nil, err // Classify maps it to cursor_expired with guidance
		}
		return nil, errf(ErrBadInput, "%v", err)
	}
	if idx >= len(chunks) {
		idx = len(chunks) - 1
	}

	res := &ReadResult{
		Markdown:              chunks[idx],
		Mode:                  mode,
		ArticleFallback:       articleFallback,
		ArticleFallbackReason: fallbackReason,
		ArticleCoverage:       coverage,
		CollapsedSections:     collapsed,
		Page:                  idx + 1,
		TotalPages:            len(chunks),
		ContentType:           pc.ContentType,
		Kind:                  kindString(pc.Kind),
		Bytes:                 len(pc.Raw),
	}
	if idx+1 < len(chunks) {
		res.NextCursor = tokens.EncodeCursor(idx+1, fp)
		res.Truncated = true
	}
	if len(chunks) > 1 {
		res.TotalTokens = tokens.Estimate(pc.Markdown)
	}
	if d := pc.RenderDiag; d != nil {
		if d.WaitRequested {
			wm := d.WaitMet
			res.WaitMet = &wm
		}
		res.PendingNavigation = d.PendingNavigation
		res.Framework = d.Framework
		res.JSErrors = capErrors(d.Errors)
		res.Dialogs, res.DialogsTruncated = d.Dialogs, d.DialogsTruncated
		res.NetRequests = d.NetRequests
		res.NetFailed = d.NetFailed
		res.NetBytes = d.NetBytes
		res.NetPending = d.NetPending
		res.NetDenied = d.NetDenied
		res.RenderBudgetHit = d.DeadlineHit
		res.DOMBusy = d.DOMBusy
		res.TimersPending = d.TimersPending
		res.RenderDiscarded = d.Discarded
		if d.TotalDur > 0 {
			res.RenderTiming = &RenderTiming{Setup: d.SetupDur, Exec: d.ExecDur, Settle: d.SettleDur, Total: d.TotalDur,
				SettledIdle: d.SettledIdle, TasksHeld: d.TasksHeld, TimersFastForwarded: d.TimersFastForwarded}
		}
	}
	if req.IncludeBytes && pc.Kind == page.KindImage {
		res.ImageBytes = pc.Raw
		res.ImageMIME = pc.ContentType
	}
	slog.Debug("read: stage timings", "url", pageURL(p), "mode", mode,
		"resolve", resolveDur, "reduce", reduceDur, "emit", emitDur,
		"paginate", time.Since(tp), "total", time.Since(t0))
	return res, nil
}

// capErrors bounds a JS-error list for tool output: at most maxJSErrors entries,
// each truncated to maxJSErrorLen runes.
func capErrors(errs []string) []string {
	if len(errs) == 0 {
		return nil
	}
	out := make([]string, 0, maxJSErrors)
	for _, e := range errs {
		if len(out) == maxJSErrors {
			out = append(out, fmt.Sprintf("… (%d more)", len(errs)-maxJSErrors))
			break
		}
		if r := []rune(e); len(r) > maxJSErrorLen {
			e = string(r[:maxJSErrorLen]) + "…"
		}
		out = append(out, e)
	}
	return out
}

// kindString reports a page's Kind for the wire, mapping the "" zero value (an
// internally-built or HTML page) to "html".
func kindString(k page.Kind) string {
	if k == "" {
		return string(page.KindHTML)
	}
	return string(k)
}

// rawHTML returns the page's HTML source for Read's raw_html format. With a
// selector, only the matching subtrees are serialized. Otherwise, when JavaScript
// ran (a --js render or a live session snapshot) the post-JS DOM is serialized;
// with no JS the exact fetched bytes are returned (best fidelity for SSR-embedded
// JSON). All paths are read-only and leave relative URLs untouched (raw source).
func (b *Browser) rawHTML(pc *page.Page, selector string) (string, error) {
	if s := strings.TrimSpace(selector); s != "" {
		if pc.Doc == nil {
			return "", errf(ErrBadInput, "selector requires an HTML page (got %s)", kindString(pc.Kind))
		}
		out, n, err := dom.RenderSelector(pc.Doc, s)
		if err != nil {
			return "", errf(ErrBadInput, "%v", err)
		}
		if n == 0 {
			return "", errf(ErrBadInput, "selector %q matched no elements", s)
		}
		return out, nil
	}
	if pc.Rendered && pc.Doc != nil {
		return dom.Render(pc.Doc)
	}
	return string(pc.Raw), nil
}

// rawText returns the page's visible plain text for Read's text format, or the
// raw body when there is no DOM (json/feed/text bodies are already plain UTF-8).
func (b *Browser) rawText(pc *page.Page) string {
	if pc.Doc != nil {
		return dom.Text(pc.Doc, b.safeOutput)
	}
	return string(pc.Raw)
}

// Counts summarizes the structural elements found on a page.
type Counts struct {
	Links    int `json:"links"`
	Forms    int `json:"forms"`
	Images   int `json:"images"`
	Headings int `json:"headings"`
	Controls int `json:"controls"`
	// FormlessFields counts fields outside any form (listed by the forms tool).
	FormlessFields int `json:"formless_fields,omitempty"`
}

// PageMetadata groups a page's head metadata into a token-compact object for the
// browse result. Every field is best-effort and omitted when absent; the whole
// object is omitted when the page carries none.
type PageMetadata struct {
	Canonical   string `json:"canonical,omitempty"`
	Image       string `json:"image,omitempty"`
	Author      string `json:"author,omitempty"`
	Published   string `json:"published,omitempty"`
	Modified    string `json:"modified,omitempty"`
	Favicon     string `json:"favicon,omitempty"`
	ThemeColor  string `json:"theme_color,omitempty"`
	TwitterCard string `json:"twitter_card,omitempty"`
	TwitterSite string `json:"twitter_site,omitempty"`
}

// BrowseResult is a cheap orientation summary of a page.
type BrowseResult struct {
	FinalURL    string            `json:"final_url"`
	Status      int               `json:"status"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	SiteName    string            `json:"site_name,omitempty"`
	Lang        string            `json:"lang,omitempty"`
	Metadata    *PageMetadata     `json:"metadata,omitempty"`
	Counts      Counts            `json:"counts"`
	Regions     []page.Region     `json:"regions,omitempty"`     // semantic landmark map + by-region counts
	Collections []page.Collection `json:"collections,omitempty"` // detected repeating record-sets + extract schemas
	Excerpt     string            `json:"excerpt,omitempty"`
	Outline     string            `json:"outline,omitempty"`  // indented-text TOC (back-compat)
	Headings    []page.Heading    `json:"headings,omitempty"` // structured TOC: level/text/id (deep-linkable)
	ContentType string            `json:"content_type,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Bytes       int               `json:"bytes,omitempty"`

	// Agent-facing site hints (populated by Browse when site hints are enabled).
	LLMsTxt bool        `json:"llms_txt,omitempty"`
	Robots  *RobotsHint `json:"robots,omitempty"`

	// Framework/JSErrors surface JavaScript render diagnostics when the page was
	// rendered (browse/click/submit with render=true) — same contract as read.
	Framework string   `json:"framework,omitempty"`
	JSErrors  []string `json:"js_errors,omitempty"`
	// Dialogs/DialogsTruncated: alert/confirm/prompt calls while the page
	// loaded — same contract as read.
	Dialogs          []page.Dialog `json:"dialogs,omitempty"`
	DialogsTruncated int           `json:"dialogs_truncated,omitempty"`
	// RenderDiscarded: the JavaScript render lost the server-rendered content, so
	// this summary describes the server's HTML (ADR 0023) — same contract as read.
	RenderDiscarded bool `json:"render_discarded,omitempty"`
}

// summarize builds a BrowseResult from a page.
func summarize(p *page.Page) *BrowseResult {
	excerpt := p.Meta.Description
	if excerpt == "" && p.Doc != nil {
		excerpt = dom.FirstParagraph(p.Doc)
	}
	final := ""
	if p.FinalURL != nil {
		final = p.FinalURL.String()
	}
	res := &BrowseResult{
		FinalURL:    final,
		Status:      p.StatusCode,
		Title:       p.Meta.Title,
		Description: p.Meta.Description,
		SiteName:    p.Meta.SiteName,
		Lang:        p.Meta.Lang,
		Counts: Counts{
			Links:          len(p.Meta.Links),
			Forms:          len(p.Meta.Forms),
			Images:         len(p.Meta.Images),
			Headings:       len(p.Meta.Headings),
			Controls:       len(p.Meta.Controls),
			FormlessFields: len(p.Meta.FormlessFields),
		},
		Excerpt:     excerpt,
		Outline:     truncateOutline(emit.Outline(p)),
		ContentType: p.ContentType,
		Kind:        kindString(p.Kind),
		Bytes:       len(p.Raw),
	}
	res.Metadata = pageMetadata(p)
	res.Regions = capRegions(p.Meta.Regions)
	res.Collections = capCollections(p.Meta.Collections)
	res.Headings = capHeadings(p.Meta.Headings)
	if d := p.RenderDiag; d != nil {
		res.Framework = d.Framework
		res.JSErrors = capErrors(d.Errors)
		res.Dialogs, res.DialogsTruncated = d.Dialogs, d.DialogsTruncated
		res.RenderDiscarded = d.Discarded
	}
	return res
}

// pageDialogs maps the engine's dialog records onto the page model.
func pageDialogs(ds []js.Dialog) []page.Dialog {
	if len(ds) == 0 {
		return nil
	}
	out := make([]page.Dialog, len(ds))
	for i, d := range ds {
		out[i] = page.Dialog{Type: d.Type, Message: d.Message, Accepted: d.Accepted, Response: d.Response}
		if d.Type == "prompt" {
			def := d.Default
			out[i].Default = &def
		}
	}
	return out
}

// maxRegionsOut / maxHeadingsOut bound the structured orientation lists so a
// pathological page can't turn the cheap browse tool into a token bomb.
const (
	maxRegionsOut     = 64
	maxHeadingsOut    = 200
	maxCollectionsOut = 4
)

// pageMetadata groups the page's head metadata, returning nil when the page
// carries none (so the whole object is omitted from browse output).
func pageMetadata(p *page.Page) *PageMetadata {
	m := &PageMetadata{
		Canonical:   p.Meta.Canonical,
		Image:       p.Meta.Image,
		Author:      p.Meta.Author,
		Published:   p.Meta.Published,
		Modified:    p.Meta.Modified,
		Favicon:     p.Meta.Favicon,
		ThemeColor:  p.Meta.ThemeColor,
		TwitterCard: p.Meta.TwitterCard,
		TwitterSite: p.Meta.TwitterSite,
	}
	if *m == (PageMetadata{}) {
		return nil
	}
	return m
}

func capRegions(r []page.Region) []page.Region {
	if len(r) > maxRegionsOut {
		return r[:maxRegionsOut]
	}
	return r
}

func capHeadings(h []page.Heading) []page.Heading {
	if len(h) > maxHeadingsOut {
		return h[:maxHeadingsOut]
	}
	return h
}

func capCollections(c []page.Collection) []page.Collection {
	if len(c) > maxCollectionsOut {
		return c[:maxCollectionsOut]
	}
	return c
}

// maxOutlineBytes bounds a browse outline — a pathological page with thousands
// of headings must not turn the "cheap orientation" tool into a token bomb.
const maxOutlineBytes = 8 << 10

func truncateOutline(outline string) string {
	if len(outline) <= maxOutlineBytes {
		return outline
	}
	cut := strings.LastIndexByte(outline[:maxOutlineBytes], '\n')
	if cut <= 0 {
		cut = maxOutlineBytes
	}
	return outline[:cut] + "\n… (outline truncated)"
}

// Browse returns a cheap orientation summary of req's page. When site hints are
// enabled, it also folds in llms.txt/robots.txt presence (host-cached, so only
// the first browse of a host pays the origin-root probe).
func (b *Browser) Browse(ctx context.Context, req Request) (*BrowseResult, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: browse: %w", err)
	}
	res := summarize(p)
	if b.siteHints {
		res.LLMsTxt, res.Robots = b.siteHint(ctx, p.FinalURL)
	}
	return res, nil
}

// Links returns req's links, optionally filtered by a case-insensitive substring
// (matched against text or href) and/or restricted to internal links.
func (b *Browser) Links(ctx context.Context, req Request, filter string, internalOnly bool) ([]page.Link, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: links: %w", err)
	}
	f := strings.ToLower(strings.TrimSpace(filter))
	out := make([]page.Link, 0, len(p.Meta.Links))
	for _, l := range p.Meta.Links {
		if internalOnly && !l.Internal {
			continue
		}
		if f != "" &&
			!strings.Contains(strings.ToLower(l.Text), f) &&
			!strings.Contains(strings.ToLower(l.Href), f) {
			continue
		}
		out = append(out, l)
	}
	return out, nil
}

// Forms returns req's forms and their fields.
func (b *Browser) Forms(ctx context.Context, req Request) ([]page.Form, error) {
	forms, _, err := b.FormsAndFields(ctx, req)
	return forms, err
}

// FormsAndFields returns req's forms and the fields no form owns. A formless
// field can be filled through interact by its selector but not submitted with
// submit_form, which needs a real form.
func (b *Browser) FormsAndFields(ctx context.Context, req Request) ([]page.Form, []page.Field, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, nil, fmt.Errorf("browser: forms: %w", err)
	}
	return p.Meta.Forms, p.Meta.FormlessFields, nil
}

// Controls returns req's non-anchor interactive controls (buttons, role=button,
// onclick/tabindex elements, submit/reset inputs, tabs, summaries), each with a
// stable CSS selector the interact tool accepts.
func (b *Browser) Controls(ctx context.Context, req Request) ([]page.Control, error) {
	return b.FilterControls(ctx, req, ControlFilter{})
}

// ControlFilter narrows a controls listing; every set field must match, and the
// zero value matches every control.
type ControlFilter struct {
	Text string // case-insensitive substring of the accessible name
	Role string // ARIA role: the role attribute, else the native element's (button, tab)
	Kind string // one of page.ControlKinds
}

// FilterControls returns req's controls that match f, in document order. An
// unknown kind is a bad-input error rather than an empty list, so a typo is not
// mistaken for "no such control".
func (b *Browser) FilterControls(ctx context.Context, req Request, f ControlFilter) ([]page.Control, error) {
	kind := strings.ToLower(strings.TrimSpace(f.Kind))
	if kind != "" && !slices.Contains(page.ControlKinds, kind) {
		return nil, errf(ErrBadInput, "controls: unknown kind %q; valid: %s", f.Kind, strings.Join(page.ControlKinds, ", "))
	}
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: controls: %w", err)
	}
	text := strings.ToLower(strings.Join(strings.Fields(f.Text), " "))
	role := strings.ToLower(strings.TrimSpace(f.Role))
	if text == "" && role == "" && kind == "" {
		return p.Meta.Controls, nil
	}
	var out []page.Control
	for _, c := range p.Meta.Controls {
		if kind != "" && c.Kind != kind {
			continue
		}
		if role != "" && controlRole(c) != role {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(c.Text), text) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// controlRole is the ARIA role a control exposes: its role attribute's first
// token (an explicit role wins over the element's), else the implicit role of a
// native button or a tab-kind element.
func controlRole(c page.Control) string {
	if r := strings.Fields(c.Role); len(r) > 0 {
		return strings.ToLower(r[0])
	}
	switch c.Kind {
	case "button", "submit", "reset", "role-button":
		return "button"
	case "tab":
		return "tab"
	}
	return ""
}

// Requests returns the subrequests the page's JavaScript made during its render —
// the escape hatch for finding a page's underlying data API (render once, see what
// it fetched, read that endpoint directly). Empty when the page ran no JS.
func (b *Browser) Requests(ctx context.Context, req Request) ([]page.NetRequest, bool, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, false, fmt.Errorf("browser: requests: %w", err)
	}
	if p.RenderDiag == nil {
		return nil, false, nil
	}
	return p.RenderDiag.Requests, p.RenderDiag.RequestsTruncated, nil
}

// RequestFilter narrows the requests tool's list; the zero value keeps every
// request. Types are resource kinds (page.NetRequest.Type); URLContains is a
// case-insensitive substring of the URL; StatusMin/StatusMax bound the HTTP
// status inclusively (0: unbounded), so a request that got no response (status
// 0) passes only without StatusMin; FailedOnly keeps requests that got no
// response at all (a network error, or one the engine refused).
type RequestFilter struct {
	Types       []string
	URLContains string
	StatusMin   int
	StatusMax   int
	FailedOnly  bool
}

// FilterRequests applies f to reqs, keeping their order. A malformed filter is
// ErrBadInput.
func FilterRequests(reqs []page.NetRequest, f RequestFilter) ([]page.NetRequest, error) {
	for _, v := range []struct {
		name string
		n    int
	}{{"status_min", f.StatusMin}, {"status_max", f.StatusMax}} {
		if v.n < 0 || v.n > 999 {
			return nil, errf(ErrBadInput, "%s must be an HTTP status (100-999), got %d", v.name, v.n)
		}
	}
	if f.StatusMax > 0 && f.StatusMin > f.StatusMax {
		return nil, errf(ErrBadInput, "status_min (%d) is above status_max (%d)", f.StatusMin, f.StatusMax)
	}
	types := map[string]bool{}
	for _, t := range f.Types {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			types[t] = true
		}
	}
	sub := strings.ToLower(f.URLContains)
	out := make([]page.NetRequest, 0, len(reqs))
	for _, r := range reqs {
		switch {
		case len(types) > 0 && !types[r.Type],
			sub != "" && !strings.Contains(strings.ToLower(r.URL), sub),
			f.StatusMin > 0 && r.Status < f.StatusMin,
			f.StatusMax > 0 && (r.Status == 0 || r.Status > f.StatusMax),
			f.FailedOnly && !r.Failed:
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// Console returns the page's captured console.* output from its render (all
// levels), for debugging why a page rendered as it did. Empty when no JS ran.
func (b *Browser) Console(ctx context.Context, req Request) ([]page.ConsoleMessage, bool, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, false, fmt.Errorf("browser: console: %w", err)
	}
	if p.RenderDiag == nil {
		return nil, false, nil
	}
	return p.RenderDiag.Console, p.RenderDiag.ConsoleTruncated, nil
}

// DataCounts reports how many items of each structured-data kind were found.
type DataCounts struct {
	JSONLD    int `json:"jsonld"`
	Tables    int `json:"tables"`
	Microdata int `json:"microdata"`
}

// DataResult is the structured data extracted from a page by the data tool.
type DataResult struct {
	Kind      string               `json:"kind"`
	JSONLD    []any                `json:"jsonld,omitempty"`
	Tables    []page.Table         `json:"tables,omitempty"`
	Microdata []page.MicrodataItem `json:"microdata,omitempty"`
	Counts    DataCounts           `json:"counts"`
}

// Data extracts machine-readable structured data from req's page: JSON-LD, HTML
// data tables, and/or microdata, selected by kind (jsonld|tables|microdata|all,
// default all). HTML pages only — the extraction is read-only over p.Doc.
func (b *Browser) Data(ctx context.Context, req Request, kind string) (*DataResult, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: data: %w", err)
	}
	if p.Doc == nil {
		return nil, fmt.Errorf("browser: data: structured extraction requires an HTML page (got %s)", kindString(p.Kind))
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "all"
	}
	base := dom.BaseURL(p)
	res := &DataResult{Kind: kind}
	switch kind {
	case "jsonld":
		res.JSONLD = dom.JSONLD(p.Doc)
	case "tables":
		res.Tables = dom.Tables(p.Doc)
	case "microdata":
		res.Microdata = dom.Microdata(p.Doc, base)
	case "all":
		res.JSONLD = dom.JSONLD(p.Doc)
		res.Tables = dom.Tables(p.Doc)
		res.Microdata = dom.Microdata(p.Doc, base)
	default:
		return nil, fmt.Errorf("browser: data: unknown kind %q (want jsonld|tables|microdata|all)", kind)
	}
	res.Counts = DataCounts{JSONLD: len(res.JSONLD), Tables: len(res.Tables), Microdata: len(res.Microdata)}
	return res, nil
}

// ExtractResult is the structured records the extract tool pulled from a page
// via a caller-supplied CSS-selector schema.
type ExtractResult struct {
	Root      string       `json:"root,omitempty"`
	Fields    []string     `json:"fields"`
	Count     int          `json:"count"`
	Truncated bool         `json:"truncated,omitempty"`
	Records   []dom.Record `json:"records"`
}

// Extract pulls caller-directed structured records from req's page: for each
// element matching root (or the whole document when root is empty) it applies
// the fields schema (each selector → the first match's collapsed text, or a
// named attribute) and emits one record per match, capped at limit. HTML pages
// only; read-only over p.Doc. An invalid root or field selector is a bad_input
// error; zero root matches is an empty result, not an error.
func (b *Browser) Extract(ctx context.Context, req Request, root string, fields map[string]dom.FieldSpec, limit int) (*ExtractResult, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: extract: %w", err)
	}
	if p.Doc == nil {
		return nil, errf(ErrBadInput, "extract requires an HTML page (got %s)", kindString(p.Kind))
	}
	root = strings.TrimSpace(root)
	recs, truncated, err := dom.Records(p.Doc, root, fields, limit)
	if err != nil {
		// The only failure mode is a bad root/field selector — the caller's fault.
		return nil, errf(ErrBadInput, "%v", err)
	}
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	return &ExtractResult{
		Root:      root,
		Fields:    names,
		Count:     len(recs),
		Truncated: truncated,
		Records:   recs,
	}, nil
}

// Find searches req's page text for query and returns up to maxHits snippets.
func (b *Browser) Find(ctx context.Context, req Request, query string, maxHits int) ([]dom.Hit, error) {
	p, _, err := b.resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("browser: find: %w", err)
	}
	if p.Doc == nil {
		// Non-HTML pages have no DOM to search.
		return nil, nil
	}
	return dom.Find(p.Doc, query, maxHits), nil
}

// Click follows a link from the session's current page — by match (case-
// insensitive substring of text or href) when given, otherwise by linkIndex —
// navigating the session to it.
func (b *Browser) Click(ctx context.Context, sessionID string, linkIndex int, match string, render bool) (*BrowseResult, error) {
	sess, err := b.sessions.GetOrCreate(sessionID)
	if err != nil {
		return nil, err
	}
	cur := sess.Current()
	if cur == nil {
		return nil, errNoCurrentPage(sessionID)
	}
	links := cur.Meta.Links

	var href string
	if m := strings.ToLower(strings.TrimSpace(match)); m != "" {
		for _, l := range links {
			if strings.Contains(strings.ToLower(l.Text), m) || strings.Contains(strings.ToLower(l.Href), m) {
				href = l.Href
				break
			}
		}
		if href == "" {
			return nil, errf(ErrBadInput, "no link matching %q on the current page (%d links; list them with the links tool)", match, len(links))
		}
	} else {
		if linkIndex < 0 || linkIndex >= len(links) {
			return nil, errf(ErrBadInput, "link_index %d out of range (%d links)", linkIndex, len(links))
		}
		href = links[linkIndex].Href
	}

	p, err := b.fetchPage(ctx, sess.Client(), href, renderOpts{render: render, storageFor: storageProviderFor(sess)})
	if err != nil {
		return nil, err
	}
	sess.Visit(p)
	return summarize(p), nil
}

// FilePart is one file attached to a form submission. The content is supplied
// inline by the caller — never read from the server's disk.
type FilePart = fetch.FilePart

// Submit submits a form from the session's current page. The form is chosen by
// formRef (id, name, or numeric index; optional when the page has one form).
// values overlay the form's default field values. files (or a form declaring
// enctype=multipart/form-data) switch the submission to multipart encoding;
// file uploads require a POST form.
func (b *Browser) Submit(ctx context.Context, sessionID, formRef string, values map[string]string, files []FilePart, render bool) (*BrowseResult, error) {
	sess, err := b.sessions.GetOrCreate(sessionID)
	if err != nil {
		return nil, err
	}
	cur := sess.Current()
	if cur == nil {
		return nil, errNoCurrentPage(sessionID)
	}
	form, ok := selectForm(cur.Meta.Forms, formRef)
	if !ok {
		if len(cur.Meta.Forms) == 0 && len(cur.Meta.FormlessFields) > 0 {
			return nil, errf(ErrBadInput, "no form on page; its %d fields outside any form cannot be submitted — fill them with interact (selectors from the forms tool) and click the page's own button", len(cur.Meta.FormlessFields))
		}
		return nil, errf(ErrBadInput, "no form matching %q (%d forms on page; list them with the forms tool)", formRef, len(cur.Meta.Forms))
	}

	// The defaults are the form's entry list as the forms tool showed it: fields
	// sharing a name (checkboxes, a custom element's FormData entries, repeated
	// inputs) each contribute, in order, and an unchecked checkbox/radio contributes
	// nothing. A caller's value for a name then replaces every entry of that name.
	vals := url.Values{}
	for _, f := range form.Fields {
		value := f.Value
		switch strings.ToLower(f.Type) {
		case "checkbox", "radio":
			if f.Checked != "true" {
				continue
			}
			if value == "" {
				value = "on"
			}
		}
		if f.Name != "" && value != "" {
			vals.Add(f.Name, value)
		}
	}
	for k, v := range values {
		vals.Set(k, v)
	}

	multipart := len(files) > 0 || strings.Contains(form.Enctype, "multipart/form-data")
	if multipart && !strings.EqualFold(form.Method, "POST") {
		return nil, errf(ErrBadInput, "multipart submission requires a POST form (form method is %s)", form.Method)
	}
	// A submission navigates to the form's action: under --respect-robots check
	// the URL that will actually be requested (a GET form's values are its query).
	if b.respectRobots {
		if target, perr := url.Parse(form.Action); perr == nil {
			if m := strings.TrimSpace(form.Method); m == "" || strings.EqualFold(m, "GET") {
				target.RawQuery = vals.Encode()
			}
			if err := b.checkRobots(ctx, target); err != nil {
				return nil, err
			}
		}
	}
	var p *page.Page
	if multipart {
		p, err = sess.Client().SubmitMultipart(b.navContext(ctx), form.Action, vals, files)
	} else {
		p, err = sess.Client().Submit(b.navContext(ctx), form.Method, form.Action, vals)
	}
	if err != nil {
		return nil, err
	}
	if _, err := b.processFetched(ctx, sess.Client(), p, renderOpts{render: render, storageFor: storageProviderFor(sess)}); err != nil {
		return nil, err
	}
	sess.Visit(p)
	return summarize(p), nil
}

// InteractResult reports the outcome of an interact call.
type InteractResult struct {
	Summary  *BrowseResult `json:"summary"`
	Selector string        `json:"selector"`
	Event    string        `json:"event"`
	Matched  bool          `json:"matched"` // the selector resolved to a node during dispatch
	Changed  bool          `json:"changed"` // the live DOM differs from before the action
	// Scrolled counts the event=scroll steps that moved the page, over the
	// whole call; a wheel listener that cancels the wheel blocks a step.
	Scrolled int `json:"scrolled,omitempty"`
	// Diff is what the action changed among the page's controls, links, fields
	// and headings, and in its text; absent when nothing it lists changed.
	Diff     *InteractDiff  `json:"diff,omitempty"`
	Controls []page.Control `json:"controls,omitempty"`
	// JSErrors are uncaught script errors recorded while this interaction ran
	// (capped) — a handler that threw is visible instead of a silent no-op.
	JSErrors []string `json:"js_errors,omitempty"`
	// PendingNavigation is a URL the handler asked to navigate to via
	// location.href/assign/replace (interact never navigates itself); follow it with
	// read/click. Empty when the interaction requested no cross-document navigation.
	PendingNavigation string `json:"pending_navigation,omitempty"`
	// RenderWasDiscarded is true when, before this interaction, the session's page
	// was the server's HTML because its JavaScript render had lost the content
	// (render_discarded on read/browse, ADR 0023). interact always runs against
	// the live JavaScript DOM, so the page this call acted on — and the session's
	// current page from here on, as Summary shows — is that live DOM, not the
	// content earlier reads returned.
	RenderWasDiscarded bool `json:"render_was_discarded,omitempty"`
	// WaitMet is set only when the call carried wait_for/wait_text: true if the
	// condition held before the settle ended, false if the budget elapsed first
	// (the content the agent waited for is likely missing from Summary) or an
	// actions batch stopped before its last action.
	WaitMet *bool `json:"wait_met,omitempty"`
	// Dialogs are the alert/confirm/prompt calls the page made during this call
	// (and any it made between calls), in order, with how each was answered;
	// DialogsTruncated counts the calls past the cap.
	Dialogs          []page.Dialog `json:"dialogs,omitempty"`
	DialogsTruncated int           `json:"dialogs_truncated,omitempty"`
	// Actions reports each action of an actions batch that was attempted, in
	// order; absent for a single action. The batch stops at the first action
	// that matched nothing or could not run, and after one that requested a
	// navigation, so it can be shorter than the batch. For a batch, Selector and
	// Event are the last attempted action's and Matched is true only when every
	// action ran and matched.
	Actions []ActionOutcome `json:"actions,omitempty"`
}

// ActionOutcome is one attempted action of an interact actions batch.
type ActionOutcome struct {
	Index     int    `json:"index"`
	Matched   bool   `json:"matched"`
	Error     string `json:"error,omitempty"`     // why the action did not run (nothing was dispatched)
	Navigated bool   `json:"navigated,omitempty"` // it requested a navigation; see pending_navigation
	Scrolled  int    `json:"scrolled,omitempty"`  // event=scroll steps that moved
}

// InteractRequest is one interact call: a single action given by its fields,
// or a batch in Actions (the two are exclusive). Session is required.
// WaitFor/WaitText hold the settle after the (last) action open until the
// selector resolves and/or the text appears, within WaitTimeout (0: the engine's
// render budget; capped at 30s like read's).
type InteractRequest struct {
	Session     string
	Selector    string
	Event       string
	Value       string
	Values      []string
	Key         string
	Keys        []string
	Modifiers   []string
	Clear       bool
	PressEnter  bool
	Times       int
	Actions     []InteractAction
	WaitFor     string
	WaitText    string
	WaitTimeout time.Duration
	// Dialog is how the page's confirm/prompt calls during this call are
	// answered: "" (confirm returns true, prompt PromptText or else null),
	// "accept" (a prompt returns PromptText or else its default value) or
	// "dismiss" (confirm false, prompt null).
	Dialog     string
	PromptText *string
}

// InteractAction is one action. Selector is required except for the keyboard
// events (keydown/keyup/keypress/type), which act on the focused element when it
// is empty. Event defaults to "click" ("keydown" when Keys is set). Value, when
// given, is written to the target form control before the event fires (for type
// it is the text typed key by key; on a <select> it names an option by value,
// else by text); Values names several options of a <select multiple>. Key is the
// key for keydown/keyup/keypress; Keys is a sequence of key presses for keydown;
// Modifiers are held for the action. Clear and PressEnter apply to type. Event
// "scroll" scrolls Selector's element, or the page when Selector is empty, one
// viewport height Times times (default once), settling after each. See
// validateAction for the limits.
type InteractAction struct {
	Selector   string
	Event      string
	Value      string
	Values     []string
	Key        string
	Keys       []string
	Modifiers  []string
	Clear      bool
	PressEnter bool
	Times      int
}

// single is the request's own action fields as one action.
func (r InteractRequest) single() InteractAction {
	return InteractAction{
		Selector: r.Selector, Event: r.Event, Value: r.Value, Values: r.Values, Key: r.Key,
		Keys: r.Keys, Modifiers: r.Modifiers, Clear: r.Clear, PressEnter: r.PressEnter, Times: r.Times,
	}
}

// Interact dispatches a DOM event (default "click") at the request's selector on
// the session's current page and runs its JavaScript so handlers fire and mutate
// the DOM, then snapshots the updated page.
//
// The session holds a persistent JS runtime (opened lazily on first interact), so
// state — listeners, timers, variables, fetched data — survives across calls; there
// is no replay. Requires WithJS; the flat-DOM model lets frameworks hydrate, so the
// handlers they attach fire on dispatch. Never navigates.
func (b *Browser) Interact(ctx context.Context, req InteractRequest) (*InteractResult, error) {
	sessionID := req.Session
	if b.liveEngine == nil {
		return nil, errf(ErrJSRequired, "interact requires JavaScript, which this server was started without (--disable-js)")
	}
	acts, err := validateInteract(req)
	if err != nil {
		return nil, err
	}
	sess, err := b.sessions.GetOrCreate(sessionID)
	if err != nil {
		return nil, err
	}
	cur := sess.Current()
	if cur == nil {
		return nil, errNoCurrentPage(sessionID)
	}

	wasDiscarded := cur.RenderDiag != nil && cur.RenderDiag.Discarded
	lc, err := b.ensureLive(ctx, sess)
	if err != nil {
		return nil, err
	}
	// Changed is version-bracketed: the live DOM's mutation counter before vs
	// after the dispatch+settle window. This replaces hashing two full tree
	// serializations per interact. Semantic nuance: a handler that rewrites a
	// value to itself now reports true (the page reacted) where a byte-hash
	// reported false. Version read errors degrade to Changed=true (never
	// under-report). A freshly opened runtime replays scripts before v0 is
	// read, so first-interact bracketing still covers only the dispatch.
	//
	// The diff's "before" is the live page as the action finds it — not the
	// session's stored page, which may predate the runtime (a fresh one replays
	// the load) or the page's own work since the last call. Free when the live
	// DOM has not changed since it was last snapshotted.
	before, err := b.refreshFromLive(ctx, sess, lc)
	if err != nil || before == nil {
		before = cur
	}
	v0, v0err := lc.DOMVersion(ctx)
	out := &InteractResult{RenderWasDiscarded: wasDiscarded}
	var waitMet bool
	if len(req.Actions) == 0 {
		act := acts[0]
		act.WaitFor, act.WaitText, act.WaitTimeout = req.WaitFor, req.WaitText, req.WaitTimeout
		res, err := lc.Dispatch(ctx, act)
		if errors.Is(err, js.ErrRunaway) {
			b.liveStopped(sess, lc)
			return nil, errLiveStopped(sessionID)
		}
		if err != nil {
			return nil, err
		}
		if res.ActionErr != "" {
			return nil, errf(ErrBadInput, "%s", res.ActionErr)
		}
		out.Selector, out.Event, out.Matched, out.JSErrors = req.Selector, act.Type, res.Matched, capErrors(res.Errors)
		out.Scrolled = res.Scrolled
		out.Dialogs, out.DialogsTruncated = pageDialogs(res.Dialogs), res.DialogsDropped
		waitMet = res.WaitMet
	} else {
		var cond *js.WaitCondition
		if req.WaitFor != "" || req.WaitText != "" {
			cond = &js.WaitCondition{Selector: req.WaitFor, Text: req.WaitText}
		}
		res, err := lc.DispatchBatch(ctx, acts, cond, req.WaitTimeout)
		if errors.Is(err, js.ErrRunaway) {
			b.liveStopped(sess, lc)
			return nil, errLiveStopped(sessionID)
		}
		if err != nil {
			return nil, err
		}
		out.Matched = len(res.Steps) == len(acts)
		for i, st := range res.Steps {
			o := ActionOutcome{Index: i, Matched: st.Matched, Error: st.Err, Navigated: st.Navigated, Scrolled: st.Scrolled}
			out.Scrolled += st.Scrolled
			if !st.Matched && o.Error == "" {
				o.Error = "the selector matched no element"
			}
			out.Matched = out.Matched && st.Matched && st.Err == ""
			out.Actions = append(out.Actions, o)
		}
		if n := len(res.Steps); n > 0 {
			out.Selector, out.Event = req.Actions[n-1].Selector, acts[n-1].Type
		}
		out.JSErrors = capErrors(res.Errors)
		out.Dialogs, out.DialogsTruncated = pageDialogs(res.Dialogs), res.DialogsDropped
		waitMet = res.WaitMet
	}
	// A handler may have requested a cross-document navigation (location.href); read
	// and clear it so the caller can follow it. Best-effort — a snapshot failure below
	// still returns the nav signal.
	out.PendingNavigation, _ = lc.PendingNavigation(ctx)
	np, err := b.refreshFromLive(ctx, sess, lc)
	if err != nil {
		return nil, err
	}
	v1, v1err := lc.DOMVersion(ctx)
	// The runtime may have been stopped after the dispatch returned — while the
	// page was being read back. The interaction's effect on the page is then
	// unknowable and the runtime is gone, so this is the same answer as a stop
	// found before the dispatch, not a success with a note attached.
	if errors.Is(v1err, js.ErrRunaway) {
		b.liveStopped(sess, lc)
		return nil, errLiveStopped(sessionID)
	}
	out.Summary = summarize(np)
	out.Changed = v0err != nil || v1err != nil || v1 != v0
	if out.Changed {
		out.Diff = diffPages(before, np)
	}
	out.Controls = np.Meta.Controls
	if req.WaitFor != "" || req.WaitText != "" {
		out.WaitMet = &waitMet
	}
	return out, nil
}

// ensureLive returns the session's live JS runtime, opening one from the current
// page's original bytes if none exists yet (the first interact pays the page-load
// cost; later interacts are cheap single dispatches). Opening a new runtime first
// enforces the live-runtime cap.
func (b *Browser) ensureLive(ctx context.Context, sess *session.Session) (js.LiveContext, error) {
	if lc := sess.Live(); lc != nil {
		return lc, nil
	}
	b.trimLiveContexts(sess)
	cur := sess.Current()
	if cur == nil {
		return nil, fmt.Errorf("session has no current page")
	}
	tmp := &page.Page{Raw: cur.Raw, RequestURL: cur.RequestURL, FinalURL: cur.FinalURL}
	if err := dom.Parse(tmp); err != nil {
		return nil, err
	}
	origin := originKey(renderPageURL(tmp)) // origin-partition storage (SOP, ADR 0015)
	env := js.Env{Cookies: cookieAdapter{jar: sess.Client().Jar()}, Storage: sess.Storage(origin), SessionStorage: sess.SessionStorage(origin), AllowCrossOrigin: b.jsAllowCrossOrigin, DisableSRI: b.jsDisableSRI, DisableCSP: b.jsDisableCSP, ResponseHeaders: cur.Header, ClockStart: b.pageClock}
	if b.jsNetwork {
		env.Transport = b.newLiveTransport(sess.Client())
	}
	lc, err := b.liveEngine.Open(ctx, tmp.Doc, renderPageURL(tmp), env)
	if err != nil {
		return nil, err
	}
	sess.SetLive(lc)
	return lc, nil
}

// trimLiveContexts enforces the live-runtime cap before a new context opens:
// each runtime is a full goja heap plus a goroutine, so the most-idle sessions'
// runtimes are torn down until there is room for one more. The sessions and
// their pages survive — a later interact reopens the runtime from the stored
// page (JS state is lost, exactly as on eviction).
func (b *Browser) trimLiveContexts(opening *session.Session) {
	if b.jsMaxLive <= 0 {
		return
	}
	var lively []*session.Session
	for _, s := range b.sessions.List() {
		if s != opening && s.Live() != nil {
			lively = append(lively, s)
		}
	}
	drop := len(lively) - (b.jsMaxLive - 1)
	if drop <= 0 {
		return
	}
	sort.Slice(lively, func(i, j int) bool { return lively[i].Idle() > lively[j].Idle() })
	for _, s := range lively[:drop] {
		s.Close() // tears down only the live runtime; the session and page remain
		slog.Debug("js: live runtime evicted to honor cap", "session", s.ID, "cap", b.jsMaxLive)
	}
}

// refreshFromLive snapshots the live runtime's current DOM, re-parses it into a
// detached tree, extracts its structure, and stores it as the session's current
// page (so the read pipeline never touches the loop-owned live tree). On snapshot
// failure it degrades to the last stored page.
//
// The serialize -> parse -> extract round trip is skipped entirely when the live
// DOM hasn't mutated since the stored page was snapshotted: the bridge bumps a
// version counter on every tree mutation, and the session remembers the version
// its stored page corresponds to. A freshly opened runtime always takes the
// full path (SetLive resets the recorded version).
func (b *Browser) refreshFromLive(ctx context.Context, sess *session.Session, lc js.LiveContext) (*page.Page, error) {
	cur := sess.Current()
	v, verr := lc.DOMVersion(ctx)
	if verr == nil {
		if pv, ok := sess.LiveSyncVersion(); ok && pv == v {
			return cur, nil
		}
	}
	snap, ver, err := lc.Snapshot(ctx)
	if errors.Is(verr, js.ErrRunaway) || errors.Is(err, js.ErrRunaway) {
		return b.liveStopped(sess, lc), nil
	}
	if err != nil {
		return cur, nil
	}
	tmp := &page.Page{Raw: snap, RequestURL: cur.RequestURL, FinalURL: cur.FinalURL}
	if err := dom.Parse(tmp); err != nil {
		return cur, nil
	}
	np := *cur // carries the original Raw forward for any later re-open
	np.Doc = tmp.Doc
	np.Article = nil
	np.Markdown = ""
	np.Rendered = true
	np.RenderDiag = liveRenderDiag(cur.RenderDiag)
	if d := np.RenderDiag; d != nil && (len(d.Dialogs) > 0 || d.DialogsTruncated > 0) {
		// The load's dialogs were reported by the read that loaded the page; a
		// live page's dialogs are reported by the interact that raised them.
		c := *d
		c.Dialogs, c.DialogsTruncated = nil, 0
		np.RenderDiag = &c
	}
	if err := dom.Extract(&np); err != nil {
		return cur, nil
	}
	sess.ReplaceCurrentPage(&np)
	sess.SetLiveSyncVersion(ver)
	return &np, nil
}

// liveStoppedNote is the js_errors line a session page carries once its live
// runtime has been stopped by the idle watchdog (js.ErrRunaway).
const liveStoppedNote = "live JavaScript runtime stopped: the page's scripts kept running without yielding; this is the last page state captured before that"

// liveStopped handles a live runtime the js idle watchdog shut down: the handle
// is dropped (so the next interact opens a fresh runtime from the page's
// original bytes) and the session's current page — the last state that was
// snapshotted — is marked, so a read says its JavaScript is no longer running
// instead of passing a frozen snapshot off as live.
func (b *Browser) liveStopped(sess *session.Session, lc js.LiveContext) *page.Page {
	sess.DropLive(lc)
	cur := sess.Current()
	if cur == nil {
		return nil
	}
	if cur.RenderDiag != nil {
		for _, e := range cur.RenderDiag.Errors {
			if e == liveStoppedNote {
				return cur
			}
		}
	}
	np := *cur
	var d page.RenderDiag
	if cur.RenderDiag != nil {
		d = *cur.RenderDiag
	}
	d.Errors = append([]string{liveStoppedNote}, d.Errors...) // first: js_errors is capped
	np.RenderDiag = &d
	sess.ReplaceCurrentPage(&np)
	return &np
}

// errLiveStopped is interact's answer when the runtime it was about to drive (or
// was driving) has been stopped. Retryable: the next interact reloads the page's
// scripts from scratch — which the message says, since in-page state is gone.
func errLiveStopped(sessionID string) *Error {
	return &Error{Code: ErrLiveStopped, Retryable: true, Err: js.ErrRunaway,
		Message: fmt.Sprintf("session %q: the page's JavaScript kept running without yielding and its live runtime was shut down; in-page state (variables, timers, listeners) is lost. The session's page is the last state captured. Calling interact again reloads the page's scripts from the start", sessionID)}
}

func selectForm(forms []page.Form, ref string) (page.Form, bool) {
	ref = strings.TrimSpace(ref)
	for _, f := range forms {
		if (f.ID != "" && f.ID == ref) || (f.Name != "" && f.Name == ref) {
			return f, true
		}
	}
	if i, err := strconv.Atoi(ref); err == nil && i >= 0 && i < len(forms) {
		return forms[i], true
	}
	if ref == "" && len(forms) == 1 {
		return forms[0], true
	}
	return page.Form{}, false
}

// --- session lifecycle / navigation ---

// SessionState is a session's current position. AuthType/AuthScope report the
// session's credentials without ever echoing the secret itself.
type SessionState struct {
	ID         string `json:"id"`
	HasCurrent bool   `json:"has_current"`
	CurrentURL string `json:"current_url,omitempty"`
	Title      string `json:"title,omitempty"`
	LiveJS     bool   `json:"live_js,omitempty"`    // a persistent JS runtime is attached
	AuthType   string `json:"auth_type,omitempty"`  // bearer|basic|headers|cookies (redacted)
	AuthScope  string `json:"auth_scope,omitempty"` // origin the credentials are pinned to
}

// SessionHistory is a session's visited URLs and current index.
type SessionHistory struct {
	ID       string   `json:"id"`
	URLs     []string `json:"urls"`
	Position int      `json:"position"`
}

// NewSession creates a session (generating an id when id is empty) with the given
// credential config and returns its id. Pass session.Config{} for an anonymous
// session.
func (b *Browser) NewSession(id string, cfg session.Config) (string, error) {
	s, err := b.sessions.NewWithConfig(id, cfg)
	if err != nil {
		return "", err
	}
	return s.ID, nil
}

// SessionState returns the current state of an existing session.
func (b *Browser) SessionState(id string) (*SessionState, error) {
	s, err := b.sessions.Get(id)
	if err != nil {
		return nil, err
	}
	st := sessionStateOf(s)
	return &st, nil
}

// sessionStateOf builds a SessionState snapshot without touching secrets.
func sessionStateOf(s *session.Session) SessionState {
	st := SessionState{ID: s.ID}
	if cfg := s.Config(); cfg.HasCredentials() {
		st.AuthScope = cfg.Origin
		switch {
		case cfg.Bearer != "":
			st.AuthType = "bearer"
		case cfg.BasicUser != "":
			st.AuthType = "basic"
		case len(cfg.Headers) > 0:
			st.AuthType = "headers"
		default:
			st.AuthType = "cookies"
		}
	}
	if cur := s.Current(); cur != nil {
		st.HasCurrent = true
		if cur.FinalURL != nil {
			st.CurrentURL = cur.FinalURL.String()
		}
		st.Title = cur.Meta.Title
	}
	st.LiveJS = s.Live() != nil
	return st
}

// CookieInput is a cookie to set via the cookies tool. Only Name/Value are
// required. Without Domain the cookie is host-only; without Path it takes the
// scope URL's default path. Expires (RFC 3339) and MaxAge (seconds, > 0) are
// exclusive; with neither it is a session cookie. SameSite is Strict, Lax or
// None (None needs Secure).
type CookieInput struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path,omitempty"`
	Expires  string `json:"expires,omitempty"`
	MaxAge   int    `json:"max_age,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	HTTPOnly bool   `json:"http_only,omitempty"`
	SameSite string `json:"same_site,omitempty"`
}

// CookieOut is a cookie a request to the scope URL carries, with the attributes
// it was stored under. HttpOnly cookies are listed (page JavaScript still cannot
// read them). Domain is absent, and HostOnly false, only for a cookie whose
// attributes the jar has no record of.
type CookieOut struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	HostOnly bool   `json:"host_only,omitempty"`
	Path     string `json:"path,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	HTTPOnly bool   `json:"http_only,omitempty"`
	SameSite string `json:"same_site,omitempty"`
	Expires  string `json:"expires,omitempty"` // RFC 3339; absent for a session cookie
}

// CookiesResult is the cookies tool's output.
type CookiesResult struct {
	Action  string      `json:"action"`
	Session string      `json:"session"`
	URL     string      `json:"url"` // the origin the cookies are scoped to
	Cookies []CookieOut `json:"cookies,omitempty"`
	Cleared int         `json:"cleared,omitempty"`
}

// maxCookieNames bounds clear's names filter.
const maxCookieNames = 256

// Cookies inspects or mutates a session's cookie jar, scoped to a URL (the given
// url, else the session's current page). Cookies are inherently per-origin and the
// jar exposes no cross-origin enumeration, so a scope URL is required. action is
// list (default), set, or clear; names narrows clear to cookies of those names.
func (b *Browser) Cookies(sessionID, action, rawURL string, set []CookieInput, names []string) (*CookiesResult, error) {
	if sessionID == "" {
		return nil, &Error{Code: ErrBadInput, Message: "cookies: session is required"}
	}
	sess, err := b.sessions.Get(sessionID)
	if err != nil {
		return nil, err
	}
	u, err := cookieScopeURL(sess, rawURL)
	if err != nil {
		return nil, err
	}
	client := sess.Client()
	res := &CookiesResult{Session: sessionID, URL: u.String()}
	act := strings.ToLower(strings.TrimSpace(action))
	if len(names) > 0 && act != "clear" {
		return nil, errf(ErrBadInput, "cookies: names applies to action=clear")
	}
	switch act {
	case "", "list":
		res.Action = "list"
		res.Cookies = cookieOut(client.CookieDetails(u))
	case "set":
		res.Action = "set"
		cks, err := httpCookies(set)
		if err != nil {
			return nil, err
		}
		if err := client.SetCookiesChecked(u, cks); err != nil {
			return nil, errf(ErrBadInput, "cookies: %v", err)
		}
		res.Cookies = cookieOut(client.CookieDetails(u))
	case "clear":
		res.Action = "clear"
		if len(names) > maxCookieNames {
			return nil, errf(ErrBadInput, "cookies: names has %d entries; at most %d", len(names), maxCookieNames)
		}
		res.Cleared = client.ClearCookies(u, names...)
	default:
		return nil, &Error{Code: ErrBadInput, Message: "cookies: unknown action " + action + "; valid: list, set, clear"}
	}
	return res, nil
}

// cookieScopeURL resolves the origin a cookies operation applies to: the provided
// absolute URL, else the session's current page.
func cookieScopeURL(sess *session.Session, rawURL string) (*url.URL, error) {
	if raw := strings.TrimSpace(rawURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || !u.IsAbs() {
			return nil, &Error{Code: ErrBadInput, Message: "cookies: url must be an absolute URL"}
		}
		return u, nil
	}
	if cur := sess.Current(); cur != nil && cur.FinalURL != nil {
		return cur.FinalURL, nil
	}
	return nil, &Error{Code: ErrBadInput, Message: "cookies: pass url to scope the cookies, or navigate the session first"}
}

// httpCookies turns the cookies tool's set entries into cookies, checking the
// attributes only the tool's form has (expiry, SameSite); the jar checks the rest
// (fetch.Client.SetCookiesChecked).
func httpCookies(in []CookieInput) ([]*http.Cookie, error) {
	out := make([]*http.Cookie, 0, len(in))
	for i, c := range in {
		bad := func(format string, a ...any) error {
			return errf(ErrBadInput, "cookies: cookies[%d] (%q): %s", i, c.Name, fmt.Sprintf(format, a...))
		}
		if c.Name == "" {
			return nil, bad("name is required")
		}
		ck := &http.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly}
		switch {
		case c.Expires != "" && c.MaxAge != 0:
			return nil, bad("pass expires or max_age, not both")
		case c.MaxAge < 0:
			return nil, bad("max_age must be positive; delete a cookie with action=clear and names")
		case c.MaxAge > 0:
			ck.MaxAge = c.MaxAge
		case c.Expires != "":
			t, err := time.Parse(time.RFC3339, c.Expires)
			if err != nil {
				return nil, bad("expires must be an RFC 3339 time such as 2027-01-02T15:04:05Z")
			}
			if !t.After(time.Now()) {
				return nil, bad("expires is in the past; delete a cookie with action=clear and names")
			}
			ck.Expires = t
		}
		switch strings.ToLower(strings.TrimSpace(c.SameSite)) {
		case "":
		case "strict":
			ck.SameSite = http.SameSiteStrictMode
		case "lax":
			ck.SameSite = http.SameSiteLaxMode
		case "none":
			if !c.Secure {
				return nil, bad("same_site=None needs secure (RFC 6265bis)")
			}
			ck.SameSite = http.SameSiteNoneMode
		default:
			return nil, bad("same_site must be Strict, Lax or None, got %q", c.SameSite)
		}
		out = append(out, ck)
	}
	return out, nil
}

func cookieOut(cks []fetch.CookieDetail) []CookieOut {
	out := make([]CookieOut, len(cks))
	for i, c := range cks {
		out[i] = CookieOut{
			Name: c.Name, Value: c.Value, Domain: c.Domain, HostOnly: c.HostOnly, Path: c.Path,
			Secure: c.Secure, HTTPOnly: c.HTTPOnly, SameSite: c.SameSite,
		}
		if !c.Expires.IsZero() {
			out[i].Expires = c.Expires.UTC().Format(time.RFC3339)
		}
	}
	return out
}

// SessionList returns the state of every live session, sorted by id.
func (b *Browser) SessionList() []SessionState {
	live := b.sessions.List()
	out := make([]SessionState, 0, len(live))
	for _, s := range live {
		out = append(out, sessionStateOf(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SessionHistoryOf returns the navigation history of an existing session.
func (b *Browser) SessionHistoryOf(id string) (*SessionHistory, error) {
	s, err := b.sessions.Get(id)
	if err != nil {
		return nil, err
	}
	urls, pos := s.HistoryURLs()
	return &SessionHistory{ID: id, URLs: urls, Position: pos}, nil
}

// Back moves a session to the previous page and returns its summary.
func (b *Browser) Back(id string) (*BrowseResult, error) {
	s, err := b.sessions.Get(id)
	if err != nil {
		return nil, err
	}
	p, ok := s.Back()
	if !ok {
		return nil, errf(ErrBadInput, "already at the start of history")
	}
	return summarize(p), nil
}

// Forward moves a session to the next page and returns its summary.
func (b *Browser) Forward(id string) (*BrowseResult, error) {
	s, err := b.sessions.Get(id)
	if err != nil {
		return nil, err
	}
	p, ok := s.Forward()
	if !ok {
		return nil, errf(ErrBadInput, "already at the end of history")
	}
	return summarize(p), nil
}

// CloseSession removes a session, reporting whether one existed.
func (b *Browser) CloseSession(id string) bool {
	return b.sessions.Close(id)
}

// RenderTiming breaks a JavaScript render's wall clock into its phases: Setup
// (runtime acquisition, bridge, preludes, binding), Exec (scripts, modules and
// lifecycle events) and Settle (waiting for the page to go quiet).
type RenderTiming struct {
	Setup, Exec, Settle, Total time.Duration
	// SettledIdle: the settle closed on the provable-idle tier (ADR 0004).
	SettledIdle bool
	// TasksHeld is how long queued scheduler tasks held the quiet window.
	TasksHeld time.Duration
	// TimersFastForwarded counts long one-shot timers run early because the
	// page had otherwise gone quiet.
	TimersFastForwarded int
}
