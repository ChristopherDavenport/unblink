package emit

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
)

// Page text that contains "<", ">" or something shaped like a character
// reference must reach the Markdown as literal text: it must not become raw
// HTML (an agent host that renders Markdown would build the element — an
// attacker-chosen <img> is a zero-click beacon, see DefangImages), and it must
// not be decoded into a different character.
//
// The converter's base plugin does this with HTML entities ("&lt;", "&gt;"),
// which is correct for a renderer but is noise to a model reading the Markdown
// as text — link text "<svelte:window>" arrived as "&lt;svelte:window&gt;" — and
// it leaves a literal "&lt;" in page text indistinguishable from a real "<".
// literalText replaces that with CommonMark backslash escapes, which are just
// as inert to a renderer and read as the character itself:
//
//	<   ->  \<          never starts a tag or an autolink
//	>   ->  >           inert once no "<" can open a tag; "\>" at the start of a
//	                    line, where it would open a block quote
//	&   ->  \&          only when it begins a character reference (&amp; &#39;)
//
// It works by swapping the characters for private sentinels before the base
// plugin's entity replacement sees them (text nodes only: code spans and code
// blocks never pass through text transformers) and swapping them back after all
// other rendering. The sentinels are Unicode noncharacters, which have no
// meaning in interchange; any already in the page text are dropped first so
// page content cannot forge one.
//
// Text transformers see text nodes only. The attributes the converter writes
// into the Markdown (a link's title, an image's alt and title) it writes as they
// are, so literalText escapes those itself, before rendering: a title ending in
// a backslash would otherwise escape its own closing quote, and what the title
// holds would be read as Markdown. A "|" gets a sentinel as well, in attributes
// and in code spans inside a table, because a bare one ends the table cell
// wherever it stands, and the cut-off half of a link or a code span is markup
// again:
//
//	|   ->  |           "\|" in a table row
type literalText struct{}

const (
	sentLT   = '\uFDD0'
	sentGT   = '\uFDD1'
	sentAmp  = '\uFDD2'
	sentPipe = '\uFDD3'

	sentinels = string(sentLT) + string(sentGT) + string(sentAmp) + string(sentPipe)
)

// charRef matches the start of a named, decimal or hex character reference.
var charRef = regexp.MustCompile(`&(?:[A-Za-z][A-Za-z0-9]{1,31}|#[0-9]{1,7}|#[xX][0-9A-Fa-f]{1,6});`)

var (
	dropSentinels = strings.NewReplacer(string(sentLT), "", string(sentGT), "", string(sentAmp), "", string(sentPipe), "")
	toSentinels   = strings.NewReplacer("<", string(sentLT), ">", string(sentGT))
)

func (literalText) Name() string { return "unblink-literal-text" }

func (literalText) Init(conv *converter.Converter) error {
	conv.Register.TextTransformer(func(_ converter.Context, content string) string {
		return protectText(content)
	}, converter.PriorityEarly-50)
	// After capLinkTitles, which measures the title the page wrote.
	conv.Register.PreRenderer(func(_ converter.Context, doc *html.Node) {
		protectNodes(doc, false)
	}, converter.PriorityLate)
	conv.Register.PostRenderer(func(_ converter.Context, result []byte) []byte {
		return restoreText(result)
	}, converter.PriorityLate+500)
	return nil
}

// protectNodes escapes what the converter writes out verbatim below n: the
// attributes of links and images, and a "|" in a code span inside a table.
func protectNodes(n *html.Node, inTable bool) {
	if n.Type == html.ElementNode {
		switch n.Data {
		case "table":
			inTable = true
		case "pre":
			// A code block; its lines are verbatim and no table row holds one.
			return
		case "code", "var", "samp", "kbd", "tt":
			if inTable {
				protectPipes(n)
			}
			return
		case "a", "img":
			for i := range n.Attr {
				switch a := &n.Attr[i]; a.Key {
				case "title":
					a.Val = protectAttr(a.Val)
				case "alt":
					a.Val = escapeBrackets.Replace(protectAttr(a.Val))
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		protectNodes(c, inTable)
	}
}

var (
	pipeToSentinel = strings.NewReplacer("|", string(sentPipe))
	escapeBrackets = strings.NewReplacer("[", `\[`, "]", `\]`)
)

// protectPipes swaps every "|" in the text below n for its sentinel.
func protectPipes(n *html.Node) {
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			d.Data = pipeToSentinel.Replace(d.Data)
		}
	}
}

// protectAttr makes an attribute's value literal where the converter writes it
// into Markdown: on one line, since a blank line ends the link it stands in;
// its backslashes escaped; and the characters literalText owns swapped.
func protectAttr(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return pipeToSentinel.Replace(protectText(escapeBackslashes(s)))
}

// escapeBackslashes doubles each backslash that Markdown would read as an
// escape: before ASCII punctuation, and at the end, where what follows is not
// known. Others ("C:\Users") are literal already.
func escapeBackslashes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		b.WriteByte(s[i])
		if s[i] == '\\' && (i+1 == len(s) || isASCIIPunct(s[i+1])) {
			b.WriteByte('\\')
		}
	}
	return b.String()
}

func isASCIIPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

// protectText swaps the characters literalText owns for sentinels.
func protectText(s string) string {
	if strings.ContainsAny(s, sentinels) {
		s = dropSentinels.Replace(s)
	}
	if !strings.ContainsAny(s, "<>&") {
		return s
	}
	s = toSentinels.Replace(s)
	if strings.Contains(s, "&") {
		s = charRef.ReplaceAllStringFunc(s, func(m string) string {
			return string(sentAmp) + m[1:]
		})
	}
	return s
}

// restoreText turns the sentinels into their Markdown-escaped characters.
func restoreText(md []byte) []byte {
	if !bytes.ContainsAny(md, sentinels) {
		return md
	}
	var out bytes.Buffer
	out.Grow(len(md) + 16)
	// A ">" opens a block quote when it is the first thing in a block: at the
	// start of a line, or after indentation, list markers ("- ", "12. ") and
	// other quote markers. blockStart tracks that prefix.
	const (
		atStart   = iota // only indentation, quote markers and whole list markers so far
		inNumber         // digits of an ordered-list marker
		wantSpace        // a list marker that needs its space to count
		inContent        // the block's content has begun
	)
	state := atStart
	// A line whose first character is a "|" is a table row: the converter escapes
	// one that opens a line of text.
	inRow := false
	for _, r := range string(md) {
		switch r {
		case sentLT:
			out.WriteString(`\<`)
		case sentAmp:
			out.WriteString(`\&`)
		case sentGT:
			if state == atStart {
				out.WriteString(`\>`)
			} else {
				out.WriteByte('>')
			}
		case sentPipe:
			if inRow {
				out.WriteByte('\\')
			}
			out.WriteByte('|')
		default:
			out.WriteRune(r)
		}
		switch {
		case r == '\n':
			state, inRow = atStart, false
		case state == inContent:
		case r == ' ' || r == '\t':
			switch state {
			case wantSpace:
				state = atStart
			case inNumber:
				state = inContent
			}
		case state == atStart && (r == '-' || r == '*' || r == '+'):
			state = wantSpace
		case (state == atStart || state == inNumber) && r >= '0' && r <= '9':
			state = inNumber
		case state == inNumber && (r == '.' || r == ')'):
			state = wantSpace
		case state == atStart && r == '>':
		case state == atStart && r == '|':
			state, inRow = inContent, true
		default:
			state = inContent
		}
	}
	return out.Bytes()
}

// escapeInline makes a plain string (the page title) safe to place in Markdown
// outside the converter, with the same rules as literalText. It also breaks
// image syntax, which the converter does for text by escaping its brackets.
func escapeInline(s string) string {
	s = protectText(escapeBackslashes(strings.Join(strings.Fields(s), " ")))
	return string(restoreText([]byte(strings.ReplaceAll(s, "![", `!\[`))))
}
