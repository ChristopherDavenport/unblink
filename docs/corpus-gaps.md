# Real-page corpus: where unblink still falls short

This is the running record of every corpus page that scores, or recently
scored, under the 0.85 pass line in `make corpus`, with what was found and what
comes next. [corpus.md](corpus.md) explains how a page is replayed and scored.
The head-to-head with Charlotte is in
[comparison.md](comparison.md#real-page-corpus-unblink-vs-charlotte).

**Updating it.** After a corpus or comparison run, change a row's scores and
status in place and add a line to the page's "History"; do not start a new
document. A status is one of:

- **fixed** (with the change that fixed it): the page passes on unblink's own merits;
- **open**: the loss is unblink's to fix and has not been;
- **decision**: a fix exists, but it changes a documented policy (an ADR), so it waits for that call;
- **budget**: the page renders, given time; at the default 5 s budget it does not finish, and its score follows the machine's speed;
- **ceiling**: the loss comes from a deliberate non-goal or a documented output rule;
- **capture**: the capture or the oracle, not the engine, is what fails;
- **harness**: the replay cannot answer what the page needs, so the score says nothing about the engine.

A page can carry two statuses when its loss has two causes, for example a fixed engine bug with a replay artefact behind it.

## Scores

`run 4` is unblink's full-mode median in `make corpus-compare` run four
(2026-11-28, [comparison.md](comparison.md)). `before` and `after` are the
worst of two `make corpus` replays (`CORPUS_REPEAT=2`, the same captures),
on main at v0.27.0 and on the corpus-gaps stack of 2026-11-28 respectively.
The `after` column uses the new scorer (bare URLs the page displays are
kept), so a change in it is partly the scorer's. Budget-bound pages
(`discourse-meta`, `github-repo`) move with the machine's speed: re-run main
beside the stack before reading a change in them.

| page | run 4 | before | after | bucket after | status |
|---|---|---|---|---|---|
| emberobserver | 0.000 | 0.000 | 0.997 | pass | fixed: `setAttributeNS` |
| mastodon-explore | 0.000 | 0.000 | 0.000 | d | harness (+ ceiling: regex `v` flag) |
| swagger-petstore | 0.000 | 0.000 | 0.980 | pass | fixed: `NamedNodeMap`, document methods honour `this` |
| crates-home | ~0 | 0.000 | 0.960 | pass | fixed: stylesheet `load` |
| crates-serde | ~0 | 0.000 | 0.922 | pass | fixed: stylesheet `load` |
| hackerweb | ~0 | 0.002 | 0.002 | d | capture (+ fixed: window `load` ordering, `Worker` left undefined) |
| owid-life-expectancy | 0.252 | 0.252 | 0.268 | d | ceiling: its chart needs an element height (ADR 0024) |
| discourse-meta | 0.498 | 0.469 | 0.23–0.30 | d | budget: goja WeakMap cost (upstream) |
| dw-persian | 0.490 | 0.490 | 0.842 | d | fixed: redefinable `document` attributes, timer pull-in; harness: consent script query |
| caniuse-grid | 0.739 | 0.739 | 0.959 | pass | fixed: object listeners, upgrade on clone |
| vue-realworld | 0.812 | 0.812 | 0.977 | pass | fixed: list items inside a link |
| angular-home | 0.724 | 0.724 | 0.724 | b | ceiling: WebAssembly, `aria-hidden` |
| github-repo | 0.681 | 0.695 | 0.46–0.77 | ? | budget: regexp2 `/i` compile cost (upstream); ceiling: oracle, `aria-hidden` |
| bundlephobia-react | 0.709 | 0.709 | 0.880 | pass | fixed: touching buttons separated |
| hn-algolia | 0.709 | 0.709 | 0.988 | pass | fixed: scorer kept displayed URLs |
| htmx-lazy-load | 0.804 | 0.804 | 0.990 | pass | fixed: timers inside the budget pulled in, in virtual time |
| tagesschau | — | 0.973 | 0.956 | pass | known cost of the IntersectionObserver fix |
| spectrum-wc-button | — | 0.900 | 0.914 | pass | open: render discarded (recall = static on main too) |
| bbc-arabic, devto-home, npr-news | — | 0.850, 0.863, 0.870 | 0.850, 0.863, 0.867 | pass | not investigated; pass narrowly |

Over all 113 pages, with main re-run beside the stack on the same machine
(2026-11-28), the stack moves `make corpus` from 97 to 106 passes and mean
full-mode recall from 0.929 to 0.973. Bucket d (excused by replay loss) goes
from 7 pages to 5. No page fell by more than run-to-run noise. `tagesschau`
fell 0.973 → 0.956 and still passes (see its section). `discourse-meta` is
budget-bound. Total read time rose 11% (115 → 128 s). The 14 pages that now
render more account for 3 s of it. On the other 99 the median read fell
(255 → 227 ms), and their total rose 10%, mostly on a few heavy pages that now
run timers they used to skip.

## Policy changes made, and the rule they follow

Four changes loosened documented rules. Each was taken only where the result
stays an honest browser, meaning one that says nothing false to the page or
to the agent:

1. **Virtual time (ADR 0004, amended 2026-11-28).** Fast-forwarding a timer
   used to run it early by the page's own clock. Now the page's clock first
   jumps to the instant the timer was due, and every timer already due by
   then runs once, late, in order. No callback can observe itself running
   early. Stepping the clock through every due time was tried and rejected:
   a short interval then ticked once per period on the way.
2. **Timers inside the budget are pulled in (ADR 0004, amended 2026-11-28).**
   This is honest only because of (1). It is what fixed `htmx-lazy-load`, and
   it steadied `dw-persian`.
3. **Nominal geometry (ADR 0024).** All-zero geometry told page code every
   element was hidden. Every rendered element is now a viewport-wide box of no
   height, an unrendered one is empty, and every API and observer agrees. The
   MCP server's initialisation instructions disclose it. A viewport-tall box
   would have fixed `owid-life-expectancy`, but it truncated virtualised code
   samples (lit.dev, react.dev). A height would be an invented measurement, so
   owid is a ceiling under this model.
4. **`Worker` is undefined.** The inert stub claimed workers that never ran.
   Pages now take their own fallback, as hackerweb does (its fallback
   request is not in the capture).

Still open in the same spirit: `navigator.serviceWorker` is a stub whose
`register()` resolves, which claims a capability the engine does not have.
Removing it needs its own corpus run (pages await `serviceWorker.ready`).

## Upstream fixes waiting

Both fixes are ready on branches in forks, with no upstream PR opened yet.
Adopting one means an upstream PR, then a reviewed version bump under ADR
0002. A `replace` directive is not allowed: it would break
`go install <module>@version`. Each branch carries a regression benchmark, and
the dependency's own test suite passes on it.

| dependency | branch | what it fixes | what it would solve here |
|---|---|---|---|
| `github.com/dop251/goja` | [ChristopherDavenport/goja `fix/weakmap-per-map-cleanup`](https://github.com/ChristopherDavenport/goja/tree/fix/weakmap-per-map-cleanup) (2d31bf9, on upstream `516d13c`) | WeakMap operations cost in proportion to the neighbouring maps' entries | `discourse-meta` 0.23–0.76 between runs → 0.979 on 4 of 4 runs |
| `github.com/dlclark/regexp2/v2` | [ChristopherDavenport/regexp2 `fix/ignorecase-fold-table`](https://github.com/ChristopherDavenport/regexp2/tree/fix/ignorecase-fold-table) (b5fd1d8, on upstream `c549261`) | compiling an `/i` class visits every rune of its ranges | `github-repo` render 5.6 s → 1.35 s, out of the budget; recall 0.695 → 0.733 under the old scorer, about 0.81 with the current one; 8% of `owid-life-expectancy`'s render CPU |

- **goja WeakMap.** `(*weakMap).get/set/has/remove` call `weak.Make(wm)` on
  every operation, and `set` adds one `runtime.AddCleanup` per entry. Both
  walk the span's list of specials, which holds the specials of every object
  sharing the span, so an operation costs about as much as the neighbouring
  maps' entries. Ember/Glimmer uses WeakMaps heavily. A CPU profile of
  `discourse-meta` puts 26% of all CPU in
  `runtime.(*mspan).specialFindSplicePoint`. Which maps share a span varies
  with allocation order, and that is the page's run-to-run instability. The
  branch makes one weak pointer and one cleanup per map, over a separately
  allocated key set; `BenchmarkWeakMapGetWithLargeNeighbour` goes from
  520 µs to 1.4 µs per probe. To adopt: open the PR against `dop251/goja`,
  and once it is merged bump the pseudo-version pin in `go.mod` as its own
  reviewed change (ADR 0002).
- **regexp2 case-insensitive classes.** For an `IgnoreCase` pattern,
  `(*CharSet).addCaseEquivalences` called `tryFindCaseEquivalences` for every
  rune of every class range, so `.`, `\S` or a negated class cost 10–40 ms to
  compile. GitHub's router compiles `new RegExp("^/blob/([^\\/]+)…", "i")` and
  its siblings about 500 times per render, about 5.9 s in all. The branch
  visits only the runes whose simple fold is not themselves, from a table
  built once per process; the result is identical, since
  `tryFindCaseEquivalences` returns nothing for any other rune.
  `BenchmarkCompileIgnoreCaseNegatedClass` goes from 10.5 ms to 0.24 ms. The
  loop is the same in v2.11.0, our version, and v2.13.3. To adopt: open the PR
  against `dlclark/regexp2`, and once it is in a release bump the indirect
  `github.com/dlclark/regexp2/v2` requirement. goja takes regexp2 as a
  dependency, so no goja change is needed.

## Harness work open

- **Capture what a different feature-detection branch loads.** The engine
  lacks the regex `v` flag, so Mastodon's polyfill loader imports
  `emoji-_tOAC-f3.js`, which Chromium never fetched. The import rejects,
  startup awaits it, and the page renders nothing. After capture,
  `scripts/corpus` could scan the captured first-party scripts for literal
  relative `import("./…")` targets and Vite's `__vite__mapDeps` list, then
  fetch the same-origin ones Chromium skipped (bounded, flagged as
  capture-fetched). On a copy of the capture with that one file added, the
  page scores 0.896 with the engine unchanged. Needs network and a
  recapture.
- **Record worker traffic.** The capture attaches to the page target only
  (`scripts/corpus/capture.go`), so a Worker's own requests (hackerweb's
  stories, Mastodon's `/api/v1/custom_emojis`) are never archived. It needs
  `Target.setAutoAttach` with `flatten` and `waitForDebuggerOnStart`,
  Network enabled on each worker session, then
  `Runtime.runIfWaitingForDebugger`. Needs a recapture.
- **Long-polls.** `discourse-meta`'s message-bus poll carries a random client
  id and was still in flight in Chromium at the snapshot, so replay can never
  answer it, and it counts as a consequential loss. A lost request whose
  archive counterpart, same path apart from that id, was "in flight at
  snapshot" could be counted as failed at capture instead.
- **Requests keyed on state the capture lacks.** `dw-persian`'s consent
  script adds `__cmpfcc=1` to its URL when `document.cookie` is non-empty.
  The cookie came from `Set-Cookie` headers Chromium withholds from DevTools,
  so the archive has only that variant. bundlephobia's Carbon ad adds
  `&v=true` when its slot is at least half visible, and with no layout every
  slot is. Both miss on the query. A tolerance for one extra or missing flag
  parameter is possible but risky. Live, both requests are answered.

## Per page

### emberobserver: fixed

- Class: engine gap. Ember's renderer calls `setAttributeNS` for SVG icons'
  `xlink:href` and threw `Object has no member 'setAttributeNS'`, aborting
  the first render. The one lost request was trackjs reporting that crash,
  so the page sat in bucket d. Now error reporters count as harmless.
- Ruled out: data loading (all four `/api/v2` XHRs replayed exactly); the
  never-requested GA/GTM.
- History: 2026-11-28, fixed in `corpus-gaps/attr-ns` (0.000 → 0.997).

### mastodon-explore: harness, ceiling

- Class: replay artefact caused by an engine feature gap. The polyfill loader
  runs `` `unicodeSets` in RegExp.prototype || await import(`./emoji-….js`) ``
  inside the `Promise.all` that startup waits on. goja has no `v` flag, so
  unblink takes the polyfill branch, whose chunk was never captured.
- Ruled out: claiming `unicodeSets`. The app would then compile
  `\p{RGI_Emoji}` with `v`, which goja rejects, and a regex-compat layer is
  out per ADR 0017. The 9 never-requested requests all follow once startup
  proceeds.
- Also found, and fixed in `corpus-gaps/idb-prototypes`: the IndexedDB
  stand-in's methods were not on `IDBObjectStore.prototype`, so the `idb`
  library's shortcuts were undefined (`Value is not an object`). With the
  chunk added to a copy of the capture, the page scores 0.896 either way. The
  next request it makes (`/api/v1/custom_emojis`) comes from a Worker in
  Chromium, so it is not archived.
- What remains past 0.896: each post's counters ("10 / 211 / 275") meet
  digit to digit, and the inline-separation rule keeps them together. That
  is deliberate.
- Next: the capture change in "Harness work open". The page should then pass
  at about 0.90.

### swagger-petstore: fixed

- Class: engine gap, two bugs. DOMPurify's clobbering check
  (`attributes instanceof NamedNodeMap`) threw, and React unmounted the
  app. Behind that, DOMPurify borrows `document.getElementsByTagName` and
  calls it on its `DOMParser` document. The method ignored `this`, so
  DOMPurify sanitised the live page, removing its form, and returned the
  page's body as every description.
- Ruled out: replay. The lost requests were a consent manager, GA and the
  GA4 collector.
- Remaining: the server select's options run together (`select` is opaque
  to inline separation, by design).
- History: 2026-11-28, fixed in `corpus-gaps/dompurify` (0.000 → 0.931,
  0.980 with the new scorer).

### crates-home, crates-serde: fixed

- Class: engine gap. Vite's preload helper inserts a `<link rel=stylesheet>`
  per CSS dependency and awaits its `load` before `import()`. The engine
  never fired it, so the route chunk and the API calls were never requested.
  It failed silently: no error, no lost request.
- Ruled out: the capture (all 200s, API JSON archived, oracle healthy) and
  CSP (the inline hashes match). Charlotte's ~0 is its own: it reads at
  `load`, before this client-only app boots.
- History: 2026-11-28, fixed in `corpus-gaps/stylesheet-load` (0.000 → 0.960
  and 0.897; 0.922 for serde with the new scorer).

### hackerweb: capture

- Class: capture. The stories come from `api.hackerwebapp.com` via a Worker,
  and the capture records neither the worker script's body (in flight at
  snapshot) nor its requests. No tool can score this page from this capture.
- Two engine bugs found on the way, both fixed:
  - window `load` fired before a script-inserted script had run, so the
    bundle's `window.onload = hw.init` never ran
    (`corpus-gaps/load-waits-inserted-scripts`);
  - the inert Worker stub defeated the page's XHR fallback
    (`corpus-gaps/no-worker-stub`). The page now makes that request. Chromium
    made it from inside its worker, so the capture lacks it and the page is
    in bucket d.
- Next: record worker traffic, or capture the fallback request, and recapture.

### owid-life-expectancy: ceiling

- Class: engine gap, then a geometry gate. The Grapher mounts only when
  usehooks-ts reports it visible, which needs `observer.thresholds` (fixed in
  `corpus-gaps/io-options`). It then renders only once its element has a
  non-zero width *and* height (`_K(..., {preserveLastNonZeroBounds: true})`).
  Under nominal geometry (ADR 0024) a box has no height.
- Measured: with viewport-tall boxes the page reaches 0.968 at a 20 s budget,
  and 0.338 at 5 s, because the related charts below the fold then mount
  too. Those boxes broke virtualised code samples elsewhere, so they were not
  kept.
- Ruled out: replay (only beacons were lost before the observer fix);
  SVG/canvas (the missing text is DOM and SVG `<text>`); the memory guard;
  the collapse guard.
- Side effect: with the observer working, below-the-fold related-chart
  blocks fetch 10 first-party JSON files Chromium never requested, so the
  page stays in bucket d.
- Next: none under the current model. Revisit only if a height can be given
  without inventing a measurement.

### discourse-meta: budget (upstream)

- Class: engine gap (speed). Every run hits the render budget with about 14
  of 30 topics listed. `CORPUS_JS_TIMEOUT=20s` scores 0.979, so the page is
  slow to render, not unable to. The cause is the goja WeakMap cost in
  "Upstream fixes waiting", and that is also the source of the instability
  (0.43–0.76 between runs).
- Ruled out: the message-bus loss, which does not gate content.
- Next: the goja branch in "Upstream fixes waiting": open its PR, then bump the pin.

### dw-persian: fixed, harness

- Class: engine gap. The app runs
  `document.__defineGetter__("referrer", …)`, and a non-configurable
  `referrer` threw `Cannot redefine property`. React's error boundary showed
  only "Something went wrong" (with no `console.error`), the collapse guard
  discarded the render, and recall equalled static. Fixed in
  `corpus-gaps/redefinable-props`: every `document` attribute is now
  configurable, except `document.location` and `location.href`.
- The consent banner used to make the score swing (0.552–0.842). Its script's
  first `cmp.php` URL lacks the `__cmpfcc=1` that Chromium's carried (see
  "Requests keyed on state the capture lacks"). The retry, which matches,
  waits 100 ms, longer than the 60 ms quiet window, so it landed only on slow
  runs. Since `corpus-gaps/timer-pull-in` the retry is pulled in and runs in
  virtual time, and the page scores 0.842 on every run. Live, the first
  request is answered. Past 0.842 the loss is inline-separation spaces
  Chromium does not show (deliberate). It stays in bucket d only because the
  first consent request is lost.
- Next: nothing on the engine side.

### caniuse-grid: fixed

- Class: engine gap, two bugs that break Lit. `addEventListener` dropped
  `{handleEvent}` objects, which is how Lit registers every `@event`
  binding. `importNode` did not upgrade custom elements, so `.model` set on a
  clone before insertion was lost.
- Ruled out: replay. The notes POST was answered exactly; only GA4 beacons
  were lost.
- Remaining: `<option>`s run together, and the oracle's own glued
  "alignedUsage relativeDate" is the inline rule.
- History: 2026-11-28, fixed in `corpus-gaps/lit-listeners` (0.739 → 0.959).

### vue-realworld: fixed

- Class: output rule. Markdown cannot nest a list in a link, so the converter
  writes the card's tag `<ul>` as spans, and inline separation ran before
  that and treated them as blocks: "Read more...aidatasciencemachinelearning".
- Remaining: "Popular Tags" pills are glued in Chromium's `innerText` (CSS
  margins only), so the separated output misses three shingles. That is the
  inline rule's purpose; Charlotte loses them too.
- History: 2026-11-28, fixed in `corpus-gaps/list-in-link` (0.812 → 0.977).

### angular-home: ceiling

- Class: non-goal and output rule. About 68 of 93 missing shingles are the
  two code samples, rendered only by Shiki's Oniguruma WASM engine
  (`WebAssembly is not defined`). About 25 are Material Symbols ligature
  words inside `aria-hidden` icons, which unblink drops by rule.
- Ruled out: replay (14/14 exact) and the oracle (healthy). Charlotte's
  0.727 fits the same two losses.
- Now in bucket b (the harness counts WebAssembly as a non-goal).

### github-repo: budget (upstream), ceiling

- Class: engine gap (speed) plus oracle artefacts. The sidebar (releases,
  contributors, languages) stays empty because the render hits the budget
  compiling `/i` regexes (see regexp2 above). `CORPUS_JS_TIMEOUT=20s`
  renders it.
- Ceiling: `innerText` runs the file table's cells together ("apiapi:
  promote …"), about 60 shingles no cell-separating tool can match. That is
  likely why Charlotte scores 0.5. The counters are `aria-hidden` (about
  12).
- The scorer used to drop the repository's displayed homepage URL (fixed in
  `corpus-gaps/scorer-visible-urls`, 0.695 → 0.774). With the regexp2 fix
  as well: 0.811.

### bundlephobia-react: fixed

- Class: output rule. Adjacent version buttons met digit to digit
  ("19.1.919.1.10"). Touching buttons are now always separated, like table
  cells.
- Ruled out: the "consequential" lost chunk, which is Amplitude analytics,
  loaded only for a UA that is not headless.
- Remaining: the Carbon ad (see "Requests keyed on state the capture
  lacks"); the CSS-uppercased logo.
- History: 2026-11-28, fixed in `corpus-gaps/button-separation`
  (0.709 → 0.880).

### hn-algolia: fixed (scorer)

- Class: scorer. Every missing shingle was a story's URL, which the page
  shows as text and the scorer stripped as a bare URL. Charlotte had the
  same loss.
- History: 2026-11-28, fixed in `corpus-gaps/scorer-visible-urls`
  (0.709 → 0.988).

### htmx-lazy-load: fixed

- Class: engine gap in the settle policy. The demo's fake server answers
  after 2 s, and a timer between the quiet window and the clamp deadline was
  neither waited for nor run. Fixed by pulling such timers in, in virtual
  time (`corpus-gaps/virtual-time`, `corpus-gaps/timer-pull-in`):
  0.804 → 0.990.
- Ruled out: the oracle (Chromium really loaded the result), replay (9/9
  exact) and the htmx boot (all events fire). Charlotte ties at 0.804
  because it snapshots early.

### tagesschau: known cost

- With `IntersectionObserver` thresholds present, every observed element
  counts as visible, because there is no layout. So the below-the-fold video
  players start and insert their durations ("00:28 Min") between labels the
  oracle reads as adjacent: 0.973 → 0.956, still a pass. The content added is
  real.

### spectrum-wc-button: open

- Passes at 0.914, but its recall equals its static recall on main and on
  the stack, and the stack's report shows `render_discarded`. Its render
  collapses and the server HTML is what passes. Not investigated.
