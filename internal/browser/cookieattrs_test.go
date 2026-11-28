package browser_test

import (
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/browser"
	"github.com/christopherdavenport/unblink/internal/page"
	"github.com/christopherdavenport/unblink/internal/session"
)

func cookieSession(t *testing.T) *browser.Browser {
	t.Helper()
	b := newBrowser(t)
	if _, err := b.NewSession("s", session.Config{}); err != nil {
		t.Fatal(err)
	}
	return b
}

// set takes the attributes a server could send; list shows them back, HttpOnly
// cookies included.
func TestCookiesSetAttributesAndList(t *testing.T) {
	b := cookieSession(t)
	const app = "https://www.example.com/app/page"
	exp := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	res, err := b.Cookies("s", "set", app, []browser.CookieInput{
		{Name: "sid", Value: "s1", Domain: "example.com", Path: "/", Secure: true, HTTPOnly: true, SameSite: "lax", Expires: exp},
		{Name: "pref", Value: "p", MaxAge: 3600},
	}, nil)
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	byName := map[string]browser.CookieOut{}
	for _, c := range res.Cookies {
		byName[c.Name] = c
	}
	sid, pref := byName["sid"], byName["pref"]
	if sid != (browser.CookieOut{Name: "sid", Value: "s1", Domain: "example.com", Path: "/", Secure: true, HTTPOnly: true, SameSite: "Lax", Expires: exp}) {
		t.Errorf("sid = %+v", sid)
	}
	if pref.Domain != "www.example.com" || !pref.HostOnly || pref.Path != "/app" || pref.Expires == "" || pref.HTTPOnly || pref.Secure {
		t.Errorf("pref = %+v, want host-only on the default path with an expiry", pref)
	}
	// A subdomain sees the domain cookie but not the host-only one.
	res, _ = b.Cookies("s", "list", "https://api.example.com/", nil, nil)
	if len(res.Cookies) != 1 || res.Cookies[0].Name != "sid" {
		t.Errorf("api.example.com sees %+v, want only sid", res.Cookies)
	}
}

func TestCookiesSetRejects(t *testing.T) {
	b := cookieSession(t)
	for _, tc := range []struct {
		name string
		url  string
		in   browser.CookieInput
		want string
	}{
		{"public suffix", "https://shop.example.co.uk/", browser.CookieInput{Name: "a", Domain: ".co.uk"}, "public suffix"},
		{"foreign domain", "https://example.com/", browser.CookieInput{Name: "a", Domain: "other.com"}, "does not domain-match"},
		{"secure on http", "http://example.com/", browser.CookieInput{Name: "a", Secure: true}, "secure origin"},
		{"bad expires", "https://example.com/", browser.CookieInput{Name: "a", Expires: "tomorrow"}, "RFC 3339"},
		{"past expires", "https://example.com/", browser.CookieInput{Name: "a", Expires: "2001-01-01T00:00:00Z"}, "in the past"},
		{"both lifetimes", "https://example.com/", browser.CookieInput{Name: "a", Expires: "2099-01-01T00:00:00Z", MaxAge: 5}, "not both"},
		{"negative max_age", "https://example.com/", browser.CookieInput{Name: "a", MaxAge: -1}, "positive"},
		{"samesite none", "https://example.com/", browser.CookieInput{Name: "a", SameSite: "None"}, "needs secure"},
		{"samesite junk", "https://example.com/", browser.CookieInput{Name: "a", SameSite: "loose"}, "Strict, Lax or None"},
		{"no name", "https://example.com/", browser.CookieInput{Value: "v"}, "name is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := b.Cookies("s", "set", tc.url, []browser.CookieInput{tc.in}, nil)
			if got := browser.Classify(err).Code; got != browser.ErrBadInput || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q (%v), want bad_input containing %q", got, err, tc.want)
			}
		})
	}
	if _, err := b.Cookies("s", "list", "https://example.com/", nil, []string{"a"}); browser.Classify(err).Code != browser.ErrBadInput {
		t.Errorf("names on list: %v", err)
	}
}

func TestCookiesClearNames(t *testing.T) {
	b := cookieSession(t)
	const u = "https://example.com/"
	if _, err := b.Cookies("s", "set", u, []browser.CookieInput{
		{Name: "sid", Value: "1", Path: "/"}, {Name: "theme", Value: "dark", Path: "/"}, {Name: "lang", Value: "en", Path: "/", HTTPOnly: true},
	}, nil); err != nil {
		t.Fatal(err)
	}
	cr, err := b.Cookies("s", "clear", u, nil, []string{"sid", "lang"})
	if err != nil || cr.Cleared != 2 {
		t.Fatalf("clear = %+v, %v; want 2 cleared", cr, err)
	}
	res, _ := b.Cookies("s", "list", u, nil, nil)
	if len(res.Cookies) != 1 || res.Cookies[0].Name != "theme" {
		t.Errorf("left %+v, want theme only", res.Cookies)
	}
}

func TestFilterRequests(t *testing.T) {
	reqs := []page.NetRequest{
		{Method: "GET", URL: "https://a.test/app.js", Status: 200, Type: "js"},
		{Method: "GET", URL: "https://a.test/API/items", Status: 200, Type: "xhr"},
		{Method: "POST", URL: "https://a.test/api/save", Status: 500, Type: "xhr"},
		{Method: "GET", URL: "https://a.test/api/missing", Status: 404, Type: "xhr"},
		{Method: "GET", URL: "http://10.0.0.1/api/x", Failed: true, Err: "blocked", Type: "xhr"},
	}
	urls := func(f browser.RequestFilter) []string {
		t.Helper()
		out, err := browser.FilterRequests(reqs, f)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		var u []string
		for _, r := range out {
			u = append(u, r.URL[strings.LastIndex(r.URL, "/")+1:])
		}
		return u
	}
	for _, tc := range []struct {
		name string
		f    browser.RequestFilter
		want string
	}{
		{"none", browser.RequestFilter{}, "app.js items save missing x"},
		{"types", browser.RequestFilter{Types: []string{" XHR "}}, "items save missing x"},
		{"url case-insensitive", browser.RequestFilter{URLContains: "/api/"}, "items save missing x"},
		{"errors", browser.RequestFilter{StatusMin: 400}, "save missing"},
		{"range", browser.RequestFilter{StatusMin: 400, StatusMax: 499}, "missing"},
		{"max drops no-response", browser.RequestFilter{StatusMax: 299}, "app.js items"},
		{"failed", browser.RequestFilter{FailedOnly: true}, "x"},
		{"combined", browser.RequestFilter{Types: []string{"xhr"}, URLContains: "save", StatusMin: 500}, "save"},
	} {
		if got := strings.Join(urls(tc.f), " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, f := range []browser.RequestFilter{{StatusMin: 500, StatusMax: 400}, {StatusMin: -1}, {StatusMax: 1000}} {
		if _, err := browser.FilterRequests(reqs, f); browser.Classify(err).Code != browser.ErrBadInput {
			t.Errorf("%+v: err = %v, want bad_input", f, err)
		}
	}
}
