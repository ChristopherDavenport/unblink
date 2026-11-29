package js

import (
	"math"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Scrolling without layout. There are no boxes, so there is no scroll range to
// clamp to; a scroll position is a number the page can read back and that
// advances when something scrolls. That is enough for the infinite-scroll checks
// pages actually make (innerHeight + scrollY >= body.offsetHeight - n, or
// el.scrollTop + el.clientHeight >= el.scrollHeight - n): with the nominal
// geometry (no element below the root has a height)
// they already hold, so what the page is waiting for is the scroll event, and a
// position that grows for the ones that also compare against the last one.
//
// The viewport's position is window.scrollX/scrollY (and pageX/YOffset,
// documentElement.scrollTop/Left); every other element keeps its own.

// scrollPos is a scroll offset in CSS pixels.
type scrollPos struct{ x, y float64 }

// scrollTarget names what scrolled: nil is the viewport.
type scrollTarget = *html.Node

// installWindowScroll defines window.scrollX/scrollY/pageXOffset/pageYOffset over
// the viewport's position and the scroll/scrollTo/scrollBy methods that move it.
func (b *bridge) installWindowScroll(win *goja.Object) {
	vm := b.vm
	for name, axisY := range map[string]bool{"scrollX": false, "pageXOffset": false, "scrollY": true, "pageYOffset": true} {
		name, axisY := name, axisY
		get := vm.ToValue(func(goja.FunctionCall) goja.Value {
			if axisY {
				return vm.ToValue(b.winScroll.y)
			}
			return vm.ToValue(b.winScroll.x)
		})
		// [Replaceable]: an assignment replaces the accessor with a plain value,
		// as in a browser, rather than throwing in strict code.
		set := vm.ToValue(func(call goja.FunctionCall) goja.Value {
			_ = win.DefineDataProperty(name, call.Argument(0), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
			return goja.Undefined()
		})
		_ = win.DefineAccessorProperty(name, get, set, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	to := func(call goja.FunctionCall) goja.Value {
		b.scrollViewportTo(b.scrollArgs(call, b.winScroll, false))
		return goja.Undefined()
	}
	_ = win.Set("scrollTo", to)
	_ = win.Set("scroll", to)
	_ = win.Set("scrollBy", func(call goja.FunctionCall) goja.Value {
		b.scrollViewportTo(b.scrollArgs(call, b.winScroll, true))
		return goja.Undefined()
	})
}

// installElementScroll defines Element's scroll/scrollTo/scrollBy and
// HTMLElement's writable scrollTop/scrollLeft over the element's own position (the
// viewport's, for the root element).
func (b *bridge) installElementScroll(el, he *goja.Object) {
	vm := b.vm
	to := func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.scrollNodeTo(n, b.scrollArgs(call, b.scrollOf(n), false))
		return goja.Undefined()
	}
	b.protoMethod(el, "scrollTo", to)
	b.protoMethod(el, "scroll", to)
	b.protoMethod(el, "scrollBy", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.scrollNodeTo(n, b.scrollArgs(call, b.scrollOf(n), true))
		return goja.Undefined()
	})
	b.protoProp(he, "scrollTop",
		func(n *html.Node) goja.Value { return vm.ToValue(b.scrollOf(n).y) },
		func(n *html.Node, v goja.Value) {
			p := b.scrollOf(n)
			p.y = scrollCoord(v)
			b.scrollNodeTo(n, p)
		})
	b.protoProp(he, "scrollLeft",
		func(n *html.Node) goja.Value { return vm.ToValue(b.scrollOf(n).x) },
		func(n *html.Node, v goja.Value) {
			p := b.scrollOf(n)
			p.x = scrollCoord(v)
			b.scrollNodeTo(n, p)
		})
}

// scrollsViewport reports whether n's scroll position is the viewport's: the
// document's root element (the standards-mode scrolling element).
func (b *bridge) scrollsViewport(n *html.Node) bool {
	return n != nil && n.Data == "html" && n.Parent == b.doc
}

// scrollOf returns n's scroll position.
func (b *bridge) scrollOf(n *html.Node) scrollPos {
	if b.scrollsViewport(n) {
		return b.winScroll
	}
	return b.elemScroll[n]
}

// scrollCoord converts a script's coordinate as a browser does: a non-finite
// value is 0, and there is nothing before the start to scroll to.
func scrollCoord(v goja.Value) float64 {
	f := v.ToFloat()
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0
	}
	return f
}

// scrollArgs reads the (x, y) or ({left, top}) arguments of scroll/scrollTo
// (relative false) or scrollBy (relative true) against the current position cur.
// A coordinate an options dictionary leaves out keeps its current value.
func (b *bridge) scrollArgs(call goja.FunctionCall, cur scrollPos, relative bool) scrollPos {
	num := func(v goja.Value) float64 {
		f := v.ToFloat()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	dx, dy, hasX, hasY := 0.0, 0.0, false, false
	if a := call.Argument(0); len(call.Arguments) >= 2 {
		dx, dy, hasX, hasY = num(a), num(call.Argument(1)), true, true
	} else if o, ok := a.(*goja.Object); ok {
		if v := o.Get("left"); v != nil && !goja.IsUndefined(v) {
			dx, hasX = num(v), true
		}
		if v := o.Get("top"); v != nil && !goja.IsUndefined(v) {
			dy, hasY = num(v), true
		}
	}
	p := cur
	if relative {
		p.x, p.y = cur.x+dx, cur.y+dy
	} else {
		if hasX {
			p.x = dx
		}
		if hasY {
			p.y = dy
		}
	}
	return scrollPos{x: max(p.x, 0), y: max(p.y, 0)}
}

// scrollViewportTo moves the viewport to p. A move queues a scroll event for the
// next frame, the way a script's scroll is reported in a browser.
func (b *bridge) scrollViewportTo(p scrollPos) {
	if p == b.winScroll {
		return
	}
	b.winScroll = p
	b.queueScrollEvent(nil)
}

// scrollNodeTo moves n (the viewport, for the root element) to p.
func (b *bridge) scrollNodeTo(n *html.Node, p scrollPos) {
	if b.scrollsViewport(n) {
		b.scrollViewportTo(p)
		return
	}
	if p == b.elemScroll[n] {
		return
	}
	if b.elemScroll == nil {
		b.elemScroll = make(map[*html.Node]scrollPos)
	}
	if p == (scrollPos{}) {
		delete(b.elemScroll, n)
	} else {
		b.elemScroll[n] = p
		trimNodeState(b, b.elemScroll, &b.elemScrollBound)
	}
	b.queueScrollEvent(n)
}

// queueScrollEvent records that t scrolled and arranges for its scroll event to
// fire in the next animation frame. Several scrolls of one target before then are
// one event. The frame is the prelude's requestAnimationFrame, so a scroll pending
// delivery counts as a live timer — the provable-idle tier waits for it — but not
// as settle activity: a page that scrolls on every frame cannot pin the settle,
// exactly as an animation loop cannot (ADR 0004).
func (b *bridge) queueScrollEvent(t scrollTarget) {
	for _, q := range b.scrollQueue {
		if q == t {
			return
		}
	}
	b.scrollQueue = append(b.scrollQueue, t)
	if b.scrollFrameArmed {
		return
	}
	schedule := b.rafFn
	if schedule == nil {
		return // no frame source (a runtime without the prelude): the position still moves
	}
	if b.scrollFlushVal == nil {
		b.scrollFlushVal = b.vm.ToValue(func(goja.FunctionCall) goja.Value {
			b.flushScrollEvents()
			return goja.Undefined()
		})
	}
	if _, err := schedule(goja.Undefined(), b.scrollFlushVal); err == nil {
		b.scrollFrameArmed = true
	}
}

// flushScrollEvents fires the queued scroll events, in the order the targets
// first scrolled. A handler that scrolls again queues for the following frame.
func (b *bridge) flushScrollEvents() {
	q := b.scrollQueue
	b.scrollQueue, b.scrollFrameArmed = nil, false
	for _, t := range q {
		b.fireScroll(t)
	}
}

// fireScroll dispatches scroll then scrollend for t: at the document (bubbling
// to window) for the viewport, at the element (not bubbling) otherwise. A
// disconnected element's scroll is dropped.
func (b *bridge) fireScroll(t scrollTarget) {
	for _, typ := range []string{"scroll", "scrollend"} {
		if t == nil {
			b.dispatchOnDocument(b.newEvent(typ, true, false, b.documentObj))
			continue
		}
		if !b.isConnected(t) {
			return
		}
		b.dispatchOnNode(t, b.newEvent(typ, false, false, b.wrap(t)))
	}
}

// scrollStep is one step of interact's event=scroll on n (nil, or the
// document's <html>/<body>, scrolls the viewport): a wheel turn over the target,
// then — unless a listener cancelled the wheel — the position moves down one
// viewport height and scroll/scrollend fire, and the page's intersection
// observers hear their targets leave and re-enter view. Reports whether the
// position moved.
func (b *bridge) scrollStep(n *html.Node) bool {
	viewport := n == nil || b.isViewportRoot(n)
	over := n
	if viewport {
		if over = findTag(b.doc, "body"); over == nil {
			over = findTag(b.doc, "html")
		}
	}
	if over != nil {
		ev := b.newUIEvent("wheel", true, true, b.wrap(over))
		_ = ev.js.Set("deltaX", 0)
		_ = ev.js.Set("deltaY", viewportHeight)
		_ = ev.js.Set("deltaZ", 0)
		_ = ev.js.Set("deltaMode", 0) // pixels
		_ = ev.js.Set("detail", 0)
		// Listeners on window/document/<html>/<body> are passive by default, so
		// only one the page registered non-passive can cancel the scroll.
		if !b.dispatchOnNode(over, ev) {
			return false
		}
	}
	var t scrollTarget
	if viewport {
		b.winScroll.y += viewportHeight
	} else {
		t = n
		if b.elemScroll == nil {
			b.elemScroll = make(map[*html.Node]scrollPos)
		}
		p := b.elemScroll[n]
		p.y += viewportHeight
		b.elemScroll[n] = p
		trimNodeState(b, b.elemScroll, &b.elemScrollBound)
	}
	b.dropQueuedScroll(t) // this step reports it now
	b.fireScroll(t)
	if b.ioScrolled != nil {
		_, _ = b.ioScrolled(goja.Undefined())
	}
	return true
}

// dropQueuedScroll removes t from the scroll events waiting for the next frame.
func (b *bridge) dropQueuedScroll(t scrollTarget) {
	out := b.scrollQueue[:0]
	for _, q := range b.scrollQueue {
		if q != t {
			out = append(out, q)
		}
	}
	b.scrollQueue = out
}
