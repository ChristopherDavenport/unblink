package emit_test

import (
	"html"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/christopherdavenport/unblink/internal/emit"
	"github.com/christopherdavenport/unblink/internal/page"
)

var linkTitle = regexp.MustCompile(`(?s)^\[text\]\(https://x\.test/a(?: "(.*)")?\)\n$`)

// A link's title is emitted whole up to 100 characters; a longer one is cut at a
// word and marked. The article HTML it came from is not changed.
func TestMarkdownCapsLinkTitles(t *testing.T) {
	commit := "lib/hg: pass byte strings to the revision lookup\n\n" +
		strings.Repeat("The full message goes on for many lines. ", 40) + "\nReviewed-by: Someone"
	for _, c := range []struct{ name, title, want string }{
		{"none", "", ""},
		{"short", "A short note", "A short note"},
		{"exactly the cap", strings.Repeat("a", 100), strings.Repeat("a", 100)},
		{"the cap in characters, not bytes", strings.Repeat("語", 100), strings.Repeat("語", 100)},
		{"long only through its whitespace", "one" + strings.Repeat(" ", 120) + "two", "one" + strings.Repeat(" ", 120) + "two"},
		{"cut at a word", commit,
			"lib/hg: pass byte strings to the revision lookup The full message goes on for many lines. The full…"},
		{"no word to cut at", strings.Repeat("語", 101), strings.Repeat("語", 99) + "…"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := `<a href="https://x.test/a" title="` + html.EscapeString(c.title) + `">text</a>`
			p := &page.Page{Article: &page.Article{ContentHTML: src}}
			if err := emit.Markdown(p); err != nil {
				t.Fatal(err)
			}
			m := linkTitle.FindStringSubmatch(p.Markdown)
			if m == nil {
				t.Fatalf("not a link: %q", p.Markdown)
			}
			if m[1] != c.want {
				t.Errorf("title = %q (%d characters), want %q", m[1], utf8.RuneCountInString(m[1]), c.want)
			}
			if p.Article.ContentHTML != src {
				t.Error("the article HTML was changed")
			}
		})
	}
}
