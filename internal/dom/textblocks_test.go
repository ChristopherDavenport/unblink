package dom_test

import (
	"reflect"
	"testing"

	"github.com/christopherdavenport/unblink/internal/dom"
)

// Each element holding text of its own is one block, whitespace-collapsed;
// hidden subtrees, scripts and styles are left out, and limit caps the count.
func TestTextBlocks(t *testing.T) {
	doc := parse(t, `<html><head><title>T</title><style>p{}</style></head><body>
		<p>Hello <b>big</b>
		   world</p><ul><li>one</li><li>two</li></ul>
		<div hidden><p>secret</p></div><p style="display:none">gone</p>
		<script>var x = 1;</script><div role="status">Saved</div></body></html>`)
	want := []string{"Hello big world", "big", "one", "two", "Saved"}
	if got := dom.TextBlocks(doc, 0); !reflect.DeepEqual(got, want) {
		t.Errorf("blocks = %q, want %q", got, want)
	}
	if got := dom.TextBlocks(doc, 2); len(got) != 2 {
		t.Errorf("limit 2: %q", got)
	}
}
