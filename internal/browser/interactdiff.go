package browser

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/christopherdavenport/unblink/internal/dom"
	"github.com/christopherdavenport/unblink/internal/page"
)

// The structural delta interact reports: what the action added, removed and
// changed among the page's controls, links, form fields and headings, and how
// much of its text changed, so an agent sees "a menu opened" or "the checkbox is
// now checked" without diffing two summaries itself.

const (
	maxDiffEntries   = 25   // per list (added.controls, removed.links, changed, …)
	maxDiffText      = 80   // runes of an entry's text, a changed value
	maxDiffSamples   = 3    // added text blocks quoted
	maxDiffTextBlock = 5000 // text blocks compared per page
)

// InteractDiff is the delta between the page before an interact call and after
// it. Lists are capped at maxDiffEntries each; Truncated counts the entries left
// out across all of them.
type InteractDiff struct {
	Added     *DiffSet     `json:"added,omitempty"`
	Removed   *DiffSet     `json:"removed,omitempty"`
	Changed   []DiffChange `json:"changed,omitempty"`
	Text      *TextDelta   `json:"text,omitempty"`
	Truncated int          `json:"truncated,omitempty"`
}

// DiffSet is the controls, links, fields and headings that appeared (or went).
type DiffSet struct {
	Controls []DiffItem `json:"controls,omitempty"`
	Links    []DiffItem `json:"links,omitempty"`
	Fields   []DiffItem `json:"fields,omitempty"`
	Headings []DiffItem `json:"headings,omitempty"`
}

func (s *DiffSet) empty() bool {
	return len(s.Controls)+len(s.Links)+len(s.Fields)+len(s.Headings) == 0
}

// DiffItem identifies one element: its content-hash id where it has one (ADR
// 0008), its kind (a control kind, a field type, "link", "h2"), its text (the
// accessible name, label, link text or heading), and the selector or href to act
// on it.
type DiffItem struct {
	ID       string `json:"id,omitempty"`
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	Selector string `json:"selector,omitempty"`
	Href     string `json:"href,omitempty"`
}

// DiffChange is one state change of an element present before and after:
// Field is checked, expanded, pressed, selected, disabled, value or invalid
// (and text or level for a heading).
type DiffChange struct {
	DiffItem
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// TextDelta counts the text blocks (paragraphs, list items, messages — any
// element holding text) that appeared and went, quoting the first few new ones.
type TextDelta struct {
	Added   int      `json:"added,omitempty"`
	Removed int      `json:"removed,omitempty"`
	New     []string `json:"new,omitempty"`
}

// diffPages computes the delta from before to after, or nil when nothing an
// agent would see changed.
func diffPages(before, after *page.Page) *InteractDiff {
	if before == nil || after == nil {
		return nil
	}
	d := &InteractDiff{Added: &DiffSet{}, Removed: &DiffSet{}}
	add := func(list *[]DiffItem, it DiffItem) {
		if len(*list) >= maxDiffEntries {
			d.Truncated++
			return
		}
		*list = append(*list, it)
	}
	changeShown := func(it DiffItem, field string, differs bool, was, now string) {
		if !differs {
			return
		}
		if len(d.Changed) >= maxDiffEntries {
			d.Truncated++
			return
		}
		d.Changed = append(d.Changed, DiffChange{DiffItem: it, Field: field, Before: clipDiff(was), After: clipDiff(now)})
	}
	change := func(it DiffItem, field, was, now string) { changeShown(it, field, was != now, was, now) }

	// Controls: keyed by their content-hash id, which ignores their state.
	bc, ac := keyed(before.Meta.Controls, controlKey), keyed(after.Meta.Controls, controlKey)
	diffKeyed(bc, ac, func(c page.Control) { add(&d.Added.Controls, controlItem(c)) },
		func(c page.Control) { add(&d.Removed.Controls, controlItem(c)) },
		func(was, now page.Control) {
			it := controlItem(now)
			change(it, "checked", was.Checked, now.Checked)
			change(it, "expanded", was.Expanded, now.Expanded)
			change(it, "pressed", was.Pressed, now.Pressed)
			change(it, "selected", was.Selected, now.Selected)
			change(it, "disabled", boolText(was.Disabled), boolText(now.Disabled))
			change(it, "invalid", boolText(was.Invalid), boolText(now.Invalid))
			change(it, "value", was.Value, now.Value)
		})

	// Fields: a field's content-hash id hashes its value, so they are keyed by
	// what does not change as it is filled in — type, name and label.
	bf, af := keyed(allFields(before), fieldKey), keyed(allFields(after), fieldKey)
	diffKeyed(bf, af, func(f page.Field) { add(&d.Added.Fields, fieldItem(f)) },
		func(f page.Field) { add(&d.Removed.Fields, fieldItem(f)) },
		func(was, now page.Field) {
			it := fieldItem(now)
			change(it, "checked", was.Checked, now.Checked)
			change(it, "disabled", boolText(was.Disabled), boolText(now.Disabled))
			change(it, "invalid", boolText(was.Invalid), boolText(now.Invalid))
			if strings.EqualFold(now.Type, "password") {
				// The diff says a password changed, never what it is.
				changeShown(it, "value", was.Value != now.Value, maskSecret(was.Value), maskSecret(now.Value))
			} else {
				change(it, "value", was.Value, now.Value)
			}
		})

	// Links have no id: an href with its text is the link.
	bl, al := keyed(before.Meta.Links, linkKey), keyed(after.Meta.Links, linkKey)
	diffKeyed(bl, al, func(l page.Link) { add(&d.Added.Links, linkItem(l)) },
		func(l page.Link) { add(&d.Removed.Links, linkItem(l)) }, nil)

	bh, ah := keyed(before.Meta.Headings, headingKey), keyed(after.Meta.Headings, headingKey)
	diffKeyed(bh, ah, func(h page.Heading) { add(&d.Added.Headings, headingItem(h)) },
		func(h page.Heading) { add(&d.Removed.Headings, headingItem(h)) },
		func(was, now page.Heading) {
			it := headingItem(now)
			change(it, "text", was.Text, now.Text)
			change(it, "level", strconv.Itoa(was.Level), strconv.Itoa(now.Level))
		})

	if before.Doc != nil && after.Doc != nil {
		d.Text = textDelta(dom.TextBlocks(before.Doc, maxDiffTextBlock), dom.TextBlocks(after.Doc, maxDiffTextBlock))
	}

	if d.Added.empty() {
		d.Added = nil
	}
	if d.Removed.empty() {
		d.Removed = nil
	}
	if d.Added == nil && d.Removed == nil && len(d.Changed) == 0 && d.Text == nil && d.Truncated == 0 {
		return nil
	}
	return d
}

// keyedList is a list in page order with each element's key: the element's key
// function, plus "#n" for its nth repeat so twins pair up by occurrence.
type keyedList[T any] struct {
	keys  []string
	items map[string]T
}

func keyed[T any](list []T, key func(T) string) keyedList[T] {
	out := keyedList[T]{items: make(map[string]T, len(list))}
	seen := make(map[string]int, len(list))
	for _, it := range list {
		k := key(it)
		seen[k]++
		if n := seen[k]; n > 1 {
			k += "#" + strconv.Itoa(n)
		}
		out.keys = append(out.keys, k)
		out.items[k] = it
	}
	return out
}

// diffKeyed calls added for each key only after holds, removed for each only
// before holds, and same (when non-nil) for each in both — in page order.
func diffKeyed[T any](before, after keyedList[T], added, removed func(T), same func(was, now T)) {
	for _, k := range after.keys {
		now := after.items[k]
		if was, ok := before.items[k]; ok {
			if same != nil {
				same(was, now)
			}
			continue
		}
		added(now)
	}
	for _, k := range before.keys {
		if _, ok := after.items[k]; !ok {
			removed(before.items[k])
		}
	}
}

func controlKey(c page.Control) string {
	if c.ID != "" {
		return c.ID
	}
	return c.Kind + "\x00" + c.Text + "\x00" + c.Selector
}

func fieldKey(f page.Field) string {
	k := strings.ToLower(f.Type) + "\x00" + f.Name + "\x00" + f.Label
	switch strings.ToLower(f.Type) {
	case "checkbox", "radio", "hidden":
		k += "\x00" + f.Value // their value is fixed: it tells a group's members apart
	}
	return k
}

func linkKey(l page.Link) string { return l.Href + "\x00" + l.Text }

func headingKey(h page.Heading) string {
	if h.ID != "" {
		return h.ID
	}
	return strconv.Itoa(h.Level) + "\x00" + h.Text
}

func allFields(p *page.Page) []page.Field {
	var out []page.Field
	for _, f := range p.Meta.Forms {
		out = append(out, f.Fields...)
	}
	return append(out, p.Meta.FormlessFields...)
}

func controlItem(c page.Control) DiffItem {
	return DiffItem{ID: c.ID, Kind: c.Kind, Text: clipDiff(c.Text), Selector: c.Selector, Href: c.Href}
}

func fieldItem(f page.Field) DiffItem {
	text := f.Label
	if text == "" {
		text = f.Name
	}
	return DiffItem{ID: f.ID, Kind: f.Type, Text: clipDiff(text), Selector: f.Selector}
}

func linkItem(l page.Link) DiffItem {
	return DiffItem{Kind: "link", Text: clipDiff(l.Text), Href: l.Href}
}

func headingItem(h page.Heading) DiffItem {
	return DiffItem{ID: h.ID, Kind: "h" + strconv.Itoa(h.Level), Text: clipDiff(h.Text)}
}

// textDelta compares two pages' text blocks as multisets, or nil when they hold
// the same text.
func textDelta(before, after []string) *TextDelta {
	count := make(map[string]int, len(before))
	for _, t := range before {
		count[t]++
	}
	td := &TextDelta{}
	for _, t := range after {
		if count[t] > 0 {
			count[t]--
			continue
		}
		td.Added++
		if len(td.New) < maxDiffSamples {
			td.New = append(td.New, clipDiff(t))
		}
	}
	for _, n := range count {
		td.Removed += n
	}
	if td.Added == 0 && td.Removed == 0 {
		return nil
	}
	return td
}

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// maskSecret stands in for a password field's value.
func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	return "(hidden)"
}

func clipDiff(s string) string {
	if utf8.RuneCountInString(s) <= maxDiffText {
		return s
	}
	return string([]rune(s)[:maxDiffText]) + "…"
}
