package browser_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

const defaultSuccessfulFields = "absent=Display+text&default_check=on&empty_check=&explicit=&implicit=&legend=kept&note=&repeat=one&repeat=two&some=one&some="

type formRequest struct {
	method, path, data string
}

type formRequests struct {
	mu  sync.Mutex
	log []formRequest
}

func (r *formRequests) snapshot() []formRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]formRequest(nil), r.log...)
}

func (r *formRequests) expectOnly(t *testing.T, before int, want formRequest) {
	t.Helper()
	got := r.snapshot()[before:]
	if len(got) != 1 || got[0] != want {
		t.Errorf("outgoing requests = %#v, want %#v only", got, want)
	}
}

func successfulForm(t *testing.T) (context.Context, *browser.Browser, *formRequests) {
	t.Helper()
	html, err := os.ReadFile("testdata/forms-successful.html")
	if err != nil {
		t.Fatal(err)
	}
	return countedForm(t, string(html))
}

// countedForm records every request, including unexpected methods and paths.
func countedForm(t *testing.T, html string) (context.Context, *browser.Browser, *formRequests) {
	t.Helper()
	requests := &formRequests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := r.URL.RawQuery
		var readErr error
		if r.Method == http.MethodPost {
			var body []byte
			body, readErr = io.ReadAll(r.Body)
			data = string(body)
		}
		requests.mu.Lock()
		requests.log = append(requests.log, formRequest{r.Method, r.URL.Path, data})
		requests.mu.Unlock()
		if readErr != nil {
			http.Error(w, "fixture read failed", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, html)
		case "/post", "/get":
			_, _ = io.WriteString(w, "<!doctype html><title>Done</title>")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	b, err := browser.New(browser.WithAllowPrivate(true))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := b.Browse(ctx, browser.Request{SessionID: "form", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	return ctx, b, requests
}

func TestSubmitSuccessfulControlsDefault(t *testing.T) {
	ctx, b, requests := successfulForm(t)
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
	before := len(requests.snapshot())
	if _, err := b.Submit(ctx, "form", "filters", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	requests.expectOnly(t, before, formRequest{http.MethodPost, "/post", defaultSuccessfulFields})
}

func TestSubmitSuccessfulControlsLegacySelection(t *testing.T) {
	ctx, b, requests := successfulForm(t)
	values := map[string]string{
		"op": "Apply", "note": "updated", "repeat": "override", "blocked": "ignored",
		"reset": "ignored", "ordinary": "ignored", "legacy": "kept",
	}
	before := len(requests.snapshot())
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
	requests.expectOnly(t, before, formRequest{http.MethodPost, "/post", want.Encode()})
}

func TestSubmitSuccessfulControlsIgnoresInertTemplate(t *testing.T) {
	ctx, b, requests := countedForm(t, `
		<form id="filters" action="/post" method="post">
			<input name="q" value="one">
			<button name="op" value="Apply" id="real">Apply</button>
			<template>
				<button name="op" value="Apply" id="ghost">Apply</button>
				<input name="ghost" type="hidden" value="">
			</template>
		</form>`)
	forms, err := b.Forms(ctx, browser.Request{SessionID: "form", UseCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	if fields := forms[0].Fields; len(fields) != 2 || fields[1].Selector != "#real" {
		t.Errorf("form fields = %+v, want q and #real only", fields)
	}
	before := len(requests.snapshot())
	if _, err := b.Submit(ctx, "form", "filters", map[string]string{"op": "Apply"}, nil, false); err != nil {
		t.Fatal(err)
	}
	got := requests.snapshot()[before:]
	want := formRequest{http.MethodPost, "/post", "op=Apply&q=one"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("outgoing requests = %#v, want %#v only", got, want)
	}
}

func TestSubmitSuccessfulControlsGet(t *testing.T) {
	for _, tc := range []struct {
		name, submitter, want string
		values                map[string]string
	}{
		{"ordinary override at disabled name", "", "empty=&line=1&line=2&search=blue", map[string]string{"search": "blue", "disabled_only": "ignored"}},
		{"whitespace in name", " apply ", "+apply+=Spaced&empty=&line=1&line=2&search=initial", nil},
		{"name without whitespace", "apply", "apply=Plain&empty=&line=1&line=2&search=initial", nil},
		{"data and chosen action share a name", "#choose", "empty=&line=1&line=2&search=Choose&search=blue", map[string]string{"search": "blue"}},
		{"matching enabled action takes priority", "", "empty=&line=1&line=2&search=Choose&search=initial", map[string]string{"search": "Choose"}},
		{"only disabled action has this value", "", "empty=&line=1&line=2&search=Disabled", map[string]string{"search": "Disabled"}},
		{"nonmatching value with enabled action", "", "empty=&line=1&line=2&search=green", map[string]string{"search": "green"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, b, requests := countedForm(t, `
				<form id="filters" action="/get" method="get">
					<button name="search" value="Disabled" disabled>Disabled</button>
					<button name="search" value="Choose" id="choose">Choose</button>
					<input name="search" value="initial">
					<input name="disabled_only" value="x" disabled>
					<select name="empty"><option value="">Empty</option></select>
					<input name="line" value="1"><input name="line" value="2">
					<button name=" apply " value="Spaced">Spaced</button>
					<button name="apply" value="Plain">Plain</button>
				</form>`)
			before := len(requests.snapshot())
			if _, err := b.SubmitWithSubmitter(ctx, "form", "filters", tc.submitter, tc.values, nil, false); err != nil {
				t.Fatal(err)
			}
			got := requests.snapshot()[before:]
			want := formRequest{http.MethodGet, "/get", tc.want}
			if len(got) != 1 || got[0] != want {
				t.Errorf("outgoing requests = %#v, want %#v only", got, want)
			}
		})
	}
}

func TestSubmitSuccessfulControlsOverrideSharedDisabledName(t *testing.T) {
	ctx, b, requests := countedForm(t, `
		<form id="filters" action="/get">
			<input name="search" value="initial">
			<button name="search" value="Disabled" disabled>Disabled</button>
		</form>`)
	before := len(requests.snapshot())
	if _, err := b.Submit(ctx, "form", "filters", map[string]string{"search": "blue"}, nil, false); err != nil {
		t.Fatal(err)
	}
	got := requests.snapshot()[before:]
	want := formRequest{http.MethodGet, "/get", "search=blue"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("outgoing requests = %#v, want %#v only", got, want)
	}
}

func TestSubmitSuccessfulControlsIgnoresInertOptions(t *testing.T) {
	ctx, b, requests := countedForm(t, `
		<form id="filters" action="/post" method="post">
			<select name="filter">
				<option value="" selected>Choose one</option>
				<template><option selected value="ghost">Inert choice</option></template>
				<option value="ready">Ready</option>
			</select>
			<select name="fallback">
				<template><option value="ghost">Inert fallback</option></template>
				<option value="">Choose one</option>
			</select>
			<select name="label"><option>Visible<template><span>ghost</span></template></option></select>
			<select name="tags" multiple>
				<option value="" selected>Blank</option>
				<template><option value="ghost" selected>Inert tag</option></template>
				<option value="blue" selected>Blue</option>
			</select>
		</form>
		<template><form id="ghost-form" action="/ghost"><input name="unused"></form></template>`)
	forms, err := b.Forms(ctx, browser.Request{SessionID: "form", UseCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(forms) == 0 || forms[0].ID != "filters" {
		t.Fatalf("forms = %+v, want filters", forms)
	}
	if len(forms) != 1 {
		t.Errorf("visible forms = %d, want only filters", len(forms))
	}
	want := map[string]struct {
		value   string
		options []string
	}{
		"filter":   {"", []string{"", "ready"}},
		"fallback": {"", []string{""}},
		"label":    {"Visible", []string{"Visible"}},
		"tags":     {"", []string{"", "blue"}},
	}
	for _, field := range forms[0].Fields {
		if expected, ok := want[field.Name]; !ok || !slices.Equal(field.Options, expected.options) || field.Value != expected.value {
			t.Errorf("field %q value = %q and options = %q, want %+v", field.Name, field.Value, field.Options, expected)
		}
		delete(want, field.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing fields: %v", want)
	}
	before := len(requests.snapshot())
	if _, err := b.Submit(ctx, "form", "filters", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	requests.expectOnly(t, before, formRequest{http.MethodPost, "/post", "fallback=&filter=&label=Visible&tags=&tags=blue"})
}
