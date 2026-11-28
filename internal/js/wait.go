package js

import (
	"time"

	"strings"

	"golang.org/x/net/html"
)

// WaitCondition is an optional gate the render/interact settle waits for before it
// considers the page ready: the selector resolves and/or the text appears in the
// live DOM. When both fields are set, both must hold. A nil or blank condition is
// treated as satisfied immediately, so the settle behaves exactly as before.
type WaitCondition struct {
	Selector string // CSS selector (cascadia) that must resolve to a node
	Text     string // substring that must appear in the tree's visible text
}

// empty reports whether the condition asks for nothing (nil receiver included), in
// which case it is satisfied from the first tick.
func (w *WaitCondition) empty() bool {
	return w == nil || (w.Selector == "" && w.Text == "")
}

// settleStats reports how a settle ended, so callers can tell a page that went
// quiet from one that was cut off mid-work by the budget. Filled by settlePoll on
// its closing tick; read only after the loop has terminated (or the close has been
// observed), which provides the happens-before edge.
type settleStats struct {
	met           bool          // the wait condition held before the settle closed
	deadline      bool          // closed by the budget deadline, not by quiescence
	pending       int32         // network requests still in flight at close
	domBusy       bool          // the DOM mutated within the final tick window
	timersPending int           // clamped one-shot timers still scheduled at close (content may be behind one)
	timersLive    int           // all live wrapped timers at close (why the idle fast path did/didn't fire)
	idleExit      bool          // closed by the provable-idle fast path, not the quiet-window heuristic
	taskHeld      time.Duration // how long pending queued tasks held the quiet window open
	fastForwards  int           // clamped timers run early because the page was otherwise quiet
}

// satisfied reports whether the condition holds in the tree rooted at doc. An empty
// condition is always satisfied. Selector and text both pierce shadow subtrees (via the
// bridge) so a wait can target content a component rendered into its shadow root.
func (w *WaitCondition) satisfied(b *bridge, doc *html.Node) bool {
	if w.empty() || doc == nil {
		return w.empty()
	}
	if w.Selector != "" && b.queryPierce(doc, w.Selector) == nil {
		return false
	}
	if w.Text != "" && !strings.Contains(renderedText(doc), w.Text) && !strings.Contains(b.shadowText(doc), w.Text) {
		return false
	}
	return true
}

// renderedText is the text a reader of the page would see: textContent without
// the subtrees a browser does not render (script and style source, templates,
// hidden and display:none elements). Matching textContent let a wait_text gate
// be met at once by the string the script that later renders it carries.
func renderedText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(nd *html.Node) {
		if notRendered(nd) {
			return
		}
		if nd.Type == html.TextNode {
			sb.WriteString(nd.Data)
		}
		for c := nd.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}
