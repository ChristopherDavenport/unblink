package dom

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"

	"github.com/christopherdavenport/unblink/internal/page"
)

// Precompiled selectors. cascadia.MustCompile panics on a bad selector, so these
// are validated at package init. Selector.MatchAll returns matches in document
// order (pre-order DFS).
var (
	selMeta     = cascadia.MustCompile("meta")
	selTitle    = cascadia.MustCompile("title")
	selHTML     = cascadia.MustCompile("html")
	selBase     = cascadia.MustCompile("base[href]")
	selCanon    = cascadia.MustCompile("link[rel=canonical]")
	selIcon     = cascadia.MustCompile("link[rel~=icon]")
	selAnchor   = cascadia.MustCompile("a[href]")
	selImg      = cascadia.MustCompile("img[src]")
	selForm     = cascadia.MustCompile("form")
	selField    = cascadia.MustCompile("input, select, textarea, button, [" + page.FormValueAttr + "]")
	selOption   = cascadia.MustCompile("option")
	selHeadings = cascadia.MustCompile("h1, h2, h3, h4, h5, h6")
	selPara     = cascadia.MustCompile("p")
	// Non-anchor interactive controls. a[href] is covered by links/click; this is
	// the surface that needs real DOM-event dispatch (the interact tool). The last
	// two are a custom element whose ElementInternals default role is button/tab
	// (an explicit role attribute wins, so it must be absent).
	selInteractive = cascadia.MustCompile(
		"button, [role=button], input[type=submit], input[type=button], " +
			"input[type=reset], [onclick], [tabindex], summary, [role=tab], " +
			"[" + page.AriaDefaultPrefix + "role=button]:not([role]), " +
			"[" + page.AriaDefaultPrefix + "role=tab]:not([role])")
	// A field whose form owner is not (necessarily) its ancestor form: it names the
	// form by id, or the JS engine stamped the owner it resolved.
	selFormRef = cascadia.MustCompile(
		"input[form], select[form], textarea[form], button[form], [" + page.FormValueAttr + "][form], " +
			"[" + page.FormValueAttr + "][" + page.FormOwnerAttr + "]")
)

// Extract walks p.Doc and fills p.Meta (title, description, links, forms, images,
// headings). URLs are resolved to absolute against the page's base URL.
func Extract(p *page.Page) error {
	if p.Doc == nil {
		return fmt.Errorf("dom: extract called before parse")
	}
	base := BaseURL(p)
	m := &p.Meta

	metas := map[string]string{}
	for _, mn := range selMeta.MatchAll(p.Doc) {
		key := attr(mn, "name")
		if key == "" {
			key = attr(mn, "property")
		}
		if key == "" {
			continue
		}
		metas[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(attr(mn, "content"))
	}

	if t := selTitle.MatchFirst(p.Doc); t != nil {
		m.Title = collapsedText(t)
	}
	if m.Title == "" {
		m.Title = metas["og:title"]
	}
	m.Description = firstNonEmpty(metas["description"], metas["og:description"])
	m.SiteName = metas["og:site_name"]
	if h := selHTML.MatchFirst(p.Doc); h != nil {
		m.Lang = attr(h, "lang")
	}
	if c := selCanon.MatchFirst(p.Doc); c != nil {
		m.Canonical = resolveURL(base, attr(c, "href"))
	}
	m.Image = resolveURL(base, firstNonEmpty(metas["og:image"], metas["twitter:image"]))
	m.Author = firstNonEmpty(metas["author"], metas["article:author"])
	m.Published = metas["article:published_time"]
	m.Modified = metas["article:modified_time"]
	m.ThemeColor = metas["theme-color"]
	m.TwitterCard = metas["twitter:card"]
	m.TwitterSite = metas["twitter:site"]
	if ic := selIcon.MatchFirst(p.Doc); ic != nil {
		m.Favicon = resolveURL(base, attr(ic, "href"))
	}

	res := newIDResolver(p.Doc)
	minter := newIDMinter()
	ix := buildSelIndex(p.Doc) // one document DFS, shared by controls + collections

	m.Links = extractLinks(p.Doc, base)
	m.Forms, m.FormlessFields = extractForms(p.Doc, base, p.FinalURL, res, minter, ix)
	m.Images = extractImages(p.Doc, base)
	m.Headings = extractHeadings(p.Doc, minter)
	m.Controls = extractInteractive(p.Doc, base, res, minter, ix)
	m.Regions = extractRegions(p.Doc, res, minter)
	m.Collections = detectCollections(p.Doc, ix, res)
	return nil
}

// BaseURL returns the page's base URL: the <base href> if present and resolvable,
// otherwise the final (post-redirect) URL.
func BaseURL(p *page.Page) *url.URL {
	base := p.FinalURL
	if bn := selBase.MatchFirst(p.Doc); bn != nil {
		if href := strings.TrimSpace(attr(bn, "href")); href != "" {
			if u, err := url.Parse(href); err == nil {
				if u.IsAbs() {
					return u
				}
				if base != nil {
					return base.ResolveReference(u)
				}
			}
		}
	}
	return base
}

// AbsolutizeURLs rewrites a[href] and img[src] under n to absolute URLs resolved
// against base. It mutates n in place, so callers must pass a clone of any tree
// they want to keep relative (reduce passes the readability clone).
func AbsolutizeURLs(n *html.Node, base *url.URL) {
	if n == nil || base == nil {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		AbsolutizeURLs(c, base)
	}
	if n.Type != html.ElementNode {
		return
	}
	switch n.Data {
	case "a":
		setAbs(n, "href", base)
	case "img":
		setAbs(n, "src", base)
	}
}

// FirstParagraph returns the collapsed text of the first non-empty <p>, truncated
// to a short excerpt. Used for a cheap browse excerpt when no meta description.
func FirstParagraph(doc *html.Node) string {
	for _, p := range selPara.MatchAll(doc) {
		if t := collapsedText(p); t != "" {
			return truncate(t, 300)
		}
	}
	return ""
}

func extractLinks(doc *html.Node, base *url.URL) []page.Link {
	var out []page.Link
	seen := map[string]bool{}
	for _, a := range selAnchor.MatchAll(doc) {
		href := resolveURL(base, attr(a, "href"))
		if href == "" {
			continue
		}
		text := collapsedText(a)
		key := href + "\x00" + text
		if seen[key] {
			continue
		}
		seen[key] = true
		hu, _ := url.Parse(href)
		out = append(out, page.Link{
			Text:     text,
			Href:     href,
			Rel:      attr(a, "rel"),
			Internal: sameRegistrableDomain(base, hu),
		})
	}
	return out
}

// extractForms returns the page's forms with their fields, and the fields no form
// owns. A formless field cannot be submitted, only filled through interact, so
// hidden inputs (nothing to fill) and button-type inputs (in controls already) are
// left out of that list, as is anything inside a <template> (inert, not on the page).
func extractForms(doc *html.Node, base, pageURL *url.URL, res *idResolver, minter *idMinter, ix *selIndex) ([]page.Form, []page.Field) {
	var out []page.Form
	owned, unowned := formFields(doc, res)
	fx := fieldExtractor{doc: doc, res: res, minter: minter, ix: ix}
	for _, f := range selForm.MatchAll(doc) {
		if inTemplate(f) {
			continue
		}
		action := resolveURL(base, attr(f, "action"))
		if action == "" && pageURL != nil {
			action = pageURL.String()
		}
		method := strings.ToUpper(strings.TrimSpace(attr(f, "method")))
		if method == "" {
			method = "GET"
		}
		form := page.Form{
			ID:      attr(f, "id"),
			Name:    attr(f, "name"),
			Action:  action,
			Method:  method,
			Enctype: strings.ToLower(strings.TrimSpace(attr(f, "enctype"))),
		}
		for _, fld := range owned[f] {
			form.Fields = append(form.Fields, fx.fields(fld)...)
		}
		out = append(out, form)
	}
	var formless []page.Field
	for _, fld := range unowned {
		if fld.Data == "button" {
			continue
		}
		if fld.Data == "input" {
			switch strings.ToLower(attr(fld, "type")) {
			case "hidden", "submit", "reset", "button", "image":
				continue
			}
		}
		formless = append(formless, fx.fields(fld)...)
	}
	return out, formless
}

// formFields maps each form to its fields in tree order and lists the fields with
// no form owner. A field belongs to its form owner: the form its form="id"
// attribute names (the first element with that id, if it is a form — otherwise it
// has no owner), else its nearest ancestor form. The JS engine's form.elements
// applies the same rule.
//
// A form-associated custom element the engine stamped with page.FormOwnerAttr is the
// exception: its owner is the form carrying that page.FormKeyAttr (none when empty).
// The engine resolved it on the real trees; in the flattened tree extraction reads, a
// control from a shadow root sits under forms — and beside ids — it never belonged to.
func formFields(doc *html.Node, res *idResolver) (map[*html.Node][]*html.Node, []*html.Node) {
	var keyed map[string]*html.Node
	if selFormRef.MatchFirst(doc) != nil { // some field names its form owner
		keyed = map[string]*html.Node{}
		for _, f := range selForm.MatchAll(doc) {
			if inTemplate(f) {
				continue
			}
			if key := attr(f, page.FormKeyAttr); key != "" && keyed[key] == nil {
				keyed[key] = f
			}
		}
	}
	owned := map[*html.Node][]*html.Node{}
	var unowned []*html.Node
	for _, fld := range selField.MatchAll(doc) {
		if inTemplate(fld) {
			continue
		}
		var owner *html.Node
		if key, ok := lookupAttr(fld, page.FormOwnerAttr); ok && isCustomField(fld) {
			owner = keyed[key]
		} else if id, ok := lookupAttr(fld, "form"); ok {
			if t := res.get(id); t != nil && t.Data == "form" && !inTemplate(t) {
				owner = t
			}
		} else {
			for p := fld.Parent; p != nil && owner == nil; p = p.Parent {
				if p.Type == html.ElementNode && p.Data == "form" {
					owner = p
				}
			}
		}
		if owner != nil {
			owned[owner] = append(owned[owner], fld)
		} else {
			unowned = append(unowned, fld)
		}
	}
	return owned, unowned
}

// inTemplate reports whether n sits in a <template>'s contents.
func inTemplate(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "template" {
			return true
		}
	}
	return false
}

// fieldExtractor holds what turning a field element into page.Fields needs.
type fieldExtractor struct {
	doc    *html.Node
	res    *idResolver
	minter *idMinter
	ix     *selIndex
}

// fields returns n's fields: one for a native control, one per submitted entry for
// a form-associated custom element. Each gets its label and a selector, except a
// hidden input, which an agent has no reason to address.
func (fx fieldExtractor) fields(n *html.Node) []page.Field {
	var out []page.Field
	if isCustomField(n) {
		out = extractCustomFields(n, fx.res, fx.minter)
	} else {
		out = []page.Field{extractField(n, fx.res, fx.minter)}
	}
	if n.Data == "input" && strings.EqualFold(attr(n, "type"), "hidden") {
		return out
	}
	label := fieldLabel(n, fx.res)
	if label == "" && (isCustomField(n) || n.Data == "button") {
		label = accessibleName(n, fx.res)
	}
	sel := selectorFor(fx.ix, fx.doc, n)
	for i := range out {
		out[i].Label, out[i].Selector = label, sel
	}
	return out
}

func extractField(n *html.Node, res *idResolver, minter *idMinter) page.Field {
	f := page.Field{
		Name:        attr(n, "name"),
		Value:       attr(n, "value"),
		Placeholder: attr(n, "placeholder"),
		Required:    hasAttr(n, "required") || strings.EqualFold(ariaAttr(n, "aria-required"), "true"),
		Disabled:    formFieldDisabled(n),
		Invalid:     ariaInvalid(n),
	}
	switch n.Data {
	case "select":
		f.Type = "select"
		f.Options, f.Value, f.SubmitValues = selectFieldValues(n)
	case "textarea":
		f.Type = "textarea"
		if f.Value == "" {
			f.Value = collapsedText(n)
		}
		f.SubmitValues = []string{f.Value}
	case "button":
		switch strings.ToLower(attr(n, "type")) {
		case "reset", "button":
			f.Type = strings.ToLower(attr(n, "type"))
		default:
			f.Type = "submit"
		}
	default:
		f.Type = attr(n, "type")
		if f.Type == "" {
			f.Type = "text"
		}
		switch strings.ToLower(f.Type) {
		case "checkbox", "radio":
			checked := hasAttr(n, "checked")
			f.Checked = boolStr(checked || strings.EqualFold(attr(n, "aria-checked"), "true"))
			if checked {
				value, exists := lookupAttr(n, "value")
				if !exists {
					value = "on"
				}
				f.SubmitValues = []string{value}
			}
		case "submit", "reset", "button", "image", "file":
		default:
			f.SubmitValues = []string{f.Value}
		}
	}
	f.SubmitOverrides = hasAttr(n, "formaction") || hasAttr(n, "formmethod") || hasAttr(n, "formenctype")
	if f.Disabled {
		f.SubmitValues = nil
	}
	f.ID = minter.mint(fieldPrefix(f.Type), n, accessibleName(n, res), "")
	return f
}

// formFieldDisabled follows native disabled fieldsets, except for controls in
// their first legend. A legend can still be inside another disabled fieldset.
func formFieldDisabled(n *html.Node) bool {
	if hasAttr(n, "disabled") {
		return true
	}
	for p, child := n.Parent, n; p != nil; p, child = p.Parent, p {
		if p.Type != html.ElementNode || p.Data != "fieldset" || !hasAttr(p, "disabled") {
			continue
		}
		var first *html.Node
		for legend := p.FirstChild; legend != nil; legend = legend.NextSibling {
			if legend.Type == html.ElementNode && legend.Data == "legend" {
				first = legend
				break
			}
		}
		if first != child {
			return true
		}
	}
	return false
}

func selectFieldValues(n *html.Node) (options []string, displayed string, submitted []string) {
	multiple := hasAttr(n, "multiple")
	size, _ := strconv.Atoi(strings.TrimSpace(attr(n, "size")))
	var firstEnabled, chosen bool
	var fallback string
	for _, option := range selOption.MatchAll(n) {
		if inTemplate(option) {
			continue
		}
		value, exists := lookupAttr(option, "value")
		if !exists {
			value = fieldLabelText(option)
		}
		options = append(options, value)
		disabled := hasAttr(option, "disabled") ||
			(option.Parent != nil && option.Parent.Data == "optgroup" && hasAttr(option.Parent, "disabled"))
		if !disabled && !firstEnabled {
			fallback, firstEnabled = value, true
		}
		if !hasAttr(option, "selected") {
			continue
		}
		if !chosen || !multiple {
			displayed = value
		}
		if !multiple {
			submitted = nil // Only the last selected option is used for a single select.
		}
		if !disabled {
			submitted = append(submitted, value)
		}
		chosen = true
	}
	if !chosen && firstEnabled && !multiple && size <= 1 {
		displayed, submitted = fallback, []string{fallback}
	}
	return options, displayed, submitted
}

// isCustomField reports whether n is a form-associated custom element as reflected
// onto the tree by the JS engine. A native control carrying the marker stays native.
func isCustomField(n *html.Node) bool {
	switch n.Data {
	case "input", "select", "textarea", "button":
		return false
	}
	return hasAttr(n, page.FormValueAttr)
}

// extractCustomFields turns a form-associated custom element (a design-system
// <my-input name="email">) into fields: one per entry it contributes to the form's
// entry list — normally a single value under its name attribute, several when the
// component submits a FormData — or one valueless field under its name when it
// currently submits nothing, so the control is still discoverable and fillable.
// Type is the element's tag name. The values come from page.FormValueAttr, which the
// engine writes from ElementInternals.setFormValue; this never consults the JS heap.
func extractCustomFields(n *html.Node, res *idResolver, minter *idMinter) []page.Field {
	base := page.Field{
		Type:        n.Data,
		Placeholder: attr(n, "placeholder"),
		Required:    hasAttr(n, "required") || strings.EqualFold(ariaAttr(n, "aria-required"), "true"),
		Disabled:    formFieldDisabled(n),
		Invalid:     ariaInvalid(n) || hasAttr(n, page.FormInvalidAttr),
		// A custom checkbox/switch states its checkedness through ARIA.
		Checked: normTristate(ariaAttr(n, "aria-checked"), false, false),
	}
	label := accessibleName(n, res)
	var out []page.Field
	for _, pair := range strings.Split(attr(n, page.FormValueAttr), "&") {
		k, v, present := strings.Cut(pair, "=")
		name, err1 := url.QueryUnescape(k)
		value, err2 := url.QueryUnescape(v)
		if !present || name == "" || err1 != nil || err2 != nil {
			continue
		}
		f := base
		f.Name, f.Value = name, value
		if !f.Disabled {
			f.SubmitValues = []string{value}
		}
		f.ID = minter.mint(fieldPrefix(f.Type), n, label, "")
		out = append(out, f)
	}
	if len(out) == 0 {
		base.Name = attr(n, "name")
		base.ID = minter.mint(fieldPrefix(base.Type), n, label, "")
		out = append(out, base)
	}
	return out
}

func fieldPrefix(fieldType string) string {
	switch strings.ToLower(fieldType) {
	case "select":
		return "sel"
	case "textarea":
		return "txt"
	case "checkbox", "radio":
		return "chk"
	default:
		return "inp"
	}
}

func extractImages(doc *html.Node, base *url.URL) []page.Image {
	var out []page.Image
	for _, im := range selImg.MatchAll(doc) {
		src := resolveURL(base, attr(im, "src"))
		if src == "" {
			continue
		}
		out = append(out, page.Image{Alt: attr(im, "alt"), Src: src})
	}
	return out
}

func extractHeadings(doc *html.Node, minter *idMinter) []page.Heading {
	var out []page.Heading
	for _, h := range selHeadings.MatchAll(doc) {
		lvl := headingLevel(h.Data)
		if lvl == 0 {
			continue
		}
		text := collapsedText(h)
		id := attr(h, "id")
		if id == "" {
			id = minter.mint("h", h, text, "heading")
		}
		out = append(out, page.Heading{Level: lvl, Text: text, ID: id})
	}
	return out
}

// extractRegions maps the page's semantic landmarks into Region records with a
// per-region interactive inventory (the "by-landmark" orientation). No spatial
// data — roles/labels/counts are all computed from the node tree.
func extractRegions(doc *html.Node, res *idResolver, minter *idMinter) []page.Region {
	// One cheap DFS with a tag/role switch, rather than a MatchAll over a big
	// landmark selector group — a 14-way cascadia group evaluated on every node
	// is a page-wide cost even when there are no landmarks at all.
	var order []*html.Node
	roleOf := map[*html.Node]string{}
	var scan func(*html.Node)
	scan = func(n *html.Node) {
		if n.Type == html.ElementNode && isLandmarkCandidate(n) {
			if role := landmarkRole(n, res); role != "" {
				roleOf[n] = role
				order = append(order, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			scan(c)
		}
	}
	scan(doc)
	if len(order) == 0 {
		return nil
	}
	// Preallocated so &regions[i] stays valid for the regionSet ownership map.
	regions := make([]page.Region, len(order))
	regionSet := make(map[*html.Node]*page.Region, len(order))
	for i, n := range order {
		role := roleOf[n]
		label := explicitName(n, res)
		if label == "" {
			label = nearestHeadingText(n)
		}
		regions[i] = page.Region{
			ID:    minter.mint("rgn", n, label, role),
			Role:  role,
			Label: label,
		}
		regionSet[n] = &regions[i]
	}
	countRegionMembers(doc, regionSet)
	return regions
}

// isLandmarkCandidate cheaply screens whether n could be a landmark before the
// fuller landmarkRole check. A sectioning tag qualifies outright; any other
// element qualifies only if it carries a landmark role attribute (one attr scan).
func isLandmarkCandidate(n *html.Node) bool {
	switch n.Data {
	case "header", "footer", "nav", "main", "aside", "section", "form":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(ariaAttr(n, "role"))) {
	case "banner", "contentinfo", "navigation", "main", "complementary", "region", "search", "form":
		return true
	}
	return false
}

// landmarkRole returns n's ARIA landmark role, or "" if n is not a landmark. An
// explicit role attribute wins. header/footer are banner/contentinfo only at the
// top level — scoped inside article/aside/main/nav/section they are generic
// (ARIA scoping). form and section/[role=region] are landmarks only when they
// carry an explicit accessible name.
func landmarkRole(n *html.Node, res *idResolver) string {
	switch strings.ToLower(strings.TrimSpace(ariaAttr(n, "role"))) {
	case "banner":
		return "banner"
	case "navigation":
		return "navigation"
	case "main":
		return "main"
	case "complementary":
		return "complementary"
	case "contentinfo":
		return "contentinfo"
	case "search":
		return "search"
	case "form":
		return namedLandmark(n, res, "form")
	case "region":
		return namedLandmark(n, res, "region")
	}
	switch n.Data {
	case "nav":
		return "navigation"
	case "main":
		return "main"
	case "aside":
		return "complementary"
	case "header":
		if sectioningScoped(n) {
			return ""
		}
		return "banner"
	case "footer":
		if sectioningScoped(n) {
			return ""
		}
		return "contentinfo"
	case "form":
		return namedLandmark(n, res, "form")
	case "section":
		return namedLandmark(n, res, "region")
	}
	return ""
}

// namedLandmark returns role only when n has an explicit accessible name.
func namedLandmark(n *html.Node, res *idResolver, role string) string {
	if explicitName(n, res) != "" {
		return role
	}
	return ""
}

// sectioningScoped reports whether n is nested within a sectioning element, in
// which case a header/footer is generic rather than a banner/contentinfo landmark.
func sectioningScoped(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type != html.ElementNode {
			continue
		}
		switch p.Data {
		case "article", "aside", "main", "nav", "section":
			return true
		}
	}
	return false
}

// nearestHeadingText returns the first descendant heading's text (a display-only
// label fallback for an otherwise-unnamed landmark).
func nearestHeadingText(n *html.Node) string {
	if h := selHeadings.MatchFirst(n); h != nil {
		return collapsedText(h)
	}
	return ""
}

// countRegionMembers tallies links/forms/headings/controls into their innermost
// owning region in a single DFS that carries the enclosing region down the tree.
// A node is classified against its *enclosing* region before entering its own,
// so a landmark element counts toward its parent, never itself — nested
// landmarks don't double-count. Matching each node against the same compiled
// selectors the flat extractors use keeps the per-region counts definitionally
// identical to the links/forms/controls tools, in one walk instead of four.
func countRegionMembers(doc *html.Node, regionSet map[*html.Node]*page.Region) {
	if len(regionSet) == 0 {
		return
	}
	var walk func(n *html.Node, current *page.Region)
	walk = func(n *html.Node, current *page.Region) {
		if n.Type == html.ElementNode {
			if current != nil {
				if selAnchor.Match(n) {
					current.Links++
				}
				if n.Data == "form" {
					current.Forms++
				}
				if selHeadings.Match(n) {
					current.Headings++
				}
				if selInteractive.Match(n) {
					current.Controls++
				}
			}
			if r := regionSet[n]; r != nil {
				current = r // n's subtree belongs to n's own region
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, current)
		}
	}
	walk(doc, nil)
}

// extractInteractive collects the page's non-anchor interactive controls, each
// with a stable selector the interact tool can replay. An element matching more
// than one sub-selector (e.g. <button onclick>) appears once (dedup by node).
// The uniqueness index is built once (one walk) on the first control, replacing
// a full-document query per control on control-dense pages.
func extractInteractive(doc *html.Node, base *url.URL, res *idResolver, minter *idMinter, ix *selIndex) []page.Control {
	var out []page.Control
	seen := map[*html.Node]bool{}
	for _, n := range selInteractive.MatchAll(doc) {
		if seen[n] {
			continue
		}
		seen[n] = true
		name := accessibleName(n, res)
		role := ariaAttr(n, "role")
		kind := controlKind(n)
		c := page.Control{
			Text:     name,
			Selector: selectorFor(ix, doc, n),
			ID:       minter.mint(controlPrefix(kind), n, name, role),
			Kind:     kind,
			Role:     role,
		}
		applyControlState(&c, n, base)
		out = append(out, c)
	}
	return out
}

// applyControlState fills a control's ARIA/DOM-derivable state in a single pass
// over n.Attr (control-dense pages call this per control, so it avoids the ~15
// separate linear attribute scans a call-per-field version would cost). Tri/bi-
// state values are "" when not applicable, so omitempty drops them for plain
// controls.
func applyControlState(c *page.Control, n *html.Node, base *url.URL) {
	var ariaChecked, ariaExpanded, ariaPressed, ariaSelected, value, placeholder, href, typ string
	var hasChecked, hasRequired, ariaRequired, invalid, disabled, nativeDisabled bool
	for _, a := range n.Attr {
		switch a.Key {
		case "aria-checked":
			ariaChecked = a.Val
		case "aria-expanded":
			ariaExpanded = a.Val
		case "aria-pressed":
			ariaPressed = a.Val
		case "aria-selected":
			ariaSelected = a.Val
		case "checked":
			hasChecked = true
		case "required":
			hasRequired = true
		case "aria-required":
			ariaRequired = strings.EqualFold(a.Val, "true")
		case "aria-invalid":
			invalid = !strings.EqualFold(strings.TrimSpace(a.Val), "false")
		case "disabled":
			disabled, nativeDisabled = true, true
		case "aria-disabled":
			if strings.EqualFold(a.Val, "true") {
				disabled = true
			}
		case "value":
			value = a.Val
		case "placeholder":
			placeholder = a.Val
		case "href":
			href = a.Val
		case "type":
			typ = a.Val
		}
	}
	if isCustomTag(n) {
		// A custom element may state these through ElementInternals instead; re-read
		// the ARIA ones with the explicit-attribute-else-default order.
		ariaChecked, ariaExpanded = ariaAttr(n, "aria-checked"), ariaAttr(n, "aria-expanded")
		ariaPressed, ariaSelected = ariaAttr(n, "aria-pressed"), ariaAttr(n, "aria-selected")
		ariaRequired = strings.EqualFold(ariaAttr(n, "aria-required"), "true")
		invalid = ariaInvalid(n)
		disabled = nativeDisabled || strings.EqualFold(ariaAttr(n, "aria-disabled"), "true")
	}
	nativeChecked := hasChecked && n.Data == "input" && isCheckableType(typ)
	c.Checked = normTristate(ariaChecked, true, nativeChecked)
	c.Expanded = normTristate(ariaExpanded, false, false)
	c.Pressed = normTristate(ariaPressed, true, false)
	c.Selected = normTristate(ariaSelected, false, false)
	c.Required = hasRequired || ariaRequired
	c.Invalid = invalid
	c.Disabled = disabled
	if v := strings.TrimSpace(value); v != "" {
		c.Value = v
	}
	if pl := strings.TrimSpace(placeholder); pl != "" {
		c.Placeholder = pl
	}
	if h := strings.TrimSpace(href); h != "" {
		c.Href = resolveURL(base, h)
	}
}

// isCheckableType reports whether an input type carries a native checked state.
func isCheckableType(typ string) bool {
	switch strings.ToLower(typ) {
	case "checkbox", "radio":
		return true
	}
	return false
}

// controlPrefix maps a control kind to a stable-id prefix (see ADR 0008).
func controlPrefix(kind string) string {
	switch kind {
	case "tab":
		return "tab"
	case "summary":
		return "sum"
	case "interactive":
		return "el"
	default: // button|submit|reset|role-button
		return "btn"
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func controlKind(n *html.Node) string {
	switch n.Data {
	case "button":
		return "button"
	case "summary":
		return "summary"
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "submit":
			return "submit"
		case "reset":
			return "reset"
		default:
			return "button"
		}
	}
	switch strings.ToLower(ariaAttr(n, "role")) {
	case "button":
		return "role-button"
	case "tab":
		return "tab"
	}
	return "interactive"
}

// selectorFor builds a stable CSS selector that resolves uniquely to n within doc:
// an id first, then a tag+class combination, then an :nth-of-type path from the
// nearest id-bearing ancestor (or the document root). The result always compiles,
// so the JS engine's query() can replay it.
//
// The index proves most selectors unique in O(1); anything it can't prove (or
// any identifier too exotic to embed unescaped) falls back to uniqueMatch's
// compile+query, so the output is identical to the pre-index implementation.
func selectorFor(ix *selIndex, doc, n *html.Node) string {
	rawID := attr(n, "id")
	if id := strings.TrimSpace(rawID); id != "" {
		if rawID == id && cssSafeIdent(id) {
			if ix.idCount[id] == 1 {
				return "#" + id
			}
			// Duplicated id: "#id" can't resolve uniquely; try tag+class.
		} else if sel := "#" + id; uniqueMatch(doc, sel, n) {
			return sel
		}
	}
	if sel, ok, proven := ix.uniqueTagClass(n); proven {
		if ok {
			return sel
		}
	} else if sel := tagClassSelector(n); uniqueMatch(doc, sel, n) {
		return sel
	}
	return nthOfTypePath(n)
}

// selIndex holds one walk's worth of uniqueness facts about a document, so
// selectorFor can prove selectors unique without a full-document query per
// control. Counts are keyed by raw attribute values, matching cascadia's exact
// id semantics; class tokens are deduped per element (class="a a" counts once).
type selIndex struct {
	idCount   map[string]int // elements per raw id value
	tagCount  map[string]int // elements per tag name
	pairCount map[string]int // elements per tag+"\x00"+class token
	sigCount  map[string]int // elements per tag+"\x00"+sorted-deduped-class signature
}

func buildSelIndex(doc *html.Node) *selIndex {
	ix := &selIndex{
		idCount: map[string]int{}, tagCount: map[string]int{},
		pairCount: map[string]int{}, sigCount: map[string]int{},
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if id := attr(n, "id"); id != "" {
				ix.idCount[id]++
			}
			ix.tagCount[n.Data]++
			if classes := dedupSorted(strings.Fields(attr(n, "class"))); len(classes) > 0 {
				for _, c := range classes {
					ix.pairCount[n.Data+"\x00"+c]++
				}
				ix.sigCount[n.Data+"\x00"+strings.Join(classes, "\x00")]++
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return ix
}

// dedupSorted returns the unique class tokens in sorted order (a canonical
// signature: class order is irrelevant to selector matching).
func dedupSorted(fields []string) []string {
	if len(fields) < 2 {
		return fields
	}
	sort.Strings(fields)
	out := fields[:1]
	for _, c := range fields[1:] {
		if c != out[len(out)-1] {
			out = append(out, c)
		}
	}
	return out
}

// uniqueTagClass decides n's tag+class selector from the index alone.
// proven=false means the index can't answer (exotic identifiers, or every
// class shared) and the caller must fall back to compile+query. With classes,
// uniqueness is provable only when some class of n appears on exactly one
// element of n's tag: class selectors match supersets (div.a matches
// class="a b"), so an exact-signature count alone would over-claim.
func (ix *selIndex) uniqueTagClass(n *html.Node) (sel string, ok, proven bool) {
	// The selector parser lowercases tag names, so a camelCase foreign element
	// (svg foreignObject) can't be proven from Data-keyed counts — fall back.
	if !cssSafeIdent(n.Data) || strings.ToLower(n.Data) != n.Data {
		return "", false, false
	}
	classes := strings.Fields(attr(n, "class"))
	if len(classes) == 0 {
		return n.Data, ix.tagCount[n.Data] == 1, true
	}
	for _, c := range classes {
		if !cssSafeIdent(c) {
			return "", false, false
		}
	}
	canon := dedupSorted(append([]string(nil), classes...))
	for _, c := range canon {
		if ix.pairCount[n.Data+"\x00"+c] == 1 {
			// Some class of n appears on exactly one element of n's tag (n
			// itself): no other element can match the full selector.
			return tagClassSelector(n), true, true
		}
	}
	if ix.sigCount[n.Data+"\x00"+strings.Join(canon, "\x00")] >= 2 {
		// Another element has the identical tag+class set, and it matches n's
		// selector too — provably not unique, skip straight to nth-of-type.
		return "", false, true
	}
	// Every class is shared but no identical twin exists; a superset match may
	// or may not exist — not provable from counts.
	return "", false, false
}

// cssSafeIdent reports whether s can be embedded in a selector without
// escaping: ASCII letters, digits, hyphen, underscore; no leading digit; no
// leading hyphen followed by a digit or hyphen. Exotic identifiers take the
// compile+query fallback instead.
func cssSafeIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_', c == '-':
		case c >= '0' && c <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	if s[0] == '-' && (len(s) == 1 || s[1] == '-' || (s[1] >= '0' && s[1] <= '9')) {
		return false
	}
	return true
}

// uniqueMatch reports whether selector compiles and resolves to exactly n.
func uniqueMatch(doc *html.Node, selector string, want *html.Node) bool {
	sel, err := cascadia.Compile(selector)
	if err != nil {
		return false
	}
	matches := cascadia.QueryAll(doc, sel)
	return len(matches) == 1 && matches[0] == want
}

func tagClassSelector(n *html.Node) string {
	sel := n.Data
	for _, c := range strings.Fields(attr(n, "class")) {
		sel += "." + c
	}
	return sel
}

// nthOfTypePath builds a child-combinator path of :nth-of-type steps from n up to
// the nearest id-bearing ancestor (anchored as #id), or to the document root.
func nthOfTypePath(n *html.Node) string {
	var steps []string
	for cur := n; cur != nil && cur.Type == html.ElementNode; cur = cur.Parent {
		if cur != n {
			if id := strings.TrimSpace(attr(cur, "id")); id != "" {
				return strings.Join(append([]string{"#" + id}, steps...), " > ")
			}
		}
		steps = append([]string{cur.Data + nthOfType(cur)}, steps...)
	}
	return strings.Join(steps, " > ")
}

// nthOfType returns the 1-based :nth-of-type position of n among its same-tag
// siblings, or "" when it has no element parent.
func nthOfType(n *html.Node) string {
	if n.Parent == nil {
		return ""
	}
	idx := 0
	for c := n.Parent.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == n.Data {
			idx++
			if c == n {
				return fmt.Sprintf(":nth-of-type(%d)", idx)
			}
		}
	}
	return ""
}

// --- small node helpers (shared across the dom package) ---

func attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func setAbs(n *html.Node, key string, base *url.URL) {
	for i, a := range n.Attr {
		if a.Key == key {
			if abs := resolveURL(base, a.Val); abs != "" {
				n.Attr[i].Val = abs
			}
			return
		}
	}
}

// collapsedText returns the concatenated descendant text of n with runs of
// whitespace collapsed to single spaces.
func collapsedText(n *html.Node) string {
	if n == nil {
		return ""
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(nd *html.Node) {
		if nd.Type == html.TextNode {
			sb.WriteString(nd.Data)
			sb.WriteByte(' ')
			return
		}
		for c := nd.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(sb.String()), " ")
}

func resolveURL(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base == nil {
		if u.IsAbs() {
			return u.String()
		}
		return ""
	}
	return base.ResolveReference(u).String()
}

func sameRegistrableDomain(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	ha, hb := strings.ToLower(a.Hostname()), strings.ToLower(b.Hostname())
	if ha == "" || hb == "" {
		return false
	}
	if ha == hb {
		return true
	}
	da, err1 := publicsuffix.EffectiveTLDPlusOne(ha)
	db, err2 := publicsuffix.EffectiveTLDPlusOne(hb)
	if err1 != nil || err2 != nil {
		return false
	}
	return da == db
}

func headingLevel(tag string) int {
	if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
		return int(tag[1] - '0')
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max])) + "…"
}
