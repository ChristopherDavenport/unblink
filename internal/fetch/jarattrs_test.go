package fetch

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func newJarClient(t *testing.T) (*Client, *trackingJar) {
	t.Helper()
	c, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, c.Jar().(*trackingJar)
}

func pairs(cks []*http.Cookie) []string {
	var out []string
	for _, ck := range cks {
		out = append(out, ck.Name+"="+ck.Value)
	}
	slices.Sort(out)
	return out
}

// RFC 6265bis 5.7: an insecure origin cannot set a Secure cookie, nor set one
// that would overwrite, shadow or delete a live Secure cookie whose domain and
// path cover it — from a response or from document.cookie alike.
func TestInsecureOriginCannotTouchSecureCookies(t *testing.T) {
	c, tj := newJarClient(t)
	jar := c.Jar()
	https := jarURL(t, "https://www.example.com/")
	jar.SetCookies(https, []*http.Cookie{{Name: "sid", Value: "secure", Path: "/", Domain: "example.com", Secure: true}})

	plain := jarURL(t, "http://www.example.com/app/page")
	jar.SetCookies(plain, []*http.Cookie{
		{Name: "sid", Value: "overwrite", Path: "/", Domain: "example.com"},
		{Name: "sid", Value: "shadow", Path: "/app"}, // host-only, narrower path: still covered
		{Name: "sid", Path: "/", Domain: "example.com", MaxAge: -1},
		{Name: "flag", Value: "1", Path: "/", Secure: true},
		{Name: "theme", Value: "dark", Path: "/"},
	})
	tj.SetCookiesFromScript(plain, []*http.Cookie{{Name: "sid", Value: "script", Path: "/"}})
	if got, want := pairs(jar.Cookies(https)), []string{"sid=secure", "theme=dark"}; !slices.Equal(got, want) {
		t.Errorf("https sees %v, want %v", got, want)
	}
	if got, want := pairs(jar.Cookies(plain)), []string{"theme=dark"}; !slices.Equal(got, want) {
		t.Errorf("http sees %v, want %v", got, want)
	}

	// A Secure cookie on an unrelated domain does not block the name here, and
	// an https origin may overwrite its own Secure cookie.
	jar.SetCookies(jarURL(t, "https://other.test/"), []*http.Cookie{{Name: "id", Value: "o", Path: "/", Secure: true}})
	jar.SetCookies(plain, []*http.Cookie{{Name: "id", Value: "here", Path: "/"}})
	jar.SetCookies(https, []*http.Cookie{{Name: "sid", Value: "rotated", Path: "/", Domain: "example.com", Secure: true}})
	if got, want := pairs(jar.Cookies(https)), []string{"id=here", "sid=rotated", "theme=dark"}; !slices.Equal(got, want) {
		t.Errorf("https sees %v, want %v", got, want)
	}

	// localhost and loopback are secure origins over plain http.
	for _, raw := range []string{"http://localhost:8080/", "http://127.0.0.1:8080/"} {
		jar.SetCookies(jarURL(t, raw), []*http.Cookie{{Name: "lsec", Value: "1", Path: "/", Secure: true}})
		if !jarHas(jar.Cookies(jarURL(t, raw)), "lsec") {
			t.Errorf("%s could not set a Secure cookie", raw)
		}
	}
}

func TestSetCookiesCheckedRejects(t *testing.T) {
	future := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name, url string
		ck        http.Cookie
		want      string
	}{
		{"public suffix", "https://www.example.co.uk/", http.Cookie{Name: "a", Domain: "co.uk"}, "public suffix"},
		{"foreign domain", "https://www.example.com/", http.Cookie{Name: "a", Domain: "evil.com"}, "does not domain-match"},
		{"sibling", "https://www.example.com/", http.Cookie{Name: "a", Domain: "api.example.com"}, "does not domain-match"},
		{"ip host", "https://10.0.0.1/", http.Cookie{Name: "a", Domain: "10.0.0.2"}, "does not domain-match"},
		{"secure over http", "http://www.example.com/", http.Cookie{Name: "a", Secure: true}, "secure origin"},
		{"relative path", "https://www.example.com/", http.Cookie{Name: "a", Path: "app"}, "must start with /"},
		{"bad name", "https://www.example.com/", http.Cookie{Name: "a b"}, "invalid"},
		{"no name", "https://www.example.com/", http.Cookie{}, "name is required"},
		{"bad value", "https://www.example.com/", http.Cookie{Name: "a", Value: "x;y", Expires: future}, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newJarClient(t)
			u := jarURL(t, tc.url)
			ok := &http.Cookie{Name: "first", Value: "1", Path: "/"}
			ck := tc.ck
			err := c.SetCookiesChecked(u, []*http.Cookie{ok, &ck})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			if got := c.Jar().Cookies(u); len(got) != 0 {
				t.Errorf("a failed set stored %v; it must store nothing", pairs(got))
			}
		})
	}

	c, _ := newJarClient(t)
	_ = c.SetCookiesChecked(jarURL(t, "https://www.example.com/"), []*http.Cookie{{Name: "sid", Value: "s", Path: "/", Secure: true}})
	err := c.SetCookiesChecked(jarURL(t, "http://www.example.com/"), []*http.Cookie{{Name: "sid", Value: "x", Path: "/"}})
	if err == nil || !strings.Contains(err.Error(), "cannot overwrite") {
		t.Errorf("http overwrite of a Secure cookie: err = %v", err)
	}
}

// CookieDetails lists what a URL is sent with the attributes it was stored
// under, HttpOnly cookies included.
func TestCookieDetails(t *testing.T) {
	c, _ := newJarClient(t)
	u := jarURL(t, "https://www.example.com/app/page")
	exp := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	if err := c.SetCookiesChecked(u, []*http.Cookie{
		{Name: "sid", Value: "s", Path: "/", Domain: "example.com", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: exp},
		{Name: "pref", Value: "p"},
		{Name: "pref", Value: "root", Path: "/"},
	}); err != nil {
		t.Fatal(err)
	}
	got := c.CookieDetails(u)
	want := []CookieDetail{
		{Name: "pref", Value: "p", Domain: "www.example.com", HostOnly: true, Path: "/app"},
		{Name: "sid", Value: "s", Domain: "example.com", Path: "/", Secure: true, HTTPOnly: true, SameSite: "Strict", Expires: exp},
		{Name: "pref", Value: "root", Domain: "www.example.com", HostOnly: true, Path: "/"},
	}
	if len(got) != len(want) {
		t.Fatalf("details = %+v, want %+v", got, want)
	}
	for _, w := range want {
		if !slices.ContainsFunc(got, func(g CookieDetail) bool {
			return g.Name == w.Name && g.Value == w.Value && g.Expires.Equal(w.Expires) && withoutTime(g) == withoutTime(w)
		}) {
			t.Errorf("missing %+v in %+v", w, got)
		}
	}
	if got[0].Path != "/app" {
		t.Errorf("longer path should come first: %+v", got)
	}
	// A plain-http URL is not sent the Secure cookie.
	for _, d := range c.CookieDetails(jarURL(t, "http://www.example.com/app/page")) {
		if d.Name == "sid" {
			t.Error("http listing shows the Secure cookie")
		}
	}
}

func withoutTime(d CookieDetail) CookieDetail { d.Expires = time.Time{}; return d }

func TestClearCookiesByName(t *testing.T) {
	c, _ := newJarClient(t)
	u := jarURL(t, "https://www.example.com/app/page")
	jar := c.Jar()
	jar.SetCookies(u, []*http.Cookie{
		{Name: "sid", Value: "1", Path: "/"},
		{Name: "sid", Value: "2", Path: "/app"},
		{Name: "theme", Value: "dark", Path: "/"},
		{Name: "lang", Value: "en", Path: "/", HttpOnly: true},
	})
	if n := c.ClearCookies(u, "sid", "lang", "absent"); n != 3 {
		t.Errorf("cleared %d, want 3", n)
	}
	if got, want := pairs(jar.Cookies(u)), []string{"theme=dark"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}
