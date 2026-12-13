package browser_test

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

const defaultSuccessfulFields = "absent=Display+text&default_check=on&empty_check=&explicit=&implicit=&legend=kept&note=&repeat=one&repeat=two&some=one&some="

func successfulForm(t *testing.T) (context.Context, *browser.Browser, func() string) {
	t.Helper()
	html, err := os.ReadFile("testdata/forms-successful.html")
	if err != nil {
		t.Fatal(err)
	}
	srv, posted := formSite(t, string(html))
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := b.Browse(ctx, browser.Request{SessionID: "form", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	return ctx, b, posted
}

func TestSubmitSuccessfulControlsDefault(t *testing.T) {
	ctx, b, posted := successfulForm(t)
	forms, err := b.Forms(ctx, browser.Request{SessionID: "form", UseCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, field := range forms[0].Fields {
		if field.Name == "implicit" && field.Value == "" && len(field.Options) == 1 && field.Options[0] == "" {
			found = true
		}
	}
	if !found {
		t.Error("the implicit empty option was not listed as empty")
	}
	if _, err := b.Submit(ctx, "form", "filters", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := posted(); got != defaultSuccessfulFields {
		t.Errorf("POST body = %q, want %q", got, defaultSuccessfulFields)
	}
}

func TestSubmitSuccessfulControlsLegacySelection(t *testing.T) {
	ctx, b, posted := successfulForm(t)
	values := map[string]string{
		"op": "Apply", "note": "updated", "repeat": "override", "blocked": "ignored",
		"reset": "ignored", "ordinary": "ignored", "legacy": "kept",
	}
	if _, err := b.Submit(ctx, "form", "filters", values, nil, false); err != nil {
		t.Fatal(err)
	}
	want, err := url.ParseQuery(defaultSuccessfulFields)
	if err != nil {
		t.Fatal(err)
	}
	want.Set("note", "updated")
	want.Set("repeat", "override")
	want.Set("legacy", "kept")
	want.Set("op", "Apply")
	if got := posted(); got != want.Encode() {
		t.Errorf("POST body = %q, want %q", got, want.Encode())
	}
}
