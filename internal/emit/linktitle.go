package emit

import (
	"strings"
	"unicode"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
)

// maxLinkTitle is the longest link title emitted, in characters. A title is a
// tooltip: a phrase that names or qualifies the link fits, a document does not.
const maxLinkTitle = 100

// capLinkTitles shortens long title attributes on links. The converter writes a
// title out in full, so a page that puts a document in one — GitHub's file
// tables carry each commit's whole message there, beside a link text that is
// already its first line — spends most of its Markdown on tooltips.
//
// It edits the tree the converter parsed for this one conversion, never the
// page's own.
type capLinkTitles struct{}

func (capLinkTitles) Name() string { return "unblink-cap-link-titles" }

func (capLinkTitles) Init(conv *converter.Converter) error {
	conv.Register.PreRenderer(func(_ converter.Context, doc *html.Node) {
		for n := range doc.Descendants() {
			if n.Type != html.ElementNode || n.Data != "a" {
				continue
			}
			for i := range n.Attr {
				if n.Attr[i].Key == "title" {
					n.Attr[i].Val = truncateTitle(n.Attr[i].Val)
				}
			}
		}
	}, converter.PriorityStandard)
	return nil
}

// truncateTitle cuts s to at most maxLinkTitle characters, the ellipsis
// included, at the last word boundary in the second half of what fits, or
// mid-word when there is none. A title that fits is returned as it is.
func truncateTitle(s string) string {
	if len(s) <= maxLinkTitle { // bytes bound characters from above
		return s
	}
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= maxLinkTitle {
		return s
	}
	cut := maxLinkTitle - 1
	for i := cut; i > maxLinkTitle/2; i-- {
		if r[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimRightFunc(string(r[:cut]), unicode.IsSpace) + "…"
}
