package dom

import (
	"strings"

	"golang.org/x/net/html"
)

// TextBlocks returns the visible text of each element under root that holds
// text of its own (a direct, non-blank text node), whitespace-collapsed, in
// document order: a paragraph, a list item, a status message, a button label.
// It is for comparing two states of one page cheaply — what text appeared or
// went — not for rendering. Hidden subtrees (IsHidden) and non-rendered
// elements are skipped; at most limit blocks are returned (0: no limit).
func TextBlocks(root *html.Node, limit int) []string {
	var out []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if limit > 0 && len(out) >= limit {
				return
			}
			if c.Type != html.ElementNode {
				continue
			}
			switch c.Data {
			case "script", "style", "template", "noscript", "head", "title":
				continue
			}
			if IsHidden(c) {
				continue
			}
			if ownsText(c) {
				if t := strings.Join(strings.Fields(textOf(c)), " "); t != "" {
					out = append(out, t)
				}
			}
			walk(c)
		}
	}
	walk(root)
	return out
}

func ownsText(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) != "" {
			return true
		}
	}
	return false
}

// textOf is n's text content, without script/style text.
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				b.WriteString(c.Data)
			case html.ElementNode:
				if c.Data != "script" && c.Data != "style" && !IsHidden(c) {
					walk(c)
				}
			}
		}
	}
	walk(n)
	return b.String()
}
