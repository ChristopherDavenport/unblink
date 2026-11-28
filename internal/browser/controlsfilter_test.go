package browser_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
	"github.com/christopherdavenport/unblink/internal/page"
)

const controlsPage = `<!doctype html><html><body>
<header><button id="menu" aria-label="Open menu">☰</button></header>
<main>
  <button id="signin">Sign  in</button>
  <input type="submit" id="go" value="Sign in with SSO">
  <input type="reset" id="clr" value="Clear">
  <div role="button" id="fake" tabindex="0">Sign up</div>
  <button role="tab" id="tab1">Overview</button>
  <div role="tab" id="tab2">Details</div>
  <details><summary>More sign in options</summary></details>
  <span onclick="x()" id="span">Help</span>
</main></body></html>`

func selectors(cs []page.Control) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Selector)
	}
	return strings.Join(out, ",")
}

func TestFilterControls(t *testing.T) {
	srv := serveHTML(t, controlsPage)
	b := newBrowser(t)
	ctx := context.Background()
	all, err := b.Controls(ctx, req(srv.URL))
	if err != nil {
		t.Fatalf("controls: %v", err)
	}
	if len(all) != 9 {
		t.Fatalf("unfiltered = %d controls (%s), want 9", len(all), selectors(all))
	}
	cases := []struct {
		name string
		f    browser.ControlFilter
		want string
	}{
		// Case-insensitive, whitespace-collapsed substring of the accessible name.
		{"text", browser.ControlFilter{Text: "  SIGN   in "}, "#signin,#go,summary"},
		{"text by aria-label", browser.ControlFilter{Text: "menu"}, "#menu"},
		// Native buttons and submit/reset inputs have the implicit role; an explicit
		// role wins, so <button role=tab> is a tab, not a button.
		{"role button", browser.ControlFilter{Role: "Button"}, "#menu,#signin,#go,#clr,#fake"},
		{"role tab", browser.ControlFilter{Role: "tab"}, "#tab1,#tab2"},
		{"kind", browser.ControlFilter{Kind: "submit"}, "#go"},
		{"kind interactive", browser.ControlFilter{Kind: "interactive"}, "#span"},
		{"all three", browser.ControlFilter{Text: "sign", Role: "button", Kind: "button"}, "#signin"},
		{"no match", browser.ControlFilter{Text: "checkout"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := b.FilterControls(ctx, req(srv.URL), tc.f)
			if err != nil {
				t.Fatalf("filter: %v", err)
			}
			if s := selectors(got); s != tc.want {
				t.Errorf("selectors = %q, want %q", s, tc.want)
			}
		})
	}

	_, err = b.FilterControls(ctx, req(srv.URL), browser.ControlFilter{Kind: "textbox"})
	var be *browser.Error
	if !errors.As(err, &be) || be.Code != browser.ErrBadInput || !strings.Contains(be.Message, "role-button") {
		t.Errorf("unknown kind: err = %v, want a bad-input error listing the kinds", err)
	}
}
