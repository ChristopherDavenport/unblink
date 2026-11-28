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

// TestTrackingJarRecordsHttpOnly confirms the HttpOnly tracking that lets the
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
		{Name: "sid", Value: "s", HttpOnly: true, Path: "/", Domain: "example.com"},
		{Name: "theme", Value: "dark", Path: "/"},
	})
	if got := scriptPairs(tj, "https://example.com/"); !slices.Equal(got, []string{"theme=dark"}) {
		t.Errorf("script sees %v, want only theme=dark", got)
	}
	// A subdomain read still hides the domain-scoped HttpOnly cookie.
	if got := scriptPairs(tj, "https://app.example.com/"); len(got) != 0 {
		t.Errorf("subdomain script read sees %v, want nothing", got)
	}
}

// TestScriptWriteCannotUnmaskHttpOnly covers RFC 6265bis 5.6's non-HTTP API
// rules. The HttpOnly flag once lived in a per-name set that any same-named
// write cleared, so writing sid on another path exposed the server's HttpOnly sid.
func TestScriptWriteCannotUnmaskHttpOnly(t *testing.T) {
	const site = "https://www.example.com/"
	fresh := func(t *testing.T) *trackingJar {
		t.Helper()
		c, err := New()
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		tj := c.Jar().(*trackingJar)
		tj.SetCookies(jarURL(t, site), []*http.Cookie{{Name: "sid", Value: "secret", Path: "/", HttpOnly: true}})
		return tj
	}
	script := func(t *testing.T, tj *trackingJar, raw string, cks ...*http.Cookie) {
		t.Helper()
		tj.SetCookiesFromScript(jarURL(t, raw), cks)
	}
	all := func(t *testing.T, tj *trackingJar, raw string) []string {
		t.Helper()
		var out []string
		for _, ck := range tj.Cookies(jarURL(t, raw)) {
			out = append(out, ck.Name+"="+ck.Value)
		}
		return out
	}

	t.Run("same name on another path", func(t *testing.T) {
		tj := fresh(t)
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "x", Path: "/zzz"})
		if got := scriptPairs(tj, site); len(got) != 0 {
			t.Errorf("script read at / sees %v, want nothing", got)
		}
		// Both entries are sent at /zzz; the script sees only its own.
		if got := all(t, tj, site+"zzz"); !slices.Equal(got, []string{"sid=x", "sid=secret"}) {
			t.Errorf("jar sends %v at /zzz", got)
		}
		if got := scriptPairs(tj, site+"zzz"); !slices.Equal(got, []string{"sid=x"}) {
			t.Errorf("script read at /zzz sees %v, want [sid=x]", got)
		}
	})
	t.Run("overwrite, delete and Domain twin are ignored", func(t *testing.T) {
		tj := fresh(t)
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "forged", Path: "/"})
		script(t, tj, site+"a/b", &http.Cookie{Name: "sid", Value: "dflt"}) // default path /a: a new entry
		script(t, tj, site, &http.Cookie{Name: "sid", Path: "/", MaxAge: -1})
		script(t, tj, site, &http.Cookie{Name: "sid", Path: "/", Expires: time.Now().Add(-time.Hour)})
		// The stdlib keys host-only and Domain=host cookies alike, so this would replace it.
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "twin", Path: "/", Domain: "www.example.com"})
		if got := all(t, tj, site); !slices.Equal(got, []string{"sid=secret"}) {
			t.Errorf("jar sends %v at /, want the untouched HttpOnly cookie", got)
		}
		if got := scriptPairs(tj, site+"a/"); !slices.Equal(got, []string{"sid=dflt"}) {
			t.Errorf("script read at /a/ sees %v, want [sid=dflt]", got)
		}
	})
	t.Run("HttpOnly-flagged write is ignored", func(t *testing.T) {
		tj := fresh(t)
		script(t, tj, site, &http.Cookie{Name: "late", Value: "1", Path: "/", HttpOnly: true})
		if got := all(t, tj, site); slices.Contains(got, "late=1") {
			t.Errorf("an HttpOnly script write was stored: %v", got)
		}
	})
	t.Run("parent-domain HttpOnly stays hidden beside a host cookie", func(t *testing.T) {
		tj := fresh(t)
		tj.SetCookies(jarURL(t, site), []*http.Cookie{{Name: "tok", Value: "p", Path: "/", Domain: "example.com", HttpOnly: true}})
		script(t, tj, "https://app.example.com/", &http.Cookie{Name: "tok", Value: "mine", Path: "/"})
		if got := scriptPairs(tj, "https://app.example.com/"); !slices.Equal(got, []string{"tok=mine"}) {
			t.Errorf("script read sees %v, want [tok=mine]", got)
		}
	})
	t.Run("same name and value on two entries", func(t *testing.T) {
		tj := fresh(t)
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "secret", Path: "/a"})
		if got := scriptPairs(tj, site+"a"); !slices.Equal(got, []string{"sid=secret"}) {
			t.Errorf("script read at /a sees %v, want the script's own entry once", got)
		}
	})
	t.Run("HTTP may replace an HttpOnly cookie", func(t *testing.T) {
		tj := fresh(t)
		tj.SetCookies(jarURL(t, site), []*http.Cookie{{Name: "sid", Value: "open", Path: "/"}})
		if got := scriptPairs(tj, site); !slices.Equal(got, []string{"sid=open"}) {
			t.Errorf("script read sees %v, want [sid=open]", got)
		}
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "mine", Path: "/"})
		if got := scriptPairs(tj, site); !slices.Equal(got, []string{"sid=mine"}) {
			t.Errorf("script could not overwrite a non-HttpOnly cookie: %v", got)
		}
	})
	t.Run("expired HttpOnly entry no longer blocks", func(t *testing.T) {
		tj := fresh(t)
		k := entryKey{domain: "www.example.com", path: "/", name: "sid"}
		e := tj.entries[k]
		e.expires = time.Now().Add(-time.Second)
		tj.entries[k] = e
		script(t, tj, site, &http.Cookie{Name: "sid", Value: "mine", Path: "/"})
		if got := all(t, tj, site); !slices.Equal(got, []string{"sid=mine"}) {
			t.Errorf("jar sends %v, want the script's cookie", got)
		}
	})
}

func scriptPairs(tj *trackingJar, raw string) []string {
	u, _ := url.Parse(raw)
	var out []string
	for _, ck := range tj.ScriptCookies(u) {
		out = append(out, ck.Name+"="+ck.Value)
	}
	return out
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
		var script, wantScript []string
		for _, ck := range tj.ScriptCookies(u) {
			script = append(script, ck.Name)
		}
		for _, n := range want {
			if n != "ho" { // the fixture's one HttpOnly cookie
				wantScript = append(wantScript, n)
			}
		}
		if !slices.Equal(script, wantScript) {
			t.Errorf("%s: script sees %v, want %v", raw, script, wantScript)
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
	keep := "https://www.example.com/keep"
	if !jarHas(jar.Cookies(jarURL(t, keep)), "ho2") || slices.Contains(scriptPairs(tj, keep), "ho2=1") {
		t.Error("an HttpOnly cookie on a path the clear could not see lost its entry or its marker")
	}
}
