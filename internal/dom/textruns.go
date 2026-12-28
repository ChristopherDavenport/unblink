package dom

import (
	"bytes"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// walkTextRuns visits each uninterrupted run of inline text once, in document
// order. Flush on both sides of a block so matches and snippets cannot cross
// paragraphs. A false result stops the walk.
func walkTextRuns(root *html.Node, visibleOnly bool, visit func(text string, heading int) bool) {
	if root == nil {
		return
	}
	var buf bytes.Buffer
	var level int
	emit := func(raw string) bool {
		text := collapseSpace(raw)
		h := level
		level = 0
		return text == "" && h == 0 || visit(text, h)
	}
	flush := func() bool {
		if buf.Len() == 0 && level == 0 {
			return true
		}
		raw := buf.String()
		buf.Reset()
		return emit(raw)
	}
	var walk func(*html.Node, bool) bool
	walk = func(n *html.Node, opaque bool) bool {
		if n.Type == html.TextNode {
			buf.WriteString(n.Data)
			return true
		}
		block := false
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "noscript", "template":
				if visibleOnly {
					return true
				}
				// Explicit extraction can select e.g. a JSON script. Keep its
				// contents apart from the surrounding page text.
				block = true
			case "br":
				buf.WriteByte(' ')
				return true
			case "td", "th", "dt", "dd", "option":
				block = true
			default:
				block = textBlockTags[n.Data]
			}
			if block {
				if !flush() {
					return false
				}
				level = headingLevel(n.Data)
				// A plain paragraph already has the entire run in one string.
				if c := n.FirstChild; c != nil && c == n.LastChild && c.Type == html.TextNode {
					return emit(c.Data)
				}
			}
			opaque = opaque || sepOpaque(n)
		}
		var prev *html.Node
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !opaque && (prev != nil || c.NextSibling != nil) {
				var space bool
				prev, space = inlineBoundary(prev, c, false)
				if space {
					buf.WriteByte(' ')
				}
			}
			if !walk(c, opaque) {
				return false
			}
		}
		return !block || flush()
	}
	if walk(root, false) {
		flush()
	}
}

// collapseSpace normalizes runs and queries alike, avoiding a fields slice
// for the common case of words already separated by single spaces.
func collapseSpace(s string) string {
	s = strings.TrimSpace(s)
	for i, r := range s {
		if unicode.IsSpace(r) && (r != ' ' || i > 0 && s[i-1] == ' ') {
			return strings.Join(strings.Fields(s), " ")
		}
	}
	return s
}
