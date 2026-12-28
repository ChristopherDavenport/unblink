package emit_test

import (
	"html"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/unblink/internal/emit"
)

// A page cannot turn an attribute, its title or a code span into live markup:
// what the converter writes out verbatim is escaped, and still reads as itself.
// The cases with "harmless" or "elsewhere" in the name are for what must not change.
func TestAttributesCannotBecomeMarkup(t *testing.T) {
	const img = `<img src=//evil.test/x>`
	link := func(title string) string {
		return `<a href="https://x.test/a" title="` + html.EscapeString(title) + `">text</a>`
	}
	cell := func(content string) string {
		return `<table><tr><th>a</th><th>b</th></tr><tr><td>` + content + `</td><td>c</td></tr></table>`
	}
	for _, c := range []struct{ name, title, html, want string }{
		{"link title ending in a backslash", "", link(img + `\`),
			`[text](https://x.test/a "\<img src=//evil.test/x>\\")`},
		{"link title escaping its quote", "", link(`it's \"` + img),
			`[text](https://x.test/a "it's \\\"\<img src=//evil.test/x>")`},
		{"link title over a blank line", "", link("a\n\n" + img + "\r\rb"),
			`[text](https://x.test/a "a \<img src=//evil.test/x> b")`},
		{"link title with a pipe in a table", "", cell(link(img + `|`)),
			`| [text](https://x.test/a "\<img src=//evil.test/x>\|") | c |`},
		{"link title with a pipe elsewhere", "", link(`Page | Site`),
			`[text](https://x.test/a "Page | Site")`},
		{"link title with a harmless backslash", "", link(`C:\Users`),
			`[text](https://x.test/a "C:\Users")`},
		{"code with a pipe in a table", "", cell(`<code>` + html.EscapeString(img) + `|</code>`),
			"| `<img src=//evil.test/x>\\|` | c |"},
		{"code with a pipe elsewhere", "", `<p><code>a | b</code></p>`, "`a | b`"},
		{"code with a pipe elsewhere, in a table that is not a grid", "",
			`<table role="presentation"><tr><td><code>a | b</code></td></tr></table>`, "`a | b`"},
		{"image alt", "", `<img src="https://x.test/i" alt="a\](//evil.test/x) ` + html.EscapeString(img) + `">`,
			`![a\\\](//evil.test/x) \<img src=//evil.test/x>](https://x.test/i)`},
		{"page title escaping the escape", `\` + img, `<p>x</p>`, `# \\\<img src=//evil.test/x>`},
		{"page title holding an image", `![a [b] ](//evil.test/x)`, `<p>x</p>`, `# !\[a [b] ](//evil.test/x)`},
		{"page title over two lines", "a\n\n" + img, `<p>x</p>`, `# a \<img src=//evil.test/x>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := md(t, c.title, c.html)
			for _, line := range strings.Split(got, "\n") {
				if line == c.want {
					return
				}
			}
			t.Errorf("got %q, want the line %q", got, c.want)
		})
	}
}

// Images whose brackets the old pattern could not match stayed live, so a "]"
// in the alt text was enough to keep a beacon.
func TestDefangImagesBrackets(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"escaped bracket", `![\]](//e/x)`, `[image: \] — //e/x]`},
		{"nested brackets", `![a [b] c](//e/x)`, `[image: a [b] c — //e/x]`},
		{"image in the alt text", `![a ![b](c) d](e)`, `!\[a [image: b — c] d](e)`},
		{"bracket in a code span", "![a `]` b](//e/x)", "!\\[a `]` b](//e/x)"},
		{"image in the destination", `![a](![b](c)`, `!\[a]([image: b — c]`},
		{"placeholder after an exclamation mark", `!![a](b)(//e/x)`, `!\[image: a — b](//e/x)`},
		{"not an image", "Use `#![no_std]` and vec![1, 2]; see [docs](u).", "Use `#![no_std]` and vec![1, 2]; see [docs](u)."},
		{"no close in the paragraph", "a ![b\n\n[c](d)", "a ![b\n\n[c](d)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := emit.DefangImages(c.in); got != c.want {
				t.Errorf("DefangImages(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Hostile runs of brackets are scanned once, not once per "![": a quadratic scan
// of these takes minutes.
func TestDefangImagesLinear(t *testing.T) {
	for _, unit := range []string{"![", "![a](", "![`", "![a]", "![](", "![a\n"} {
		s := strings.Repeat(unit, 2_000_000/len(unit))
		_ = emit.DefangImages(s)
		_ = emit.DefangImages(s + strings.Repeat("]", len(s)/2) + "(x)")
	}
}
