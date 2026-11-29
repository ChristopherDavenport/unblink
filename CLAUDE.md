# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

unblink is a pure-Go (no cgo, no Chromium) MCP server that exposes the web to AI
agents. It fetches a page, parses HTML5, optionally runs the page's JavaScript,
strips visual-only junk, and returns clean, token-budgeted Markdown over the
Model Context Protocol (stdio). The job is *semantic reduction*, not rendering.

The single binary is `cmd/unblink`. The authoritative design doc is
`docs/architecture.md` — read it before any non-trivial change.

## Commands

The `Makefile` is the canonical task runner. CI (`.github/workflows/ci.yml`)
runs the gofmt check, `make vet`, golangci-lint (`.golangci.yml` — default
linters, errcheck relaxed for idiomatic Close/test handlers, `third_party/`
exempt), then `make test eval` on every push/PR. `make lint` runs the same
lint locally (needs the golangci-lint binary).

```sh
make build     # go build (version stamped from the nearest v* tag)
make test      # go test ./... (includes every fuzz target's seed corpus)
make eval      # offline in-process MCP eval gate (build tag `eval`; scorecard on stderr)
make eval-fixtures # rebuild the built-from-source framework fixtures in testdata/frameworks/built (needs network + Node; local-only)
make wpt       # offline web-platform-tests conformance report (build tag `wpt`; on-demand, not a gate)
make wpt-sync  # refresh the vendored WPT subset in testdata/wpt/ (needs network; local-only)
make corpus    # offline real-page differential report vs. a Chromium oracle (build tag `corpus`; on-demand, not a gate)
make corpus-capture # capture corpus/manifest.json with local headless Chromium into testdata/corpus/ (needs network; local-only, not committed)
make corpus-compare # unblink vs. Charlotte over the captured corpus, same oracle and scorer (scripts/membench, tag `corpus`; CHROME=<capture Chromium>, TOOLS=, ARGS=)
make fuzz      # coverage-guided fuzzing of the untrusted-input parsers (FUZZTIME=15s each)
make bench     # perf benchmarks over the hot-path packages (narrow: BENCH=regexp, repeat: BENCHCOUNT=N)
make membench  # unblink vs. headless Chromium footprint/latency (scripts/membench, separate module)
make crossbench # membench across every tool in docs/comparison.md incl. token cost (TOOLS=, ARGS=)
make vet       # go vet ./...
make fmt       # gofmt -w .
make tidy      # go mod tidy
make run       # build, then serve MCP over stdio
```

Run a single test (not in the Makefile — standard Go):

```sh
GOTOOLCHAIN=auto go test ./internal/js -run TestName -v
GOTOOLCHAIN=auto go test ./internal/dom -run TestExtract/subtest -v
```

Proving a performance change: `make bench > /tmp/base.txt` on the baseline
commit, apply the change, `make bench > /tmp/new.txt`, then
`go run golang.org/x/perf/cmd/benchstat@latest /tmp/base.txt /tmp/new.txt`.
Include the benchstat table in the PR. JS renders settle on two tiers (ADR
0004): provably-idle pages (no in-flight network, no live timers) close in
~1-3ms; anything armed pays the ~60ms quiet window after its last activity
(a DOM mutation, a request, or a pending queued task — a scheduler's
`setImmediate`/`MessageChannel` continuation).

**Go-version gotcha:** the module needs Go ≥ 1.27 (`whatwg-url` 0.9 requires it). The Makefile exports
`GOTOOLCHAIN=auto` so `go` downloads the toolchain pinned in `go.mod`
automatically. If you invoke `go` directly instead of via `make`, prefix it with
`GOTOOLCHAIN=auto`.

Drive the server by hand (MCP over stdio) — see the JSON-RPC snippet in
`README.md`. JavaScript rendering is **on by default** (reads render unless the
caller passes `render=false`); `./bin/unblink --disable-js` turns it off for the
static-only path. `--version` prints the version.

## Architecture

One `page.Page` (`internal/page/page.go`) flows through the pipeline and is
enriched **in place** — stages never re-fetch or re-parse:

```
fetch ──▶ dom.Parse ──▶ [js render] ──▶ dom.Extract ──▶ reduce ──▶ emit
```

Three load-bearing decisions hold the design together:

1. **The `*html.Node` tree (`Page.Doc`) is the single source of truth.** Every
   stage reads or mutates that one tree; goquery/cascadia are *views* over it,
   not a second model. When JS runs it mutates the *same* tree, so reduce/emit
   never need to know whether JS ran (`Page.Rendered` records that it did).
2. **Hybrid statefulness.** Every page tool takes an optional `session`. With
   one: cookies + history + current page persist, and `interact` keeps a *live JS
   runtime* alive for the page (`internal/session`). Without: a throwaway one-shot
   fetch. Keep `read(url)` trivial while supporting `click`/`submit_form`/`interact`.
3. **goja is quarantined** behind the `browser.Renderer` interface, so the JS
   engine stays optional and swappable. A `*goja.Runtime` is single-goroutine and
   never shared: a one-shot `Render` builds and discards one per call (bounded by a
   semaphore + prewarm pool); a persistent `js.Context` (`Open`/`Dispatch`/
   `Snapshot`/`Close`, for true sessions) keeps one alive on its own event-loop
   goroutine — all access marshalled via `RunOnLoop`, reads via on-loop snapshots.
   It is the only single-threaded island.

### Package boundaries (enforced dependency direction)

`page` → capability packages → `browser` → `mcpserver`. Respect these:

- `internal/page` — core data model (`Page`, `Article`, `Link`, `Form`…). Pure types.
- `internal/fetch` — HTTP-client-as-browser: cookies, redirects, brotli/gzip/deflate, charset→UTF-8, opt-in per-host rate limit (`--rate-limit`, default off), retries, optional utls TLS mimic.
- `internal/ratelimit` — process-global, per-host token-bucket limiter behind `--rate-limit` (off by default); `fetch` clients share it.
- `internal/dom` — **the only importer of `x/net/html`/`cascadia`**: parse; extraction (regions/landmarks, interactive ARIA state, stable content-hash ids, heading outline); caller-directed schema extraction (`dom.Records`); repeating-collection discovery (`dom.detectCollections`); find.
- `internal/content` — converts non-HTML bodies to Markdown: JSON and plain text inline, plus the `feed`/`image`/`pdf` subpackages (RSS/Atom/JSON feeds, image manifests, PDF text via `third_party/pdf`).
- `internal/reduce` — readability extraction + bluemonday sanitize (`Article` vs `Full`); `Full` also suppresses repeated link-dense blocks (desktop nav + mobile-drawer twin) via `dom.StripDuplicateBlocks`.
- `internal/emit` — serialize reduced content to Markdown + heading outline.
- `internal/tokens` — token estimation + Markdown cursor pagination.
- `internal/session` — per-session cookie jar + navigation history + a live `js.LiveContext` (persistent JS runtime) bound to the current page; navigation/eviction/close tears it down (manager `onEvict` hook).
- `internal/js` — quarantined goja + eventloop DOM bridge (scripts, ESM, fetch/XHR, events, cookies). One-shot `Render` *and* persistent `Context`/`LiveContext` (true sessions). Opt-in. Defines its own `Transport`/`CookieJar` interfaces and **never imports `internal/fetch`**; the browser supplies adapters (`internal/browser/transport.go`).
- `internal/robots` — robots.txt (REP) parser + matcher: groups, `*`, Allow/Disallow (`*`/`$`), Crawl-delay, Sitemaps, RFC 9309 percent-encoding normalization (`MatchNormalized`). Pure stdlib, no fetching, and it never decides — by default unblink surfaces rules as context; with `--respect-robots` (ADR 0020, off by default) `internal/browser/robotsgate.go` refuses disallowed agent-directed navigations.
- `internal/sitemap` — pure-stdlib sitemaps.org XML decoder (`<urlset>`/`<sitemapindex>`, gzip-aware) behind the `map` tool. No fetch, no `x/net/html`.
- `internal/search` — optional web search behind a `Provider` interface (SearXNG + Brave adapters); off unless `--search-provider` is set, injected into `browser`.
- `internal/webext` — models MV2/MV3 WebExtensions (manifest, match patterns, a tokenized no-ReDoS Adblock `urlFilter` matcher, dir/archive loaders with traversal + zip-bomb guards) so unblink can runtime-load one (e.g. uBlock Origin Lite). Pure Go; imports neither `js` nor `browser` — the direction is `browser → js → webext`. The JS-side surface lives in `internal/js/ext*.go`.
- `internal/browser` — the orchestrator that wires the pipeline + sessions. **The only package `mcpserver` calls.** Owns the host-scoped robots.txt/llms.txt cache (`sitecache.go`, `site.go`), the `map`/`search` discovery surface, and the engine-lifetime `ExtensionHost` (shared read-only across renders/sessions).
- `internal/mcpserver` — thin MCP adapter: tool registration + handlers + transport.

**No MCP types appear below `internal/mcpserver`**, and no browser logic lives in
it — that keeps the engine transport-agnostic and the SDK swappable.

## Security posture

unblink **executes untrusted page JavaScript**, so it treats the page's own code as
hostile and applies the browser's security model as **defaults** over it. The
guiding principle mirrors a browser + its devtools: **gate the page, not the
operator** — a blocked cross-origin request is still *sent and logged* (visible to
the agent via the `requests` tool); only the page-JS *read* is denied. The layers
(each detailed in an ADR; escape hatches are opt-in-to-*less*-secure, default off):

- **SSRF guard** (default on): no fetch — primary, session, one-shot, or page-JS
  subrequest — reaches a private/loopback/metadata IP (checked on the *resolved*
  IP). Hatches `--allow-private`, `--js-allow-private`. (Detailed gotcha below.)
- **Same-Origin Policy** (ADR 0015): SOP is the default. Cross-origin *network
  reads* go through CORS; cookies are origin/domain-scoped (public-suffix jar,
  HttpOnly hidden from `document.cookie`, and `Set-Cookie` stripped from every
  response object page JS sees — `responseObject` in `internal/js/async.go`).
  HttpOnly is recorded **per stored entry** (domain, path, name — `trackingJar`,
  `internal/fetch/jar.go`), never per name: a `document.cookie` read hides exactly
  the HttpOnly entries the URL sees, and a script write is dropped when it carries
  `HttpOnly` or would replace or delete a live HttpOnly entry
  (`SetCookiesFromScript`); an insecure origin cannot set, shadow or delete a
  Secure cookie. Per-name bookkeeping is how an HttpOnly cookie leaked before
  (CHANGELOG, Unreleased). **Web Storage is origin-partitioned** per
  session (`internal/session`). The cross-*document* half (iframes/`contentWindow`,
  `window.open`/`opener`/`frames`, `postMessage`, `document.domain`, `window.name`)
  is **moot by architecture** — single-document, one runtime per render, no
  reachable foreign document — a deliberate non-goal.
- **CORS** (ADR 0011, default on): cross-origin `fetch`/XHR over page JS obeys
  `Access-Control-*` + preflight; non-credentialed cross-origin drops cookies;
  `no-cors` yields an opaque response. A same-origin request that *redirects*
  cross-origin is re-validated against the final response's CORS (so a redirect
  can't launder a cross-origin read). `internal/js/cors.go` (`doFetch`); hatch
  `--js-allow-cross-origin`.
- **CSP** (ADR 0014, default on): the document's `Content-Security-Policy` (header +
  `<meta>`) is enforced over page JS — `script-src` nonce/hash/host + `strict-dynamic`,
  `connect-src`, `unsafe-eval` (via `EvalError` shims); report-only surfaces without
  blocking. Nonces are **hidden** — captured before page JS runs and blanked in the
  DOM (`hideNonces`), so page code can't scrape and reuse one. An inline
  `<script type="importmap">` passes the same inline-script check
  (`cspAllowInlineElement`), so a non-nonced map cannot remap a trusted module's
  imports. `internal/js/csp.go`; hatch `--no-csp`.
- **SRI** (ADR 0012, default on): `integrity`-pinned scripts/modules are hashed over
  the *raw pre-transcode* bytes and blocked on mismatch. `internal/js/sri.go`; hatch
  `--no-sri`.
- **Injected-credential origin scoping** (Phase 10): bearer/basic/custom headers go
  only to their configured origin, stripped on cross-origin redirect. (Gotcha below.)
- **Truthful request/isolation signals** (ADR 0013): per-context `Sec-Fetch-*` on
  every request; truthful `window.crossOriginIsolated`/`isSecureContext` from
  COOP/COEP (fidelity, not enforcement).
- **Resource bounds on untrusted JS**: process heap watchdog + `SetMemoryLimit`
  (ADR 0003, `--js-memory-limit`; a reading over the limit is confirmed after a
  forced collection before anything is interrupted), per-render/dispatch
  download-**bytes** budget (ADR 0009, `--js-max-bytes`; `DecompressionStream`
  output is charged to it too, so a decompression bomb errors the stream),
  wall-clock render budget + timer clamp, live-runtime LRU cap. **A goja
  `Interrupt` is one-shot** — it unwinds one call and is cleared — so never
  follow it with a bare `<-done` or `loop.Terminate()`: a second
  never-returning callback (`setInterval(() => { for (;;) {} }, 10)`) would run
  uninterrupted and the wait would never end. Use `interruptUntil`
  (`internal/js/engine.go`). A live session's loop is also watched *between*
  operations (`Context.watch`): a page task over the 2 s idle budget is
  interrupted, three in a row shut the runtime down (`js.ErrRunaway` →
  `live_js_stopped`), and the watchdog stands down while an operation owns the
  loop — keep any new on-loop engine work inside `Context.run` so it counts as one.

Shared implementation pattern for the JS-side policies: an `Env` field
(`AllowCrossOrigin`/`DisableSRI`/`DisableCSP`/`ResponseHeaders`) → a bridge field →
the enforcement hook, with violations recorded via `recordError` → render
diagnostics. **Gotcha: `recordError` appends without a lock — only call it on the
loop goroutine** (inside `RunOnLoop` or an on-loop native handler), never from an
off-loop fetch goroutine (this is why `connect-src` is checked in `fetchPromise`,
not `doFetch`).

## Conventions & gotchas

- **A `<select>`'s value is its selected `<option>`s** (`internal/js/selectstate.go`):
  the `selected` attribute is the single state page JS, `interact`, submission and
  `dom` form extraction share — never a `value` attribute on the `<select>`.
- **Document script order** (`runDocumentScripts`, `internal/js/scripts.go`):
  non-deferred classic scripts in document order, then `readyState` becomes
  `interactive`, then `defer` external scripts and module scripts interleaved in
  document order, then `DOMContentLoaded`. Both `Render` and `Open` go through it.
- **JS engine invariants added by the real-page corpus work** (each has a test;
  break one and real sites break):
  - *Prepare, then bind.* The prewarm pool prepares a whole runtime (install +
    both preludes) with **no page**; a render binds it (`bind`/`finishBind`,
    `internal/js/bridge.go`). Install and prelude code must never read
    page-dependent state (URL, navigation start, timer deadline, isolation flags,
    storage, "is there a network") — take it in a bind hook. A cold render runs
    the same two steps, so tests exercise the pooled path.
  - *Rarely used prelude sections are lazy* (`lazyGlobals` in
    `prelude_api.go`: Intl, IndexedDB, `crypto.subtle`, DOMMatrix, the
    ElementInternals ARIA accessors, `CompressionStream`/`DecompressionStream`).
    A lazy section runs at first use, so it must not read page state at
    definition time, register a bind hook, or patch a prototype; anything that
    must exist up front stays outside it.
  - *Scripts run via `runDocumentScripts`* (`internal/js/scripts.go`):
    non-deferred classic scripts, `readyState` → `interactive`, then deferred
    classic scripts and modules by document position. `Render`, `Open` and
    extension background pages all use it.
  - *A `<template>`'s contents are inert from the start*: every path that parses
    markup into the tree must call `sealTemplates`.
  - *A script that arrives as markup never runs.* `outerHTML` and
    `insertAdjacentHTML` parse through `parseMarkup` (`internal/js/domapi.go`),
    which seals templates and marks every parsed `<script>` already started, and
    the `innerHTML` setter marks them the same way; such a script is neither run
    nor fetched, not even when it is later moved into the document. New markup
    parsers go through `parseMarkup`.
  - *Runaway page code is interrupted repeatedly, not once.* goja's `Interrupt`
    is one-shot, so `interruptUntil` re-arms it until the loop has stopped; a
    live session's loop is watched between operations (`DefaultLiveTaskBudget`,
    three strikes → `js.ErrRunaway` → `live_js_stopped`).
  - *Queued tasks hold the settle* (ADR 0004, 2026-11-27 amendment):
    `setImmediate`/`MessageChannel`/`postMessage` continuations keep the quiet
    window open, capped at 2s per settle; `setTimeout(fn, 0)` and rAF do not.
    After the timer-clamp deadline only timers that outlast the budget are
    pulled in, 32 per render.
  - *Pulled-in timers are fast-forwarded* (ADR 0004, 2026-11-28 amendment): the
    settle runs them in due order as soon as nothing else is pending, instead of
    waiting for their clamped delay. A one-shot timer is pulled in when it
    outlasts the deadline or, at its own delay, when it is 50 ms or more
    (`minPullDelay`). A pull-in is for content behind a timer
    only: never a delay over 30s, not a callback re-arming itself, four deep,
    four rounds (`mayPull` in the `globals.go` timer wrapper). Loosening any of
    these turns polls into request loops against the page's origin.
    Fast-forward is *virtual time* (2026-11-28 amendment): the page's clock is
    moved to the pulled-in timer's due instant, and each timer already due by
    then runs once, late, first (`advanceTo`/`dueUnclampedBy` in the wrapper,
    `installClock`/`clockSkew` on the bridge), so no callback ever sees itself
    run early. Never step the clock per due time: intervals then tick once per
    period on the way. Anything that reads time goes through the
    runtime's time source; never compare the page clock with `time.Now()`.
  - *Timers and queued tasks run from one queue ordered by (due, id)* (the
    `globals.go` timer wrapper). goja arms a native timer per callback and they
    race, so a native firing only means the queue's head is due, and it runs
    the head. A callback run straight from its own native breaks the order of
    timers due together: XenForo's ready queue (one `setTimeout(fn, 0)` per
    callback) boots without its config. One callback per native keeps a
    microtask checkpoint between any two; intervals re-arm as one-shot entries
    in the same queue, before their callback runs, so a runaway interval still
    reaches three strikes.
  - *Callbacks the engine invokes report their exceptions* (`callReporting`,
    `internal/js/eventhandlers.go`): event listeners, custom element reactions,
    form-associated callbacks and MutationObserver callbacks go to
    `window.onerror`/`error` listeners, then `js_errors`, and the engine carries
    on. Never swallow a page callback's error (the old `callSafe` hid Lit's
    `createRenderRoot` crash); an interrupt is not an exception and goes to the
    diagnostics alone.
  - *`js_errors` covers the whole render*, including errors after settle began.
  - *Per-node side state is bounded* (`internal/js/nodestate.go`): a map keyed
    by `*html.Node` (control defaults, uncommitted edits, text selections,
    scroll positions, dialog return values) calls `trimNodeState` after adding
    an entry. A map key keeps its node alive, so an untrimmed map grows without
    bound in a live session whose page keeps re-rendering its controls.
  - *Page dialogs never block* (`internal/js/userprompts.go`): alert/confirm/
    prompt return at once, answered by the current operation's `DialogPolicy`
    (read at call time, so install stays page-independent) and recorded for
    `dialogs`. The native hook `__unblinkDialog` is consumed and deleted by the
    prelude before any page code runs; page script must never reach it.
  - *Scrolling has positions, not layout* (`internal/js/scroll.go`): a script's
    scroll moves a position it can read back and fires one `scroll` event in
    the next animation frame, which (like rAF) cannot hold the settle. Only
    `interact event=scroll` drives wheel → scroll/scrollend → IntersectionObserver
    re-entry.
  - *`location` keeps describing the loaded document.* The engine never commits
    a cross-document navigation (a script's `location` write, a submit-button
    click, Enter in a field); it reports it as `pending_navigation`. Moving
    `location` to the target made a repeated request look like a same-document
    change and go unreported. Only a fragment navigation stays on the page.
  - *Property state reaches extraction.* Reflected IDL attributes are
    table-driven (`internal/js/reflect.go`), `el.style` is a view over the
    `style` attribute, and a select's value is the `selected` attribute on its
    options — one state for page JS, `interact`, submission and `dom`.
    Event-handler properties and `on*` attributes run (CSP gates the
    attributes as inline script).
  - *Module source sees the page's `require`/`module`/`exports`*, never the CJS
    wrapper's (`transformModuleCJS`, ADR 0018).
  - *Intl is en-US only, and the default time zone is the process zone*
    (`internal/js/datetime.go`): `Date` getters come from goja's `time.Local`,
    so the Intl default must match it. Formatting tests name a `timeZone` and
    must pass under any `TZ` (run them with `TZ=Pacific/Auckland` too).
  - *Known deviations*: `Array.isArray(nodeList)` is true; with form/document
    named access a built-in always wins and `'name' in form` is false; a
    single-choice select is never in the nothing-selected state; `innerText`
    judges visibility from tags and inline style only.
- **Markdown output rules** (`internal/dom`, `internal/emit`, `internal/reduce`):
  two inline elements with no text node between them are separated by a space
  (`dom/inlinesep.go`; never inside `pre`/`code`, ruby, SVG, CJK or digit runs);
  a text `<` is written `\<`, never as an entity and never raw
  (`emit/escape.go` — this is also what stops page text becoming markup);
  tables are Markdown tables unless `role="presentation"` or multi-line cells;
  a collapsed `<details>` is kept with its summary marked `▸ ` (unlike `hidden`,
  `aria-hidden`, inline `display:none` and a closed `<dialog>`, which are
  dropped); an ARIA disclosure control (`<button>`/`role=button` with
  `aria-expanded`, or a ≥3-word `<button>` heading a ≥200-byte sibling panel)
  is kept as a label in every mode, marked `▸ ` when collapsed,
  while its hidden panel is still dropped (`dom/disclosure.go`; `read` reports
  `collapsed_sections`); an inline SVG emits its `<text>` labels joined with ` · `. A
  paginated `read` reports `total_tokens`, and an article extraction holding
  under 85% of the content region reports `article_coverage`.
- **stdout is reserved for MCP JSON-RPC.** All logging goes to stderr via `slog`
  (`--log-level`). Never print to stdout outside the MCP transport.
- **Never return an unbounded blob.** `read` defaults to article-mode extraction
  and paginates via an opaque cursor; whole-page Markdown can be huge.
- **Page-JS state lives in the node tree, not on wrappers.** Extraction reads only
  the `*html.Node` tree, so anything page JS can set must land there: reflected IDL
  attributes come from the one table in `internal/js/reflect.go` (add a row, not a
  hand-written accessor; presence is per interface because Preact/Vue branch on
  `name in el`), `el.style` writes go to the `style` attribute
  (`internal/js/cssstyle.go`), and `on<type>` handlers are real listener entries
  (`internal/js/eventhandlers.go`). Prototype accessors cost allocations on every
  render — share one get/set function per rule, as those files do. Inline-style
  writes bump `styleVersion` (snapshot staleness), **not** `domVersion` (settle
  activity): an animation loop must not pin the settle.
- **Article mode checks its own coverage** (`internal/reduce/readability.go`,
  `dom.MeasureContent`): when the readability extraction holds under half of the
  page's content-region text (or under two-thirds with the remainder mostly link
  text), and at least 1000 bytes were left out, `read` falls back to the main
  landmark (`mode: "main"`) or `Full` and reports `article_fallback_reason`
  (`partial_article`/`no_article`) — hub and listing pages are not articles.
- reduce/emit run on a **copy** of the page so shared (cached or session) pages
  are never mutated — see `Browser.Read`.
- New capability code goes in the relevant `internal/<pkg>`; route everything to
  the MCP layer through `internal/browser`, not directly.
- **Tool surface** (all routed through `internal/browser`, registered in
  `internal/mcpserver`): **18 tools**. Beyond `read`/`browse`/`links`/`forms`/
  `find`/`site`/`click`/`submit_form`/`controls`/`interact`/`data`/`session`/
  `map`/`search`, the recent additions are `extract` (caller-directed CSS-schema
  extraction, `dom.Records`), `browse`'s `collections` (auto-proposed `extract`
  schemas, `dom.detectCollections`), and the inspection tools `requests`/
  `console`/`cookies`. `interact` is the UI-driving surface: one action or an
  `actions` batch (≤20, each settling before the next), events incl. `type`/
  `dblclick`/`contextmenu`/`scroll`, `keys`/`modifiers`, `wait_for`/`wait_text`,
  a per-call `dialog` policy, and a result carrying `diff` (what the action
  added/removed/changed, `internal/browser/interactdiff.go`), `dialogs`,
  `actions`, `wait_met` and `scrolled`. Its targets are CSS selectors from
  `controls` (filters `text`/`role`/`kind`) or `forms` (every field has a
  `selector`; inputs outside any `<form>` are `formless_fields`); content-hash
  ids stay references (ADR 0008). Operators narrow the advertised set with `--tools`/
  `--disable-tools` (presets `core`/`read-only`/`full`), and capability-unusable
  tools auto-hide (`search` without a provider; `interact`/`requests`/`console`
  under `--disable-js`).
- **SSRF guard**: every page fetch — the primary, per-session, and one-shot
  clients *and* page-JS subrequests — is blocked from reaching
  private/loopback/metadata IPs (checked against the *resolved* IP). On by default
  (`ssrfControl` in `internal/browser/transport.go`, wired into `base` in
  `browser.New` + the JS transports); escape hatches `--allow-private` (page
  fetches) and `--js-allow-private` (JS subrequests, also has a per-render budget).
- **Injected credentials are origin-scoped** (Phase 10): `fetch`'s
  `WithBearer`/`WithBasicAuth`/`WithHeaders` apply only to requests matching
  `WithCredentialScope`'s origin and are stripped on any cross-origin redirect
  (`Client.checkRedirect`) — a bearer/API-key never leaks to another host. Session
  auth lives in `session.Config`; secrets resolve via `token_env`/`password_env`
  in `internal/mcpserver/auth.go` and are never logged or echoed in session state.
- Tests use external `_test` packages with fixtures in `testdata/`. `internal/js`
  carries the densest suite; `internal/browser/browser_test.go` is the
  integration-level test of the whole pipeline. Every parser that eats untrusted
  bytes (dom, reduce, pdf, feed, robots, token cursors) has a fuzz target — `make fuzz`
  (FUZZTIME per target); seed corpora run in `make test`.
- `docs/decisions/` holds the ADRs (numbered `NNNN-slug.md`): 0001 keeps
  `dslipak/pdf` but **vendors it at `third_party/pdf`** (imported by its
  in-repo path `…/unblink/third_party/pdf` — never via a `replace` directive,
  which would break `go install <module>@version`) with three loop-bounding
  patches after fuzzing found an infinite-loop DoS that recover+ctx couldn't
  contain, plus a fourth (`NewReaderContext`, `third_party/pdf/cancel.go`) that binds
  the reader to the request context so the extraction stops when the context ends —
  cooperative, at the reader's checkpoints — sync upstream manually, re-fuzz before adopting; 0002 is the dependency pinning policy (goja/goja_nodejs
  pseudo-version pins are deliberate — bumping goja is its own reviewed
  change); 0003 is the JS memory guard (process-level heap watchdog +
  `debug.SetMemoryLimit`, because goja has no per-runtime accounting; its gauge
  counts unswept garbage, so per the 2026-11-28 amendment a reading over the
  threshold forces one collection, at most once per 250 ms sample process-wide,
  and interrupts only if the heap is still over); 0004 is the
  provable-idle settle invariant (every new async primitive must route through the
  timer audit / `pending` bracket; per the 2026-11-27 amendment a primitive that
  means "continue as soon as possible" — `setImmediate`, `MessageChannel`,
  `postMessage` — goes through the prelude's `queueTask`, whose pending tasks hold
  the quiet window for up to `settleTaskHoldMax` = 2s so time-sliced hydration is
  not cut off; `setTimeout(fn, 0)` and rAF loops deliberately do not); 0005 is the composed Shadow DOM (flattened tree
  + cross-boundary events); 0006 is the broad Go-backed `crypto.subtle` (reversing
  the earlier "leave undefined", since real pages call it on first paint); 0007 is
  the semantic-only structured representation (computed from the node tree, never a
  layout — spatial/bounding-box geometry is a permanent non-goal); 0008 is the stable
  content-hash element ids (a reference/cache key, not an `interact` target — interact
  still uses CSS selectors); 0009 is the
  move to resource-based JS budgets — a per-render/per-dispatch **byte** budget
  (`--js-max-bytes`, default 64 MiB) replaces the fixed request-count cap (now an
  off-by-default backstop) and the removed 60s live-session rate window, plus
  concurrent `<link rel=modulepreload>` warming so code-split SPAs' serial
  `import()` graph loads as cache hits (adds no async primitive, so ADR 0004
  holds); 0010 is WebExtensions runtime loading (the operator supplies the
  extension; MIT/GPL separation, no vendored extension bytes — see the
  WebExtensions gotcha above); 0011 is CORS enforcement over untrusted page JS
  (default on, enforced in `internal/js/cors.go` `doFetch`; the request is still
  sent + logged in `requests`, only the page-JS *read* is gated — history
  preservation; `--js-allow-cross-origin` opts out); 0012 is Subresource Integrity
  (default on, `internal/js/sri.go`; hashes the raw pre-transcode bytes — hence the
  `Raw` field on `fetch.Result`/`js.Response`; `--no-sri` opts out); 0013 is
  Fetch-Metadata + cross-origin isolation fidelity (truthful per-context
  `Sec-Fetch-*` on primary + every subrequest via `internal/js/secfetch.go`,
  decoupled from `--tls-mimic`; truthful `window.crossOriginIsolated`/
  `isSecureContext` from COOP/COEP in `internal/js/isolation.go`, no COEP
  enforcement — the document response headers now reach the engine via
  `Env.ResponseHeaders`); 0014 is Content-Security-Policy enforcement over
  untrusted page JS (default on, `internal/js/csp.go`: header + `<meta>` parsing,
  script-src nonce/hash/host incl. `strict-dynamic`, connect-src on fetch/XHR,
  `unsafe-eval` via `EvalError` shims; report-only surfaces without blocking; a
  resource must satisfy every enforced policy; `--no-csp` opts out); 0015 is the
  Same-Origin-Policy posture (SOP is the default: network reads via CORS, cookies,
  and now origin-partitioned Web Storage are isolated; the DOM/window/frame half is
  moot-by-architecture — single-document, one runtime per render — so it's a
  deliberate non-goal. The one behavior change was origin-keying localStorage/
  sessionStorage in `internal/session`); 0016 is web-platform-tests as a
  conformance *measurement* tool (the `wpt/` package + `make wpt`, build tag `wpt`,
  mirroring `eval/`: runs the in-scope WPT testharness.js corpus directly against
  the JS engine and buckets every subtest into pass / (a) in-scope-gap / (b)
  by-design / (c) goja-ceiling / (d) runner-limit so conformance = pass/(pass+a) is
  honest; a pinned vendored corpus under `testdata/wpt/`; on-demand analysis, not a
  CI gate. The ranked roadmap it feeds is `docs/wpt-compatibility.md` — headline
  findings: HTML tree-construction is already strong (html/syntax 0.944), the top
  content-fidelity gaps are the URL parser and TextDecoder/TextEncoder — but those figures predate the 2026-11-27 re-measurement in that doc: a missing `Element.insertAdjacentText` crashed testharness.js's result rendering, hiding ~37k subtests as timeouts, so compare PASS counts across runs, not the older ratios); 0017 is the
  `[\s-…]` regex-class rewrite (goja rejects a valid-ECMAScript `-` after a
  `\s`/`\d`/`\w` shorthand — the camelCase/slugify idiom — with "invalid character
  class range", aborting the whole script/module; `fixClassRangeHyphen` in
  `internal/js/regexfix.go` escapes the hyphen before compile at compileCached +
  classicProgram — value-preserving in every JS context, odd-backslash guard for the
  real `[\\s-z]` range; a targeted goja workaround, not a regex-compat layer — upstream
  goja accepts the idiom as of the 2026-11-25 pin, so the rewrite is now redundant but
  retained, see the ADR's dated note); 0018 is
  the per-render module-instance registry (`internal/js/moduleregistry.go`) giving
  dynamic `import()` browser module-map semantics — each resolved URL fetched +
  esbuild-CJS-transformed + evaluated once, its live namespace shared across
  importers, so a dep shared by two `import()`s (React across an Astro island's
  component + renderer chunks) isn't duplicated into two singleton copies (the
  "useMemoCache of null" failure); two-phase (off-loop instantiate/dedup, on-loop
  post-order evaluate), replaces bundleDynamicChunk, preserves the ADR 0004 settle
  bracket; as of the 2026-11-27 amendment static `<script type=module>` entries
  (external and inline) load through the same registry, so a module URL is one
  instance across static entries and `import()`, an uncalled literal `import()` is
  not fetched, and a failed module fails only its importers. **`esbuild.Build` must
  never be used on page code** — its bundler expands a non-literal relative
  `import()`/`require` as a glob over the real filesystem, bypassing plugins (a
  local-file read by untrusted page JS, v0.16.0–v0.25.0); only `esbuild.Transform`
  is allowed, and `TestNoEsbuildBundlerOnPageCode` is the tripwire. A module's source must not see
  the CommonJS wrapper it runs in: free `require`/`module`/`exports` are rewritten to
  the page's globals with esbuild `Define` (`transformModuleCJS`), and the runtime's
  neutered Node `require` global is deleted from the page world. Import maps (`internal/js/importmap.go`: `imports` + `scopes`)
  resolve through one `bridge.moduleResolve` on every path — static bundling, registry
  deps, dynamic `import()`; a classic script's or non-literal `import()` uses the
  document base as referrer, only the first import map is read, and its `integrity`
  key is not handled; 0019 is form-associated custom element reflection (the engine
  stamps an `ElementInternals` submission value onto the extraction-bound tree as
  `data-unblink-form-value`/`-invalid` — names in `internal/page` — so `dom` form
  extraction sees design-system controls without reading the JS heap; never visible
  to page JS; Amendment 1 extends it to default ARIA semantics via
  `data-unblink-default-*`, `:state()` matching, and `form="id"` ownership); 0020 is
  opt-in robots.txt enforcement (`--respect-robots`, default off so browsing for a
  user is unchanged: `internal/browser/robotsgate.go` checks every agent-directed
  navigation — the `fetchPage`/`fetchStateless`/`Submit`/`map` funnels plus each
  redirect hop via the context-carried `fetch.WithRedirectCheck` — against the
  target origin's `*` group before the request is sent, refusing with
  `ErrRobotsDisallowed` → `robots_disallowed`; a 4xx robots.txt allows, 5xx or
  unreachable disallows for a 30s TTL per RFC 9309; subresources, page-JS
  subrequests, the robots.txt/llms.txt probes, `search` and Crawl-delay are
  deliberately not gated); 0021 is
  Markdown content negotiation (a `text/markdown` response is always passed through
  as `page.KindMarkdown`, unfenced; *asking* for it — `Accept: text/markdown` on a
  `read` navigation only — is per call via `read`'s tri-state `prefer_markdown`, with
  the operator default `--prefer-markdown` provisionally off behind the single
  constant `browser.DefaultPreferMarkdown` in `internal/browser/markdownneg.go`; the
  operator default reaches stateless reads only, a session negotiates only on an
  explicit per-call true; the two representations cache under separate keys; it is
  not suppressed under `--tls-mimic`, where it breaks the Chrome header persona);
  0022 is the real-page differential corpus (the `corpus/` package + `make corpus`,
  build tag `corpus`, mirroring `wpt/`: `scripts/corpus` — a separate module —
  captures each `corpus/manifest.json` page's network responses and Chromium's
  rendered text into the gitignored `testdata/corpus/`; replay runs the full
  pipeline offline over an archive-backed transport (`browser.WithJSRoundTripper`,
  test-only in intent — it replaces the pool carrying the SSRF dial guard) with
  the page clock pinned to the capture instant (`browser.WithPageClock`) and
  scores main-content recall per feature-matrix cell; only a *consequential* replay
  loss — script, document, data, style — excuses a low score, an unusable oracle is
  refused rather than scored, a GET recorded both empty (a `<link rel=prefetch>`)
  and with a body is replayed from the body, the scorer drops what the output adds
  and `innerText` never shows (link/image targets, `[image: …]` placeholders,
  ordered-list numbers) from the tool's text but never the oracle's, and
  `CORPUS_ONLY`/`CORPUS_DEBUG`/`CORPUS_DUMP`/
  `CORPUS_OUT` drive one page; on-demand measurement, not a CI gate); 0023 is the
  render-collapse guard (`internal/browser/collapse.go`: if the content-region text
  was ≥1000 bytes before scripts ran and is under 10% of that after, and under
  512 bytes (`collapseMaxAfter`, the 2026-11-28 amendment), the render is
  discarded, the server HTML is re-parsed and returned, and `read`/`browse` report
  `render_discarded`; `Page.Rendered` then means "the tree is the rendered DOM" —
  scripts having run is `RenderDiag != nil`; a met `wait_for`/`wait_text` gate is
  never discarded and a live session's runtime tree is never swapped; because the
  guard hides an engine crash behind the static score, check `render_discarded`
  when judging a corpus page); 0024 is nominal geometry (`internal/js/geometry.go`:
  no layout, so geometry is one declared answer — `<html>`/`<body>` are the
  1280×720 viewport, any other rendered element is a viewport-wide box of **no
  height** at (0, 0), a non-rendered one (judged as `innerText` judges it) is
  empty; every geometry API and both observers agree, and the MCP server's
  initialisation instructions disclose it. A viewport-tall box was measured and
  rejected: virtualised editors then show one line). Add a new
  ADR when a decision would otherwise live only in a PR description.
  (`reference/` and `internal/config/` were empty scaffolding, deleted in
  Phase 20.)
- **WebExtensions (opt-in, ADR 0010)**: `--extension <dir|.xpi|.crx|.zip>` /
  `--extensions-dir` runtime-load a real, unmodified extension — unblink ships
  **no** extension bytes, keeping GPL tooling (uBlock Origin is GPL-3) out of the
  MIT tree the way a browser loads a user add-on. The model lives in
  `internal/webext`; the engine surface (the `chrome`/`browser` API, content
  scripts, cosmetic filtering as physical node removal, background worker +
  runtime messaging, static/dynamic `declarativeNetRequest`, and MV2
  `webRequest` blocking) in `internal/js/ext*.go`. Extensions are **rejected
  under `--disable-js`** and run in the same heap/byte/SSRF sandbox as page JS.
  **uBlock Origin Lite (MV3/DNR) is verified working** (18,249 host-evaluated
  rules, blocks real trackers, ~0.1s, no service worker); *full* uBO (MV2) is
  not viable in-process (compiling its filter lists in goja is too slow).
- **Framework rendering (flat-DOM model)**: with its JavaScript engine (on by
  default; `--disable-js` opts out) the engine renders
  mainstream SPA frameworks (React/Vue/Preact/Svelte/Lit) — a real Node/Element
  prototype chain, MutationObserver, custom-element upgrade, and an
  **encapsulating, composed Shadow DOM** (Phase 23, ADR 0005): each shadow root is a
  detached subtree (page-JS `querySelector` respects the boundary), and a compose pass
  flattens it — resolving `<slot>` distribution — into the light tree for extraction.
  Events cross the boundary correctly (composed path + `target` retargeting +
  `composedPath()`); declarative Shadow DOM (`<template shadowrootmode>`) is flattened
  on the static no-JS path. **Still permanent non-goals** (no layout engine): real
  *element* layout/geometry and CSSOM (never computed: geometry is the declared
  *nominal* model of ADR 0024, where `<html>`/`<body>` are the 1280×720 viewport,
  every other rendered element is a viewport-wide box of no height and a
  non-rendered one is empty, one answer on every geometry API and observer
  (`internal/js/geometry.go`); CSSOM is empty; `el.style` is a declaration block over the `style` attribute so inline
  writes reach the tree, but nothing is validated or cascaded), canvas/WebGL, Workers/WebSocket/IndexedDB, and Shadow-DOM *style scoping*
  (`:host`/`::slotted`/`::part`) / slot reprojection / closed-mode privacy from
  extraction. The **viewport
  environment** is the one exception (Phase 21): `innerWidth`/`screen`/
  `devicePixelRatio` are a truthful constant 1280×720@1x and `matchMedia`
  evaluates against it, so responsive code takes its real branch. Untrusted page
  JS is also bounded on heap (`--js-memory-limit`, ADR 0003), time, network bytes
  (`--js-max-bytes`, ADR 0009), and live-runtime count. See `docs/architecture.md`
  (Phases 8, 21, and 23).
