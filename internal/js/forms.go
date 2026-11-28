package js

import (
	"net/url"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Form support: document.forms, form.elements, form.submit()/requestSubmit(). A
// render never performs the real cross-document fetch, but a programmatic submit —
// including the one a JS bot-check interstitial fires on DOMContentLoaded — is a
// navigation, recorded in pendingNav (like location.href) so the caller can follow
// it. GET forms carry their serialized fields as the query string; POST forms record
// the action target best-effort (the body isn't carried on the follow).

// formControls returns a form's submittable controls in tree order: the
// form-associated elements a submit serializes — including form-associated custom
// elements (forminternals.go) — whose form owner is this form. That is its
// descendants, minus any whose form="id" attribute names something else, plus
// controls elsewhere in the tree whose form attribute names this form's id.
func (b *bridge) formControls(form *html.Node) []*html.Node {
	// A form attribute only counts in a connected tree, and only the first element
	// carrying an id can be named by it. Controls outside the form are only worth
	// looking for when the form can be named at all.
	connected := b.isConnected(form)
	root, id := form, ""
	if connected {
		if fid := getAttr(form, "id"); fid != "" && findByID(treeRoot(form), fid) == form {
			root, id = treeRoot(form), fid
		}
	}
	var out []*html.Node
	var walk func(n, nearest *html.Node)
	walk = func(n, nearest *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if b.isListed(c) {
				owned := nearest == form
				if connected && hasAttr(c, "form") {
					owned = id != "" && getAttr(c, "form") == id
				}
				if owned {
					out = append(out, c)
				}
			}
			if c.Data == "form" {
				walk(c, c)
			} else {
				walk(c, nearest)
			}
		}
	}
	if root == form {
		walk(form, form)
	} else {
		walk(root, nil)
	}
	return out
}

// isListed reports whether n is a control form.elements lists.
func (b *bridge) isListed(n *html.Node) bool {
	switch n.Data {
	case "input", "select", "textarea", "button", "fieldset", "output":
		return true
	}
	return b.formAssoc[n.Data]
}

// formOwner returns a listed control's form owner: with a form attribute in a
// connected tree, the first element carrying that id if it is a <form> (else none,
// with no fallback to an ancestor); otherwise the nearest ancestor <form>.
// dom.extractForms applies the same rule to the extracted tree.
func (b *bridge) formOwner(n *html.Node) *html.Node {
	if hasAttr(n, "form") && b.isConnected(n) {
		if id := getAttr(n, "form"); id != "" {
			if f := findByID(treeRoot(n), id); f != nil && f.Data == "form" {
				return f
			}
		}
		return nil
	}
	return ancestorForm(n)
}

// controlValue reads a control's current submitted value: textarea uses its text,
// select its selected option, everything else the value attribute.
func controlValue(n *html.Node) string {
	switch n.Data {
	case "textarea":
		return textContent(n)
	case "select":
		return selectValue(n)
	default:
		return getAttr(n, "value")
	}
}

// serializeForm builds the successful-controls name/value set per the HTML form
// submission algorithm (skips unnamed/disabled controls, unchecked checkboxes and
// radios, and buttons other than the submitter, which contributes its own
// name=value — name.x/name.y for an image button, which has no click point here).
func (b *bridge) serializeForm(form, submitter *html.Node) url.Values {
	vals := url.Values{}
	for _, c := range b.formControls(form) {
		if c == submitter {
			if name := getAttr(c, "name"); name != "" {
				if strings.EqualFold(getAttr(c, "type"), "image") {
					vals.Add(name+".x", "0")
					vals.Add(name+".y", "0")
				} else {
					vals.Add(name, getAttr(c, "value"))
				}
			}
			continue
		}
		if b.isFACE(c) {
			// A form-associated custom element contributes its setFormValue entries
			// (a File as its filename, per the urlencoded encoding algorithm).
			for _, e := range b.faceEntries(c) {
				vals.Add(e.name, e.value)
			}
			continue
		}
		name := getAttr(c, "name")
		if name == "" || hasAttr(c, "disabled") {
			continue
		}
		switch c.Data {
		case "fieldset", "output":
			continue
		case "button":
			continue // only the activated submitter submits; we don't model button values
		case "input":
			switch strings.ToLower(getAttr(c, "type")) {
			case "checkbox", "radio":
				if !hasAttr(c, "checked") {
					continue
				}
				v := getAttr(c, "value")
				if v == "" {
					v = "on"
				}
				vals.Add(name, v)
				continue
			case "submit", "reset", "button", "image", "file":
				continue
			}
		}
		vals.Add(name, controlValue(c))
	}
	return vals
}

// submitForm runs the form-submission navigation. When fireEvent is set (requestSubmit,
// not submit()), a cancelable submit event fires first — through addEventListener
// listeners and the onsubmit property handler — and cancellation (preventDefault or an
// onsubmit returning false) aborts. The target is the action resolved against the
// current URL; GET replaces the query with the serialized fields, other methods keep
// the action as-is. Recorded via navigate() so it lands in pendingNav like any other
// JS navigation.
func (b *bridge) submitForm(form *html.Node, fireEvent bool) {
	b.submitFormBy(form, nil, fireEvent)
}

// submitFormBy is submitForm with a submitter: the submit button that was
// activated (nil for form.submit(), implicit submission with no submit button,
// or requestSubmit() without an argument). The submitter is the submit event's
// submitter, its formaction/formmethod/formnovalidate override the form's, and
// its name=value is part of the submitted data.
func (b *bridge) submitFormBy(form, submitter *html.Node, fireEvent bool) {
	if form == nil || form.Data != "form" {
		return
	}
	attr := func(formAttr, override string) string {
		if submitter != nil && hasAttr(submitter, override) {
			return getAttr(submitter, override)
		}
		return getAttr(form, formAttr)
	}
	// requestSubmit() validates interactively first (unless novalidate): an invalid
	// form-associated custom element fires `invalid` and blocks the submission.
	novalidate := hasAttr(form, "novalidate") || (submitter != nil && hasAttr(submitter, "formnovalidate"))
	if fireEvent && !novalidate && !b.validateForm(form) {
		return
	}
	if fireEvent && !b.fireSubmitEvent(form, submitter) {
		return // canceled
	}
	resolved := b.resolveNav(attr("action", "formaction")) // action="" resolves to the current URL
	if resolved == nil {
		return
	}
	target := *resolved // copy: resolveNav("") aliases currentURL, which navigate() reads
	method := strings.ToUpper(attr("method", "formmethod"))
	if method == "DIALOG" {
		return // closes a dialog; no navigation
	}
	if method == "" {
		method = "GET"
	}
	if method == "GET" {
		target.RawQuery = b.serializeForm(form, submitter).Encode()
		target.Fragment = "" // a GET submit drops any fragment
	}
	b.navigate(target.String())
}

// fireSubmitEvent dispatches a cancelable, bubbling submit event at the form,
// returning false if submission was canceled: preventDefault was called, or the
// form's onsubmit handler (property or content attribute, run by the dispatch
// like any other listener) returned false.
func (b *bridge) fireSubmitEvent(form, submitter *html.Node) bool {
	ev := b.newEvent("submit", true, true, b.wrap(form))
	if submitter != nil {
		_ = ev.js.Set("submitter", b.wrap(submitter))
	} else {
		_ = ev.js.Set("submitter", goja.Null())
	}
	return b.dispatchOnNode(form, ev) && !ev.defaultPrevented
}

// requestSubmitter checks requestSubmit's optional submitter argument: it must
// be a submit button (else TypeError) whose form owner is form (else
// NotFoundError). Undefined or null is no submitter.
func (b *bridge) requestSubmitter(form *html.Node, arg goja.Value) *html.Node {
	if goja.IsUndefined(arg) || goja.IsNull(arg) {
		return nil
	}
	s := b.unwrap(arg)
	if s == nil || buttonKind(s) != "submit" {
		panic(b.vm.NewTypeError("Failed to execute 'requestSubmit' on 'HTMLFormElement': The specified element is not a submit button."))
	}
	if b.formOwner(s) != form {
		b.throwDOMException("NotFoundError", "The specified element is not owned by this form element.")
	}
	return s
}

// defaultButton is a form's default button: its first submit button in tree
// order, which implicit submission (Enter in a field) activates.
func (b *bridge) defaultButton(form *html.Node) *html.Node {
	for _, c := range b.formControls(form) {
		if buttonKind(c) == "submit" {
			return c
		}
	}
	return nil
}

// implicitSubmit is Enter in a form's text field: a click on the default button
// when there is one (nothing at all when it is disabled), else a submission
// with no submitter — but only from a form with at most one field that blocks
// implicit submission (HTML's rule: Enter in one of several fields of a form
// with no button is not a request to submit it).
func (b *bridge) implicitSubmit(form *html.Node) {
	if btn := b.defaultButton(form); btn != nil {
		if !controlDisabled(btn) {
			b.syntheticClick(btn)
		}
		return
	}
	blocking := 0
	for _, c := range b.formControls(form) {
		if blocksImplicitSubmission(c) {
			blocking++
		}
	}
	if blocking > 1 {
		return
	}
	b.submitForm(form, true)
}

// blocksImplicitSubmission reports whether n is a field that blocks implicit
// submission: an <input> in a text, search, url, tel, email, password, date,
// month, week, time, datetime-local or number state. An unknown type is the
// text state.
func blocksImplicitSubmission(n *html.Node) bool {
	if n.Data != "input" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getAttr(n, "type"))) {
	case "hidden", "checkbox", "radio", "file", "submit", "image", "reset", "button", "color", "range":
		return false
	}
	return true
}
