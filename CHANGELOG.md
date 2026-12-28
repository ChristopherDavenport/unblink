# Changelog

All notable changes are recorded here. Earlier history lives in the phase log of
[docs/architecture.md](docs/architecture.md).

## v0.30.0 — 2026-12-28

### Changed

- **The module path is now `github.com/ChristopherDavenport/unblink`**, with the
  capitals of the GitHub account. It was declared in lowercase, so installing by
  the repository's real name failed with a go.mod path mismatch. Install with
  `go install github.com/ChristopherDavenport/unblink/cmd/unblink@latest`; the
  lowercase path only works for v0.29.1 and earlier, pinned by version. Docker
  image names stay lowercase, as registries require.

## v0.29.1 — 2026-12-27

### Security

- **A page could get a live image or raw HTML past the image-beacon defang.**
  Affected versions: v0.16.0 (the first public release) through v0.29.0. Safe
  output rewrites Markdown images to inert text, because an agent host that
  renders Markdown fetches an image's URL with no click, and page text must
  never become an HTML element for the same reason. Four things got through:
  - an image with a `]` in its `alt` text, or nested brackets in a page title:
    the pattern that finds images stopped at the first `]`;
  - a link `title` ending in a backslash, which escaped its own closing quote,
    so that an `<img>` in the title became raw HTML;
  - a page title with a backslash before a `<`;
  - a `|` in a link title or a code span inside a table, which ended the cell
    and cut the link or code span in half.

  It takes a host that renders the Markdown unblink returns and loads remote
  images. Titles, `alt` text and code in tables are now escaped as page text is,
  and `DefangImages` matches brackets instead of using a pattern. Tables with a
  `|` in inline code also keep their columns now.

  Not covered: a document the server itself sends as Markdown is passed through,
  and only its inline images are defanged, not raw `<img>` tags or reference
  images (`![alt][ref]`).

## v0.29.0 — 2026-12-27

### Changed

- **regexp2 v2.11.0 → v2.18.0: case-insensitive regexes compile about 350×
  faster.** goja compiles page regexes with regexp2, which visited every rune
  of a character class to look for case variants, about 25 ms for a class like
  `[^/]`. GitHub's router compiles hundreds of those per page, so repository
  pages ran out of render budget. The `github-repo` corpus page now finishes
  (5.6 s → 2.5 s, recall 0.537 → 0.811), and the whole corpus reads in 143 s
  instead of about 197 s.
- **Link titles in Markdown are capped at 100 characters.** A longer `title` is
  cut at a word and ends in `…`. GitHub's file tables put each commit's whole
  message in its link's title, beside a link text that is already the first
  line. On the `github-repo` corpus page the full read goes from 33 kB to 19 kB.

### Fixed

- **`\d-` in a regex with the `u` flag was made a syntax error.** The engine
  rewrote a hyphen after `\s`, `\d` or `\w` to `\-` in all page source, to work
  around a goja bug since fixed upstream. Outside a character class that escape
  is invalid under the `u` flag. The older regexp2 accepted it; the new one does
  not, and scripts carrying ajv's date-time format failed to load. The rewrite
  is gone ([ADR 0017](docs/decisions/0017-regex-class-hyphen-rewrite.md)).
- **A `go install` build told MCP clients it had no version.** The server's
  `serverInfo.version` came from the release-only `-ldflags` override, so a
  binary built with `go install …@vX.Y.Z` reported an empty version while
  `--version` printed the right one. Both now come from the same lookup: the
  override when set, else the module version in the build info.
- **UTF-8 scripts and JSON served without a charset were read as
  windows-1252.** The encoding of an undeclared body was guessed from its first
  1024 bytes, and pure ASCII there meant windows-1252. A minified bundle or an
  API response is often ASCII for far longer than that, so its later strings
  turned to mojibake, and a non-ASCII identifier became a syntax error that
  took down every module importing the file (alphaxiv.org's entry module, a
  chunk shared by most of GitHub's). A body that is valid UTF-8 as a whole is
  now read as UTF-8; a declared charset still wins. Pages whose scripts used to
  fail this way now run them, and so can take longer to render.
- **A burst of `fetch error … context canceled` warnings after a read.** Module
  preloads the page never imported stayed queued when its render settled, and
  each one was then requested under the finished call's cancelled context and
  logged. The render now cancels its own network when it returns and drops the
  queue, and a request its caller cancelled is logged at debug.
- **`blob:` and `data:` URLs in page JS went to the HTTP client.**
  `URL.createObjectURL` returned one constant string, and fetching it failed
  with `unsupported protocol scheme "blob"`. Object URLs are now real: unique,
  revocable, and answered from memory for `fetch`, `XMLHttpRequest`, inserted
  scripts and `import()`, under the same CSP rules as a browser. `fetch` and
  `XMLHttpRequest` of a `data:` URL are answered locally as well.

## v0.28.0 — 2026-11-28

### Fixed

- **`setAttributeNS` and the other namespaced attribute methods were
  missing.** Ember's renderer sets an SVG icon's `xlink:href` with
  `setAttributeNS`, and the `TypeError` aborted the app's first render, so the
  `emberobserver` corpus page rendered nothing (recall 0.000 → 0.997).
  `getAttributeNS`, `hasAttributeNS`, `setAttributeNS` and `removeAttributeNS`
  now work on every element. A script's attribute is stored under its qualified
  name, as `setAttribute` stores it. The namespace URI is recovered from the
  `xlink`, `xml` and `xmlns` prefixes, so a parsed `<use xlink:href>` is found
  as well. Any other namespace is matched on the local name alone.
- **A script-inserted `<link rel=stylesheet>` never fired `load`.** Vite's
  preload helper inserts one per CSS dependency of a route and waits for its
  `load` or `error` before importing the route's code. Neither event came, so
  crates.io never requested its route chunk or its API data and rendered only
  its title (`crates-home` 0.000 → 0.960, `crates-serde` 0.000 → 0.897). Such a
  link now fires `load` on a later task, inside the settle bracket. Nothing is
  fetched, because there is no CSSOM to apply the sheet to.
- **Window `load` fired before scripts that other scripts had inserted.**
  `DOMContentLoaded`, `readyState` "complete" and `load` were dispatched back
  to back once the document's own scripts had run, while a script an inline
  script had inserted was still being fetched. A bundle that ends with
  `window.onload = init` (hackerweb's) then never ran its init. As in a
  browser, `readyState` "complete" and `load` now wait until every script and
  stylesheet inserted before them has loaded or failed. `DOMContentLoaded` is
  unchanged. `hackerweb` still scores ~0 under replay: its data comes from a
  Worker whose requests the capture does not record.
- **The `idb` library's shortcut methods were undefined.** The IndexedDB
  stand-in kept each object store's and index's methods on the instance, and
  `IDBObjectStore.prototype` and `IDBIndex.prototype` were empty. `idb`
  creates `db.get`, `db.count`, `db.put(storeName, …)` and the `…FromIndex`
  forms only for method names it finds on those prototypes, so each call threw
  `Value is not an object` (Mastodon's emoji database, after `await
  db.count(…)`). The methods now live on the prototypes, as in a browser.
- **DOMPurify sanitised the live page instead of its own copy.** DOMPurify
  borrows `getElementsByTagName` and the other query methods from `document`
  and calls them on the document its `DOMParser` made. Those methods ignored
  `this` and searched the live page, so DOMPurify found the page's own body,
  stripped forbidden elements and attributes from it (Swagger UI lost its
  form), and returned the page's markup as each "sanitised" fragment. The
  document's query methods now search the document they are called on.
  `el.attributes` is now a `NamedNodeMap`, and the interface exists: without it
  DOMPurify's clobbering check threw, and React unmounted Swagger UI
  (`swagger-petstore` 0.000 → 0.931). Neither bug crossed an origin, since
  both documents belong to the same page. The corruption did reach what the
  agent was shown.
- **A list inside a link ran its items together.** Markdown cannot nest a list
  in a link or a heading, so the converter writes its `ul`/`ol`/`li` there as
  spans. Inline separation ran before that and treated them as blocks, so a
  card's tag list came out glued to the text before it: "Read
  more...aidatasciencemachinelearningpython" (`vue-realworld` 0.812 → 0.977).
  Inside an inline element or a heading, list items are now separated like
  any other touching inline pieces, by the same rules. Lists elsewhere are
  unchanged.
- **Page code could not redefine `document` properties.** In a browser,
  `document.referrer`, `document.cookie`, `document.title` and the rest are
  attributes on `Document.prototype`, and a page may shadow them. The engine
  defined them as non-configurable own properties, so dw.com's
  `document.__defineGetter__("referrer", …)` threw "Cannot redefine property".
  React's error boundary then replaced the page with its error message, and
  the render-collapse guard returned the server HTML (`dw-persian` 0.490 →
  0.554–0.842 across repeats). They are now configurable. Consent managers
  that wrap `document.cookie` hit the same error. A redefinition only changes
  what page code reads: cookie rules are enforced behind the engine's own
  setter. `document.location` and `location.href` stay non-configurable
  (`[LegacyUnforgeable]`), so a navigation through them is always reported.
- **`IntersectionObserver` had no `root`, `rootMargin` or `thresholds`.** Hooks
  such as usehooks-ts' `useIntersectionObserver` count an entry as visible only
  when its ratio reaches one of `observer.thresholds`, so with the attribute
  missing nothing ever counted as visible and content behind it never mounted.
  The three attributes now reflect the constructor's options as in a browser,
  with the same `RangeError` and `SyntaxError` for invalid ones. Every observed
  element is still reported fully visible, since there is no layout. Lazy
  widgets below the fold therefore start too: on `tagesschau` the video
  players now add their durations (0.973 → 0.952, still a pass).
  `owid-life-expectancy` needs this and a non-zero element size as well, so
  its score is unchanged (0.252).
- **Lit's event bindings never fired.** `addEventListener` silently ignored a
  listener that was an object with `handleEvent` rather than a function. Lit
  registers every `@event=` binding that way, so all of them were dead on
  every Lit page. Object listeners now work on elements, the document and the
  window, with `handleEvent` looked up at each call as the DOM standard
  requires.
- **A cloned custom element was not upgraded until it was inserted.**
  `document.importNode` and `cloneNode` now upgrade defined custom elements in
  the copy before returning it, as a browser does. A clone of a template's
  content is still left un-upgraded. Lit sets `.model` on cloned elements
  before inserting them, and an element that was not yet upgraded lost the
  value. Together with the listener fix this is `caniuse-grid` 0.739 → 0.959:
  the usage panel and the numbered notes now render.
- **Touching buttons whose labels were numbers ran together.** Inline
  separation never puts a space between two digits (a number can be rendered
  one digit group at a time), so a row of version buttons read
  "19.1.919.1.1019.2.0". Adjacent buttons are now always separated, as table
  cells already were: a control is never part of another control's number
  (`bundlephobia-react` 0.709 → 0.880).
- **A fast-forwarded timer ran early by the page's own clock.** When the
  settle runs a pulled-in timer as soon as the page is quiet, it now first
  moves the page's clock (`Date.now()`, `performance.now()`, event
  timestamps) to the instant the timer was due. Every shorter timer already
  due by then runs first, once, late. This is virtual time, like
  headless Chromium's virtual-time budget: a callback scheduled for 7 s sees
  7 s pass instead of 100 ms, and no callback ever runs before its due time.
  The page's clock ends up ahead of the wall clock by the time skipped, at
  most 30 s per step (ADR 0004, amended 2026-11-28). No corpus page's recall
  moved.
- **Content behind a timer shorter than the budget was lost.** Only a timer
  that would outlast the timer-clamp deadline (about 4.4 s at the default
  budget) was pulled into the render, so content behind a 7 s timer arrived
  and content behind a 2 s one did not. A one-shot timer of 50 ms or more is
  now pulled in at its own delay, under the same bounds as before (never over
  30 s, three times per callback), and fast-forwarded in virtual time
  (`htmx-lazy-load` 0.804 → 0.990; `dw-persian` steady at 0.842). Pages send
  a few more of the requests a browser would send in that time, mostly
  analytics beacons.
- **Page scripts were told every element was hidden.** Element geometry was
  all zeros, and on the web platform a zero box means "not rendered": jQuery's
  `:visible` was false everywhere, `offsetParent` was always null, and the
  engine's own IntersectionObserver contradicted it. Geometry is now one
  declared model (ADR 0024). `<html>`/`<body>` are the 1280×720 viewport, every
  other rendered element is a viewport-wide box of no height, and an element
  that would not be rendered (hidden, `display:none`, a closed dialog or
  details, detached) is empty. `getBoundingClientRect`, `getClientRects`, the
  `offset*`/`client*`/`scroll*` sizes, `offsetParent`, ResizeObserver and
  IntersectionObserver give that one answer. The boxes have no height on
  purpose: a viewport-tall box was measured too, and it made virtualised code
  editors show one line. No corpus page moved by more than noise.
- **The MCP server says what it is.** Its initialisation instructions now tell
  a client that unblink runs page JavaScript in its own engine with no layout,
  what page scripts see (nominal geometry, virtual time), and which APIs are
  absent, so a result is not taken for a full browser's.
- **`Worker` and `SharedWorker` are no longer inert stubs.** Construction
  succeeded and messages went nowhere, which told a page it had a worker when
  nothing ran. A page that falls back when a worker cannot start never fell
  back: hackerweb's `try { new Worker(…) } catch { XHR }` never loaded its
  stories, even live. Both are now undefined, as for any API the engine lacks,
  so feature detection and guarded construction take the page's main-thread
  path. Pages that use a worker for search (svelte.dev, lit.dev) now report
  `Worker is not defined` in `js_errors` where they used to wait silently. No
  corpus page's recall moved.

### Changed

- **The corpus harness counts lost error reports and GA4 beacons as
  harmless.** A lost request excuses a low score into bucket d only when its
  response could have changed the page. Error reporters (trackjs, Bugsnag,
  Rollbar, Raygun, Honeybadger), Google Analytics 4's `www.google.com/g/collect`
  collector and Google's ad-conversion paths cannot. The same goes for the
  `opensearch.xml` description, which Chromium fetches for itself. Each of
  those had hidden an engine bug behind "replay incomplete":
  `emberobserver`'s lost request was trackjs reporting its crash, and
  `swagger-petstore` and `caniuse-grid` lost only GA4 beacons. A
  `WebAssembly is not defined` error now lands in bucket b with the other
  declared non-goals (`angular-home` a → b). Recall does not change.
- **The corpus scorer keeps URLs the page displays.** Before tokenising a
  tool's output, the scorer drops what `innerText` never shows, bare URLs
  included. That also removed URLs that are visible text: hn.algolia's story
  domains, a GitHub repository's homepage link, an API spec's server URL.
  The oracle keeps those, and no tool could match them. A bare URL now stays
  when its words appear in the page's visible text. It still goes when they
  don't. `corpus-compare` scores every tool the same way. Over the 113 pages
  mean recall rises 0.958 → 0.965 and no page's score falls (`hn-algolia`
  0.709 → 0.988, `redoc-demo` and `htmx-home` to 1.000, `github-repo` 0.695 →
  0.774). Corpus numbers from before this change are not comparable with
  later ones.
- **The corpus report shows when a render was discarded.** A page whose
  render the collapse guard threw away (ADR 0023) scores the same as
  `render=false`. Nothing said so: `dw-persian`'s error boundary swallowed its
  script error. `render_discarded` is now in each page's JSON, on the
  `CORPUS_DEBUG` render line, and in the notes under a low-scoring page.

## v0.27.0 — 2026-11-28

### Security

- **Untrusted page JavaScript could read an HttpOnly cookie.** Affected versions:
  v0.16.0 (the first public release) through v0.26.0. The cookie jar recorded
  HttpOnly as a set of names per domain, and any write of the same name without
  HttpOnly removed the name from it, including a write from `document.cookie`.
  A page that ran `document.cookie = "sid=x; path=/elsewhere"` could then read
  the server's HttpOnly `sid` through `document.cookie` and send it to any
  origin; a same-path write could also overwrite or delete it. It needed
  JavaScript rendering (the default) and hostile script on a page of the
  cookie's site (a third-party script the page includes is enough);
  `--disable-js` was not affected. HttpOnly is now recorded on
  each stored cookie, and `document.cookie` follows RFC 6265bis: a read hides
  exactly the HttpOnly cookies the page's URL sees (a same-named cookie on
  another path stays visible), and a write is ignored when it carries
  `HttpOnly` or would replace or delete an HttpOnly cookie with the same name,
  domain and path. A server's `Set-Cookie` can still replace one.

### Added

- **`CompressionStream` and `DecompressionStream`.** They were left out until a
  page needed one, and angular.dev's bundle does: `DecompressionStream is not
  defined` was the `angular-home` corpus page's script error. Both support
  `gzip`, `deflate` and `deflate-raw` as TransformStreams over Go's codecs; any
  other format is a TypeError. Decompression runs chunk by chunk, so input split
  into single bytes decodes the same as one chunk, and corrupt data, a truncated
  stream or bytes after its end error the stream with a TypeError, as the spec
  requires. Page JS chooses the input, so decompressed output is charged to the
  `--js-max-bytes` budget and one stream stops at 64 MiB: a decompression bomb
  errors the stream and is reported in `js_errors` instead of filling the heap.
  A `TransformStream`'s `transformer.cancel` now runs when its readable side is
  cancelled or its writable side aborted. On `angular-home` the next error is
  `WebAssembly is not defined`, so its recall is unchanged (0.724).

- **`interact` can wait for the result of its action.** New `wait_for` (CSS
  selector), `wait_text` and `wait_timeout` parameters, the same as `read`'s,
  hold the settle after the event open until the selector resolves or the text
  appears, and the result reports `wait_met`. Without them, a result that
  arrives after the page goes quiet (a debounced search, a polled job status)
  was missing from the summary and the agent had to guess when to read again.

- **`forms` lists fields outside any form, and every field has a label and a
  selector.** A login or search box a script renders without a `<form>` was
  only visible in `raw_html`: `controls` skips text inputs, selects,
  checkboxes and textareas, and `forms` walked `<form>` elements only. The
  `forms` result now carries `formless_fields` (capped at 200, with
  `formless_total` and `formless_truncated`), and `browse` counts them as
  `counts.formless_fields`. Each field, in a form or not, has a `label` (its
  accessible name from `aria-labelledby`, `aria-label`, `<label for>` or a
  wrapping `<label>`, `title`, then `placeholder`) and a `selector` the
  `interact` tool takes. Fill a formless field with `interact`; `submit_form`
  still submits only real forms and now says so when a page has none. Hidden
  inputs get no label or selector and are left out of `formless_fields`.

- **`controls` can find one control by name, role or kind.** New optional
  `text` (a case-insensitive substring of the control's accessible name),
  `role` (the ARIA role: the `role` attribute, else `button` for native
  buttons and submit/reset inputs, `tab` for tabs) and `kind` filters narrow
  the list, so asking for the Sign in button returns its selector instead of
  every control on the page. `total` counts every match when the list is cut
  at its cap, and an unknown `kind` is an error listing the valid ones.

- **`interact` types, presses key chords and clicks like a user.** `event=type`
  focuses the target and types `value` one key at a time (at most 2048
  characters), each key firing keydown, keypress, beforeinput, the edit at the
  control's caret and input, then keyup, in Chromium's order; `clear` empties
  the field first and `press_enter` presses Enter after. `keys` sends a
  sequence of key presses, each a key name, a character or a chord such as
  `Control+a` or `Shift+Tab` (at most 256): Backspace and Delete edit the
  field, Control+a selects its text, and a canceled keydown or beforeinput
  leaves it alone. `modifiers` holds Shift, Control, Alt or Meta across the
  action and sets the modifier flags on its mouse and keyboard events. New
  events `dblclick` (two presses, then dblclick) and `contextmenu` (a
  right-button press). A keyboard action with no `selector` goes to the focused
  element, and is an error when nothing has focus. A `<select>` value now also
  matches an option's visible text (exact, then trimmed and case-insensitive),
  `values` selects several options of a `<select multiple>`, and a value that
  matches no option is an error instead of clearing the selection.
  Autocompletes that listen for keyup or per-key input never saw the one-shot
  `event=input` write, and a shortcut such as Control+Enter could not be sent.
  A typed field fires `change` when the edit is committed, on Enter or when
  focus leaves it, not per key.

- **`interact` runs several actions in one call.** New `actions` takes up to
  20 actions, each with the single-action fields (`selector`, `event`,
  `value`, `values`, `key`, `keys`, `modifiers`, `clear`, `press_enter`), and
  runs them in order on the live page as one operation. Each action settles
  before the next runs (at most a second; an idle page closes in
  milliseconds), so a field or button a re-render adds is there for the action
  that needs it, and `wait_for`/`wait_text` apply after the last. The batch
  stops at the first action whose selector matches nothing or that cannot run,
  and after one that requests a navigation; the result's `actions` lists each
  attempted action as `{index, matched, error, navigated}`. Filling a form took
  one round trip per field; passing `actions` with the single-action fields is
  an error.

- **`interact` reports the page's alert, confirm and prompt dialogs, and can
  dismiss them.** The dialogs were answered silently (confirm with OK, prompt
  with Cancel), so an agent could not tell that a click had passed an "Are you
  sure?" or that a page had asked for input. `interact` now returns `dialogs`,
  each call in order as `{type, message, default, accepted, response}` (at most
  20, with `dialogs_truncated` counting the rest), and `read`/`browse` return
  the ones raised while the page loaded. New `dialog` (`accept` or `dismiss`)
  and `prompt_text` parameters answer them for one call, batch included:
  `dismiss` makes confirm return false and prompt null, `prompt_text` is what
  a prompt returns, and `accept` makes a prompt return its default value.
  Without them the answers are as before.

- **`interact` says what the action changed.** The result had only
  `changed: true`, so an agent compared two summaries to learn that a menu had
  opened or a checkbox was now checked. New `diff` lists the controls, links,
  form fields and headings the action `added` and `removed` (each as `{id,
  kind, text, selector}`, links with `href`), the state `changed` on those
  still there (`{…, field, before, after}` for checked, expanded, pressed,
  selected, disabled, invalid and value; a password's value is never shown),
  and `text`: how many text blocks appeared and went, quoting the first three
  new ones. Each list holds at most 25 entries, with `truncated` counting the
  rest; a batch's diff spans the whole batch, and `diff` is absent when nothing
  it lists changed. Fields are matched by type, name and label rather than
  their id, which hashes the value being typed.

- **`interact` scrolls, so infinite-scroll lists load more.** Scrolling did
  nothing: `window.scrollTo` and `el.scrollTop =` were no-ops, every scroll
  position stayed 0 and no scroll event ever fired, so a feed that loads its
  next page on scroll showed only the first. `event=scroll` scrolls the page,
  or the `selector`'s element, down one viewport height (720px): a wheel event
  first (a non-passive wheel listener that cancels it stops the step; window
  and body listeners are passive by default), then `scroll` and `scrollend`,
  then the page's IntersectionObservers see their targets leave and come back
  into view, which is how a sentinel-driven list asks for more. `times` (1–20)
  repeats the step with a settle after each, so each page loads before the
  next scroll, and `scrolled` counts the steps that moved. Scripts' own
  scrolls now move a position they can read back (`scrollY`, `pageYOffset`,
  `scrollTop`) and fire one `scroll` event in the next animation frame, which,
  like a `requestAnimationFrame` loop, cannot hold the settle open. There is
  still no layout: element sizes are zero and positions are not clamped to a
  scroll range, so a page that decides what to load from real element
  geometry will not respond.

- **`requests` filters by URL and status, and `cookies` handles every
  attribute.** `requests` takes `url_contains` (case-insensitive), `status_min`
  and `status_max` (inclusive; a request with no response has no status and
  is left out) and `failed_only` (no response at all), alongside `types`, and
  returns at most 500 entries, with `matched` counting the rest. `cookies
  action=set` takes `domain`, `path`, `expires` (RFC 3339) or `max_age`,
  `secure`, `http_only` and `same_site`, checked the way a browser would
  accept them from the URL's server: a domain must be the host or a parent of
  it and not a public suffix, a Secure cookie needs https, and SameSite=None
  needs Secure; one bad entry fails the call with the reason and stores
  nothing. Previously only name and value reached the jar. `list` now shows
  each cookie's domain, `host_only`, path, `secure`, `http_only`, `same_site`
  and `expires`, HttpOnly cookies included (page JavaScript still cannot see
  them), and `clear` takes `names` to remove only those. SameSite is recorded
  and listed, not applied to requests.

### Changed

- **The corpus harness no longer replays prefetches as empty scripts, nor
  scores Markdown the browser never shows.** Chromium records a
  `<link rel=prefetch>` as a completed response with an empty body; when the
  page later loaded the same URL, replay could answer it with those zero bytes
  (`vue-realworld` lost its route chunks and scored 0.113; it now scores 0.812).
  A GET recorded both empty and with a body is now answered from the body. The
  scorer also drops unblink's `[image: …]` placeholders and ordered-list numbers
  from a tool's output before tokenising, since Chromium's `innerText` shows
  neither; the oracle is untouched. Over the 113 captured pages mean recall
  rose from 0.923 to 0.939 and no page's score fell (`tagesschau` 0.918 to
  0.973, `lit-docs` 0.948 to 0.974). Earlier corpus numbers are not comparable
  with later ones.

### Fixed

- **Timers due at the same time now run in the order they were scheduled.**
  goja's event loop arms a separate native timer for each `setTimeout` and they
  race, so three `setTimeout(fn, 0)` could run c, a, b — and from one render to
  the next in a different order. XenForo queues each `XF.ready` callback that way
  and booted with its config missing (the `freebsd-forums` corpus page scored
  between 0.559 and 0.926 depending on the race). The timer wrapper now keeps
  every pending timeout, interval tick and queued task (`setImmediate`,
  `postMessage`, `MessageChannel`) in one queue ordered by due time, then
  scheduling order, and each native timer runs the head of that queue. One
  callback still runs per task, so microtasks drain between any two. Intervals
  are now re-armed one tick at a time in the same queue. `clearTimeout` and
  `clearInterval` share one id space, as in browsers.

- **Exceptions thrown by custom element reactions and observer callbacks are
  now reported.** A throwing `connectedCallback`, `disconnectedCallback`,
  `attributeChangedCallback`, custom element constructor, form-associated
  callback or `MutationObserver` callback was silently
  discarded, so a component that never rendered left no trace in `js_errors`.
  They now go where an uncaught error in an event listener goes:
  `window.onerror` and `error` listeners first, then `js_errors` unless a
  handler took responsibility. The engine still carries on with the next
  callback. This is how the `lit-docs` corpus page's missing code editor
  became visible: Lit's `createRenderRoot` throws on shadow roots without
  `adoptedStyleSheets`.

- **Shadow roots have `adoptedStyleSheets`, and each document has its own.**
  Only `Document.prototype` carried the property, as a single array shared by
  every document. A component that reads its shadow root's list before
  assigning it (lit.dev's playground editor does
  `root.adoptedStyleSheets = [...styles, ...root.adoptedStyleSheets]`) threw
  and never rendered. Documents and shadow roots now each get their own list,
  created on first read, and assigning stores a copy of the sequence. It
  is still only a store: nothing is cascaded. The `lit-docs` corpus page's
  recall rose from 0.873 to 0.948.

- **`outerHTML` can be assigned.** The property was getter-only, so in strict
  mode `el.outerHTML = html` threw a TypeError. docsify mounts that way and
  never loaded its content (the `docsify-home` and `docsify-quickstart` corpus
  pages scored 0.000; they now score 0.893 and 0.979). The setter follows the
  spec: the element is replaced by the parsed markup, using its parent as the
  parsing context (a `<body>` when the parent is a fragment or a shadow root);
  a detached element is left alone, and one whose parent is the document throws
  `NoModificationAllowedError`. Observers see the change and custom elements in
  the markup upgrade, as with `innerHTML`. A `<script src>` that arrives as
  markup, through `outerHTML`, `innerHTML` or `insertAdjacentHTML`, is no longer
  fetched when it is inserted or moved: `insertAdjacentHTML` used to load one,
  where a browser never runs a script created by the fragment parser.

- **The JS memory guard no longer interrupts healthy renders because of
  garbage.** It read a heap gauge that counts objects not yet swept, and a
  long-running server, whose GC soft limit is twice the guard's, carries enough
  garbage to cross the guard's threshold. Renders were then interrupted with "JS
  memory limit exceeded" (seen on `material-angular` and `owid-life-expectancy`
  in a long corpus comparison). The guard now forces a collection when the
  gauge crosses the threshold, at most once per quarter second for the whole
  process, and interrupts only if the heap is still over it (ADR 0003
  amendment).

- **The render-collapse guard no longer discards a page whose own scripts
  shorten it to a real summary.** githubstatus.com's jQuery replaces 15 KB of
  incident history with a 941-byte status summary, under a tenth of the
  server's text, so the guard returned the server's HTML (corpus recall 0.361;
  0.990 with the render kept). A render is now discarded only when it also
  leaves under 512 bytes of content text. The real collapses in the corpus left
  57 and 96 bytes and are still discarded. The margin is thin and is spelled
  out in the ADR 0023 amendment.

- **Three sources of false `js_errors` are gone.** `supports()` threw a
  TypeError on every reflected token list, because none had a set of supported
  tokens; `iframe.sandbox` now answers for the `allow-*` keywords and the
  `blocking` lists of `<link>`, `<script>` and `<style>` for `render`, while
  `link.sizes` and `output.htmlFor`, which define none, still throw as
  specified. AdSense's `show_ads_impl.js` raised it on `caniuse-grid`, and
  scripts on `githubstatus` and `csstricks-flexbox` did too; all three are gone
  on the corpus. An empty inline `<script>` (classic,
  module or import map) is skipped before CSP looks at it, as in a browser,
  instead of being reported as a CSP violation; a script of whitespace is still
  checked; this was the CSP error on `lit-home` and `lit-docs`. The IndexedDB
  stand-in's transactions now have `objectStoreNames`, which Dexie reads.

- **`cookies action=clear` removes every cookie the URL sees.** It expired each
  visible name at `Path=/` on the URL's host, but the jar keys a cookie by domain,
  path and name, so a cookie set with `Path=/app` or `Domain=<parent>` was a
  different entry and survived, while `cleared` counted it as removed. The jar now
  records the key each cookie is stored under and the clear deletes those exact
  entries; cookies the URL cannot see (another path, a Secure cookie over plain
  http, the parent domain's own host-only cookie) are kept. `cleared` is the
  number actually removed.

- **`read` with a session and `wait_for`/`wait_text` but no `url` now waits.**
  It returned a snapshot of the session's current page at once, and `wait_met`
  described the earlier navigation's wait. It now waits on the page's live
  JavaScript runtime, opening it if no `interact` had yet, and reports this
  call's `wait_met`.

- **`wait_text` is met only by text on the page.** The condition matched the
  document's whole text content, so the script that would later render the text
  (or a `hidden` or `display:none` element holding it) satisfied the wait
  immediately and the read returned before the content existed.

- **Enter in a `<textarea>` inserts a line break instead of submitting the
  form.** `interact` treated Enter on any control inside a form as implicit
  submission; a browser submits only from an `<input>`. A printable key's
  `keypress` now also fires before the character is inserted, not after, and
  a script that assigns `.value` moves the caret to the end of the new value.

- **A click on a submit button submits the form.** Activation behaviour covered
  only checkboxes, radio buttons and labels, so `interact` clicking "Sign in" or
  `button.click()` fired the click and nothing else. An uncanceled click on a
  submit button (a `<button>` of the default type, `<input type=submit|image>`,
  including one outside the form that names it with `form="id"`) now submits
  its form the way `requestSubmit` does: a `submit` event whose `submitter` is
  the button, the button's `name=value` and `formaction`/`formmethod`/
  `formnovalidate`, and the result in `pending_navigation`. A reset button
  resets the form, restoring native controls to their state before their first
  change (`form.reset()` used to leave them as they were); a click on a
  details' `<summary>` toggles it and fires `toggle`. Disabled controls get no
  mouse events or click. On the keyboard, Enter on a button or link and Space
  on a button or checkbox click it, Enter in a text field clicks the form's
  default button when there is one, Tab and Shift+Tab move focus through the
  page's tab order (positive `tabindex` first; disabled, hidden and
  `tabindex=-1` elements skipped; one stop per radio group) with blur, focus
  and the field's pending `change`, and a number field refuses characters that
  are not part of a number. `requestSubmit(submitter)` takes its argument.

- **A plain-http page could overwrite a Secure cookie.** The jar accepted a
  Secure cookie from an `http://` response or script, and let one replace,
  shadow or delete an existing Secure cookie of the same name. It now follows
  RFC 6265bis: an insecure origin (http other than localhost and loopback)
  cannot set a Secure cookie, and a cookie it sets is ignored when a live
  Secure cookie with that name covers its domain and path, whether it comes
  from `Set-Cookie` or `document.cookie`.

- **A repeated navigation request is reported every time.** A script's
  `location.href = …` (or a form submission) moved `location` to the target
  although nothing loaded, so asking for the same URL again looked like a
  fragment change on the current page and `interact` returned no
  `pending_navigation`: a second identical search, or a retried submit, went
  unreported. `location` now keeps describing the loaded document, as in a
  browser until the new one commits, and only a fragment navigation (the
  document's own URL with a `#fragment`) stays on the page; even
  `location.href = location.href` is reported.

- **Enter no longer submits a form of several fields that has no submit
  button.** HTML submits such a form implicitly only when it has at most one
  field that blocks implicit submission (a text-like, date/time or number
  input); `interact` submitted it from any of them.

- **A long session no longer keeps every replaced control alive.** The
  engine's per-control state (a field's default for form reset, its
  uncommitted edit, its text selection, a scroll position, a dialog's return
  value) was held in maps keyed by node until the session's runtime closed, so
  a page that kept re-rendering its controls grew them without bound. Once a
  map outgrows its bound, the entries of nodes no longer in the document are
  dropped.

## v0.26.0 — 2026-11-28

### Security

- **Untrusted page JavaScript could read local files (esbuild glob imports).**
  Affected versions: v0.16.0 (the first public release) through v0.25.0.
  `<script type=module>` was bundled with esbuild, whose bundler expands a dynamic
  import or `require` with a non-literal relative argument (``import(`./${x}.json`)``,
  `import("./" + x)`, `../` forms too) as a glob over the real filesystem, without
  consulting unblink's network-only resolver. A page could read files under the
  server's working directory or its parents — or anywhere under `/` from an inline
  module — for every file type esbuild loads by default (JavaScript, TypeScript, JSON,
  CSS, text), and send the contents to any origin. The inline form also walked the
  whole filesystem, stalling the render and consuming gigabytes of memory. It needed
  JavaScript rendering (the default) and one visit to a hostile page; `--disable-js`
  was not affected. Page modules are no longer bundled: they load through the
  per-render module registry, which only uses esbuild's `Transform` (no filesystem
  access). See the 2026-11-27 amendment to
  [ADR 0018](docs/decisions/0018-module-instance-registry.md).

- **Untrusted page JavaScript could hang a render forever.** Affected versions:
  v0.16.0 (the first public release) through v0.25.0 — reproduced on every tagged
  release. The render watchdog stops a script that never
  yields by interrupting the engine, and an interrupt unwinds exactly one call. If
  another callback that never returns was already queued — the next tick of
  `setInterval(function () { for (;;) {} }, 10)` is enough — the event loop started
  it with no interrupt pending. The render never returned, its worker slot was never
  released and one CPU core spun until the process exited; a few such pages exhaust
  the render concurrency limit. A live session's operations and its close could hang
  the same way. The engine now keeps interrupting until the render's settle has
  closed and until its event loop has stopped. `--disable-js` was not affected.

- **A session page could spin a CPU core between tool calls.** Present on `main`
  after v0.25.0; tagged releases were not individually tested. A session's live JavaScript
  runtime keeps serving the page's timers between tool calls, and nothing watched
  it then: a timer callback that never returns spun one core until the next call or
  the session's close. An idle watchdog now interrupts any page task that runs
  longer than 2 s while no tool call is in flight, and shuts the runtime down after
  three in a row. `interact` then reports `live_js_stopped` (retrying reloads the
  page's scripts; in-page state is lost) and `read` returns the last captured page
  with a `js_errors` line saying its JavaScript is no longer running. A tool call
  queued behind a runtime that closes now returns instead of waiting forever.

### Changed

- **A cold JavaScript runtime is about 10% cheaper to build.** `Intl`, the
  IndexedDB stub, `crypto.subtle`, `DOMMatrix` and the ElementInternals ARIA
  accessors are built when page code first uses them instead of for every
  runtime (28.8k to 25.9k allocations for a minimal render). Each global exists
  from the start (`'Intl' in window` is true) and becomes an ordinary data
  property on first use.

- **A page with a long timer no longer takes the whole render budget to read.**
  A one-shot timer that would outlast the budget is pulled in so content behind
  it lands; the render then waited for it to fire, 600 ms before the budget
  ended, so any page with a version poll, an idle animation or a timeout guard
  took about 4.4 seconds. Pulled-in timers now run as soon as nothing else is
  pending (no request, DOM change or queued task), in the order they were due.
  Pull-ins are also narrower: never for a delay over 30 seconds, not again for a
  callback re-arming itself, four deep for a chain, and none after four rounds.
  On the real-page corpus the median read fell from 341 to 221 ms and the 90th
  percentile from 4.5 to 2.4 s, with no change in content. See the 2026-11-28
  amendment to [ADR 0004](docs/decisions/0004-provable-idle-settle.md).

- **The pre-warm pool now prepares the whole runtime, not just its event loop.**
  Installing the DOM/Web API surface and running the preludes had grown to most
  of a small render's cost. A pooled runtime (`--js-prewarm`, default 4) now has
  that done ahead of time and is only bound to its page when a render takes it:
  a minimal render on a pooled runtime takes about 1.3 ms against 2.8 ms cold.
  The work itself is unchanged, so a cold render (pool disabled, or a burst past
  the pool) costs what it did, and an idle pooled runtime holds about 1.6 MiB of
  heap where a bare loop held far less.
- **A collapsed `<details>` is marked in `read` output.** Its summary line now
  starts with `▸ `, so an agent can tell content the page shows from content the
  page keeps behind a disclosure. The content itself is still emitted, in every
  mode.

- **Module scripts load through the module registry.** One instance per module URL is
  now shared by every importer in a render, static or dynamic. A literal `import()`
  the page never calls is no longer fetched at load, and a module that fails to load
  fails only the importers that need it instead of the whole entry. `import.meta.url`
  and `import.meta.resolve()` work, `import()` of a `.json` URL works on every path,
  and a module's own non-literal `import()` resolves against that module's URL. An
  external module named by two script tags now runs once. A wide module graph costs
  more CPU per render than the single bundle did.

- **Engine-built objects are instances of their interfaces.** `window` is a `Window`
  (Ember's "is this a browser?" test, `self.constructor === Window`, now passes — an
  Ember app such as Discourse no longer boots non-interactive and blank), and
  `location`, `history`, `navigator`, `screen`, `performance`, the storages, `crypto`
  and `customElements` are instances of their interfaces. Event classes form the
  standard hierarchy, so `e instanceof Event` holds for every event and a dispatched
  `click` is a `PointerEvent` whose `button` is 0. `querySelectorAll` returns a
  `NodeList` and `children`/`getElementsBy*` an `HTMLCollection` with
  `item()`/`namedItem()`. New: `UIEvent`, `FocusEvent`, `WheelEvent`, `DragEvent`,
  `CompositionEvent`, `SubmitEvent`, `PopStateEvent`, `HashChangeEvent`,
  `PageTransitionEvent`, `BeforeUnloadEvent`, `ProgressEvent`, `AnimationEvent`,
  `TransitionEvent`, `ClipboardEvent`, `Node.baseURI`, `window.origin`,
  `window.length`, and `String(location)` is its URL.

### Added

- **The corpus replay runs each page at the moment it was captured.**
  `browser.WithPageClock` (harness-only, no flag; `js.Env.ClockStart`
  underneath) pins what page code reads as the time — `Date` and the
  performance time origin — while timers and the settle stay on the real clock.
  A page that prints "3 hours ago" now computes it against the capture instant,
  as Chromium did for the oracle: bbc.com 0.881 to 0.940, lobste.rs 0.688 to
  0.821.

- **Named access on forms and the document.** `form.fieldname`, `form[0]`,
  `form.elements.fieldname` (an `HTMLFormControlsCollection`, with a
  `RadioNodeList` and its `.value` where several controls share a name) and
  `document.formname` / `document.imagename` now resolve, and an inline event
  handler can name its form's controls directly (`onclick="q.value = ''"`).
  Two deviations: a built-in member always wins over a control of the same name
  (a browser lets `<input name="submit">` shadow `form.submit`), and
  `'fieldname' in form` is false. Window named access (a global per element id)
  is deliberately not provided.
- **`read` says how much it did not return.** A paginated result carries
  `total_tokens` and its note reads "Page 1 of 5 of a document of about 28,452
  tokens", with the cursor and the `find`/`browse` alternatives. An article-mode
  result that holds under 85% of the page's main content carries
  `article_coverage` and a note pointing at `mode=full`.

- **`mode=article` no longer returns a fragment of a hub page.** On a section
  front, a link directory or an index, readability's best block is one card or
  the footer blurb, and `read` (whose default mode is `article`) returned it as
  the page. The extraction is now checked against the page's content — the main
  landmark or body, minus navigation, sidebar, header and footer chrome — and
  when it holds under half of it (or under two thirds, with the rest a list of
  links) `read` returns the main landmark instead, or the whole page when there
  is none. The result reports it: `mode` is `main` or `full`, `article_fallback`
  is true and the new `article_fallback_reason` is `partial_article`
  (`no_article` for the existing nothing-found fallback). Real article pages are
  unchanged.
- **Render-collapse guard.** When a server-rendered page's JavaScript leaves
  under a tenth of its content — a hydration crash that puts the framework's
  error boundary where the document was, an error or consent shell — the
  rendered DOM is discarded and the page is the server's HTML, as with
  `render=false`. `read` and `browse` report `render_discarded`; in a session,
  `interact` still acts on the live JavaScript DOM and says so
  (`render_was_discarded`). A client-rendered app (nothing to fall back to), a
  render that merely shortens or hides content, and a render whose
  `wait_for`/`wait_text` gate was met are never discarded. See
  [ADR 0023](docs/decisions/0023-render-collapse-guard.md).
- **Markdown content negotiation (`read`'s `prefer_markdown`,
  `--prefer-markdown`).** A `text/markdown` response is now returned as-is
  (`kind: "markdown"`), no longer wrapped in a code fence as plain text. `read`
  gained a tri-state `prefer_markdown`: `true` asks the site for its Markdown
  version (`Accept: text/markdown, text/html;q=0.9, …`), `false` fetches the
  HTML page (also after a Markdown read of the same URL), and absent follows the
  server default, which `--prefer-markdown` / `--prefer-markdown=false` set and
  which is off for now. A site without a Markdown version answers with HTML and
  the read is unchanged. No other tool, subresource, page-JS request, form
  submit or discovery probe sends the header, and the URL cache keeps the two
  representations apart. See
  [ADR 0021](docs/decisions/0021-markdown-content-negotiation.md).
- **Opt-in robots.txt enforcement (`--respect-robots`).** Off by default, so
  nothing changes unless an operator sets it. With it on, every agent-directed
  navigation is checked against the target origin's robots.txt (`*` group, path
  plus query) before the request is sent: the page fetch of every page tool
  (cached or not, with or without a session), `click`, `submit_form`, each page
  and declared sitemap file `map` fetches, and every redirect hop of those. A
  disallowed URL is never requested; the tool returns a non-retryable
  `robots_disallowed` error naming the URL and the matching rule, and `map`
  skips it and reports `skipped_by_robots`. A robots.txt answering 4xx means no
  restrictions; 5xx or a failed fetch means the origin is disallowed, re-checked
  after 30 seconds (RFC 9309 section 2.3.1). `site` and the `browse` robots hint
  gain `enforced`. Not gated: a page's own subresources and page-JS requests,
  the robots.txt/llms.txt discovery probes, and `search` provider
  calls. `Crawl-delay` is still only reported; pace with `--rate-limit`. See
  [ADR 0020](docs/decisions/0020-opt-in-robots-enforcement.md).

### Fixed

- **`document.forms.<name>` and the SVG interfaces exist.** An `HTMLCollection`
  answers by id and name (`document.forms.login`, `document.images.logo`), not
  only by index. The SVG interface family (`SVGAElement`, `SVGPathElement`,
  `SVGGElement` and some forty more) is published and SVG elements are
  instances of their own interface; `x instanceof SVGAElement`, which
  SvelteKit's router runs on every click, was a `ReferenceError`. They are
  built on first use.
- **A static read no longer includes `<template>` contents.** With JavaScript
  off (`render=false`, `--disable-js`), the text and links inside a `<template>`
  were emitted as page content; they are inert markup a browser never renders.

- **Clicking a checkbox or radio button changes it.** A click — from the
  `interact` tool or `element.click()` — dispatched the event and nothing else,
  so `interact` on a checkbox reported `changed: false` and left it unchecked.
  The click now carries the element's activation behaviour: a checkbox toggles
  and a radio button takes over its group before the event is dispatched (a
  listener reads the new `checked`), a canceled click restores the previous
  state, `input` and `change` follow an uncanceled one, a click on a `<label>`
  reaches its control, and a disabled control ignores it.

- **Dates, times and relative times format as a browser's do, in English.**
  `Date.prototype.toLocaleString`/`toLocaleDateString`/`toLocaleTimeString`
  ignored their arguments and printed 24-hour ISO-like text ("13:37:00" where a
  browser shows "1:37 PM"), and `Intl.DateTimeFormat` ignored `timeZone`,
  `timeZoneName`, `hour12`/`hourCycle`, `fractionalSecondDigits` and most field
  widths. Both now follow the CLDR English patterns for every field
  combination and style, resolve time zones (IANA names, case-insensitively,
  and ±hh:mm offsets) from the system zone database, return typed
  `formatToParts`, and throw the specified `RangeError`/`TypeError` for bad
  options. With no `timeZone` the formatter uses the process zone — the one
  `Date`'s own getters use — and reports its IANA name instead of always
  claiming UTC. `Intl.RelativeTimeFormat` honours `numeric: "auto"`
  ("yesterday") and `style`; `Intl.PluralRules` validates and reports its
  categories; `Intl.NumberFormat` formats `style: "unit"`; `Intl.Collator`
  orders accents and case as English does instead of by code point. Other
  locales still format as en-US.

- **A `<template>`'s contents are inert from the start.** They were moved into
  the content fragment only when page code first read `.content`; until then
  they were the element's children, reachable by `firstElementChild`,
  `querySelector` and `document.querySelectorAll`. A library that walks the
  document before reading `.content` (Alpine, for every `x-teleport`/`x-if`
  template) initialised nodes that were then pulled out from under it, and each
  expression inside threw a `ReferenceError` — 50 of them on arstechnica.com.
  Contents are now sealed when the page is bound and whenever markup is parsed
  (`innerHTML`, `insertAdjacentHTML`, `DOMParser`); `cloneNode(true)` and
  `importNode` copy a template's content, and `innerHTML`/`outerHTML` serialize
  it, nested templates included. Declarative shadow roots are unchanged.
- **A connected `<style>` element has a `sheet`** that stores inserted rules in
  order (`insertRule`, `deleteRule`, `cssRules`). It is a store, not a CSSOM —
  nothing is parsed or applied — but styled-components and Emotion in production
  mode treat its absence as fatal, which replaced bbc.com's app with Next's
  error page.
- **A data race in live-session `Dispatch`** when the runtime was stopped while
  the action was still running: the matched flag is now handed over atomically.
- **An MV2 extension background page's scripts run in the page order**
  (deferred scripts and modules after immediate ones, by document position).

- **`Intl.NumberFormat` formats compact notation and significant digits.**
  `notation: 'compact'` ("61.1K", "1.2M"; `compactDisplay: 'long'` gives
  "61 thousand") and `minimumSignificantDigits`/`maximumSignificantDigits` were
  ignored, so a count badge came out as "61,110" where the server had rendered
  "61.1K" — a Vue hydration mismatch on nuxt.com and visibly different text on
  solidjs.com. English only, like the rest of the Intl layer.

- **`Intl.DurationFormat` and the IndexedDB interface objects exist.** An app
  that finds no `Intl.DurationFormat` loads a polyfill chunk before it boots
  (Mastodon does); the engine now formats English durations in the `long`,
  `short`, `narrow` and `digital` styles (`formatToParts` is coarse: one part
  per unit). The in-memory IndexedDB stub's requests, databases, transactions
  and stores are instances of `IDBRequest`, `IDBOpenDBRequest`, `IDBDatabase`,
  `IDBTransaction` and `IDBObjectStore`, which wrapper libraries test with
  `instanceof`; a missing `IDBRequest` was an unhandled `ReferenceError`.
- **The first page of a paginated `read` is no longer cut short before a long
  block.** A list, table or code block larger than `max_tokens` made everything
  before it a page of its own, so some reads returned only the site menu. Such a
  block is now packed line by line into the page being filled.

- **Inline SVG chart labels are separate.** The `<text>` elements of an inline
  SVG ran together (`EmberReactAngular 1Angular 2`); each is now its own label,
  joined with ` · `, and SVG `<style>`/`<defs>` content never reaches the output.

- **Tables in `read` output are Markdown tables.** A `<table>` was emitted as its
  cell text run together on one line. Data tables are now GFM tables (header row,
  one line per row); `role="presentation"` tables and tables whose cells hold
  several lines fall back to rows as paragraphs with the cells kept apart.

- **Angle brackets in page text are no longer HTML entities in Markdown.** Link
  text `<svelte:window>` came out as `&lt;svelte:window&gt;`. Text `<` is now
  `\<`, `>` is bare (or `\>` where it would open a block quote), and `&` is
  escaped only when it begins a character reference, so literal `&lt;` in a page
  stays distinguishable from `<`. Page text still can never become raw HTML or an
  autolink, and the title — previously written unescaped — now follows the same
  rule.

- **Adjacent inline elements no longer run together in Markdown.** Markup such as
  `<span>01</span><span>Getting Started</span>` or a row of touching links is laid
  out apart by CSS, but came out as `01Getting Started` / `JanMarMay`. Two
  inline-level elements with no text between them now get a space
  (`dom.SeparateInlineSiblings`), except inside code, ruby, SVG and maths, at
  CJK boundaries, between digits, around punctuation and after a lone letter.
  Found by the Charlotte comparison on the real-page corpus.

- **`<select>` has one state.** A select's value is its selected options, kept as
  the `selected` attribute on the `<option>` elements, and page JavaScript, `interact`,
  form submission and extraction all read and write that. `select.options`
  (an `HTMLOptionsCollection`), `selectedOptions`, `selectedIndex`, `value`, `type`,
  `length`, `add()`, `remove(index)`, `item()`, `namedItem()`, `option.index` and
  `new Option(…)` are new; `option.selected` reports selectedness, so a single-choice
  select with nothing marked has its first enabled option selected. React reads
  `select.options` for every controlled select and threw without it. `interact` no
  longer writes a `value` attribute on the `<select>`, and a form field's extracted
  value for a select is its selected option. `NodeList`/`HTMLCollection` are real
  arrays underneath, so a property set on one sticks.

- **`defer` is honoured.** External classic scripts with `defer` now run after the
  document is parsed — after every other classic script, in document order,
  interleaved with module scripts, with `readyState` `"interactive"` — instead of
  where they appear. A deferred library in `<head>` configured by an inline script
  in `<body>` (Alpine registering components on `alpine:init`) started before the
  page had configured it, and every component was "not defined".

- **DOM and platform gaps traced to script errors on real pages** (each was an
  error on a corpus page):
  - `comment.nextElementSibling`/`previousElementSibling` (Lit's SSR hydration
    walked from its marker comment to `undefined`; every hydrating component threw).
  - `protocol`, `host`, `hostname`, `port`, `pathname`, `search`, `hash`, `origin`,
    `href`, `src` and `relList` are on the elements that have them, not on every
    element. A component class with its own `this.search` or `this.host` no longer
    throws "Cannot assign to read only property" in its constructor. The anchor
    components are now writable.
  - A classic script containing an async generator or `for await` is lowered and
    run instead of being skipped whole (the vendor bundle on webpack.js.org).
  - `Intl.NumberFormat`, `DateTimeFormat` and `Collator` work called without `new`,
    and their `format`/`compare` are bound, so `list.map(nf.format)` works.
    `Intl.ListFormat`, `Intl.Locale`, `Intl.DisplayNames` (answers with the code) and
    an approximate `Intl.Segmenter` are new.
  - `document.doctype` and `DocumentType`, `document.createAttribute`,
    `Node.normalize`, `document.elementFromPoint`/`elementsFromPoint` (answered from
    the same no-layout model as the rects: the body inside the viewport, nothing
    outside), text-control selection (`setSelectionRange`, `select`, `setRangeText`,
    `selectionStart/End`), `SVGAnimatedString` for an SVG element's `className`,
    `navigator.appVersion` and the other frozen identification members, an iterable
    `document.styleSheets`, and `template.innerHTML` reading and writing the
    template's content.

- **A render no longer closes in the middle of time-sliced work.** React hydrates in
  ~5 ms slices, yielding through `setImmediate`, and changes nothing in the page
  until it commits; with no request in flight that looked like a quiet page, and the
  render closed 60 ms in. `setImmediate`, `MessageChannel` and `window.postMessage`
  — the ways a scheduler yields and continues — now hold the settle open while one is
  pending, for at most 2 s per render. `setTimeout(fn, 0)` and
  `requestAnimationFrame` loops do not. See the amendment to
  [ADR 0004](docs/decisions/0004-provable-idle-settle.md).
- **A `MessagePort` delivers a message posted from inside a handler in a later
  task,** as a browser does, instead of in the same synchronous drain.

- **A self-rearming timer no longer becomes a busy loop at the end of a render.** A
  one-shot timer longer than the render budget is pulled in so the content behind it
  still appears. Once that deadline had passed, *every* new timer was pulled in to
  zero delay, so a timer that re-arms itself — a 30-second poll, a retry backoff —
  ran back to back for the last 600 ms of the budget: about 20,000 times in a test,
  and on a Discourse forum 1,731 `POST …/message-bus/…/poll` requests in one read.
  After the deadline a timer is now pulled in only if it would outlast the budget,
  and at most 32 times per render.
- **`CSS.supports()` no longer claims other engines' vendor properties.** It answered
  `true` to everything, including `-webkit-backdrop-filter`, `-webkit-touch-callout`
  and `-moz-appearance` — the probes pages use to detect Safari, iOS and Firefox. A
  component library took its WebKit branch, rendered different markup on the client,
  and React hydration failed (error #418) on Next.js App Router pages. Standard
  properties still answer `true`; vendor-prefixed ones answer as desktop Chrome does.
- **A closed `<dialog>` is hidden content, and `dialog.show()`/`showModal()`/`close()`
  exist.** A `<dialog>` without `open` is not rendered by any browser, but its text
  was extracted like visible text; a page that builds hundreds of closed dialogs (a
  specification's per-term reference panels) grew its Markdown by half. It now counts
  as hidden, like `[hidden]`, and the three methods set and remove `open`, so a dialog
  a script opens is visible. Calling them used to throw.

- **Property writes reach the page tree (reflected attributes).** `input.name = …`,
  `a.title = …`, `img.alt = …`, `el.hidden = true`, `link.rel = …`,
  `option.selected = true`, `el.ariaLabel = …` set an expando on the JavaScript
  wrapper and nothing else, so `read`, `forms` and `links` never saw state a page set
  through properties; only `id`, `className`, `href`, `src`, `value`, `checked` and
  `slot` reflected. The common reflected attributes of every HTML interface now read
  and write the content attribute, with the standard's defaults and keyword rules,
  and exist only on the interfaces that have them (`'disabled' in input` is true,
  `'disabled' in div` is false — the test Preact and Vue use to choose between a
  property and an attribute). `meta.content` no longer reads `undefined`.
- **`el.style` writes reach the `style` attribute.** `el.style.display = 'none'`,
  `style.setProperty(…)` and `style.cssText = …` changed a private object; the
  element's `style` attribute, which `innerText` and hidden-content stripping read,
  never moved. `el.style` is now a declaration block over the attribute. There is
  still no CSSOM: values are not validated and nothing is computed. Content a page
  hides with an inline style is now treated as hidden, and content it reveals as
  visible.
- **`innerHTML`/`outerHTML` write void elements as `<br>`, not `<br/>`.**

- **Event-handler properties and attributes run.** `window.onload = fn`,
  `el.onclick = fn`, `document.onreadystatechange = fn` and `onclick="…"` in markup
  were stored and never called; only `addEventListener` listeners ran. They are now
  real event handlers: one entry in the target's listener list at the position the
  handler was first set, `this` and `event` bound, `return false` cancelling the
  event, `<body onload>` and friends forwarded to the window. An attribute's text is
  compiled on first use, with the element, its form owner and the document in scope,
  and is gated by the page's Content-Security-Policy as inline script
  (`script-src-attr`, `'unsafe-inline'`, `'unsafe-hashes'`; a nonce never covers an
  attribute). `interact` clicks and submits run them.
- **Uncaught exceptions reach `window.onerror` and `error` listeners.** An exception
  that escapes a script, an event listener or a timer callback fires an `ErrorEvent`
  at the window (`onerror` gets the five-argument form, and returning `true` handles
  it). Listener and timer exceptions used to vanish without a trace; they are now in
  `js_errors` unless a handler took them.
- **`js_errors` covers the whole render.** It was filled once, after the initial
  script pass, so an error raised later — from a timer, a lazily loaded chunk, a
  `console.error` in an async callback, a promise rejected after load — was never
  reported by a one-shot `read`. It is now read when the render settles.

- **JavaScript engine: DOM and Web API gaps found by the real-page corpus.** Each
  of these stopped a mainstream framework from booting or hydrating, or made a page
  update the engine could not see:
  - `ReadableStream.read()` on an open, empty stream now stays pending until the
    producer enqueues (it resolved `{done: true}`, which React's Flight client reads
    as "Connection closed" — no Next.js App Router page hydrated). `tee()`,
    `pipeTo()`/`pipeThrough()` and `TransformStream` go through the controller;
    `Response.body`, `Blob.stream()`, `new Response(stream)` and
    `ReadableStream.from()` are new.
  - The ParentNode and ChildNode mixins exist on every interface that has them:
    `append`/`prepend`/`replaceChildren` and `querySelector(All)`/`children`/
    `getElementById` on `DocumentFragment` (`template.content`, range and created
    fragments), `ShadowRoot` and parsed documents; `before`/`after`/`replaceWith`/
    `remove` on elements, text and comment nodes. `new DocumentFragment()`,
    `new Text()` and `new Comment()` construct real nodes. `ShadowRoot` is a global
    and a `DocumentFragment`.
  - Every element is an instance of its tag's interface (`HTMLScriptElement`, …),
    `Object.prototype.toString.call(el)` names it, and `constructor.name` no longer
    exposes a Go symbol.
  - `innerText`/`outerText` exist (a layout-free approximation on read, exact on
    write). `textContent` on a text or comment node reads and writes its data.
  - `document.readyState` goes `loading` → `interactive` → `complete` with
    `readystatechange`, where it was a constant `complete`.
  - `document.evaluate`, `XPathEvaluator`, `XPathExpression` and `XPathResult`: an
    XPath 1.0 evaluator over the node tree, bounded in expression size, nesting and
    evaluation steps.
  - `el.attributes` is live and `removeAttributeNode`/`setAttributeNode` exist;
    `classList` is a full, live `DOMTokenList` and `link.relList.supports()` answers
    from what the engine acts on; `document.createNodeIterator`, `document.scripts`/
    `images`/`links`, `document.domain`, `history.state`, `StorageEvent`,
    `performance.timing`/`navigation` and the navigation timing entry are new.
  - `<html>`/`<body>` report the constant 1280×720 viewport rect; element scroll
    methods exist and `scrollTop` is writable.
  - `n.toLocaleString('en-US')` formats (it threw a `RangeError`).
  - `unhandledrejection` is dispatched to window listeners; an element's `load`
    event no longer reaches window listeners.
  - Inside a module script a free `require`, `module` or `exports` is the page's
    global of that name (usually undefined), as in a browser, instead of the engine's
    module wrapper: a bundler runtime no longer takes its CommonJS branch, a page's AMD
    loader is reachable with its properties (`require.entries`), and a UMD prologue in
    a module no longer clobbers the module's exports. A module with no import/export
    syntax is still a module (top-level `this` is `undefined`). The page world has no
    Node-style `require` global, so `typeof require` is `"undefined"`.
- **`data:` script URLs are decoded locally** on every script path (classic,
  script-inserted, module entry and dependency, `import()`, preload hints) instead
  of being sent to the network. They are subject to `script-src` — only an explicit
  `data:` source or `'strict-dynamic'` admits one — to `integrity`, and to
  `--js-max-bytes`.

## v0.25.0 — 2026-11-27

### Added

- **Import map `scopes`.** The import map is parsed and resolved per the HTML Standard
  (`internal/js/importmap.go`): `"imports"` and `"scopes"`, exact and trailing-slash
  prefix keys, the most specific matching scope first. One resolver serves static
  `<script type=module>` bundling, the module registry's static dependencies, and
  dynamic `import()` — which previously did not consult the import map at all. A
  registry module's nested `import()` now resolves against that module's own URL.
  Limits: a classic script's `import()` and a non-literal `import()` in a bundled
  module use the document base as referrer; only the first import map is read; the
  import map `"integrity"` key is not handled.
- **Form-associated custom elements.** `ElementInternals` is real for elements defined
  with `static formAssociated = true`: `setFormValue`, `form`, `labels`, the validity
  API (`setValidity`, `checkValidity`, `reportValidity`), `states`, and the
  `formAssociatedCallback`/`formDisabledCallback`/`formResetCallback` reactions. Such an
  element takes part in `form.elements`, `new FormData(form)`, form submission and
  form validation, and its value appears in the `forms` tool and is sent by
  `submit_form` ([ADR 0019](docs/decisions/0019-form-associated-element-reflection.md)).
  `attachInternals()` now throws `NotSupportedError` on a non-custom element or a
  second call, as browsers do. `form.reset()` is new, and `requestSubmit()` validates
  first unless `novalidate`. Not implemented: `formStateRestoreCallback`, `:state()`,
  `form="id"` association, reflection of `File` values to the `forms` tool.
- **`form="id"`, `:state()` and default ARIA semantics for custom elements**
  ([ADR 0019](docs/decisions/0019-form-associated-element-reflection.md), Amendment 1).
  A control's `form` attribute now decides its form owner, for native and custom
  controls, in page JS and in the `forms` tool alike; a descendant control that names
  another form no longer belongs to its ancestor form. `:state(x)` matches
  `ElementInternals.states` in `matches`/`querySelector`/`closest`. A custom
  element's `internals.role`, `ariaLabel`, `ariaLabelledByElements` and checked/
  expanded/pressed/selected/required/invalid/disabled defaults reach the semantic
  output; an explicit `role`/`aria-*` attribute wins. `adoptedCallback` is still
  not fired.
- **`Element.insertAdjacentText`.** It was missing and threw a `TypeError`.
- **Passive-by-default touch/wheel listeners.** `touchstart`/`touchmove`/`wheel`/
  `mousewheel` listeners on window, document, `<html>` and `<body>` are passive unless
  registered with an explicit `passive: false`, as the DOM Standard specifies, so a
  `preventDefault()` there no longer cancels the event. Re-adding the same
  (type, callback, capture) listener is now a no-op.
- **DOM `Range` and `Selection`.** `Range` implements the DOM Standard's boundary
  points, comparison methods, `toString`, and the clone/extract/delete/insert/surround
  algorithms over the node tree (it was a shape-only stub returning empty results);
  `Selection` holds the range it was given, and `getRangeAt` on an empty selection
  throws `IndexSizeError`. Ranges are not live, no `selectionchange` event fires, and
  the geometry methods remain zero stubs.

### Changed

- **Go 1.27 is now the minimum.** The refreshed `golang.org/x/*` dependencies need
  1.26 and `whatwg-url` 0.9 needs 1.27; the `go` directive moved 1.25 → 1.27.
  `GOTOOLCHAIN=auto` (set by the Makefile) still downloads the toolchain automatically.
- **`--tls-mimic` uses `net/http`'s HTTP/2 client** instead of the deprecated
  `x/net/http2` client API. The opening HTTP/2 frames are unchanged and are now pinned
  by a wire-level test.
- **`whatwg-url` 0.9**, under its new module path
  `github.com/nationallibraryofnorway/whatwg-url`.
- **WPT conformance re-measured**; see `docs/wpt-compatibility.md`. Earlier figures
  undercounted because the missing `insertAdjacentText` crashed the test harness's
  result rendering.
- **Dependencies refreshed**, including releases that clear govulncheck findings, and a
  reviewed goja/goja_nodejs bump ([ADR 0002](docs/decisions/0002-dependency-pinning-policy.md))
  that picks up upstream fixes for out-of-bounds access through detached TypedArray
  buffers and several parser panics. Upstream goja now accepts the `[\s-_]` regex idiom
  itself; the [ADR 0017](docs/decisions/0017-regex-class-hyphen-rewrite.md) rewrite is
  retained as a no-op.
- **`statusText` is the server's reason phrase.** `XMLHttpRequest.statusText` and
  `Response.statusText` report the phrase from the HTTP/1.x status line instead of a
  constant `OK`. It is empty on HTTP/2 and later, which have no reason phrase.

### Fixed

- **`XMLHttpRequest` follows the XHR Standard where it previously diverged.** `abort()`
  cancels the request and fires `abort`/`loadend` instead of delivering the response;
  `timeout`/`ontimeout` cut the request at the deadline; a response walks
  `HEADERS_RECEIVED` → `LOADING` → `DONE` with `readystatechange` at each step (also
  delivered to `addEventListener` listeners); `overrideMimeType` and `responseXML`
  work; `send()` throws `InvalidStateError` outside the `OPENED` state.
- **Next.js pages that rendered as "Application error" now render.** Three engine gaps,
  each fatal to a page such as react.dev/learn: `Node.isEqualNode`/`isSameNode` were
  missing (Next.js's head manager calls `isEqualNode`); `document.hasFocus` was
  missing; and `MutationObserver` handed an observer the mutations made while it was
  disconnected, which crashed CodeMirror 6, and never called back an observer that
  re-observed after `disconnect()`. Records are now queued per observer at mutation
  time, as the DOM Standard specifies.
- **A throwing XHR event handler no longer strands the request.** Each handler and
  listener is isolated; the exception is reported to the console and delivery
  continues.
- **`submit_form` sends what `forms` shows.** Repeated field names are all sent, in
  order (only the last was sent before); an unchecked checkbox or radio contributes
  nothing (a radio group used to post its last radio whether or not it was checked),
  and a checked one without a `value` posts `on`. A caller-supplied value for a name
  still replaces every entry of that name.
- **Custom elements created through `innerHTML` are upgraded.** The setter never
  upgraded them, in the light tree or a shadow root.
- **`--tls-mimic` connection pool.** A burst of concurrent requests to a host with no
  pooled connection each dialed and closed the previous connection under its
  in-flight request, so all but one failed; they now share one dial. A connection at
  the server's stream limit is treated as busy, not dead. A request that fails on its
  own deadline returns that error and leaves the healthy connection pooled.
- **Import maps:** a map inserted by a classic script before the first module loads is
  honoured again; URLs are parsed and serialised with the WHATWG URL parser; duplicate
  keys resolve last-wins; a map whose `imports` or `scopes` is not an object is
  rejected. Lookups no longer scan every key, and a map is rejected above 4 MiB of
  source, 50,000 entries or 2,000 scopes.
- **PDF extraction stops when its request ends**
  ([ADR 0001](docs/decisions/0001-pdf-extraction-library.md), Amendment 3). The
  extraction goroutine used to keep running after the context ended or the wall-clock
  limit passed. The vendored reader is now bound to the context and fails at its
  checkpoints once it is done. Cancellation is cooperative: a loop that reaches no
  checkpoint would not be stopped; none is known.
- **Feed (RSS/Atom/JSON Feed) Markdown.** A literal `<` in plain-text content is no
  longer treated as a tag opener (which dropped the text after it), adjacent block
  elements are separated instead of glued together, titles are collapsed to one line,
  and link labels and destinations are escaped. Relative item links are resolved
  against the feed URL.

### Security

- **`Set-Cookie` never reaches page JS.** Response headers handed to page script kept
  `Set-Cookie`, so an HttpOnly cookie's value could be read through
  `fetch()`'s `response.headers`, through `XMLHttpRequest.getResponseHeader`/
  `getAllResponseHeaders`, and through an internal property of the XHR object.
  `Set-Cookie` and `Set-Cookie2` are now dropped where the engine builds the response
  object for page JS, which covers fetch and XHR alike. The cookie jar is fed below
  that point and still stores the cookies.
- **Import maps are gated by CSP.** An inline `<script type="importmap">` now needs
  the same nonce/hash allowance as an inline script (`internal/js/csp.go`,
  `cspAllowInlineElement`). Previously a non-nonced import map under
  `script-src 'nonce-…'` was honoured and could redirect a trusted module's imports.
  A blocked map is ignored and recorded as a CSP violation; report-only reports
  without blocking; `--no-csp` disables the gate.

## v0.24.0 — 2026-07-06

### Fixed

- **Astro/React islands now hydrate** ([ADR 0017](docs/decisions/0017-regex-class-hyphen-rewrite.md),
  [ADR 0018](docs/decisions/0018-module-instance-registry.md)). Two goja-level gaps kept
  `client:only` islands (e.g. poe.ninja) silently inert:
  - goja rejects a valid-ECMAScript `-` immediately after a `\s`/`\d`/`\w` shorthand in a
    character class (the `/[\s-_]/` camelCase/slugify idiom) with "invalid character class
    range", aborting the whole script/module. `fixClassRangeHyphen`
    (`internal/js/regexfix.go`) source-rewrites the hyphen to `\-` before compile —
    value-preserving in every JS context, with an odd-backslash guard for a real
    `[\\s-z]` range.
  - Dynamic `import()` duplicated a module shared by two entry chunks (React's dispatcher
    across an island's component + renderer chunks → "useMemoCache of null"). A per-render
    module-instance registry (`internal/js/moduleregistry.go`) gives browser module-map
    semantics — each resolved URL is fetched, transformed, and evaluated once, its live
    namespace shared across importers.

### Changed

- **`requests` keeps the tail and classifies by resource type.** The network log is now a
  ring buffer that evicts the oldest record (raised to 4096, sized for a heavy SPA's whole
  subrequest set) instead of a 256-record head cap that dropped exactly the late-firing
  data calls the tool exists to surface. Every request carries a devtools-style resource
  type (`html`/`js`/`xhr`/`css`/`fonts`/`images`/`media`/`websocket`/`other`) from its
  initiator refined by `Content-Type`; the tool takes `types=[...]` to filter (e.g.
  `types=["xhr"]` for just the data calls) and reports the pre-filter `total` alongside
  `count`.

## v0.23.1 — 2026-07-05

### Fixed

- **Version reporting is now correct by construction.** The advertised server
  version (`--version` and the MCP handshake) came from a hardcoded constant
  overridden only by the release `-ldflags` stamp, so a `go install …@vX.Y.Z`
  build — which runs no ldflags — reported a stale version. `Version()` now falls
  back to the module version the Go toolchain embeds (`debug.ReadBuildInfo`), so
  every build path reports its real version with no constant to hand-maintain.
  The release workflow also auto-stamps the README Status headline from the tag,
  matching how `.claude-plugin/plugin.json` is already synced.

## v0.23.0 — 2026-07-05

### Added

- **web-platform-tests conformance harness ([ADR 0016](docs/decisions/0016-wpt-conformance.md)).**
  `make wpt` runs the in-scope WPT `testharness.js` corpus directly against the JS
  engine and emits an honest, bucketed scorecard — every subtest is pass, an in-scope
  gap, by-design, a goja ceiling, or a runner limitation; conformance = pass/(pass+gap)
  with all exclusions itemized in `wpt/last-run.json`. The corpus is a pinned, vendored
  subset refreshed by `make wpt-sync` and kept out of the repo (only the upstream SHA
  is tracked). On-demand analysis, not a CI gate. The ranked roadmap it produces lives
  in [docs/wpt-compatibility.md](docs/wpt-compatibility.md).

### Changed

- **URL is now a native WHATWG parser.** `window.URL`/`URLSearchParams` are backed by
  `github.com/nlnwa/whatwg-url` (Go binding in `internal/js/urlnative.go`) with
  reparsing setters, `canParse`/`parse`, IDNA/punycode, special-scheme rules, and a
  live `searchParams` — replacing the previous regex shim. WPT `url/` conformance
  0.11 → 0.98. The Go-side link/fetch pipeline keeps `net/url` and is unaffected.
- **TextDecoder/TextEncoder correctness.** `fatal` mode throws on malformed input,
  `{fatal, ignoreBOM}` are reflected + honored (BOM stripping), encoding labels are
  validated/canonicalized (invalid labels throw `RangeError`; valid legacy labels are
  accepted), and `TextEncoder` emits U+FFFD for lone surrogates instead of WTF-8. WPT
  `encoding/` 0.50 → 0.87.
- **DOM conformance.** A real `DOMException` (legacy `.code`, Go-side throwing),
  UTF-16-correct `CharacterData` mutation methods (`substringData`/`insertData`/
  `deleteData`/`replaceData`/`appendData` + `IndexSizeError`), DOMTokenList branding,
  `createHTMLDocument` Document identity, and `dispatchEvent` `InvalidStateError` for
  events dispatched before `initEvent`. WPT `dom/` 0.49 → 0.65.

### Security

- **Same-Origin-Policy audit + hardening** (confirmed against unblink's own targeted
  tests, which WPT structurally cannot reach). CSP **nonce hiding** — page JS can no
  longer scrape and reuse a nonce past `script-src`. A same-origin fetch **redirected
  cross-origin** is re-validated against CORS, so a redirect can't launder a
  cross-origin read past the Same-Origin Policy. Plus regression locks for
  SharedArrayBuffer-absence-under-isolation, cross-origin SRI, the public-suffix
  cookie jar, and the moot-by-architecture SOP DOM-isolation stubs.

## v0.22.0 — 2026-07-04

### Added

- **WebExtensions runtime loading — ad/tracker blocking with real, unmodified
  extensions ([ADR 0010](docs/decisions/0010-webextensions-runtime-loading.md)).**
  `--extension <dir|.xpi|.crx|.zip>` and `--extensions-dir` load a user-supplied
  browser extension at runtime — unblink ships **no** extension bytes, keeping GPL
  tooling (uBlock Origin is GPL-3) out of the MIT tree the way a browser loads a
  user add-on. A new pure-Go `internal/webext` package models MV2/MV3 manifests,
  match patterns, and a tokenized no-ReDoS Adblock `urlFilter` matcher; the engine
  surface (`internal/js/ext*.go`) provides the `chrome`/`browser` API, content
  scripts, cosmetic filtering (element-hiding CSS → physical node removal, since
  there is no CSSOM), a background worker + runtime messaging, static/dynamic
  `declarativeNetRequest`, and MV2 `webRequest` blocking. **uBlock Origin Lite
  (MV3) is verified working**: its 18,249 `declarativeNetRequest` rules compile
  into unblink's host matcher and block real trackers (~0.1 s render, no service
  worker); Privacy Badger fully initializes. Extensions require JavaScript
  (rejected under `--disable-js`) and run in the same heap/byte/SSRF sandbox as
  page JS. *Full* uBlock Origin (MV2) is not viable in-process — compiling its
  filter lists in goja is too slow; Lite is the answer.
- **Resource-based JavaScript budgets + concurrent module-graph warming
  ([ADR 0009](docs/decisions/0009-resource-based-js-budgets.md)).** A per-render /
  per-dispatch **byte** budget (`--js-max-bytes`, default 64 MiB) replaces the
  fixed request-count cap (now an off-by-default backstop, `--js-max-requests`)
  and the removed live-session rate window. Concurrent `<link rel=modulepreload>`
  warming loads a code-split SPA's serial `import()` graph as cache hits — adding
  no async primitive, so the provable-idle settle invariant (ADR 0004) still holds.

## v0.21.0 — 2026-07-04

### Added

- **`extract` tool — caller-directed CSS-schema extraction.** Pass a `fields` schema mapping
  each output name to a CSS selector (a string takes the first matching element's collapsed text;
  an object `{selector, attr}` takes an attribute value instead) and an optional `root` selector to
  emit one record per matching container (e.g. `root="li.product"`); omit `root` to treat the whole
  document as a single record. Returns an array of records — `limit` defaults to 50 (hard cap 200)
  and `truncated` reports whether more matched. Read-only, HTML only, no JavaScript injection: pure
  selection over the parsed DOM via the new `dom.Records` primitive (`internal/dom/schema.go`).
  Complements `data` (auto-discovered JSON-LD/tables/microdata) with agent-directed extraction, and
  closes the one Obscura/Lightpanda differentiator ("CSS-schema extraction") that fit unblink's
  reduce-to-meaning identity. Included in the `read-only` and `full` tool presets; not capability-gated.
- **`browse` now proposes extraction schemas (`collections`).** Every `browse` auto-detects the
  page's dominant repeating record-sets (product lists, search results, table-like rows) and returns
  each as a ready-to-use `extract` schema: a validated `root` selector, the enclosing landmark region,
  and record-relative field selectors (`{name, selector, attr}`). Detection runs inside the always-on
  structural pass (`internal/dom/collections.go`), reuses `browse`'s region classification to rank
  candidates (content lists in `main`/`article` win; nav/footer chrome is demoted or dropped), and
  validates every emitted schema by round-tripping it through the `extract` executor — so a surfaced
  collection always works. This closes the discovery gap: an agent orienting with `browse` gets the
  selectors for free instead of reading raw HTML to find them. Terse and capped to keep `browse` cheap.

## v0.20.0 — 2026-07-04

### Added

- **A semantic structured representation of the page, computed from the parsed node
  tree with no browser ([ADR 0007](docs/decisions/0007-semantic-structured-representation.md),
  [ADR 0008](docs/decisions/0008-stable-element-ids.md)).** `browse` now returns a
  landmark/region map (banner/navigation/main/… with per-region link/form/control/
  heading counts), a structured heading outline (level/text/id, deep-linkable), and a
  unified `metadata` object (canonical — finally surfaced — plus og:image, author,
  published/modified time, favicon, twitter). `controls`/`forms`/`interact` controls
  gain rich ARIA state (checked/expanded/pressed/selected/required/invalid, plus
  value/placeholder/href), and every control/region/heading carries a stable
  content-hash `id` — a mutation-resilient reference key alongside the CSS selector.
  Ports charlotte's accessibility-tree decomposition to unblink's no-layout model;
  geometry/bounds/CSSOM remain permanent non-goals.
- **`requests`, `console`, and `cookies` tools.** `requests` lists the network
  requests a page's JavaScript made while rendering (method/url/status) — render once,
  see the JSON endpoint the page fetched, then `read` it directly instead of scraping
  the hydrated DOM. `console` returns the page's captured console output
  (log/info/warn/error/debug), filterable by level, for debugging a render. `cookies`
  inspects, sets, or clears a session's cookies, scoped to an origin.
  `requests`/`console` require JavaScript.

### Changed

- **Configurable tool exposure.** The server now advertises only tools that can do
  something: `search` is hidden without `--search-provider`, and `interact`/
  `requests`/`console` are hidden under `--disable-js` — a tool that could only return
  an error is context cost with no value. Operators can narrow the surface further with
  `--tools` (comma-separated tool names and/or the presets `core`/`read-only`/`full`)
  and `--disable-tools`.

## v0.19.0 — 2026-07-03

### Added

- **A broad Web API surface so JS pages render instead of crashing at boot
  (Phases 24–26, [docs/web-api-priorities.md](docs/web-api-priorities.md)).** The
  flat-DOM engine now provides the browser APIs mainstream apps touch during
  hydration, each by the cheapest treatment that lets content materialize — a real
  implementation, an inert crash-avoidance stub, or a deliberate leave-undefined:
  - **Tier 1** — `CSS.escape`/`CSS.supports`, `FileReader`, `ReadableStream`/
    `WritableStream`/`TransformStream`, `EventSource`, an in-memory `indexedDB`, an
    inert canvas-2D context, the `navigator` serviceWorker/clipboard/permissions/
    geolocation/mediaDevices surfaces, and `Element` `lastElementChild`/
    `getAttributeNode`/`namespaceURI`.
  - **Tier 2** — `DOMMatrix`/`DOMPoint`/`DOMRect`/`DOMQuad`/`Path2D`, `document.fonts`/
    `FontFace`, `Element.animate` (Web Animations), custom-element `disconnectedCallback`
    + `attachInternals`/`ElementInternals`, the Navigation API, `TextEncoderStream`/
    `TextDecoderStream`, `cookieStore`, `reportError`.
  - **`crypto.subtle`** ([ADR 0006](docs/decisions/0006-crypto-subtle.md)) — a real,
    Go-backed WebCrypto: `digest` (SHA-1/256/384/512), HMAC sign/verify, AES-GCM/CBC/CTR
    encrypt/decrypt, PBKDF2/HKDF derive, and symmetric key generate/import/export, with
    `getRandomValues` re-pointed at `crypto/rand`. RSA/ECDSA and wrap/unwrap reject
    catchably rather than throwing. Reverses the earlier "leave `crypto.subtle`
    undefined" decision.
  - **Tier 3** — inert crash-avoidance stubs for media playback + the full Web Audio
    node graph, WebRTC, Payment Request, Web Speech, the sensor family, `Notification`
    (`permission:'denied'`), Popover, Fullscreen, Picture-in-Picture, View Transitions,
    and the WebHID/USB/Serial/MIDI/Bluetooth/WebXR/WebGPU device family.

  Async completions route through the provable-idle settle audit (ADR 0004). Still
  permanent non-goals: pixels/layout/geometry, real media/GPU rendering, real Workers/
  WebSocket/persistent storage, and Shadow-DOM style scoping.

### Changed

- **[docs/comparison.md](docs/comparison.md)** reframes the JavaScript "what it
  forfeits" ceiling: with the broad Web API surface, pages rarely crash at boot, so
  the forfeit is now specifically pixels/layout and second-thread features — not the
  API surface itself.

## v0.18.0 — 2026-07-03

### Changed

- **JavaScript rendering is on by default.** The opt-in `--js` flag is replaced by
  an opt-out **`--disable-js`**, and the `read`/`click`/`submit_form` `render` arg now
  **defaults to on** — a read runs the page's JavaScript unless the caller passes
  `render=false` (or the server was started with `--disable-js`). For a robustness-first
  tool, seeing SPA content by default beats making every agent opt in per call; renders
  are ~2–10 ms (ADR 0004) and pages with no scripts still pay ~nothing. The `render`
  MCP arg became tri-state (omitted = render, explicit `false` = skip). Migration:
  drop `--js` from your launch args (JS is already on); add `--disable-js` for the
  static-only path.

### Added

- **Composed, encapsulating Shadow DOM (Phase 23, ADR 0005).** Replaces the flat,
  non-encapsulating model. Each shadow root is a detached subtree (page-JS
  `document.querySelector` respects the boundary); a compose pass flattens it —
  resolving `<slot>` distribution — into the light tree for extraction, fixing content
  loss where a component's `shadowRoot.innerHTML` used to destroy slotted children.
  Events cross the boundary correctly (composed path + `target` retargeting +
  `composedPath()`, `bubbles`/`composed` kept orthogonal); interact and `wait_for`
  pierce the boundary to reach shadow-rendered controls; declarative Shadow DOM
  (`<template shadowrootmode>`) renders on the static no-JS path; closed roots are
  hidden from page JS but still composed into output.

### Performance

- **Provable-idle settle (ADR 0004).** Every JS work source was already
  instrumented (network via the in-flight bracket, macrotasks via the wrapped
  timer table) except goja's native `setImmediate` — now wrapped. With that
  leak closed, zero in-flight requests plus zero live timers *proves* the page
  cannot change again, so the settle closes after a ~1 ms confirmation tick
  instead of waiting out the 60 ms quiet window; pages with anything armed
  keep the unchanged 60 ms-quiet-after-last-activity heuristic (now polled at
  5 ms granularity). Render benchmarks: minimal 63.3 ms → 1.8 ms, React
  81.6 ms → 9.4 ms, Vue 65.7 ms → 3.5 ms; synchronous-only `interact`
  dispatches stop paying the window per click. `SettledIdle` is recorded in
  render diagnostics.
- **Concurrent script-body prefetch.** The initial external `<script src>`
  bodies fetch in parallel (4 bounded workers, same counting/budgeted/
  SSRF-guarded transport) while execution stays strictly document-ordered:
  N scripts cost max(RTT) instead of sum(RTT), with identical request
  accounting (nothing speculative is fetched).
- **Content-only compile caches.** Identical script bytes share one compiled
  `goja.Program` regardless of URL or page position (external scripts now
  compile under their absolute URL — better stack traces than the positional
  `script-N.js`), and the esbuild bundle key ignores the page URL's
  query/fragment, so `?utm=`-style variants stop re-running the whole
  module-graph build.
- **Markdown memo on the page cache.** Repeat reads and pagination cursor
  pages within the 60 s cache TTL skip reduce+emit+defang entirely (warm read
  657 µs → 11 µs, allocations −99%). The memo lives and dies with its cache
  entry; sessions, waited renders, and credentialed one-shots are unaffected.
- **`--js-concurrency`** (new flag, default auto = CPU count clamped to
  4..16): the one-shot render semaphore was silently pinned at 4; it now
  scales with cores. `--js-prewarm` stays at 4; `MaxIdleConnsPerHost` rises
  8 → 16 to match.
- **Crossbench was measuring unblink's politeness limiter, not its engine**:
  with the limiter at its old 5 req/s default, the single-host cache-busted
  corpus paced every render at ~200 ms and pinned sequential throughput at
  exactly 5 pages/s. `docs/comparison.md` now also publishes the
  concurrent-throughput row. Re-measured medians: SPA renders ~2–10 ms (was
  ~200 ms), ~249 pages/s sequential / ~827 pages/s at 8-way concurrent (was
  ~5 pages/s).

### Changed

- **The per-host politeness rate limiter is now opt-in** (`--rate-limit`
  defaults to `0`/off, was 5 req/s): out of the box unblink runs
  like-for-like with the other benchmarked tools, none of which ships a
  crawl limiter, and throughput is bounded by the site rather than by
  unblink. Set `--rate-limit 5` (with `--rate-burst`) to restore the old
  polite-crawl behavior. Live-session JS subrequests stay bounded either
  way: the rolling window (300/min) enforces the same 5/s average the old
  default did.

### Added

- **Cross-tool benchmark harness** (`make crossbench`): `scripts/membench`
  generalized from a chromedp-only baseline into a generic stdio MCP client +
  per-tool adapters that measure every tool in `docs/comparison.md` — unblink,
  raw headless Chromium, Playwright MCP, Charlotte (npx, pinned versions), and
  Obscura/Lightpanda (external binaries, skipped with a note when absent) — on
  identical local fixtures. New metric family: **token cost per task**
  (`read-article` / `read-full` / `orient`), counted with an offline
  o200k_base BPE tokenizer, bytes alongside, every output sentinel-validated
  so an error can never score as token efficiency — and whole-document reads
  tail-verified, so a silent truncation can't either (this caught Obscura's
  ~4 KB snapshot cap). Plus a **content-boundary probe** (`-safety`) that
  measures what an untrusted page smuggles into the model — hidden-instruction
  text, image-beacon exfiltration, PDF handling, untrusted-content fencing —
  across each tool's read surface. And `-probe` (dump a
  server's tool list), `-selfcheck` (directional sanity assertions),
  `-dump-dir`, `-debug-mem`, and a generated provenance header.
  `docs/comparison.md`'s measured sections are now produced by this harness.
- **golangci-lint** as the linter (`.golangci.yml`, `make lint`, CI step):
  default linter set, errcheck relaxed for idiomatic `Close` and test HTTP
  handlers, `third_party/` exempt. Its first run removed one piece of dead
  code (`js.Context.settleThenClose`).

### Fixed

- **Off-screen hidden text leaked through the default article read.** The
  safe-output hidden-strip ran *after* readability extraction, but readability
  drops inline `style` attributes while cleaning — erasing the
  off-screen-positioning signal (`left:-9999px`, `clip:rect(0…)`) the strip
  keys on, so injected "screen-reader" text survived into `read`'s default
  article Markdown (`display:none`/`aria-hidden`/`hidden` were already stripped,
  and `mode:"full"` stripped all channels). The strip now also runs *before*
  readability, on a clone, guarded by a cheap `dom.HasHidden` pre-scan so pages
  with no hidden nodes skip the copy (article hot path unchanged: +0.0% B/op
  on hidden-free pages). Surfaced by the cross-tool content-boundary probe.

### Changed

- Removed the Go Report Card badge — the service is retired (it recommends
  golangci-lint, adopted above). GitHub Actions bumped to current majors
  (checkout v7, goreleaser-action v7, docker actions v4; all Node 24).

## v0.17.1 — go install fix

### Fixed

- `go install github.com/christopherdavenport/unblink/cmd/unblink@latest`
  works: the vendored PDF fork is now imported by its in-repo path
  (`…/unblink/third_party/pdf`) instead of a `replace` directive, which
  `go install <module>@version` refuses
  ([ADR-0001](docs/decisions/0001-pdf-extraction-library.md), Amendment 2).

## v0.17.0 — Publication readiness (Phase 21)

The pre-first-public-release pass: close the highest-frequency browser-API gaps,
bound the last unbounded resource, make the failure modes visible and gated, and
back the footprint pitch with measured numbers.

### Added

- **Browser API tier-1** (a new prelude layer): `TextEncoder`/`TextDecoder`,
  `atob`/`btoa`, `performance.now`/`mark`/`measure`; a truthful constant viewport
  (1280×720@1x: `innerWidth`/`screen`/`devicePixelRatio`/`visualViewport`) and a
  real `matchMedia` evaluator (replacing the always-false stub); constructible
  `Headers`/`Request`/`Response`/`Blob`/`File`/`FormData` with a real `fetch`
  `Response` (arrayBuffer/blob/clone/redirected) and FormData multipart bodies;
  `postMessage` + functional `MessageChannel`; `DOMParser`/`XMLSerializer`/`Range`;
  constructable `CSSStyleSheet` + `adoptedStyleSheets` (Lit's feature-detect);
  `WeakRef`/`FinalizationRegistry` and an `Intl` crash-avoidance shim;
  `document.title` setter, `document.URL`/`referrer`/`currentScript`/
  `getElementsByName`; a fuller `navigator` (`webdriver`, `sendBeacon`,
  `userAgentData`, …).
- **`interact` keyboard support**: `event=keydown`/`keyup`/`keypress` now dispatch
  a real `KeyboardEvent` (via a new optional `key` param), fire the full
  keydown→input→keypress→keyup sequence for printable keys, and submit a form on
  `Enter` inside it — so `{event:"keydown", value:"query", key:"Enter"}` drives a
  search box end to end.
- **JS memory guard** (`--js-memory-limit`, default 1024 MiB): a process-heap
  watchdog interrupts runaway page JS before it can OOM the server
  ([ADR-0003](docs/decisions/0003-js-memory-guard.md)).
- **Timer clamp + `timers_pending`**: a one-shot `setTimeout` past the render
  budget is clamped to fire in-budget so its deferred content still materializes;
  any timer still pending at snapshot is reported.
- **Measured footprint**: `make membench` (a separate module) benchmarks unblink
  vs. headless Chromium; `docs/comparison.md` gains real numbers (≈15× lighter and
  faster to start on identical pages).
- `SECURITY.md`, `CONTRIBUTING.md`, this changelog, a README MCP-client-config
  section, and a consolidated flags table.
- **Docker images**: multi-arch (`linux/amd64` + `linux/arm64`, distroless
  static, nonroot) images published to `ghcr.io/christopherdavenport/unblink`
  (`:X.Y.Z` and `:latest`) by goreleaser on every tag.
- **MCP registry listing**: `io.github.ChristopherDavenport/unblink` —
  `server.json` plus a publish workflow that stamps the version from the tag,
  waits for the ghcr image to be pullable, and publishes via `mcp-publisher`
  with GitHub OIDC.
- **Claude Code plugin manifest** (`.claude-plugin/plugin.json`): a docker-run
  MCP server entry whose image tag is auto-synced to each release by a bot
  commit on `main`.
- **Release pipeline hardening**: the test suite + eval gate now block
  goreleaser on tag pushes; GitHub Releases get auto-generated notes; README
  badges; issue/PR templates; Dependabot for Go modules and Actions (goja pins
  excluded per [ADR-0002](docs/decisions/0002-dependency-pinning-policy.md)).

### Changed

- `navigator.webdriver` is `true` by default (unblink is automation and
  self-identifies); `--tls-mimic` flips it to `false` for fingerprint parity.
- The eval gate grew from 40 to 47 must-pass cases, now covering the
  starved-render diagnostics, `net_denied`, keydown, Svelte, Lit, and a tier-1 API
  smoke page.

See the [Phase 21 section of docs/architecture.md](docs/architecture.md) for the
full design notes.
