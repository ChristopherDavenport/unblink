package browser_test

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

func TestSubmitExplicitSuccessfulControl(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		add       url.Values
	}{
		{"selector", "#clear", url.Values{"op": {"Clear"}}},
		{"name and empty button value", "outside", url.Values{"outside": {""}}},
		{"image coordinates", "#image", url.Values{"image_pick.x": {"0"}, "image_pick.y": {"0"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, b, requests := successfulForm(t)
			before := len(requests.snapshot())
			if _, err := b.SubmitWithSubmitter(ctx, "form", "filters", tc.ref, nil, nil, false); err != nil {
				t.Fatal(err)
			}
			want, err := url.ParseQuery(defaultSuccessfulFields)
			if err != nil {
				t.Fatal(err)
			}
			for k, vs := range tc.add {
				want[k] = vs
			}
			requests.expectOnly(t, before, formRequest{http.MethodPost, "/post", want.Encode()})
		})
	}
}

func TestSubmitRejectsInvalidSubmitterWithoutRequest(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		values    map[string]string
		files     []browser.FilePart
	}{
		{name: "missing selector", ref: "#missing"},
		{name: "named reset is not a submitter", ref: "reset"},
		{name: "own disabled attribute", ref: "#duplicate"},
		{name: "inherited disabled fieldset", ref: "#blocked-action"},
		{name: "different form", ref: "#other-action"},
		{name: "ambiguous name", ref: "op"},
		{name: "conflicting name and selector", ref: "#apply", values: map[string]string{"op": "Clear"}},
		{name: "duplicate declared legacy values", values: map[string]string{"ambiguous": "Same"}},
		{name: "unknown legacy value", values: map[string]string{"op": "No such value"}},
		{name: "disabled legacy value", values: map[string]string{"blocked_action": "Blocked"}},
		{name: "two requested actions", values: map[string]string{"op": "Clear", "outside": ""}},
		{name: "alternate form route", ref: "#alternate"},
		{name: "disabled file field", files: []browser.FilePart{{Field: "disabled_file", Filename: "test.txt", Data: []byte("fixture")}}},
		{name: "disabled non-file field", files: []browser.FilePart{{Field: "blocked", Filename: "test.txt", Data: []byte("fixture")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, b, requests := successfulForm(t)
			before := len(requests.snapshot())
			_, err := b.SubmitWithSubmitter(ctx, "form", "filters", tc.ref, tc.values, tc.files, false)
			var input *browser.Error
			if !errors.As(err, &input) || input.Code != browser.ErrBadInput {
				t.Errorf("submit error = %v, want bad_input", err)
			}
			if got := requests.snapshot()[before:]; len(got) != 0 {
				t.Errorf("unexpected requests: %#v", got)
			}
		})
	}
}

func TestSubmitRejectsAmbiguousButtonWithSharedDataName(t *testing.T) {
	ctx, b, requests := countedForm(t, `
		<form id="filters" action="/get">
			<input name="search" value="initial">
			<button name="search" value="Apply">One</button>
			<button name="search" value="Apply">Two</button>
		</form>`)
	before := len(requests.snapshot())
	_, err := b.Submit(ctx, "form", "filters", map[string]string{"search": "Apply"}, nil, false)
	var input *browser.Error
	if !errors.As(err, &input) || input.Code != browser.ErrBadInput {
		t.Errorf("submit error = %v, want bad_input", err)
	}
	if got := requests.snapshot()[before:]; len(got) != 0 {
		t.Errorf("unexpected requests: %#v", got)
	}
}
