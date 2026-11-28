package fetch

import (
	"net/http"
	"net/url"
	"slices"
	"sort"
	"testing"
	"time"
)

// TestPublicSuffixJarRejectsSupercookie confirms unblink's actual cookie jar (built
// by New with publicsuffix.List) refuses a cookie scoped to a public suffix —
// otherwise `Domain=.com` would be a supercookie readable by every *.com site —
// while a legitimate registrable-domain cookie is stored and shared with subdomains.
// The rejection is stdlib behavior, but this locks that unblink keeps the
// PublicSuffixList wired into its jar construction.
func TestPublicSuffixJarRejectsSupercookie(t *testing.T) {
	c, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	jar := c.Jar()
	com := jarURL(t, "https://example.com/")

	jar.SetCookies(com, []*http.Cookie{{Name: "super", Value: "x", Domain: ".com", Path: "/"}})
	if got := jar.Cookies(jarURL(t, "https://evil.com/")); len(got) != 0 {
		t.Errorf("public-suffix (.com) cookie leaked cross-site: evil.com got %v", got)
	}

	jar.SetCookies(com, []*http.Cookie{{Name: "ok", Value: "y", Domain: "example.com", Path: "/"}})
	if !jarHas(jar.Cookies(jarURL(t, "https://sub.example.com/")), "ok") {
		t.Error("legitimate example.com cookie was not shared with sub.example.com")
	}
	if jarHas(jar.Cookies(jarURL(t, "https://evil.com/")), "ok") {
		t.Error("example.com cookie leaked to evil.com")
	}
}

// TestTrackingJarRecordsHttpOnly confirms the HttpOnly-name tracking that lets the
// document.cookie bridge hide HttpOnly cookies (the stdlib jar drops the flag on
// read, so without this an HttpOnly session cookie would be visible to page JS).
func TestTrackingJarRecordsHttpOnly(t *testing.T) {
	c, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tj, ok := c.Jar().(*trackingJar)
	if !ok {
		t.Fatalf("jar is %T, want *trackingJar", c.Jar())
	}
	tj.SetCookies(jarURL(t, "https://example.com/"), []*http.Cookie{
		{Name: "sid", Value: "s", HttpOnly: true, Path: "/"},
		{Name: "theme", Value: "dark", Path: "/"},
	})
	if !tj.IsHTTPOnly("example.com", "sid") {
		t.Error("HttpOnly cookie sid was not recorded")
	}
	if tj.IsHTTPOnly("example.com", "theme") {
		t.Error("non-HttpOnly cookie theme was wrongly recorded as HttpOnly")
	}
	// A subdomain read still hides the domain-scoped HttpOnly cookie.
	if !tj.IsHTTPOnly("app.example.com", "sid") {
		t.Error("HttpOnly sid not hidden for a subdomain read")
	}
}

func jarURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return u
}

func jarHas(cks []*http.Cookie, name string) bool {
	for _, ck := range cks {
		if ck.Name == name {
			return true
		}
	}
	return false
}

// jarFixture stores a spread of cookies the stdlib jar keys differently: narrow and
// default paths, parent-domain cookies, a parent's host-only cookie sharing a name
// with a child's, Secure, localhost, an IP host, public-suffix and foreign Domain
// attributes (rejected), and deletions by Max-Age and by a past Expires.
func jarFixture(t *testing.T) *Client {
	t.Helper()
	c, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	jar := c.Jar()
	past := time.Now().Add(-time.Hour)
	set := func(raw string, cks ...*http.Cookie) { jar.SetCookies(jarURL(t, raw), cks) }
	set("https://example.com/", &http.Cookie{Name: "sid", Value: "parent", Path: "/"})
	set("https://WWW.Example.com:8443/app/page",
		&http.Cookie{Name: "sid", Value: "www", Path: "/"},
		&http.Cookie{Name: "narrow", Value: "1", Path: "/app"},
		&http.Cookie{Name: "slash", Value: "1", Path: "/app/"},
		&http.Cookie{Name: "dflt", Value: "1"},
		&http.Cookie{Name: "badpath", Value: "1", Path: "app"},
		&http.Cookie{Name: "wide", Value: "1", Path: "/", Domain: ".EXAMPLE.com"},
		&http.Cookie{Name: "sec", Value: "1", Path: "/", Secure: true},
		&http.Cookie{Name: "ho", Value: "1", Path: "/", HttpOnly: true},
		&http.Cookie{Name: "super", Value: "x", Path: "/", Domain: "com"},
		&http.Cookie{Name: "foreign", Value: "x", Path: "/", Domain: "evil.com"},
		&http.Cookie{Name: "trail", Value: "x", Path: "/", Domain: "example.com."},
		&http.Cookie{Name: "gone", Value: "x", Path: "/"},
		&http.Cookie{Name: "stale", Value: "x", Path: "/"},
	)
	set("https://www.example.com/",
		&http.Cookie{Name: "gone", Path: "/", MaxAge: -1},
		&http.Cookie{Name: "stale", Path: "/", Expires: past},
	)
	set("https://a.b.example.com/", &http.Cookie{Name: "deep", Value: "1", Path: "/", Domain: "b.example.com"})
	set("http://localhost:9000/", &http.Cookie{Name: "lsec", Value: "1", Path: "/", Secure: true})
	set("http://127.0.0.1/x/y", &http.Cookie{Name: "ip", Value: "1", Domain: "127.0.0.1"})
	set("https://com/", &http.Cookie{Name: "psl", Value: "1", Path: "/", Domain: "com"}) // host == suffix: host-only
	return c
}

var jarQueries = []string{
	"https://www.example.com/app/page",
	"https://www.example.com/app",
	"https://www.example.com/app/",
	"https://www.example.com/apps",
	"http://www.example.com/app/x",
	"https://www.example.com.:443/",
	"https://example.com/",
	"https://other.example.com/app/z",
	"https://a.b.example.com/q",
	"https://b.example.com/",
	"http://localhost:9000/",
	"http://127.0.0.1/x/z",
	"http://127.0.0.1/",
	"https://com/",
	"https://evil.com/",
	"ftp://www.example.com/app/",
}

// TestTrackedEntriesMatchStdlibVisibility is the differential guard on the
// entries mirror: for every query URL, the entries the tracking jar predicts are
// visible must be exactly the cookies the wrapped net/http/cookiejar sends.
func TestTrackedEntriesMatchStdlibVisibility(t *testing.T) {
	c := jarFixture(t)
	tj := c.Jar().(*trackingJar)
	for _, raw := range jarQueries {
		u := jarURL(t, raw)
		var want []string
		for _, ck := range tj.Cookies(u) {
			want = append(want, ck.Name)
		}
		var got []string
		if host, ok := jarHost(u); ok {
			path := u.Path
			if path == "" {
				path = "/"
			}
			for k, e := range tj.entries {
				if e.visible(k, u.Scheme == "https", host, path) {
					got = append(got, k.name)
				}
			}
		}
		sort.Strings(want)
		sort.Strings(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: tracked visible = %v, stdlib sends %v", raw, got, want)
		}
	}
}

// TestClearCookiesRemovesExactlyWhatURLSees clears from each query URL in turn on
// a fresh fixture: afterwards the URL sees nothing, the reported count is what it
// saw before, and every other query URL lost only cookies the cleared URL saw.
func TestClearCookiesRemovesExactlyWhatURLSees(t *testing.T) {
	names := func(cks []*http.Cookie) map[string]int {
		m := map[string]int{}
		for _, ck := range cks {
			m[ck.Name+"="+ck.Value]++
		}
		return m
	}
	for _, raw := range jarQueries {
		t.Run(raw, func(t *testing.T) {
			c := jarFixture(t)
			jar := c.Jar()
			u := jarURL(t, raw)
			seen := names(jar.Cookies(u))
			before := map[string]map[string]int{}
			for _, q := range jarQueries {
				before[q] = names(jar.Cookies(jarURL(t, q)))
			}
			n := 0
			for _, v := range seen {
				n += v
			}
			if got := c.ClearCookies(u); got != n {
				t.Errorf("ClearCookies = %d, want %d", got, n)
			}
			if left := jar.Cookies(u); len(left) != 0 {
				t.Errorf("still visible after clear: %v", left)
			}
			for _, q := range jarQueries {
				after := names(jar.Cookies(jarURL(t, q)))
				for ck, cnt := range before[q] {
					if after[ck] < cnt && seen[ck] == 0 {
						t.Errorf("%s lost %s, which %s could not see", q, ck, raw)
					}
				}
			}
		})
	}
}

// A Secure cookie is invisible over plain http, so clearing from http must keep
// it; the HttpOnly marker of a cookie the clear did not touch stays in place.
func TestClearCookiesKeepsUnseenSecureAndHttpOnly(t *testing.T) {
	c := jarFixture(t)
	jar := c.Jar()
	c.ClearCookies(jarURL(t, "http://www.example.com/"))
	if !jarHas(jar.Cookies(jarURL(t, "https://www.example.com/")), "sec") {
		t.Error("Secure cookie was cleared by a plain-http clear that could not see it")
	}
	jar.SetCookies(jarURL(t, "https://www.example.com/"), []*http.Cookie{{Name: "ho2", Value: "1", Path: "/keep", HttpOnly: true}})
	c.ClearCookies(jarURL(t, "https://www.example.com/app/"))
	tj := jar.(*trackingJar)
	if !jarHas(jar.Cookies(jarURL(t, "https://www.example.com/keep")), "ho2") || !tj.IsHTTPOnly("www.example.com", "ho2") {
		t.Error("an HttpOnly cookie on a path the clear could not see lost its entry or its marker")
	}
}
