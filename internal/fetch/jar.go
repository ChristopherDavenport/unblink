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

// trackingJar wraps an http.CookieJar to remember which cookies were set with the
// HttpOnly attribute. The stdlib net/http/cookiejar discards HttpOnly on read — its
// Cookies method returns only Name=Value — so without this a server-set HttpOnly
// session cookie would be readable by page JavaScript through document.cookie,
// contrary to real-browser behavior. All storage and public-suffix scoping stays in
// the wrapped jar; this decorator only records HttpOnly cookie names by scope so the
// document.cookie bridge can hide them.
//
// It also records the identity of every stored cookie (entries), because the
// stdlib jar cannot enumerate them and its Cookies returns no Domain or Path: an
// exact delete needs the (domain, path, name) the entry was stored under, which a
// caller holding only Name=Value cannot reconstruct (see ClearCookies).
type trackingJar struct {
	http.CookieJar
	mu       sync.Mutex
	httpOnly map[string]map[string]bool // scope domain -> set of HttpOnly cookie names
	entries  map[entryKey]entryInfo
}

// entryKey is a cookie's identity in net/http/cookiejar. HostOnly is not part of
// it there either: a host-only cookie of example.com and a Domain=example.com
// cookie are the same entry, the later write replacing the earlier.
type entryKey struct{ domain, path, name string }

// entryInfo is what deciding visibility needs beyond the key.
type entryInfo struct{ hostOnly, secure bool }

// wrapTrackingJar wraps inner unless it is nil or already a *trackingJar (clients
// share one jar via Client.Jar(), so re-wrapping must be idempotent).
func wrapTrackingJar(inner http.CookieJar) http.CookieJar {
	if inner == nil {
		return nil
	}
	if _, ok := inner.(*trackingJar); ok {
		return inner
	}
	return &trackingJar{
		CookieJar: inner,
		httpOnly:  make(map[string]map[string]bool),
		entries:   make(map[entryKey]entryInfo),
	}
}

// cookieScope is the domain a cookie applies to: its explicit Domain attribute
// (leading dot stripped) or, when host-only, the request host.
func cookieScope(u *url.URL, ck *http.Cookie) string {
	d := strings.TrimPrefix(strings.ToLower(ck.Domain), ".")
	if d == "" {
		d = strings.ToLower(u.Hostname())
	}
	return d
}

func (j *trackingJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	host, hostOK := jarHost(u)
	now := time.Now()
	j.mu.Lock()
	for _, ck := range cookies {
		if hostOK {
			j.recordEntry(host, u.Path, ck, now)
		}
		scope := cookieScope(u, ck)
		names := j.httpOnly[scope]
		if ck.HttpOnly {
			if names == nil {
				names = make(map[string]bool)
				j.httpOnly[scope] = names
			}
			names[ck.Name] = true
		} else if names != nil {
			delete(names, ck.Name) // re-set without HttpOnly makes it visible again
		}
	}
	j.mu.Unlock()
	j.CookieJar.SetCookies(u, cookies)
}

// IsHTTPOnly reports whether a cookie named name, scoped to host, was set HttpOnly
// (and so must be hidden from document.cookie). It matches host-only and domain
// cookies the same way the jar does on read.
func (j *trackingJar) IsHTTPOnly(host, name string) bool {
	host = strings.ToLower(host)
	j.mu.Lock()
	defer j.mu.Unlock()
	for scope, names := range j.httpOnly {
		if names[name] && (host == scope || strings.HasSuffix(host, "."+scope)) {
			return true
		}
	}
	return false
}

// recordEntry mirrors how net/http/cookiejar stores (or deletes) ck received from
// host at reqPath, so entries holds the same keys the jar does. A cookie the jar
// would reject is not recorded. Callers hold j.mu.
func (j *trackingJar) recordEntry(host, reqPath string, ck *http.Cookie, now time.Time) {
	domain, hostOnly, ok := cookieDomain(host, ck.Domain)
	if !ok {
		return
	}
	path := ck.Path
	if path == "" || path[0] != '/' {
		path = defaultCookiePath(reqPath)
	}
	key := entryKey{domain: domain, path: path, name: ck.Name}
	if ck.MaxAge < 0 || (ck.MaxAge == 0 && !ck.Expires.IsZero() && !ck.Expires.After(now)) {
		delete(j.entries, key)
		return
	}
	j.entries[key] = entryInfo{hostOnly: hostOnly, secure: ck.Secure}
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
	j.mu.Unlock()
	j.SetCookies(u, expire)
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
