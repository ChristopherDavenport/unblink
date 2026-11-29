package dom

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// MarkDisclosures labels every ARIA disclosure control in the tree.
//
// A disclosure control is a <button>, or an element with role="button", that
// carries aria-expanded: the header of a script-driven accordion, the label a
// page shows beside content one click away. Server HTML often sends the same
// accordion before its script adds aria-expanded, so a <button> also counts
// when it heads a panel: a label of three or more words whose next element
// sibling holds at least panelMinText bytes of text. One- and two-word buttons
// ("Copy", "Show more") stay controls, and readability drops them as before. It is the <details>/<summary>
// pattern built from ARIA, and reduction treats it the same way (see
// MarkCollapsedDetails): a collapsed one (aria-expanded="false") gains a
// leading "▸ ". Its label is kept even where reduction drops controls:
// readability removes every <button> from an article, which took each header
// with it, so a <button> here becomes a paragraph-level label.
//
// The panel such a control opens is not touched. Pages usually collapse it
// with `hidden` or display:none, which IsHidden drops as content a reader
// cannot see; the marked label is then how a reader learns it is there, and
// interact on the control opens it. A control with no text (an icon-only
// toggle) is left alone: a bare marker would label nothing.
//
// Each control it handles trades aria-expanded for DisclosureAttr, so a second
// pass over the same tree (a fallback reducing a region of it again) marks
// nothing twice, and CountCollapsedDisclosures can count what survived an
// extraction. Callers must pass a tree they own (a reduce clone): it rewrites
// nodes.
func MarkDisclosures(root *html.Node) {
	if root == nil {
		return
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if isDisclosureControl(c) {
			markDisclosure(c)
			continue // a control's content is its label, not more controls
		}
		MarkDisclosures(c)
	}
}

// DisclosureAttr records, on a control MarkDisclosures labelled, whether it was
// collapsed or expanded. It lives only in reduce's clone; the sanitizer drops it.
const DisclosureAttr = "data-unblink-disclosure"

// CountCollapsedDisclosures counts the controls under root that MarkDisclosures
// labelled collapsed: the sections a reduction shows only the label of.
func CountCollapsedDisclosures(root *html.Node) int {
	if root == nil {
		return 0
	}
	n := 0
	if root.Type == html.ElementNode && attr(root, DisclosureAttr) == "collapsed" {
		n++
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		n += CountCollapsedDisclosures(c)
	}
	return n
}

// HasDisclosures reports whether MarkDisclosures would change the tree, without
// allocating, so a caller can skip cloning a tree that has none.
func HasDisclosures(root *html.Node) bool {
	if root == nil {
		return false
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if isDisclosureControl(c) || HasDisclosures(c) {
			return true
		}
	}
	return false
}

func isDisclosureControl(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	if !hasAttr(n, "aria-expanded") {
		return n.DataAtom == atom.Button && headsPanel(n)
	}
	return n.DataAtom == atom.Button || strings.EqualFold(strings.TrimSpace(attr(n, "role")), "button")
}

// Thresholds for a <button> without aria-expanded to count as an accordion
// header (see MarkDisclosures). On the real-page corpus they label
// discourse-meta's and validator-w3's sections (article recall 0.369 → 0.594
// and 0.944 → 1.000) and move no other page's score by more than 0.005.
const (
	headerMinWords = 3
	panelMinText   = 200
)

// headsPanel reports whether button n is a multi-word label directly followed
// by an element holding substantial text: the server-rendered shape of an
// accordion header and its panel.
func headsPanel(n *html.Node) bool {
	if len(strings.Fields(textOf(n))) < headerMinWords {
		return false
	}
	sib := n.NextSibling
	for sib != nil && sib.Type != html.ElementNode {
		sib = sib.NextSibling
	}
	return sib != nil && len(strings.TrimSpace(textOf(sib))) >= panelMinText
}

// markDisclosure rewrites one control.
func markDisclosure(n *html.Node) {
	collapsed := strings.EqualFold(strings.TrimSpace(attr(n, "aria-expanded")), "false")
	removeAttr(n, "aria-expanded")
	if !hasText(n) {
		return
	}
	state := "expanded"
	if collapsed {
		state = "collapsed"
	}
	n.Attr = append(n.Attr, html.Attribute{Key: DisclosureAttr, Val: state})
	if n.DataAtom == atom.Button {
		n.Data, n.DataAtom = "p", atom.P
	}
	if !collapsed {
		return
	}
	// Put the marker where the label's text starts, as markDetails does, so a
	// label wrapped in spans keeps the marker beside its words.
	at := n
	for {
		for at.FirstChild != nil && at.FirstChild.Type == html.TextNode && strings.TrimSpace(at.FirstChild.Data) == "" {
			at.RemoveChild(at.FirstChild)
		}
		if at.FirstChild == nil || at.FirstChild.Type != html.ElementNode || !hasText(at.FirstChild) {
			break
		}
		at = at.FirstChild
	}
	at.InsertBefore(&html.Node{Type: html.TextNode, Data: collapsedMarker}, at.FirstChild)
}

func removeAttr(n *html.Node, key string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Key != key {
			out = append(out, a)
		}
	}
	n.Attr = out
}

func hasText(n *html.Node) bool { return strings.TrimSpace(textOf(n)) != "" }
