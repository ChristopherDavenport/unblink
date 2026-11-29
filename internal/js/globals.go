package js

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/dop251/goja"
)

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 unblink"

// installGlobals adds navigator, location, history, and window-level no-ops. The
// remaining browser stubs (storage, observers, rAF, fetch/XHR) are installed by
// preludeJS, which is simpler to express in JS.
func (b *bridge) installGlobals(win *goja.Object) {
	vm := b.vm

	// console.error sink: frameworks catch fatal boot errors and console.error them
	// (Angular CLI's main.ts, React error boundaries), which a no-op console would
	// swallow. The prelude consumes and deletes this hook, routing console.error
	// into the render diagnostics next to uncaught exceptions.
	_ = vm.Set("__unblinkConsoleError", func(msg string) {
		b.recordError(fmt.Errorf("console.error: %s", msg))
	})

	// console.* capture sink for the console tool: the prelude formats each call's
	// arguments and reports (level, text) here. Consumed and deleted by the prelude.
	_ = vm.Set("__unblinkConsole", func(level, msg string) {
		b.recordConsole(level, msg)
	})

	// Uncaught-exception sink for the prelude's timer wrapper (consumed and
	// deleted by it): a throw that escapes a timer callback is reported like one
	// that escapes a script.
	_ = vm.Set("__unblinkReportUncaught", func(call goja.FunctionCall) goja.Value {
		b.reportThrown(call.Argument(0))
		return goja.Undefined()
	})

	// Virtual time for the prelude's timer wrapper (consumed and deleted by it):
	// before the settle runs a timer ahead of its delay, the page's clock is
	// moved to the instant the timer was due.
	_ = vm.Set("__unblinkAdvanceClock", func(call goja.FunctionCall) goja.Value {
		if ms := call.Argument(0).ToFloat(); ms > 0 && !math.IsInf(ms, 0) {
			b.advanceClock(time.Duration(ms * float64(time.Millisecond)))
		}
		return goja.Undefined()
	})

	// The nominal-geometry test for the prelude's observers (consumed and
	// deleted by it): whether an element would generate a box (geometry.go).
	_ = vm.Set("__unblinkHasBox", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.hasBox(b.unwrap(call.Argument(0))))
	})

	// The prelude's timer wrapper registers its live-timer audit here (consumed
	// and deleted like __unblinkConsoleError); settlePoll reads it on close.
	_ = vm.Set("__unblinkRegisterTimerAudit", func(call goja.FunctionCall) goja.Value {
		if fn, ok := goja.AssertFunction(call.Argument(0)); ok {
			b.timerAudit = fn
			// Second argument: run the earliest-due clamped timer now (see
			// settlePoll's fast-forward).
			if ff, ok := goja.AssertFunction(call.Argument(1)); ok {
				b.timerFastForward = ff
			}
		}
		return goja.Undefined()
	})

	nav := vm.NewObject()
	_ = nav.Set("userAgent", userAgent)
	_ = nav.Set("language", "en-US")
	_ = nav.Set("languages", []string{"en-US", "en"})
	_ = nav.Set("platform", "Linux x86_64")
	_ = nav.Set("cookieEnabled", b.cookies != nil)
	_ = nav.Set("onLine", true)
	_ = nav.Set("hardwareConcurrency", 4)
	_ = nav.Set("maxTouchPoints", 0)
	_ = nav.Set("vendor", "")
	// The legacy identification members every browser still answers with the same
	// frozen values. Old-but-live sniffing code reads them unguarded
	// (navigator.appVersion.indexOf("Mac") threw on open-wc.org and took the
	// module with it).
	_ = nav.Set("appVersion", strings.TrimPrefix(userAgent, "Mozilla/"))
	_ = nav.Set("appName", "Netscape")
	_ = nav.Set("appCodeName", "Mozilla")
	_ = nav.Set("product", "Gecko")
	_ = nav.Set("productSub", "20030107")
	_ = nav.Set("vendorSub", "")
	// No plugins, no MIME-type handlers, no built-in PDF viewer, no Java.
	_ = nav.Set("pdfViewerEnabled", false)
	_ = nav.Set("javaEnabled", func(goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	for _, name := range []string{"plugins", "mimeTypes"} {
		list := vm.NewArray()
		_ = list.Set("item", func(goja.FunctionCall) goja.Value { return goja.Null() })
		_ = list.Set("namedItem", func(goja.FunctionCall) goja.Value { return goja.Null() })
		_ = list.Set("refresh", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
		_ = nav.Set(name, list)
	}
	_ = nav.Set("doNotTrack", goja.Null())
	// webdriver is true by default: unblink is automation and says so (the UA
	// string already carries "unblink"). Under --tls-mimic the caller opts into
	// fingerprint parity and the browser flips this to false via WithWebdriver.
	_ = nav.Set("webdriver", b.webdriver)
	// sendBeacon: accepted-and-dropped. Analytics beacons return true so queued
	// flush loops don't retry forever; nothing is transmitted.
	_ = nav.Set("sendBeacon", func(goja.FunctionCall) goja.Value { return vm.ToValue(true) })
	uaData := vm.NewObject()
	_ = uaData.Set("brands", []map[string]interface{}{
		{"brand": "Chromium", "version": "124"},
		{"brand": "unblink", "version": "1"},
	})
	_ = uaData.Set("mobile", false)
	_ = uaData.Set("platform", "Linux")
	_ = uaData.Set("getHighEntropyValues", func(goja.FunctionCall) goja.Value {
		promise, resolve, _ := vm.NewPromise()
		_ = resolve(uaData)
		return vm.ToValue(promise)
	})
	_ = nav.Set("userAgentData", uaData)
	_ = vm.Set("navigator", nav)
	_ = win.Set("navigator", nav)

	loc := vm.NewObject()
	b.locationObj = loc
	b.currentURL = b.base
	b.updateLocation(b.base)
	// href is an accessor (not a data property) so `location.href = "..."` routes
	// through navigate() and is recorded as a pending cross-document navigation, the
	// same as assign/replace. The getter mirrors the current location string.
	b.defineUnforgeable(loc, "href",
		func() goja.Value {
			if b.currentURL == nil {
				return vm.ToValue("")
			}
			return vm.ToValue(b.currentURL.String())
		},
		func(v goja.Value) { b.navigate(v.String()) })
	_ = loc.Set("assign", func(call goja.FunctionCall) goja.Value {
		b.navigate(call.Argument(0).String())
		return goja.Undefined()
	})
	_ = loc.Set("replace", func(call goja.FunctionCall) goja.Value {
		b.navigate(call.Argument(0).String())
		return goja.Undefined()
	})
	_ = loc.Set("reload", noop)
	_ = vm.Set("location", loc)
	_ = win.Set("location", loc)

	if b.base != nil && len(b.historyStack) == 0 {
		b.historyStack = []historyEntry{{url: b.base}}
	}
	hist := vm.NewObject()
	_ = hist.Set("pushState", func(call goja.FunctionCall) goja.Value {
		b.historyPush(call.Argument(0), call.Argument(2), false)
		return goja.Undefined()
	})
	_ = hist.Set("replaceState", func(call goja.FunctionCall) goja.Value {
		b.historyPush(call.Argument(0), call.Argument(2), true)
		return goja.Undefined()
	})
	_ = hist.Set("back", func(goja.FunctionCall) goja.Value { b.historyGo(-1); return goja.Undefined() })
	_ = hist.Set("forward", func(goja.FunctionCall) goja.Value { b.historyGo(1); return goja.Undefined() })
	_ = hist.Set("go", func(call goja.FunctionCall) goja.Value {
		b.historyGo(int(call.Argument(0).ToInteger()))
		return goja.Undefined()
	})
	b.historyObj = hist
	_ = hist.Set("length", 1)
	// history.state is the current entry's state: null until a pushState/
	// replaceState stores one. Routers read it back right after writing it
	// (React Router's scroll restoration, Next's app router), so a missing
	// property — undefined — made `history.state.key` throw.
	b.defineGetter(hist, "state", func() goja.Value {
		if b.historyPos >= 0 && b.historyPos < len(b.historyStack) {
			if st := b.historyStack[b.historyPos].state; st != nil && !goja.IsUndefined(st) {
				return st
			}
		}
		return goja.Null()
	})
	_ = hist.Set("scrollRestoration", "auto")
	_ = vm.Set("history", hist)
	_ = win.Set("history", hist)

	_ = win.Set("addEventListener", func(call goja.FunctionCall) goja.Value {
		b.addListener(b.winListeners, call, true)
		return goja.Undefined()
	})
	_ = win.Set("removeEventListener", func(call goja.FunctionCall) goja.Value {
		b.removeListener(b.winListeners, call)
		return goja.Undefined()
	})
	_ = win.Set("dispatchEvent", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.dispatchUserEvent(call.Argument(0), win, b.dispatchOnWindow))
	})
	b.installWindowScroll(win)
	// getComputedStyle is installed by the prelude (empty-string CSSStyleDeclaration).
}

// historyEntry is one client-side navigation state (History API).
type historyEntry struct {
	state goja.Value
	url   *url.URL
}

// updateLocation rewrites the location object's fields to reflect u. Client-side
// routers read location.pathname/search after pushState to pick the active view.
func (b *bridge) updateLocation(u *url.URL) {
	if b.locationObj == nil || u == nil {
		return
	}
	loc := b.locationObj
	// href is an accessor backed by currentURL (see installGlobals); do not Set it
	// here or the setter would recurse back into navigate.
	_ = loc.Set("protocol", u.Scheme+":")
	_ = loc.Set("host", u.Host)
	_ = loc.Set("hostname", u.Hostname())
	_ = loc.Set("port", u.Port())
	_ = loc.Set("pathname", u.Path)
	_ = loc.Set("search", rawQuery(u.RawQuery))
	_ = loc.Set("hash", rawFragment(u.Fragment))
	_ = loc.Set("origin", u.Scheme+"://"+u.Host)
	b.currentURL = u
}

// resolveNav resolves a (possibly relative) URL string against the document base
// (<base href> when present, else the current location). Returns the current URL
// unchanged on empty input or a parse failure.
func (b *bridge) resolveNav(raw string) *url.URL {
	if raw == "" || b.currentURL == nil {
		return b.currentURL
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return b.currentURL
	}
	return b.docBaseNow().ResolveReference(ref)
}

// maxHistoryStack bounds the JS history stack: a router that pushState-loops
// must not grow it for the life of a live session (real browsers cap history too).
const maxHistoryStack = 100

// historyPush implements history.pushState/replaceState: it updates location and
// records the entry. There is no popstate (pushState/replaceState never fire it).
func (b *bridge) historyPush(state, urlArg goja.Value, replace bool) {
	u := b.currentURL
	if urlArg != nil && !goja.IsUndefined(urlArg) && !goja.IsNull(urlArg) {
		u = b.resolveNav(urlArg.String())
	}
	b.updateLocation(u)
	entry := historyEntry{state: state, url: u}
	if replace && len(b.historyStack) > 0 {
		b.historyStack[b.historyPos] = entry
	} else {
		b.historyStack = append(b.historyStack[:b.historyPos+1], entry)
		if len(b.historyStack) > maxHistoryStack {
			b.historyStack = append([]historyEntry(nil), b.historyStack[len(b.historyStack)-maxHistoryStack:]...)
		}
		b.historyPos = len(b.historyStack) - 1
	}
	b.syncHistoryLength()
}

// historyGo moves the history pointer by delta, updates location, and fires a
// popstate event (with the target entry's state) on window — the signal SPA
// routers listen for to re-render.
func (b *bridge) historyGo(delta int) {
	pos := b.historyPos + delta
	if pos < 0 || pos >= len(b.historyStack) {
		return
	}
	b.historyPos = pos
	entry := b.historyStack[pos]
	b.updateLocation(entry.url)

	ev := b.newEvent("popstate", false, false, b.windowObj)
	if entry.state != nil {
		_ = ev.js.Set("state", entry.state)
	} else {
		_ = ev.js.Set("state", goja.Null())
	}
	b.dispatchOnWindow(ev) // window.onpopstate runs as part of the dispatch
}

// navigate handles location.href/assign/replace. A render never performs the real
// cross-document fetch, but it records the requested URL in pendingNav so the
// caller can follow it (surfaced on the render / interact result). Only a
// fragment navigation — the document's own URL with a fragment — stays on the
// document, and fires hashchange when the fragment changed: the signal
// hash-based routers listen for. Any other request is a navigation, even to the
// URL the document already has (that reloads it in a browser).
func (b *bridge) navigate(raw string) {
	u := b.resolveNav(raw)
	if u == nil {
		return
	}
	if !strings.Contains(raw, "#") || !sameDocument(b.currentURL, u) {
		// location keeps describing the document still loaded, as in a browser
		// until the new one commits; were it moved to u, the next request for u
		// would look like a fragment navigation and go unreported.
		b.pendingNav = u
		return
	}
	old := b.currentURL
	b.updateLocation(u)
	if old != nil && u != nil && old.Fragment != u.Fragment {
		ev := b.newEvent("hashchange", false, false, b.windowObj)
		_ = ev.js.Set("oldURL", old.String())
		_ = ev.js.Set("newURL", u.String())
		b.dispatchOnWindow(ev) // window.onhashchange runs as part of the dispatch
	}
}

// sameDocument reports whether a and c differ only in their fragment (a hash change
// stays on the same document and is not a navigation).
func sameDocument(a, c *url.URL) bool {
	if a == nil || c == nil {
		return false
	}
	ax, cx := *a, *c
	ax.Fragment, cx.Fragment = "", ""
	return ax.String() == cx.String()
}

func (b *bridge) syncHistoryLength() {
	if b.historyObj != nil {
		_ = b.historyObj.Set("length", len(b.historyStack))
	}
}

func rawQuery(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

func rawFragment(f string) string {
	if f == "" {
		return ""
	}
	return "#" + f
}

// preludeJS installs the benign stubs that are simplest in JS. It runs after the
// Go-side globals and before page scripts. setTimeout/Promise come from the
// event loop / goja; this just fills the gaps so registration-time code doesn't
// throw ReferenceError.
const preludeJS = `
// Page-dependent state is not known while the preludes run: a pooled runtime is
// prepared before any page exists (Engine.prepare). Code that needs the page URL,
// the render's start instant, its timer deadline or its stores registers a bind
// hook; the engine runs the hooks once the page is bound (bridge.finishBind) and
// removes both names before any page script runs.
(function () {
  var hooks = [];
  globalThis.__unblinkOnBind = function (f) { hooks.push(f); };
  globalThis.__unblinkBind = function () { for (var i = 0; i < hooks.length; i++) { try { hooks[i](); } catch (e) {} } hooks = []; };
})();
(function () {
  // Browsers hand out numeric timer ids; goja's event loop returns a host Timer
  // object. zone.js stamps __zone_symbol__zoneTask onto non-numeric handles
  // (host objects reject expando properties) and other code compares ids with
  // ===, so wrap the natives to return plain numbers backed by a handle table.
  // (The Go-side keepalive captured the natives before this prelude runs.)
  (function () {
    var nativeSet = window.setTimeout, nativeClear = window.clearTimeout;
    var hasInterval = typeof window.setInterval === 'function';
    // Null-prototype tables: a page id is looked up as a key, and
    // clearTimeout('constructor') must find nothing.
    var seq = 1, live = Object.create(null), fires = Object.create(null);
    var realNow = Date.now;
    // A one-shot timer whose delay would fire it after the render budget never
    // runs before the snapshot, so content behind it (deferred hydration, splash
    // timeouts, polling first ticks) silently vanishes. __unblinkTimerDeadlineMs
    // (set by the one-shot engine, absent for live sessions) is the wall-clock
    // instant timers must fire by; a delay past it is pulled in to just inside
    // the budget. Only timers that otherwise never fire change behavior. Intervals
    // are never clamped (they'd busy-loop against the deadline).
    var deadline = 0;
    // Once the deadline has passed, "pull it in" would mean "run it now" — and a
    // timer that re-arms itself with a long delay (a poll loop, a retry backoff)
    // would become a busy loop for the rest of the budget, issuing its request
    // every few milliseconds. So after the deadline a timer is pulled in only if
    // it would outlast the budget (budgetEnd), and only lateClamps times in
    // total: enough to follow a short chain of deferred timers, never a loop.
    var budgetEnd = 0;
    __unblinkOnBind(function () {
      deadline = (typeof window.__unblinkTimerDeadlineMs === 'number') ? window.__unblinkTimerDeadlineMs : 0;
      budgetEnd = (typeof window.__unblinkTimerBudgetEndMs === 'number') ? window.__unblinkTimerBudgetEndMs : deadline;
    });
    var lateClamps = 32;
    // clamped tracks one-shot timers that were pulled in (a delay past the
    // deadline, or one of minPullDelay or more inside it): id -> the instant
    // it was originally due. The settle
    // poll holds open while any remain unfired, so a clamped timer's deferred
    // content lands before the snapshot, and once the page is otherwise quiet
    // it runs them early in due order (fastForward) instead of waiting out the
    // clamped delay. Cleared when the timer runs or is cleared.
    var clamped = Object.create(null);
    // A pull-in is for content behind a timer, not for a loop or a far-off
    // event. A timer that re-arms itself with a long delay (a version poll, a
    // keep-alive, an idle animation, a retry backoff) would otherwise be pulled
    // in again each time it ran — a request per pull-in when the callback
    // fetches. So:
    //   - a delay over maxPullDelay is never pulled in (a refresh interval, a
    //     session timeout, "at midnight" — not deferred content);
    //   - a callback is not pulled in again from inside a pulled-in timer's own
    //     callback, and never more than pullsPerCallback times in all;
    //   - a chain of pulled-in timers is followed maxPullDepth deep;
    //   - once the settle has fast-forwarded maxPullRounds times, nothing more
    //     is pulled in at all (a loop that re-arms under fresh closures, or
    //     from a short timer, ends there).
    // A timer that is not pulled in keeps its real delay: it does not fire in
    // this render and does not hold the settle open.
    var pulls = (typeof WeakMap === 'function') ? new WeakMap() : null;
    var pullDepth = 0, maxPullDepth = 4, pullsPerCallback = 3;
    var pullRounds = 0, maxPullRounds = 4, maxPullDelay = 30000;
    // A shorter delay fires within the settle's quiet window (60 ms) anyway.
    var minPullDelay = 50;
    function mayPull(fn, ms) {
      if (ms > maxPullDelay || pullRounds >= maxPullRounds || pullDepth >= maxPullDepth) return false;
      if (!pulls || typeof fn !== 'function') return true;
      var n = pulls.get(fn) || 0;
      if (n >= pullsPerCallback || (n > 0 && pullDepth > 0)) return false;
      pulls.set(fn, n + 1);
      return true;
    }
    function toFn(fn) { return typeof fn === 'function' ? fn : new Function(String(fn)); }
    // An exception that escapes a timer callback is uncaught: report it
    // (window.onerror, "error" listeners, diagnostics) instead of losing it in
    // the event loop.
    var reportUncaught = window.__unblinkReportUncaught;
    delete window.__unblinkReportUncaught;
    var advanceClock = window.__unblinkAdvanceClock;
    delete window.__unblinkAdvanceClock;
    function run(cb, args) {
      if (!reportUncaught) { cb.apply(undefined, args); return; }
      try { cb.apply(undefined, args); } catch (e) { reportUncaught(e); }
    }
    // Callbacks run in the order the HTML spec requires: by due time, and in
    // scheduling order among timers due at the same time. goja's loop arms a
    // separate native timer for each and they race to its job channel, so
    // three setTimeout(fn, 0) could run c, a, b — and XenForo's ready queue,
    // one setTimeout(fn, 0) per callback, booted with its config missing. So
    // every pending callback is an entry in one queue ordered by (due, id),
    // and a native timer firing only means "the queue's head is due": it runs
    // the head, not necessarily its own callback. Each pending entry owns one
    // native (live[id]); when a native runs another entry, its owner takes
    // over that entry's native, which is due no later than its own. One
    // callback per native keeps a microtask checkpoint between any two.
    var queue = [], qn = 0, dead = 0; // binary min-heap; cleared entries stay in it marked dead
    var entries = Object.create(null); // id -> pending entry
    function before(a, b) { return a.due < b.due || (a.due === b.due && a.id < b.id); }
    function siftUp(i) {
      var e = queue[i];
      while (i > 0) {
        var p = (i - 1) >> 1;
        if (!before(e, queue[p])) break;
        queue[i] = queue[p]; i = p;
      }
      queue[i] = e;
    }
    function siftDown(i) {
      var e = queue[i];
      for (;;) {
        var c = 2 * i + 1;
        if (c >= qn) break;
        if (c + 1 < qn && before(queue[c + 1], queue[c])) c++;
        if (!before(queue[c], e)) break;
        queue[i] = queue[c]; i = c;
      }
      queue[i] = e;
    }
    function popHead() {
      qn--;
      if (qn > 0) { queue[0] = queue[qn]; queue[qn] = undefined; siftDown(0); } else queue[0] = undefined;
    }
    // A page that keeps re-arming a long timer (a debounce) leaves dead
    // entries far from the head; rebuild once they outnumber the live ones.
    function kill(e) {
      e.dead = true; delete entries[e.id];
      if (++dead > 64 && dead * 2 > qn) {
        var old = queue, n = qn; queue = []; qn = 0; dead = 0;
        for (var i = 0; i < n; i++) if (!old[i].dead) { queue[qn] = old[i]; siftUp(qn++); }
      }
    }
    function arm(id, ms, fire) {
      var e = { id: id, due: realNow() + ms, run: fire, dead: false };
      entries[id] = e; queue[qn] = e; siftUp(qn++);
      var t = { owner: id, h: undefined };
      t.h = nativeSet(function () { dispatch(t); }, ms);
      live[id] = t;
    }
    function dispatch(t) {
      var o = t.owner;
      if (live[o] !== t || entries[o] === undefined) return;
      while (qn > 0 && queue[0].dead) { popHead(); dead--; }
      // The owner is pending and due, so the head is due too.
      var e = queue[0];
      if (e.id !== o) { var n = live[e.id]; n.owner = o; live[o] = n; }
      delete live[e.id]; delete entries[e.id];
      popHead();
      e.run();
    }
    function clear(id) {
      var t = live[id];
      if (t === undefined) return;
      delete live[id]; delete clamped[id]; delete fires[id]; delete tasks[id];
      var e = entries[id];
      if (e !== undefined) kill(e);
      nativeClear(t.h);
    }
    window.setTimeout = function (fn, ms) {
      var args = Array.prototype.slice.call(arguments, 2), cb = toFn(fn), id = seq++;
      ms = +ms > 0 ? +ms : 0;
      var depth = 0;
      if (deadline > 0) {
        var now = realNow(), remaining = deadline - now;
        if (remaining > 0) {
          if (ms > remaining && mayPull(fn, ms)) { clamped[id] = now + ms; ms = remaining; depth = pullDepth + 1; }
          // A delay inside the budget but longer than the settle's quiet
          // window would neither be waited for nor fire before the snapshot:
          // content behind a 2 s timer (a demo's fake server, a splash) was
          // lost while content behind a 7 s one was kept. It is pulled in at
          // its own delay, under the same bounds, and runs in virtual time.
          else if (ms >= minPullDelay && mayPull(fn, ms)) { clamped[id] = now + ms; depth = pullDepth + 1; }
        } else if (ms > budgetEnd - now && lateClamps > 0 && mayPull(fn, ms)) {
          lateClamps--; clamped[id] = now + ms; ms = 0; depth = pullDepth + 1;
        }
      }
      var fire = function () {
        delete clamped[id]; delete fires[id];
        if (!depth) { run(cb, args); return; }
        var outer = pullDepth; pullDepth = depth;
        try { run(cb, args); } finally { pullDepth = outer; }
      };
      if (depth) fires[id] = fire;
      arm(id, ms, fire);
      return id;
    };
    // fastForward runs the clamped timer that was due first, now. The settle
    // poll calls it when nothing else is going on — once per timer pending at
    // that moment, newRound set on the first — so a page whose only pending
    // work is long timers does not wait out most of the budget for them.
    //
    // It is virtual time, as in headless Chromium's virtual-time budget: the
    // page's clock is first moved to the instant the timer was due, so the
    // callback, and anything reading Date.now() or performance.now(), sees its
    // whole delay pass; nothing runs before its time on the page's own clock.
    // Each timer that was not pulled in but was already due by that instant
    // runs first, once, in (due, id) order, one per call so microtasks drain
    // between them: late, as a browser may run any timer, never early. The
    // clock is not stepped from one due time to the next: an interval every
    // 100 ms would then tick seventy times on the way to a 7 s timer.
    var drain = [], drainFor;
    function dueUnclampedBy(t) {
      var out = [];
      for (var i = 0; i < qn; i++) {
        var q = queue[i];
        if (!q.dead && q.due <= t && clamped[q.id] === undefined) out.push(q);
      }
      return out.sort(function (x, y) { return before(x, y) ? -1 : 1; });
    }
    // advanceTo moves the page's clock forward to instant t, never back.
    function advanceTo(t) {
      var skip = t - realNow();
      if (skip <= 0 || !advanceClock) return;
      advanceClock(skip);
      // The deadlines are instants on the page's clock; the real budget did
      // not move, so they move with it.
      if (deadline > 0) { deadline += skip; budgetEnd += skip; }
    }
    function fastForward(newRound) {
      if (newRound) pullRounds++;
      var best, due = Infinity, k;
      for (k in clamped) { if (clamped[k] < due) { due = clamped[k]; best = k; } }
      if (best === undefined) return false;
      if (drainFor !== best) {
        drainFor = best;
        advanceTo(due);
        drain = dueUnclampedBy(due);
      }
      while (drain.length > 0) {
        var other = drain.shift();
        if (other.dead || entries[other.id] !== other) continue; // ran or was cleared meanwhile
        var ot = live[other.id];
        delete live[other.id];
        kill(other);
        if (ot !== undefined) nativeClear(ot.h);
        other.run();
        return true;
      }
      drainFor = undefined;
      var t = live[best], e = entries[best], fire = fires[best];
      delete live[best];
      if (e !== undefined) kill(e);
      if (t !== undefined) nativeClear(t.h);
      if (fire) fire(); else delete clamped[best];
      return true;
    }
    // One id space, as in a browser: clearTimeout cancels an interval or an
    // immediate too.
    window.clearTimeout = clear;
    // A queued task: a callback with no delay semantics at all, queued to run
    // as soon as the current one returns. setImmediate, MessageChannel and
    // window.postMessage are how schedulers yield and continue (React's work
    // loop, any "yield to the event loop" helper), so a pending one means the
    // page is in the middle of work it has split into slices — even when no
    // DOM mutation or request marks it. The settle poll holds its quiet window
    // while any is pending, up to a bound (ADR 0004, amended). A timer with a
    // delay, even zero, is not one: setTimeout(fn, 0) and requestAnimationFrame
    // loops are how pages idle and animate. A task is due at once and queues
    // behind everything already due, timers included.
    var tasks = Object.create(null);
    function queueTask(cb, args) {
      var id = seq++;
      tasks[id] = true;
      arm(id, 0, function () { delete tasks[id]; run(cb, args || []); });
      return id;
    }
    window.__unblinkQueueTask = function (fn) { return queueTask(fn); }; // consumed by the API prelude
    if (hasInterval) {
      // An interval is a one-shot entry that re-arms itself, so its ticks
      // take their place in the same queue. It re-arms before the callback
      // runs: a callback the watchdog interrupts does not get to stop the
      // interval, which is what lets three strikes end a runaway page.
      window.setInterval = function (fn, ms) {
        var args = Array.prototype.slice.call(arguments, 2), cb = toFn(fn), id = seq++;
        ms = +ms >= 1 ? +ms : 1; // goja's native interval had the same floor
        var tick = function () { arm(id, ms, tick); run(cb, args); };
        arm(id, ms, tick);
        return id;
      };
      window.clearInterval = clear;
    }
    // goja's event loop exposes a native setImmediate (a 0-delay macrotask
    // here). Route it through the wrapped setTimeout so immediates land in the
    // live table: the settle audit must see every scheduled macrotask, and
    // React's scheduler prefers setImmediate over MessageChannel when it
    // exists — an unwrapped one would hide work-loop continuations from the
    // provable-idle check.
    window.setImmediate = function (fn) {
      return queueTask(toFn(fn), Array.prototype.slice.call(arguments, 1));
    };
    window.clearImmediate = window.clearTimeout;
    // Audit hook: {c: clamped one-shot timers still unfired, t: all live wrapped
    // timers (one-shots, intervals, immediates), q: queued tasks pending}. The settle poll reads this
    // every tick: non-zero c holds the poll open (deferred content pending) and
    // is reported at close as timers_pending; t==0 combined with zero in-flight
    // network is the provable-idle signal — no mechanism left to run more JS —
    // that lets the settle close without waiting out the quiet window.
    if (typeof window.__unblinkRegisterTimerAudit === 'function') {
      window.__unblinkRegisterTimerAudit(function () {
        var c = 0, t = 0, q = 0, k;
        for (k in clamped) c++;
        for (k in live) t++;
        for (k in tasks) q++;
        return { c: c, t: t, q: q };
      }, fastForward);
      delete window.__unblinkRegisterTimerAudit;
    }
  })();
  // The engine's built-in console is disabled (its printer writes to stdout, which
  // is reserved for MCP). Real browsers always expose console, so provide a no-op
  // one here: page console.* calls stay silent instead of throwing ReferenceError
  // or leaking untrusted page text into the host logs.
  var noop = function () {};
  // console.error feeds the render diagnostics (see __unblinkConsoleError); every
  // level is also captured into a buffer for the console tool (see __unblinkConsole).
  // Neither writes to the host's stdout/stderr, which stay reserved for MCP.
  var reportError = window.__unblinkConsoleError || noop;
  delete window.__unblinkConsoleError;
  var capture = window.__unblinkConsole || noop;
  delete window.__unblinkConsole;
  var fmtArgs = function (args) {
    var parts = [];
    for (var i = 0; i < args.length; i++) {
      var a = args[i];
      try {
        if (a && a.stack) parts.push(String(a.stack));
        else if (a !== null && typeof a === 'object') parts.push(JSON.stringify(a));
        else parts.push(String(a));
      } catch (e) { parts.push(String(a)); }
    }
    return parts.join(' ');
  };
  var mk = function (level) {
    return function () {
      try {
        var text = fmtArgs(arguments);
        capture(level, text);
        if (level === 'error') reportError(text);
      } catch (e) { /* diagnostics must never throw into page code */ }
    };
  };
  window.console = { log: mk('log'), info: mk('info'), warn: mk('warn'), error: mk('error'),
    debug: mk('debug'), trace: mk('trace'), dir: mk('log'), table: mk('log'),
    assert: noop, group: noop, groupCollapsed: noop, groupEnd: noop,
    count: noop, time: noop, timeEnd: noop };

  function makeStorage() {
    var m = Object.create(null);
    return {
      getItem: function (k) { return k in m ? m[k] : null; },
      setItem: function (k, v) { m[k] = String(v); },
      removeItem: function (k) { delete m[k]; },
      clear: function () { m = Object.create(null); },
      key: function (i) { return Object.keys(m)[i] || null; },
      get length() { return Object.keys(m).length; }
    };
  }
  // Go-installed persistent stores (session-scoped: a session is a tab, and both
  // areas survive navigations within it) win; the in-memory fallbacks cover
  // one-shot stateless renders.
  if (!window.localStorage) window.localStorage = makeStorage();
  if (!window.sessionStorage) window.sessionStorage = makeStorage();

  // structuredClone: a real recursive clone for the object graphs apps actually
  // clone (JSON-ish + Date/RegExp/Map/Set/typed arrays, cycles included).
  // Mainstream bundles call it without feature detection; absence threw at
  // hydration. Functions/symbols throw, matching the spec's DataCloneError.
  if (typeof window.structuredClone !== 'function') {
    window.structuredClone = function (value) {
      var seen = new Map();
      function clone(v) {
        if (v === null || typeof v !== 'object') {
          if (typeof v === 'function' || typeof v === 'symbol') {
            throw new Error('DataCloneError: ' + typeof v + ' could not be cloned');
          }
          return v;
        }
        if (seen.has(v)) return seen.get(v);
        if (v instanceof Date) return new Date(v.getTime());
        if (v instanceof RegExp) return new RegExp(v.source, v.flags);
        if (v instanceof Map) { var m = new Map(); seen.set(v, m); v.forEach(function (val, k) { m.set(clone(k), clone(val)); }); return m; }
        if (v instanceof Set) { var st = new Set(); seen.set(v, st); v.forEach(function (val) { st.add(clone(val)); }); return st; }
        if (Array.isArray(v)) { var a = []; seen.set(v, a); for (var i = 0; i < v.length; i++) a[i] = clone(v[i]); return a; }
        if (typeof ArrayBuffer === 'function') {
          if (v instanceof ArrayBuffer) return v.slice(0);
          if (ArrayBuffer.isView(v)) return new v.constructor(v);
        }
        var o = {}; seen.set(v, o);
        for (var k in v) if (Object.prototype.hasOwnProperty.call(v, k)) o[k] = clone(v[k]);
        return o;
      }
      return clone(value);
    };
  }

  // WebSocket: connection-less stub (real sockets are a permanent non-goal).
  // Constructing one no longer throws; it reports failure through the standard
  // error -> close(1006) event sequence so reconnect/offline logic degrades
  // gracefully instead of crashing hydration.
  if (typeof window.WebSocket === 'undefined') {
    var WS = function (url) {
      var self = this;
      this.url = String(url || '');
      this.readyState = WS.CONNECTING;
      this.bufferedAmount = 0; this.protocol = ''; this.extensions = '';
      this.binaryType = 'blob';
      this.onopen = null; this.onmessage = null; this.onerror = null; this.onclose = null;
      this.__l = {};
      setTimeout(function () {
        self.readyState = WS.CLOSED;
        var err = { type: 'error', target: self };
        var close = { type: 'close', target: self, code: 1006, reason: 'WebSocket is not supported in this environment', wasClean: false };
        if (typeof self.onerror === 'function') { try { self.onerror(err); } catch (e) {} }
        (self.__l.error || []).slice().forEach(function (f) { try { f.call(self, err); } catch (e) {} });
        if (typeof self.onclose === 'function') { try { self.onclose(close); } catch (e) {} }
        (self.__l.close || []).slice().forEach(function (f) { try { f.call(self, close); } catch (e) {} });
      }, 0);
    };
    WS.CONNECTING = 0; WS.OPEN = 1; WS.CLOSING = 2; WS.CLOSED = 3;
    WS.prototype.send = function () {};
    WS.prototype.close = function () { this.readyState = WS.CLOSED; };
    WS.prototype.addEventListener = function (t, f) { (this.__l[t] = this.__l[t] || []).push(f); };
    WS.prototype.removeEventListener = function (t, f) { var a = this.__l[t]; if (a) { var i = a.indexOf(f); if (i >= 0) a.splice(i, 1); } };
    WS.prototype.dispatchEvent = function () { return true; };
    window.WebSocket = WS;
  }

  // Image: HTMLImageElement constructor stub. Construction and src assignment never
  // throw; nothing is fetched or rendered (no load/error fires). Enough for code that
  // does new Image() for a beacon/probe without blocking on it.
  if (typeof window.Image === 'undefined') {
    var Img = function (w, h) {
      this.width = w || 0; this.height = h || 0;
      this.naturalWidth = 0; this.naturalHeight = 0; this.complete = false;
      this.src = ''; this.srcset = ''; this.alt = ''; this.crossOrigin = null;
      this.onload = null; this.onerror = null;
      this.addEventListener = function () {}; this.removeEventListener = function () {};
      this.setAttribute = function () {}; this.getAttribute = function () { return null; };
    };
    window.Image = Img;
  }

  // Worker/SharedWorker: inert stubs — construction succeeds, messages go
  // nowhere. Apps that offload work keep running on their main-thread fallback
  // path (or simply never receive results) instead of throwing at load.
  if (typeof window.Worker === 'undefined') {
    var Wk = function () { this.onmessage = null; this.onmessageerror = null; this.onerror = null; };
    Wk.prototype.postMessage = noop; Wk.prototype.terminate = noop;
    Wk.prototype.addEventListener = noop; Wk.prototype.removeEventListener = noop;
    Wk.prototype.dispatchEvent = function () { return true; };
    window.Worker = Wk;
    window.SharedWorker = function () {
      this.port = { postMessage: noop, start: noop, close: noop, addEventListener: noop, removeEventListener: noop, onmessage: null };
    };
  }

  window.requestAnimationFrame = function (cb) {
    return setTimeout(function () { cb(typeof Date.now === 'function' ? Date.now() : 0); }, 0);
  };
  window.cancelAnimationFrame = function (id) { clearTimeout(id); };

  // Real microtask scheduling: goja drains the promise-job queue between macrotasks.
  window.queueMicrotask = function (cb) { Promise.resolve().then(cb); };
  window.requestIdleCallback = function (cb) {
    return setTimeout(function () { cb({ didTimeout: false, timeRemaining: function () { return 50; } }); }, 1);
  };
  window.cancelIdleCallback = function (id) { clearTimeout(id); };

  // matchMedia (a real evaluator against the constant viewport) and the
  // window.innerWidth/screen/devicePixelRatio constants it reads are installed
  // by preludeAPIJS (prelude_api.go).

  // The observers' rects under the nominal geometry (geometry.go, ADR 0024): an
  // element that would be rendered is a viewport-wide block of no height at the
  // viewport's corner, any other has an empty box, as getBoundingClientRect
  // reports. The root bounds are the viewport.
  function zeroRect() {
    return { x: 0, y: 0, top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, toJSON: function () { return this; } };
  }
  function viewRect() {
    return { x: 0, y: 0, top: 0, left: 0, right: 1280, bottom: 720, width: 1280, height: 720, toJSON: function () { return this; } };
  }
  function blockRect() {
    return { x: 0, y: 0, top: 0, left: 0, right: 1280, bottom: 0, width: 1280, height: 0, toJSON: function () { return this; } };
  }
  var hasBoxNative = window.__unblinkHasBox;
  delete window.__unblinkHasBox;
  function hasBox(t) { return hasBoxNative ? !!hasBoxNative(t) : false; }

  // getComputedStyle returns empty-string values for every property, so guards
  // like getComputedStyle(el).display !== 'none' treat content as visible.
  window.getComputedStyle = function () {
    var base = { getPropertyValue: function () { return ''; }, getPropertyPriority: function () { return ''; }, setProperty: function () {}, removeProperty: function () { return ''; }, length: 0, item: function () { return ''; } };
    if (typeof Proxy === 'function') {
      return new Proxy(base, { get: function (t, k) { return (k in t) ? t[k] : ''; } });
    }
    return base;
  };

  // MutationObserver is installed Go-side (see installMutationObserver) so it can
  // observe real tree mutations; do not stub it here.
  //
  // IntersectionObserver/ResizeObserver have no layout, so they report a single
  // entry on a microtask from the nominal geometry: a rendered target is the
  // viewport's box, wholly in view. This makes lazy-loaded, infinite-scroll,
  // and visibility-gated content render instead of staying blank.
  //
  // An interact scroll step (scroll.go) then tells every observer still
  // watching something that its targets left view and came back: the two
  // crossings an infinite list's sentinel makes as the user scrolls past the
  // content the last load appended. They are separate tasks, so a framework
  // that batches state updates within a task renders the "out" before the "in"
  // arrives; queued tasks hold the settle (ADR 0004), so both land in the step.
  var ioWatching = new Map(); // observer → re-notify, while it observes anything
  var ioQueue = window.__unblinkQueueTask || function (fn) { return setTimeout(fn, 0); };
  // A target without a box intersects nothing, as in a browser; one with a box
  // lies at the viewport's corner, so it is in view, and a zero-area target
  // that intersects has ratio 1 (the standard's rule).
  function ioEntry(t, on) {
    var box = hasBox(t);
    on = on && box;
    return { isIntersecting: on, intersectionRatio: on ? 1 : 0, target: t,
             boundingClientRect: box ? blockRect() : zeroRect(), intersectionRect: on ? blockRect() : zeroRect(),
             rootBounds: viewRect(), time: typeof performance !== 'undefined' && performance.now ? performance.now() : 0 };
  }
  // The observer's options as a browser exposes them: hooks such as usehooks-ts'
  // useIntersectionObserver count an entry as visible only when
  // intersectionRatio >= one of observer.thresholds, and read nothing at all
  // while thresholds was undefined (owid's charts never mounted).
  function ioThresholds(t) {
    var list = t === undefined ? [0] : (Array.isArray(t) ? t : [t]).map(Number);
    list.forEach(function (v) { if (!(v >= 0 && v <= 1)) throw new RangeError("Failed to construct 'IntersectionObserver': Threshold values must be numbers between 0 and 1"); });
    if (!list.length) list = [0];
    return Object.freeze(list.slice().sort(function (a, b) { return a - b; }));
  }
  function ioRootMargin(m) {
    if (m === undefined) return '0px 0px 0px 0px';
    var parts = String(m).trim().split(/\s+/).filter(Boolean).map(function (p) { return p === '0' ? '0px' : p; });
    if (!parts.length) parts = ['0px'];
    if (parts.length > 4 || !parts.every(function (p) { return /^[-+]?(\d+\.?\d*|\.\d+)(px|%)$/.test(p); })) {
      throw new SyntaxError("Failed to construct 'IntersectionObserver': rootMargin must be specified in pixels or percent.");
    }
    var t = parts[0], r = parts[1] || t, b = parts[2] || t, l = parts[3] || r;
    return [t, r, b, l].join(' ');
  }
  window.IntersectionObserver = function (cb, opts) {
    opts = opts || {};
    var self = this, targets = this._t = [];
    this.root = opts.root || null;
    this.rootMargin = ioRootMargin(opts.rootMargin);
    this.thresholds = ioThresholds(opts.threshold);
    function notify(on) {
      var live = targets.filter(function (t) { return t.isConnected !== false; });
      if (live.length) cb(live.map(function (t) { return ioEntry(t, on); }), self);
    }
    function rescroll() { ioQueue(function () { notify(false); ioQueue(function () { notify(true); }); }); }
    function forget() { if (!targets.length) ioWatching.delete(self); }
    this.observe = function (t) {
      if (targets.indexOf(t) >= 0) return;
      targets.push(t);
      ioWatching.set(self, rescroll);
      queueMicrotask(function () { if (targets.indexOf(t) >= 0) cb([ioEntry(t, true)], self); });
    };
    this.unobserve = function (t) { var i = targets.indexOf(t); if (i >= 0) targets.splice(i, 1); forget(); };
    this.disconnect = function () { targets.length = 0; forget(); };
    this.takeRecords = function () { return []; };
  };
  window.__unblinkIOScrolled = function () { ioWatching.forEach(function (fn) { fn(); }); }; // taken by the engine
  window.ResizeObserver = function (cb) {
    var self = this;
    this.observe = function (t) { queueMicrotask(function () {
      var box = hasBox(t), size = [{ inlineSize: box ? 1280 : 0, blockSize: 0 }];
      cb([{ target: t, contentRect: box ? blockRect() : zeroRect(), borderBoxSize: size, contentBoxSize: size, devicePixelContentBoxSize: size }], self);
    }); };
    this.unobserve = function () {}; this.disconnect = function () {};
  };

  // Event interfaces form the standard hierarchy (Event ← UIEvent ← MouseEvent ←
  // PointerEvent, …): "e instanceof Event" holds for every event, a subclass
  // constructor runs its ancestors' initialisers, and members the dictionaries
  // default (button 0, key '', …) are prototype defaults, so an engine-built
  // event that only carries its type still answers them the way a browser does.
  function defEvent(name, parent, init, defaults) {
    if (typeof parent === 'function') { defaults = init; init = parent; parent = null; }
    var P = parent ? window[parent] : null;
    var F = function (type, opts) {
      opts = opts || {};
      if (P) P.call(this, type, opts);
      else {
        this.type = String(type);
        this.bubbles = !!opts.bubbles;
        this.cancelable = !!opts.cancelable;
        this.composed = !!opts.composed;
        this.defaultPrevented = false;
        this.timeStamp = (typeof performance !== 'undefined' && performance.now) ? performance.now() : 0;
      }
      if (init) init(this, opts);
    };
    if (P) {
      F.prototype = Object.create(P.prototype);
      Object.setPrototypeOf(F, P);
    }
    Object.defineProperty(F.prototype, 'constructor', { value: F, writable: true, configurable: true });
    Object.defineProperty(F.prototype, Symbol.toStringTag, { value: name, configurable: true });
    Object.defineProperty(F, 'name', { value: name, configurable: true });
    if (defaults) for (var k in defaults) Object.defineProperty(F.prototype, k, { value: defaults[k], writable: true, configurable: true, enumerable: true });
    Object.defineProperty(window, name, { value: F, writable: true, configurable: true, enumerable: false });
    return F;
  }
  var EvCtor = defEvent('Event', null, null, { isTrusted: false, eventPhase: 0, returnValue: true, cancelBubble: false, timeStamp: 0 });
  ['NONE', 'CAPTURING_PHASE', 'AT_TARGET', 'BUBBLING_PHASE'].forEach(function (n, i) { EvCtor[n] = i; EvCtor.prototype[n] = i; });
  defEvent('CustomEvent', 'Event', function (e, o) { e.detail = (o.detail !== undefined) ? o.detail : null; });
  var modKeys = { ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, getModifierState: function () { return false; } };
  function withMods(d) { for (var k in modKeys) d[k] = modKeys[k]; return d; }
  function copyMods(e, o) { ['ctrlKey', 'shiftKey', 'altKey', 'metaKey'].forEach(function (k) { if (o[k] !== undefined) e[k] = !!o[k]; }); }
  defEvent('UIEvent', 'Event', function (e, o) { if (o.detail !== undefined) e.detail = o.detail | 0; if (o.view !== undefined) e.view = o.view; }, { detail: 0, view: null, which: 0 });
  defEvent('MouseEvent', 'UIEvent', function (e, o) {
    e.clientX = o.clientX || 0; e.clientY = o.clientY || 0; e.button = o.button || 0; e.detail = o.detail || 0;
    ['screenX', 'screenY', 'buttons', 'movementX', 'movementY'].forEach(function (k) { if (o[k] !== undefined) e[k] = +o[k] || 0; });
    if (o.relatedTarget !== undefined) e.relatedTarget = o.relatedTarget;
    copyMods(e, o);
  }, withMods({ clientX: 0, clientY: 0, screenX: 0, screenY: 0, pageX: 0, pageY: 0, offsetX: 0, offsetY: 0, movementX: 0, movementY: 0, x: 0, y: 0, button: 0, buttons: 0, relatedTarget: null }));
  defEvent('PointerEvent', 'MouseEvent', function (e, o) { e.buttons = o.buttons || 0; e.pointerType = o.pointerType || ''; e.pointerId = o.pointerId || 0; e.isPrimary = !!o.isPrimary; e.width = o.width || 0; e.height = o.height || 0; e.pressure = o.pressure || 0; },
    { pointerId: 0, pointerType: '', isPrimary: false, width: 1, height: 1, pressure: 0, tiltX: 0, tiltY: 0, twist: 0 });
  defEvent('WheelEvent', 'MouseEvent', function (e, o) { e.deltaX = +o.deltaX || 0; e.deltaY = +o.deltaY || 0; e.deltaZ = +o.deltaZ || 0; e.deltaMode = o.deltaMode | 0; }, { deltaX: 0, deltaY: 0, deltaZ: 0, deltaMode: 0 });
  defEvent('DragEvent', 'MouseEvent', function (e, o) { e.dataTransfer = (o.dataTransfer != null) ? o.dataTransfer : null; }, { dataTransfer: null });
  defEvent('KeyboardEvent', 'UIEvent', function (e, o) {
    e.key = o.key || ''; e.code = o.code || ''; e.keyCode = o.keyCode || 0;
    if (o.repeat !== undefined) e.repeat = !!o.repeat;
    if (o.location !== undefined) e.location = o.location | 0;
    if (o.isComposing !== undefined) e.isComposing = !!o.isComposing;
    copyMods(e, o);
  }, withMods({ key: '', code: '', keyCode: 0, charCode: 0, repeat: false, isComposing: false, location: 0 }));
  defEvent('FocusEvent', 'UIEvent', function (e, o) { e.relatedTarget = (o.relatedTarget != null) ? o.relatedTarget : null; }, { relatedTarget: null });
  defEvent('InputEvent', 'UIEvent', function (e, o) { e.data = (o.data != null) ? o.data : null; if (o.inputType !== undefined) e.inputType = String(o.inputType); if (o.isComposing !== undefined) e.isComposing = !!o.isComposing; }, { data: null, inputType: '', isComposing: false });
  defEvent('CompositionEvent', 'UIEvent', function (e, o) { e.data = (o.data != null) ? String(o.data) : ''; }, { data: '' });
  defEvent('SubmitEvent', 'Event', function (e, o) { e.submitter = (o.submitter != null) ? o.submitter : null; }, { submitter: null });
  defEvent('PopStateEvent', 'Event', function (e, o) { e.state = (o.state !== undefined) ? o.state : null; }, { state: null });
  defEvent('HashChangeEvent', 'Event', function (e, o) { e.oldURL = (o.oldURL != null) ? String(o.oldURL) : ''; e.newURL = (o.newURL != null) ? String(o.newURL) : ''; }, { oldURL: '', newURL: '' });
  defEvent('PageTransitionEvent', 'Event', function (e, o) { e.persisted = !!o.persisted; }, { persisted: false });
  defEvent('BeforeUnloadEvent', 'Event');
  defEvent('ProgressEvent', 'Event', function (e, o) { e.lengthComputable = !!o.lengthComputable; e.loaded = +o.loaded || 0; e.total = +o.total || 0; }, { lengthComputable: false, loaded: 0, total: 0 });
  defEvent('AnimationEvent', 'Event', function (e, o) { e.animationName = (o.animationName != null) ? String(o.animationName) : ''; e.elapsedTime = +o.elapsedTime || 0; e.pseudoElement = (o.pseudoElement != null) ? String(o.pseudoElement) : ''; }, { animationName: '', elapsedTime: 0, pseudoElement: '' });
  defEvent('TransitionEvent', 'Event', function (e, o) { e.propertyName = (o.propertyName != null) ? String(o.propertyName) : ''; e.elapsedTime = +o.elapsedTime || 0; e.pseudoElement = (o.pseudoElement != null) ? String(o.pseudoElement) : ''; }, { propertyName: '', elapsedTime: 0, pseudoElement: '' });
  defEvent('ClipboardEvent', 'Event', function (e, o) { e.clipboardData = (o.clipboardData != null) ? o.clipboardData : null; }, { clipboardData: null });
  defEvent('StorageEvent', 'Event', function (e, o) {
    e.key = (o.key != null) ? String(o.key) : null;
    e.oldValue = (o.oldValue != null) ? String(o.oldValue) : null;
    e.newValue = (o.newValue != null) ? String(o.newValue) : null;
    e.url = (o.url != null) ? String(o.url) : '';
    e.storageArea = (o.storageArea != null) ? o.storageArea : null;
  });
  defEvent('PromiseRejectionEvent', 'Event', function (e, o) { e.promise = o.promise; e.reason = o.reason; });
  defEvent('ErrorEvent', 'Event', function (e, o) {
    e.message = (o.message != null) ? String(o.message) : '';
    e.filename = (o.filename != null) ? String(o.filename) : '';
    e.lineno = o.lineno >>> 0; e.colno = o.colno >>> 0;
    e.error = o.error;
  });

  // Minimal EventTarget + AbortController/AbortSignal (self-contained JS).
  function ETShim() { this.__l = {}; }
  ETShim.prototype.addEventListener = function (t, fn) { (this.__l[t] = this.__l[t] || []).push(fn); };
  ETShim.prototype.removeEventListener = function (t, fn) { var a = this.__l[t]; if (a) { var i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } };
  ETShim.prototype.dispatchEvent = function (ev) { var a = (this.__l[ev.type] || []).slice(); for (var i = 0; i < a.length; i++) { try { a[i].call(this, ev); } catch (e) {} } return true; };
  // window.EventTarget is the Go-installed DOM EventTarget (base of the node
  // prototype chain) so a node is instanceof EventTarget; ETShim only backs the
  // non-DOM AbortSignal below. Give the real EventTarget.prototype the same
  // generic listener methods so a plain new EventTarget() is usable too.
  if (window.EventTarget && window.EventTarget.prototype && !window.EventTarget.prototype.addEventListener) {
    var ep = window.EventTarget.prototype;
    ep.addEventListener = function (t, fn) { if (!this.__l) this.__l = {}; (this.__l[t] = this.__l[t] || []).push(fn); };
    ep.removeEventListener = function (t, fn) { if (!this.__l) return; var a = this.__l[t]; if (a) { var i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } };
    ep.dispatchEvent = function (ev) { if (!this.__l) return true; var a = (this.__l[ev.type] || []).slice(); for (var i = 0; i < a.length; i++) { try { a[i].call(this, ev); } catch (e) {} } return true; };
  }
  // DOMException: a real exception type so assert_throws_dom / instanceof and the
  // legacy .code work. Go throws these via bridge.throwDOMException (domexc.go).
  if (typeof window.DOMException === 'undefined') {
    var DOMEXC = { IndexSizeError: 1, HierarchyRequestError: 3, WrongDocumentError: 4, InvalidCharacterError: 5, NoModificationAllowedError: 7, NotFoundError: 8, NotSupportedError: 9, InUseAttributeError: 10, InvalidStateError: 11, SyntaxError: 12, InvalidModificationError: 13, NamespaceError: 14, InvalidAccessError: 15, TypeMismatchError: 17, SecurityError: 18, NetworkError: 19, AbortError: 20, URLMismatchError: 21, QuotaExceededError: 22, TimeoutError: 23, InvalidNodeTypeError: 24, DataCloneError: 25 };
    window.DOMException = function (message, name) {
      this.message = message === undefined ? '' : String(message);
      this.name = name === undefined ? 'Error' : String(name);
      this.code = DOMEXC[this.name] || 0;
      try { this.stack = Error(this.message).stack; } catch (e) {}
    };
    window.DOMException.prototype = Object.create(Error.prototype);
    window.DOMException.prototype.constructor = window.DOMException;
    window.DOMException.prototype.name = 'Error';
    window.DOMException.prototype.message = '';
    // Legacy numeric constants (DOMException.INDEX_SIZE_ERR, etc.).
    var LEGACY = { INDEX_SIZE_ERR: 1, DOMSTRING_SIZE_ERR: 2, HIERARCHY_REQUEST_ERR: 3, WRONG_DOCUMENT_ERR: 4, INVALID_CHARACTER_ERR: 5, NO_DATA_ALLOWED_ERR: 6, NO_MODIFICATION_ALLOWED_ERR: 7, NOT_FOUND_ERR: 8, NOT_SUPPORTED_ERR: 9, INUSE_ATTRIBUTE_ERR: 10, INVALID_STATE_ERR: 11, SYNTAX_ERR: 12, INVALID_MODIFICATION_ERR: 13, NAMESPACE_ERR: 14, INVALID_ACCESS_ERR: 15, VALIDATION_ERR: 16, TYPE_MISMATCH_ERR: 17, SECURITY_ERR: 18, NETWORK_ERR: 19, ABORT_ERR: 20, URL_MISMATCH_ERR: 21, QUOTA_EXCEEDED_ERR: 22, TIMEOUT_ERR: 23, INVALID_NODE_TYPE_ERR: 24, DATA_CLONE_ERR: 25 };
    for (var _lk in LEGACY) { window.DOMException[_lk] = LEGACY[_lk]; window.DOMException.prototype[_lk] = LEGACY[_lk]; }
  }
  window.AbortSignal = function () { ETShim.call(this); this.aborted = false; this.reason = undefined; this.onabort = null; };
  window.AbortSignal.prototype = Object.create(ETShim.prototype);
  window.AbortSignal.prototype.throwIfAborted = function () { if (this.aborted) throw this.reason; };
  window.AbortSignal.abort = function (reason) { var c = new AbortController(); c.abort(reason); return c.signal; };
  window.AbortSignal.timeout = function (ms) { var c = new AbortController(); setTimeout(function () { c.abort(new Error('TimeoutError')); }, ms); return c.signal; };
  window.AbortController = function () { this.signal = new AbortSignal(); };
  window.AbortController.prototype.abort = function (reason) {
    var s = this.signal;
    if (s.aborted) return;
    s.aborted = true;
    s.reason = (reason !== undefined) ? reason : new Error('AbortError');
    var ev = { type: 'abort', target: s };
    if (typeof s.onabort === 'function') s.onabort(ev);
    s.dispatchEvent(ev);
  };

  // fetch / XMLHttpRequest (and the Headers/Request/Response/Blob/FormData
  // classes they use) live in preludeAPIJS (prelude_api.go), which runs right
  // after this prelude — both the network-backed implementations and the
  // network-disabled rejecting stubs.

  // Minimal crypto: getRandomValues + randomUUID, which uuid/nanoid/react-aria's
  // useId need at import/registration time (their absence throws and breaks
  // hydration). This Math.random baseline is REPLACED at prelude_api time by a
  // crypto/rand-backed getRandomValues (and crypto.subtle is installed there,
  // Go-backed — ADR 0006) whenever the __unblinkRandomBytes native is present; it
  // stays as the fallback for the rare no-native path. Assigning to a typed-array
  // element auto-masks to its byte width, so one loop covers Uint8/16/32.
  if (!window.crypto) window.crypto = {};
  if (!window.crypto.getRandomValues) {
    window.crypto.getRandomValues = function (arr) {
      for (var i = 0; i < arr.length; i++) arr[i] = Math.floor(Math.random() * 4294967296);
      return arr;
    };
  }
  if (!window.crypto.randomUUID) {
    window.crypto.randomUUID = function () {
      var b = new Uint8Array(16); window.crypto.getRandomValues(b);
      b[6] = (b[6] & 0x0f) | 0x40; b[8] = (b[8] & 0x3f) | 0x80;
      var h = []; for (var i = 0; i < 16; i++) h.push((b[i] + 0x100).toString(16).slice(1));
      return h.slice(0, 4).join('') + '-' + h.slice(4, 6).join('') + '-' +
             h.slice(6, 8).join('') + '-' + h.slice(8, 10).join('') + '-' + h.slice(10, 16).join('');
    };
  }

  // URLSearchParams + URL: SPA routers (react-router et al.) construct these at
  // hydration time; their absence throws ReferenceError and aborts routing (mobalytics
  // hit exactly this). Pairs keep insertion order and duplicates; encoding follows
  // application/x-www-form-urlencoded ('+' <-> space). URL is backed by the native
  // WHATWG parser (urlnative.go) via __unblinkURLParse/__unblinkURLSet; this JS layer
  // is the spec-shaped class (getters/setters, statics, live searchParams).
  function uspDec(s) { try { return decodeURIComponent(String(s).replace(/\+/g, ' ')); } catch (e) { return String(s); } }
  function uspEnc(s) { return encodeURIComponent(String(s)).replace(/%20/g, '+'); }
  function uspParse(init) {
    var pairs = [];
    if (init == null || init === '') return pairs;
    if (typeof init === 'string') {
      var s = init.charAt(0) === '?' ? init.slice(1) : init;
      if (s === '') return pairs;
      var parts = s.split('&');
      for (var i = 0; i < parts.length; i++) {
        if (parts[i] === '') continue;
        var eq = parts[i].indexOf('=');
        if (eq < 0) pairs.push([uspDec(parts[i]), '']);
        else pairs.push([uspDec(parts[i].slice(0, eq)), uspDec(parts[i].slice(eq + 1))]);
      }
    } else if (Array.isArray(init)) {
      for (var j = 0; j < init.length; j++) pairs.push([String(init[j][0]), String(init[j][1])]);
    } else if (typeof init === 'object') {
      for (var key in init) if (Object.prototype.hasOwnProperty.call(init, key)) pairs.push([String(key), String(init[key])]);
    }
    return pairs;
  }
  window.URLSearchParams = function (init) {
    if (init instanceof window.URLSearchParams) this.__p = init.__p.map(function (p) { return [p[0], p[1]]; });
    else this.__p = uspParse(init);
    this.__onchange = null; // set by URL.searchParams to push mutations back to url.search
  };
  var USP = window.URLSearchParams.prototype;
  // __notify propagates a mutation to a linked URL; __reset re-syncs from url.search
  // (without notifying, to avoid a loop).
  USP.__notify = function () { if (this.__onchange) this.__onchange(this.toString()); };
  USP.__reset = function (qs) { this.__p = uspParse(qs); };
  USP.append = function (k, v) { this.__p.push([String(k), String(v)]); this.__notify(); };
  USP['delete'] = function (k, v) {
    k = String(k);
    if (arguments.length > 1 && v !== undefined) { v = String(v); this.__p = this.__p.filter(function (p) { return !(p[0] === k && p[1] === v); }); }
    else this.__p = this.__p.filter(function (p) { return p[0] !== k; });
    this.__notify();
  };
  USP.get = function (k) { k = String(k); for (var i = 0; i < this.__p.length; i++) if (this.__p[i][0] === k) return this.__p[i][1]; return null; };
  USP.getAll = function (k) { k = String(k); var r = []; for (var i = 0; i < this.__p.length; i++) if (this.__p[i][0] === k) r.push(this.__p[i][1]); return r; };
  USP.has = function (k, v) {
    k = String(k);
    if (arguments.length > 1 && v !== undefined) { v = String(v); for (var i = 0; i < this.__p.length; i++) if (this.__p[i][0] === k && this.__p[i][1] === v) return true; return false; }
    return this.get(k) !== null;
  };
  USP.set = function (k, v) { k = String(k); v = String(v); var set = false; var out = []; for (var i = 0; i < this.__p.length; i++) { if (this.__p[i][0] === k) { if (!set) { out.push([k, v]); set = true; } } else out.push(this.__p[i]); } if (!set) out.push([k, v]); this.__p = out; this.__notify(); };
  USP.sort = function () { this.__p.sort(function (a, b) { return a[0] < b[0] ? -1 : (a[0] > b[0] ? 1 : 0); }); this.__notify(); };
  Object.defineProperty(USP, 'size', { get: function () { return this.__p.length; }, enumerable: true, configurable: true });
  USP.forEach = function (cb, thisArg) { for (var i = 0; i < this.__p.length; i++) cb.call(thisArg, this.__p[i][1], this.__p[i][0], this); };
  USP.keys = function () { return this.__p.map(function (p) { return p[0]; })[Symbol.iterator](); };
  USP.values = function () { return this.__p.map(function (p) { return p[1]; })[Symbol.iterator](); };
  USP.entries = function () { return this.__p.map(function (p) { return [p[0], p[1]]; })[Symbol.iterator](); };
  USP.toString = function () { return this.__p.map(function (p) { return uspEnc(p[0]) + '=' + uspEnc(p[1]); }).join('&'); };
  if (typeof Symbol === 'function' && Symbol.iterator) USP[Symbol.iterator] = USP.entries;

  // window.URL wraps the native WHATWG parser (__unblinkURLParse/__unblinkURLSet,
  // urlnative.go). Base resolution, IDNA, percent-encoding, special schemes, and
  // reparsing setters are all handled natively; when no base is given and the input
  // is relative, the document's location is the base (routers rely on this).
  function urlBaseArg(base) {
    if (base !== undefined && base !== null) return String(base);
    if (typeof location !== 'undefined' && location && location.href) return location.href;
    return undefined;
  }
  window.URL = function (url, base) {
    var r = __unblinkURLParse(String(url), urlBaseArg(base));
    if (r.invalid) throw new TypeError("Failed to construct 'URL': Invalid URL");
    this.__u = r;
    this.__sp = null;
  };
  (function () {
    var props = ['href', 'protocol', 'username', 'password', 'host', 'hostname', 'port', 'pathname', 'search', 'hash'];
    function syncSP(u) { if (u.__sp) u.__sp.__reset(u.__u.search); }
    for (var i = 0; i < props.length; i++) {
      (function (prop) {
        Object.defineProperty(window.URL.prototype, prop, {
          get: function () { return this.__u[prop]; },
          set: function (v) { var r = __unblinkURLSet(this.__u.href, prop, String(v)); if (!r.invalid) { this.__u = r; syncSP(this); } },
          enumerable: true, configurable: true
        });
      })(props[i]);
    }
    Object.defineProperty(window.URL.prototype, 'origin', { get: function () { return this.__u.origin; }, enumerable: true, configurable: true });
    Object.defineProperty(window.URL.prototype, 'searchParams', {
      get: function () {
        if (!this.__sp) {
          var self = this;
          this.__sp = new window.URLSearchParams(this.__u.search);
          this.__sp.__onchange = function (qs) { var r = __unblinkURLSet(self.__u.href, 'search', qs); if (!r.invalid) self.__u = r; };
        }
        return this.__sp;
      }, enumerable: true, configurable: true
    });
  })();
  window.URL.prototype.toString = function () { return this.__u.href; };
  window.URL.prototype.toJSON = function () { return this.__u.href; };
  window.URL.canParse = function (url, base) { return !__unblinkURLParse(String(url), urlBaseArg(base)).invalid; };
  window.URL.parse = function (url, base) {
    var r = __unblinkURLParse(String(url), urlBaseArg(base));
    if (r.invalid) return null;
    var u = Object.create(window.URL.prototype);
    u.__u = r; u.__sp = null;
    return u;
  };
  window.URL.createObjectURL = function () { return 'blob:unblink'; };
  window.URL.revokeObjectURL = function () {};

  // document.write / writeln: append-mode. Post-parse write() must not blow the
  // document away (the destructive spec behavior); appending the parsed markup
  // to <body> keeps it visible to extraction — the dominant real-world use is
  // ad/analytics snippets injecting markup at load.
  if (typeof document !== 'undefined' && typeof document.write !== 'function') {
    var docWrite = function (html) {
      try {
        var host = document.createElement('div');
        host.innerHTML = String(html);
        var body = document.body || document.documentElement;
        if (!body) return;
        while (host.firstChild) body.appendChild(host.firstChild);
      } catch (e) {}
    };
    document.write = docWrite;
    document.writeln = function (html) { docWrite(String(html) + '\n'); };
  }
})();
`

// preludeProgram is the prelude compiled once at init and shared across every
// render and live context: a goja.Program is immutable and safe to run in
// multiple runtimes concurrently, and re-parsing the ~27KB source per render
// was the single largest fixed setup cost. MustCompile panics at init on a
// broken prelude, which any test run catches immediately.
var preludeProgram = goja.MustCompile("prelude.js", preludeJS, false)
