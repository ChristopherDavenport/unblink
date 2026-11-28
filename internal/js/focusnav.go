package js

import (
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Sequential focus navigation (Tab / Shift+Tab), per HTML's "sequential focus
// navigation order": elements with a positive tabindex first, in ascending
// tabindex then tree order, then those with tabindex 0 or focusable by default,
// in tree order. A negative tabindex, a disabled control, and anything not
// rendered (hidden, inline display:none, inert, a closed details' content) are
// skipped; a radio group is one stop, its checked button (or its first, when
// none is checked). Shadow roots are walked in place of their host's children.

type tabStop struct {
	n   *html.Node
	idx int  // tabindex; 0 for focusable-by-default
	pos bool // n is not a stop itself; it marks where navigation starts from
}

// moveFocus moves focus to the next (or, backward, previous) stop after from
// (nil: the document start). Past either end focus leaves the document, as it
// does to a browser's own UI, so document.activeElement becomes <body>; the
// next Tab from there starts over.
func (b *bridge) moveFocus(from *html.Node, backward bool) {
	if from != nil && (from.Data == "body" || from.Data == "html" || from.Type != html.ElementNode) {
		from = nil
	}
	stops := b.tabOrder(from)
	i := -1
	for k, s := range stops {
		if s.n == from {
			i = k
			break
		}
	}
	next := func(k int) int {
		if backward {
			return k - 1
		}
		return k + 1
	}
	var j int
	switch {
	case i >= 0:
		j = next(i)
	case backward:
		j = len(stops) - 1
	default:
		j = 0
	}
	for j >= 0 && j < len(stops) && stops[j].pos {
		j = next(j)
	}
	if j < 0 || j >= len(stops) {
		b.blurNode(b.activeEl)
		return
	}
	b.focusNode(stops[j].n)
}

// tabOrder lists the document's focus stops in navigation order. from, when it
// is not a stop itself, is included as a position marker at tabindex 0 so
// navigation can continue from where it is in the tree.
func (b *bridge) tabOrder(from *html.Node) []tabStop {
	var stops []tabStop
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if notRendered(c) || hasAttr(c, "inert") {
				continue
			}
			if idx, ok := tabIndexOf(c); ok {
				stops = append(stops, tabStop{n: c, idx: idx})
			} else if c == from {
				stops = append(stops, tabStop{n: c, pos: true})
			}
			if sr, ok := b.shadowRoots[c]; ok {
				if srn := b.objNode[sr]; srn != nil {
					walk(srn)
				}
			}
			if c.Data == "details" && c.Namespace == "" && !hasAttr(c, "open") {
				if s := firstChildElement(c, "summary"); s != nil && !notRendered(s) {
					if idx, ok := tabIndexOf(s); ok {
						stops = append(stops, tabStop{n: s, idx: idx})
					}
					walk(s)
				}
				continue
			}
			walk(c)
		}
	}
	walk(b.doc)
	stops = b.oneStopPerRadioGroup(stops, from)
	sort.SliceStable(stops, func(i, j int) bool {
		a, c := stops[i].idx, stops[j].idx
		if a > 0 && c > 0 {
			return a < c
		}
		return a > 0 && c == 0
	})
	return stops
}

// oneStopPerRadioGroup keeps, of each named radio group, only its checked
// button or, when none is checked, its first; from stays as a marker.
func (b *bridge) oneStopPerRadioGroup(stops []tabStop, from *html.Node) []tabStop {
	type groupKey struct {
		form *html.Node
		name string
	}
	keyOf := func(n *html.Node) (groupKey, bool) {
		if n.Data != "input" || !strings.EqualFold(getAttr(n, "type"), "radio") || getAttr(n, "name") == "" {
			return groupKey{}, false
		}
		return groupKey{b.formOwner(n), getAttr(n, "name")}, true
	}
	checked := map[groupKey]bool{}
	for _, s := range stops {
		if k, ok := keyOf(s.n); ok && hasAttr(s.n, "checked") {
			checked[k] = true
		}
	}
	seen := map[groupKey]bool{}
	out := stops[:0]
	for _, s := range stops {
		if k, ok := keyOf(s.n); ok && !s.pos {
			keep := hasAttr(s.n, "checked") || (!checked[k] && !seen[k])
			seen[k] = true
			if !keep {
				if s.n != from {
					continue
				}
				s.pos = true
			}
		}
		out = append(out, s)
	}
	return out
}

// tabIndexOf reports whether n is a sequential focus stop, and its tabindex.
func tabIndexOf(n *html.Node) (int, bool) {
	focusable := isFocusable(n) || (n.Data == "summary" && isDetailsSummary(n))
	if !focusable {
		return 0, false
	}
	if isFormControlTag(n) && controlDisabled(n) {
		return 0, false
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getAttr(n, "tabindex"))); err == nil {
		if v < 0 {
			return 0, false
		}
		return v, true
	}
	return 0, true
}
