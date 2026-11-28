package dom

// Semantic accessibility helpers computed straight from the parsed node tree —
// no layout, no browser. These back the structured representation surfaced to
// agents: accessible names (a computable subset of the WAI-ARIA accname
// algorithm — no visibility filtering, since unblink has no layout engine), the
// interactive ARIA-state read, landmark labelling, and the stable content-hash
// element ids. Everything here is pure and deterministic (in particular hashID
// uses no randomness) so re-extracting a cached page yields identical output.

import (
	"strconv"
	"strings"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"

	"github.com/christopherdavenport/unblink/internal/page"
)

const (
	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

func fnvByte(h uint64, b byte) uint64 { return (h ^ uint64(b)) * fnvPrime64 }

func fnvStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * fnvPrime64
	}
	return h
}

// fnvStrLower folds ASCII to lower case as it hashes, so casing variation of the
// same logical name maps to the same id. Non-ASCII bytes are fed verbatim
// (determinism, not locale-correct folding, is all a cache key needs).
func fnvStrLower(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		h = (h ^ uint64(c)) * fnvPrime64
	}
	return h
}

// idResolver resolves element ids to nodes for aria-labelledby, building the id
// index lazily on first use. Most pages have no aria-labelledby, so the index —
// a full-document DFS — is never built for them. Scanning the (possibly
// post-render) Doc rather than raw bytes keeps it correct when JS adds labels.
type idResolver struct {
	doc   *html.Node
	built bool
	idx   map[string]*html.Node

	labelsBuilt bool
	labels      map[*html.Node][]*html.Node // control -> the <label for> elements naming it
}

var selLabelFor = cascadia.MustCompile("label[for]")

// labelsFor returns the <label for> elements whose labeled control is n, in tree
// order. for= names the first element with that id, as getElementById does.
func (r *idResolver) labelsFor(n *html.Node) []*html.Node {
	if r == nil {
		return nil
	}
	if !r.labelsBuilt {
		r.labelsBuilt = true
		for _, l := range selLabelFor.MatchAll(r.doc) {
			if t := r.get(attr(l, "for")); t != nil {
				if r.labels == nil {
					r.labels = map[*html.Node][]*html.Node{}
				}
				r.labels[t] = append(r.labels[t], l)
			}
		}
	}
	return r.labels[n]
}

func newIDResolver(doc *html.Node) *idResolver { return &idResolver{doc: doc} }

func (r *idResolver) get(id string) *html.Node {
	if r == nil {
		return nil
	}
	if !r.built {
		r.idx = buildIDIndex(r.doc)
		r.built = true
	}
	return r.idx[id]
}

// buildIDIndex maps each element id to its node in a single DFS, first-writer-wins
// on duplicates (matching the browser's getElementById). It resolves
// aria-labelledby IDREFs without a per-element document query.
func buildIDIndex(doc *html.Node) map[string]*html.Node {
	idx := map[string]*html.Node{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if id := attr(n, "id"); id != "" {
				if _, dup := idx[id]; !dup {
					idx[id] = n
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return idx
}

// accessibleName computes an element's accessible name with ARIA precedence:
// aria-labelledby → aria-label → native input value → ancestor <label> → the
// alt/title/placeholder attributes → descendant text. Used for interactive
// controls. res may be nil (skips labelledby resolution).
func accessibleName(n *html.Node, res *idResolver) string {
	if name := labelledbyText(n, res); name != "" {
		return name
	}
	if l := strings.TrimSpace(ariaAttr(n, "aria-label")); l != "" {
		return l
	}
	if n.Data == "input" {
		if v := strings.TrimSpace(attr(n, "value")); v != "" {
			return v
		}
	}
	if l := ancestorLabelText(n); l != "" {
		return l
	}
	if a := strings.TrimSpace(attr(n, "alt")); a != "" {
		return a
	}
	if t := collapsedText(n); t != "" {
		return t
	}
	// title/placeholder are last-resort per the accname algorithm.
	if t := strings.TrimSpace(attr(n, "title")); t != "" {
		return t
	}
	return strings.TrimSpace(attr(n, "placeholder"))
}

// explicitName returns only an element's *explicit* accessible name —
// aria-labelledby → aria-label → title — with no text/native fallback. A
// landmark region (form/section) is only exposed when it carries one of these
// (per ARIA); using the full accessibleName would wrongly promote every
// text-bearing <form>/<section> to a named landmark.
func explicitName(n *html.Node, res *idResolver) string {
	if t := labelledbyText(n, res); t != "" {
		return t
	}
	if l := strings.TrimSpace(ariaAttr(n, "aria-label")); l != "" {
		return l
	}
	return strings.TrimSpace(attr(n, "title"))
}

// labelledbyText resolves n's aria-labelledby IDREF list against idIndex and
// joins the referenced elements' names. It is single-level (a referenced node's
// own aria-label is honored but its aria-labelledby is not chained) and skips
// self-references, so a malformed cyclic/self reference can neither loop nor
// recurse.
func labelledbyText(n *html.Node, res *idResolver) string {
	refs, explicit := lookupAttr(n, "aria-labelledby")
	if !explicit {
		// ElementInternals.ariaLabelledByElements refers to elements, not ids, so
		// the engine reflects the text those elements resolve to.
		return strings.TrimSpace(internalsDefault(n, page.AriaDefaultLabelledByAttr))
	}
	if refs = strings.TrimSpace(refs); refs == "" || res == nil {
		return ""
	}
	var parts []string
	for _, id := range strings.Fields(refs) {
		target := res.get(id)
		if target == nil || target == n {
			continue
		}
		if l := strings.TrimSpace(ariaAttr(target, "aria-label")); l != "" {
			parts = append(parts, l)
		} else if t := collapsedText(target); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// fieldLabel is a form field's accessible name in HTML-AAM's order for text
// inputs, selects and textareas: aria-labelledby, aria-label, its <label>
// elements, title, then placeholder. Unlike accessibleName it never falls back to
// the field's value or content — what a user typed (or a select's option text) is
// not the field's name.
func fieldLabel(n *html.Node, res *idResolver) string {
	if name := labelledbyText(n, res); name != "" {
		return name
	}
	if l := strings.TrimSpace(ariaAttr(n, "aria-label")); l != "" {
		return l
	}
	var parts []string
	for _, l := range res.labelsFor(n) {
		if t := fieldLabelText(l); t != "" {
			parts = append(parts, t)
		}
	}
	if w := wrappingLabel(n); w != nil {
		if t := fieldLabelText(w); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	if t := strings.TrimSpace(attr(n, "title")); t != "" {
		return t
	}
	return strings.TrimSpace(attr(n, "placeholder"))
}

// wrappingLabel returns the ancestor <label> whose labeled control is n: the
// nearest label ancestor, when it has no for attribute (then it labels its for
// target instead) and n is its first labelable descendant.
func wrappingLabel(n *html.Node) *html.Node {
	var l *html.Node
	for p := n.Parent; p != nil && l == nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "label" {
			l = p
		}
	}
	if l == nil || hasAttr(l, "for") {
		return nil
	}
	var first *html.Node
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		for ; c != nil && first == nil; c = c.NextSibling {
			if c.Type == html.ElementNode && isLabelable(c) {
				first = c
				return
			}
			walk(c.FirstChild)
		}
	}
	walk(l.FirstChild)
	if first != n {
		return nil
	}
	return l
}

// isLabelable is HTML's labelable element category, with a form-associated custom
// element recognized by the value the engine reflects onto it.
func isLabelable(n *html.Node) bool {
	switch n.Data {
	case "button", "meter", "output", "progress", "select", "textarea":
		return true
	case "input":
		return !strings.EqualFold(attr(n, "type"), "hidden")
	}
	return isCustomField(n)
}

// fieldLabelText is a label's text without the content of controls inside it (a
// select's options, a textarea's text), which is their value, not the label.
func fieldLabelText(l *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(nd *html.Node) {
		switch nd.Type {
		case html.TextNode:
			sb.WriteString(nd.Data)
			sb.WriteByte(' ')
			return
		case html.ElementNode:
			switch nd.Data {
			case "select", "textarea", "script", "style", "template":
				return
			}
		}
		for c := nd.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(l)
	return strings.Join(strings.Fields(sb.String()), " ")
}

// ancestorLabelText returns the text of the nearest ancestor <label> (implicit
// label association), or "".
func ancestorLabelText(n *html.Node) string {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "label" {
			return collapsedText(p)
		}
	}
	return ""
}

// normTristate normalizes an ARIA tri-state attribute value
// (aria-checked/expanded/pressed/selected): the recognized token, else a native
// boolean's presence → "true". An empty result means "not applicable"
// (absent/unrecognized) and is omitempty'd away by callers.
func normTristate(ariaVal string, allowMixed, native bool) string {
	switch v := strings.ToLower(strings.TrimSpace(ariaVal)); v {
	case "true", "false":
		return v
	case "mixed":
		if allowMixed {
			return "mixed"
		}
	}
	if native {
		return "true"
	}
	return ""
}

// ariaInvalid reports whether aria-invalid marks the element invalid: present and
// any value other than "false" (true/grammar/spelling all mean invalid).
func ariaInvalid(n *html.Node) bool {
	v, ok := lookupARIA(n, "aria-invalid")
	if !ok {
		return false
	}
	return strings.ToLower(strings.TrimSpace(v)) != "false"
}

// lookupAttr returns an attribute value and whether it was present.
func lookupAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// lookupARIA reads the role or an aria-* state of n the way the ARIA-in-HTML rules
// order it: the explicit attribute when present, else the default semantics a custom
// element declared through ElementInternals (internals.role, internals.ariaLabel, …).
// The engine reflects those defaults onto the extraction-bound tree under
// page.AriaDefaultPrefix; extraction never reads the JS heap.
func lookupARIA(n *html.Node, key string) (string, bool) {
	if v, ok := lookupAttr(n, key); ok {
		return v, true
	}
	if !isCustomTag(n) {
		return "", false
	}
	return lookupAttr(n, page.AriaDefaultPrefix+key)
}

// ariaAttr is lookupARIA without the presence flag.
func ariaAttr(n *html.Node, key string) string {
	v, _ := lookupARIA(n, key)
	return v
}

// internalsDefault reads one reflected ElementInternals attribute by its full name.
// Only a custom element can carry one.
func internalsDefault(n *html.Node, key string) string {
	if !isCustomTag(n) {
		return ""
	}
	return attr(n, key)
}

// isCustomTag reports whether n's tag is a custom element name (which always
// contains a hyphen): the only elements that can have ElementInternals.
func isCustomTag(n *html.Node) bool {
	return strings.IndexByte(n.Data, '-') > 0
}

// idMinter assigns stable content-hash ids for one Extract pass and guarantees
// per-snapshot uniqueness: identical semantic twins (same tag/role/name/path)
// share a base hash, so a repeat gets a "-2"/"-3"… suffix while the base hash
// stays reorder-stable. See ADR 0008.
type idMinter struct{ seen map[string]int }

func newIDMinter() *idMinter { return &idMinter{seen: map[string]int{}} }

func (m *idMinter) mint(prefix string, n *html.Node, name, role string) string {
	base := hashID(prefix, n, name, role)
	m.seen[base]++
	if c := m.seen[base]; c > 1 {
		return base + "-" + strconv.Itoa(c)
	}
	return base
}

// hashID returns a short, mutation-resilient identifier of the form
// "<prefix>-<6hex>". The hash is over a semantic composite key — tag, role,
// lowercased accessible name, and an ancestor tag-name path with NO positional
// (:nth) indices — so it survives class churn and sibling reordering. FNV-1a is
// deliberate: fast, stdlib, and this is a cache key, not a security token. It is
// computed with an inline accumulator (no hasher object, no []byte conversions)
// because extract calls it once per control/heading on control-dense pages.
func hashID(prefix string, n *html.Node, name, role string) string {
	h := uint64(fnvOffset64)
	h = fnvStr(h, n.Data)
	h = fnvByte(h, 0)
	h = fnvStrLower(h, strings.TrimSpace(role))
	h = fnvByte(h, 0)
	h = fnvStrLower(h, strings.TrimSpace(name))
	h = fnvByte(h, 0)
	h = feedStructuralSig(h, n)
	return formatID(prefix, h)
}

// feedStructuralSig hashes the ancestor tag-name chain down to n, WITHOUT
// positional indices, anchored at the nearest id-bearing or landmark ancestor
// when one exists. Dropping :nth positions is what lets the id survive sibling
// reordering; anchoring at a semantic ancestor keeps the signature short and
// stable across unrelated page changes.
func feedStructuralSig(h uint64, n *html.Node) uint64 {
	// Collect anchor→node into a stack buffer (no heap alloc for the common
	// shallow path), then feed root-first for a deterministic order.
	var buf [24]*html.Node
	chain := buf[:0]
	for cur := n; cur != nil && cur.Type == html.ElementNode && len(chain) < len(buf); cur = cur.Parent {
		chain = append(chain, cur)
		if cur != n && (strings.TrimSpace(attr(cur, "id")) != "" || isStructuralAnchor(cur)) {
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		cur := chain[i]
		if i == len(chain)-1 && cur != n { // the anchor node
			if id := strings.TrimSpace(attr(cur, "id")); id != "" {
				h = fnvByte(h, '#')
				h = fnvStr(h, id)
			} else {
				h = fnvByte(h, '@')
				h = fnvStr(h, cur.Data)
			}
		} else {
			h = fnvStr(h, cur.Data)
		}
		h = fnvByte(h, '>')
	}
	return h
}

// formatID builds "<prefix>-<6hex>" (low 24 bits) in one allocation.
func formatID(prefix string, h uint64) string {
	const hexd = "0123456789abcdef"
	buf := make([]byte, 0, len(prefix)+7)
	buf = append(buf, prefix...)
	buf = append(buf, '-')
	for shift := 20; shift >= 0; shift -= 4 {
		buf = append(buf, hexd[(h>>uint(shift))&0xF])
	}
	return string(buf)
}

// isStructuralAnchor reports whether n is a sectioning/landmark element that can
// anchor a structural signature (a stable semantic root).
func isStructuralAnchor(n *html.Node) bool {
	switch n.Data {
	case "main", "nav", "header", "footer", "aside", "section", "article", "form":
		return true
	}
	return false
}
