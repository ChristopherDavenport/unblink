package fetch

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// trackingJar wraps an http.CookieJar to remember each stored cookie's identity
// and the attributes the stdlib net/http/cookiejar drops on read. Its Cookies
// returns only Name=Value — no Domain, Path or HttpOnly — so without this a
// server-set HttpOnly session cookie would be readable by page JavaScript through
// document.cookie, contrary to real-browser behavior, and an exact delete could
// not name the (domain, path, name) an entry was stored under (see ClearCookies).
// All storage and public-suffix scoping stays in the wrapped jar.
//
// mu is held across the wrapped jar's calls too, so a script write's HttpOnly
// check and the write itself are one step against concurrent HTTP responses.
type trackingJar struct {
	http.CookieJar
	mu      sync.Mutex
	entries map[entryKey]entryInfo
}

// entryKey is a cookie's identity in net/http/cookiejar. HostOnly is not part of
// it there either: a host-only cookie of example.com and a Domain=example.com
// cookie are the same entry, the later write replacing the earlier.
type entryKey struct{ domain, path, name string }

// entryInfo is what deciding visibility and HttpOnly needs beyond the key. The
// value lets a read pair the jar's Name=Value results with entries; expires is
// zero for a session cookie.
type entryInfo struct {
	hostOnly, secure, httpOnly bool
	value                      string
	expires                    time.Time
}

func (e entryInfo) expired(now time.Time) bool {
	return !e.expires.IsZero() && !e.expires.After(now)
}

// wrapTrackingJar wraps inner unless it is nil or already a *trackingJar (clients
// share one jar via Client.Jar(), so re-wrapping must be idempotent).
func wrapTrackingJar(inner http.CookieJar) http.CookieJar {
	if inner == nil {
		return nil
	}
	if _, ok := inner.(*trackingJar); ok {
		return inner
	}
	return &trackingJar{CookieJar: inner, entries: make(map[entryKey]entryInfo)}
}

func (j *trackingJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.setLocked(u, cookies)
}

func (j *trackingJar) setLocked(u *url.URL, cookies []*http.Cookie) {
	if host, ok := jarHost(u); ok {
		now := time.Now()
		for _, ck := range cookies {
			j.recordEntry(host, u.Path, ck, now)
		}
	}
	j.CookieJar.SetCookies(u, cookies)
}

// SetCookiesFromScript stores cookies written through a non-HTTP API
// (document.cookie) under RFC 6265bis 5.6's rules for one: a cookie carrying
// HttpOnly is ignored, and so is one that would replace or delete a live HttpOnly
// entry (the same domain, path and name). Other entries are not touched.
func (j *trackingJar) SetCookiesFromScript(u *url.URL, cookies []*http.Cookie) {
	host, ok := jarHost(u)
	if !ok {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	kept := make([]*http.Cookie, 0, len(cookies))
	for _, ck := range cookies {
		if ck.HttpOnly {
			continue
		}
		key, _, ok := j.keyFor(host, u.Path, ck)
		if !ok {
			continue
		}
		if e, found := j.entries[key]; found && e.httpOnly && !e.expired(now) {
			continue
		}
		kept = append(kept, ck)
	}
	if len(kept) > 0 {
		j.setLocked(u, kept)
	}
}

// ScriptCookies returns the cookies a request to u would carry minus the
// HttpOnly ones: what document.cookie may show. The wrapped jar returns
// Name=Value pairs only, so each is paired with a visible entry of the same name
// and value, a non-HttpOnly one first; a pair no entry accounts for is withheld
// when any visible entry of that name is HttpOnly.
func (j *trackingJar) ScriptCookies(u *url.URL) []*http.Cookie {
	host, ok := jarHost(u)
	if !ok {
		return nil
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	https := u.Scheme == "https"
	j.mu.Lock()
	defer j.mu.Unlock()
	cs := j.Cookies(u)
	now := time.Now()
	type nameValue struct{ name, value string }
	// For each name=value, how many visible entries are (not) HttpOnly.
	plain := map[nameValue]int{}
	hidden := map[nameValue]int{}
	httpOnlyName := map[string]bool{}
	for k, e := range j.entries {
		if e.expired(now) || !e.visible(k, https, host, path) {
			continue
		}
		nv := nameValue{k.name, e.value}
		if e.httpOnly {
			hidden[nv]++
			httpOnlyName[k.name] = true
		} else {
			plain[nv]++
		}
	}
	out := make([]*http.Cookie, 0, len(cs))
	for _, ck := range cs {
		nv := nameValue{ck.Name, ck.Value}
		switch {
		case plain[nv] > 0:
			plain[nv]--
			out = append(out, ck)
		case hidden[nv] > 0:
			hidden[nv]--
		case !httpOnlyName[ck.Name]:
			out = append(out, ck)
		}
	}
	return out
}

// recordEntry mirrors how net/http/cookiejar stores (or deletes) ck received from
// host at reqPath, so entries holds the same keys the jar does. A cookie the jar
// would reject is not recorded. Callers hold j.mu.
func (j *trackingJar) recordEntry(host, reqPath string, ck *http.Cookie, now time.Time) {
	key, hostOnly, ok := j.keyFor(host, reqPath, ck)
	if !ok {
		return
	}
	var expires time.Time
	switch {
	case ck.MaxAge < 0:
		delete(j.entries, key)
		return
	case ck.MaxAge > 0:
		expires = now.Add(time.Duration(ck.MaxAge) * time.Second)
	case !ck.Expires.IsZero():
		if !ck.Expires.After(now) {
			delete(j.entries, key)
			return
		}
		expires = ck.Expires
	}
	j.entries[key] = entryInfo{hostOnly: hostOnly, secure: ck.Secure, httpOnly: ck.HttpOnly, value: ck.Value, expires: expires}
}

// keyFor is the entry key net/http/cookiejar stores ck under when received from
// host at reqPath, whether it is host-only, and false when the jar would reject it.
func (j *trackingJar) keyFor(host, reqPath string, ck *http.Cookie) (entryKey, bool, bool) {
	domain, hostOnly, ok := cookieDomain(host, ck.Domain)
	if !ok {
		return entryKey{}, false, false
	}
	path := ck.Path
	if path == "" || path[0] != '/' {
		path = defaultCookiePath(reqPath)
	}
	return entryKey{domain: domain, path: path, name: ck.Name}, hostOnly, true
}

// clearVisible deletes every stored cookie a request to u would carry, each by
// its exact key. Entries u cannot see (another path, a Secure cookie over plain
// http, the parent domain's own host-only cookie) are left alone.
func (j *trackingJar) clearVisible(u *url.URL) {
	host, ok := jarHost(u)
	if !ok {
		return
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	https := u.Scheme == "https"
	j.mu.Lock()
	defer j.mu.Unlock()
	var expire []*http.Cookie
	for k, e := range j.entries {
		if !e.visible(k, https, host, path) {
			continue
		}
		c := &http.Cookie{Name: k.name, Path: k.path, MaxAge: -1}
		if !e.hostOnly {
			c.Domain = k.domain
		}
		expire = append(expire, c)
	}
	j.setLocked(u, expire)
}

// visible is net/http/cookiejar's send rule (RFC 6265 5.4): domain, path and
// secure match.
func (e entryInfo) visible(k entryKey, https bool, host, path string) bool {
	if k.domain != host && (e.hostOnly || !hasDotSuffix(host, k.domain)) {
		return false
	}
	if !cookiePathMatch(k.path, path) {
		return false
	}
	if e.secure && !https && !isLocalhost(k.domain) {
		if ip, err := netip.ParseAddr(k.domain); err != nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}

// ClearCookies deletes every cookie in the client's jar that a request to u would
// send, and returns how many of them are actually gone. Expiring each name at
// Path=/ is not enough: the jar keys entries by (domain, path, name), so a cookie
// stored under Path=/app or as a parent-domain cookie is a different entry and
// would survive.
func (c *Client) ClearCookies(u *url.URL) int {
	jar := c.http.Jar
	if jar == nil {
		return 0
	}
	before := len(jar.Cookies(u))
	if tj, ok := jar.(*trackingJar); ok {
		tj.clearVisible(u)
	}
	return before - len(jar.Cookies(u))
}

// jarHost is net/http/cookiejar's canonical host: no port, no trailing dot,
// punycode, lower case. Like the jar, it ignores schemes other than http(s).
func jarHost(u *url.URL) (string, bool) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	ascii, err := idna.Punycode.ToASCII(host)
	if err != nil || ascii == "" {
		return "", false
	}
	return strings.ToLower(ascii), true
}

// cookieDomain is net/http/cookiejar's domainAndType with the public-suffix list
// New wires into the jar: the domain a cookie is stored under, whether it is
// host-only, and false when the jar would reject it.
func cookieDomain(host, attr string) (string, bool, bool) {
	if attr == "" {
		return host, true, true
	}
	if strings.ContainsAny(host, ":%") || net.ParseIP(host) != nil {
		return host, true, host == attr
	}
	d := strings.TrimPrefix(attr, ".")
	if d == "" || d[0] == '.' || d[len(d)-1] == '.' {
		return "", false, false
	}
	for i := 0; i < len(d); i++ {
		if d[i] >= 0x80 {
			return "", false, false
		}
	}
	d = strings.ToLower(d)
	if ps := publicsuffix.List.PublicSuffix(d); ps != "" && !hasDotSuffix(d, ps) {
		return host, true, host == d
	}
	if host != d && !hasDotSuffix(host, d) {
		return "", false, false
	}
	return d, false, true
}

func defaultCookiePath(p string) string {
	if p == "" || p[0] != '/' {
		return "/"
	}
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return "/"
}

// cookiePathMatch is RFC 6265 5.1.4 path-match.
func cookiePathMatch(cookiePath, reqPath string) bool {
	if reqPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(reqPath, cookiePath) {
		return false
	}
	return cookiePath[len(cookiePath)-1] == '/' || reqPath[len(cookiePath)] == '/'
}

func hasDotSuffix(s, suffix string) bool {
	return len(s) > len(suffix) && s[len(s)-len(suffix)-1] == '.' && s[len(s)-len(suffix):] == suffix
}

func isLocalhost(host string) bool {
	if i := strings.LastIndex(host, "."); i >= 0 {
		host = host[i+1:]
	}
	return strings.EqualFold(host, "localhost")
}
