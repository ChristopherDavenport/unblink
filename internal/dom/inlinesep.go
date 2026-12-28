package dom

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// SeparateInlineSiblings inserts a single space between adjacent inline element
// siblings whose text would otherwise run together in the emitted Markdown:
//
//	<span>Jan</span><span>Mar</span>            -> "Jan Mar", not "JanMar"
//	<a><span>01</span><span>Intro</span></a>    -> "01 Intro"
//
// Such markup is laid out by CSS (flex or grid items, margins, inline-blocks), so
// a browser shows the pieces apart and its innerText separates them, while a
// serializer that only knows tags concatenates them. unblink has no layout, so
// the rule is structural: two inline-level elements that touch — no text node,
// not even whitespace, between them — are separate pieces of text, not one word.
// A word styled in parts has text on at least one side of an element
// (un<b>believ</b>able), which this never matches.
//
// It is deliberately conservative about what it separates:
//
//   - nothing inside pre/code/kbd/samp/var, ruby, SVG, MathML, or a subtree whose
//     class names it as highlighted code or typeset maths, where touching spans
//     are the tokens of one expression;
//   - not across a boundary where either side is CJK or Thai text, which is
//     written without spaces;
//   - table cells and buttons are the exception to all of the below: touching
//     cells are always separated, since a table the Markdown renderer declines
//     is written cell after cell, and touching buttons are separate controls;
//   - not digit-to-digit (a number rendered digit group by digit group), not
//     before closing or after opening punctuation, and not after a lone letter
//     (a drop cap, or a word animated letter by letter), or before a final
//     lowercase letter in a continuation of the same link.
//
// Callers must pass a tree they own (a reduce clone): it inserts text nodes.
func SeparateInlineSiblings(root *html.Node) {
	if root == nil {
		return
	}
	separateInline(root, false)
}

// separateInline walks n's children. flattened is set below an inline element
// or a heading, where the Markdown converter cannot nest a list and renames
// ul/ol/li to span (html-to-markdown's LeafBlockAlternatives): there those are
// inline siblings like any span, so `<a><span>Read more...</span><ul><li>ai</li>
// <li>python</li></ul></a>` reads "Read more... ai python", not
// "Read more...aipython".
func separateInline(n *html.Node, flattened bool) {
	if n.Type == html.ElementNode && sepOpaque(n) {
		return
	}
	childFlattened := flattened || (n.Type == html.ElementNode && flattensLists(n))
	var prev *html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			separateInline(c, childFlattened)
		}
		var space bool
		prev, space = inlineBoundary(prev, c, childFlattened)
		if space {
			n.InsertBefore(&html.Node{Type: html.TextNode, Data: " "}, c)
		}
	}
}

// inlineBoundary returns the last text-bearing inline sibling and whether
// c needs a space before it. Extraction uses the same rule without editing
// the page's shared tree.
func inlineBoundary(prev, c *html.Node, flattened bool) (*html.Node, bool) {
	switch c.Type {
	case html.TextNode:
		if c.Data != "" {
			return nil, false
		}
		return prev, false
	case html.ElementNode:
	default:
		return prev, false
	}
	if !sepInline(c) && (!flattened || !isList(c)) {
		return nil, false
	}
	// Avoid walking a nested chain of single children at every depth.
	if prev == nil {
		return c, false
	}
	first, ok := firstTextRune(c)
	if !ok {
		return prev, false // look through empty icons
	}
	last, ok := lastTextRune(prev)
	if !ok {
		return c, false
	}
	// Cells and buttons stay separate even when their labels are digits.
	if isCell(prev) && isCell(c) || isButton(prev) && isButton(c) {
		return c, true
	}
	// A link can resume for the final letter of a word after a style change.
	if prev.Data == "a" && c.Data == "a" && unicode.IsLower(first) &&
		loneLetter(c) && attr(prev, "href") == attr(c, "href") {
		return c, false
	}
	return c, needsSpace(last, first) && !loneLetter(prev)
}

// needsSpace decides from the two runes that would touch.
func needsSpace(last, first rune) bool {
	if unicode.IsSpace(last) || unicode.IsSpace(first) {
		return false
	}
	if isCJK(last) || isCJK(first) {
		return false
	}
	wordish := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	if !wordish(last) && !strings.ContainsRune(".,:;!?)]}%", last) {
		return false // "(" "$" "#" "@" "/" "-" … bind to what follows
	}
	if !wordish(first) && !strings.ContainsRune("([{$#@", first) {
		return false // closing punctuation binds to what precedes
	}
	if unicode.IsDigit(first) && (unicode.IsDigit(last) || strings.ContainsRune(".,:", last)) {
		return false // 36 939, 3 . 5, 12 : 30 rendered piece by piece
	}
	return true
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai)
}

// sepOpaque: subtrees where adjacency is meaningful and must not be touched.
func sepOpaque(n *html.Node) bool {
	if n.Namespace != "" {
		return true // svg, math
	}
	switch n.Data {
	case "pre", "code", "kbd", "samp", "var", "tt", "ruby", "script", "style", "textarea", "select", "math", "svg", "template":
		return true
	}
	for _, a := range n.Attr {
		if a.Key != "class" {
			continue
		}
		for _, c := range strings.Fields(a.Val) {
			switch {
			case c == "katex", c == "MathJax", c == "hljs", c == "shiki", c == "highlight",
				c == "CodeMirror", c == "cm-line", c == "token-line", c == "monaco-editor",
				strings.HasPrefix(c, "language-"), strings.HasPrefix(c, "prism-"):
				return true
			}
		}
	}
	return false
}

func sepInline(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "a", "abbr", "b", "bdi", "bdo", "button", "cite", "data", "dfn", "em", "i",
		"label", "mark", "q", "s", "small", "span", "strong", "time", "u", "ins", "del", "font":
		return true
	case "td", "th":
		// Not inline, but a table the Markdown table renderer declines (a layout
		// table, a cell holding blocks) is written cell after cell on one line.
		return true
	}
	return strings.Contains(n.Data, "-") // custom elements are inline unless styled
}

// flattensLists: the converter's inline elements and leaf blocks, inside which
// it renders a list as spans.
func flattensLists(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "a", "span", "code", "b", "strong", "i", "em", "h1", "h2", "h3", "h4", "h5", "h6", "pre":
		return true
	}
	return false
}

func isList(n *html.Node) bool {
	return n.Namespace == "" && (n.Data == "ul" || n.Data == "ol" || n.Data == "li")
}

func isButton(n *html.Node) bool {
	return n.Namespace == "" && n.Data == "button"
}

func isCell(n *html.Node) bool {
	return n.Namespace == "" && (n.Data == "td" || n.Data == "th")
}

// loneLetter reports whether n's text is a single letter: a drop cap, or one
// letter of a word animated letter by letter.
func loneLetter(n *html.Node) bool {
	var count int
	var only rune
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.TextNode {
			for _, r := range n.Data {
				if unicode.IsSpace(r) {
					continue
				}
				count++
				only = r
				if count > 1 {
					return false
				}
			}
			return true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	return walk(n) && count == 1 && unicode.IsLetter(only)
}

func firstTextRune(n *html.Node) (rune, bool) {
	if n.Type == html.TextNode {
		if n.Data == "" {
			return 0, false
		}
		r, _ := utf8.DecodeRuneInString(n.Data)
		return r, true
	}
	if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template") {
		return 0, false
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r, ok := firstTextRune(c); ok {
			return r, true
		}
	}
	return 0, false
}

func lastTextRune(n *html.Node) (rune, bool) {
	if n.Type == html.TextNode {
		if n.Data == "" {
			return 0, false
		}
		r, _ := utf8.DecodeLastRuneInString(n.Data)
		return r, true
	}
	if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template") {
		return 0, false
	}
	for c := n.LastChild; c != nil; c = c.PrevSibling {
		if r, ok := lastTextRune(c); ok {
			return r, true
		}
	}
	return 0, false
}
