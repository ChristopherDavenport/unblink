package fetch

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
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
// zero for a session cookie. sameSite is recorded for listing only: nothing in
// unblink applies it to requests.
type entryInfo struct {
	hostOnly, secure, httpOnly bool
	value, sameSite            string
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
	j.setLocked(u, cookies, true)
}

// setLocked stores cookies received from u. With secureRules, it first applies
// RFC 6265bis 5.7's rules for an insecure origin (plain http, other than
// localhost and loopback): a Secure cookie from one is ignored, and so is any
// cookie that would shadow, overwrite or delete a live Secure cookie of the same
// name whose domain and path cover it. The stdlib jar applies neither. Callers
// hold j.mu.
func (j *trackingJar) setLocked(u *url.URL, cookies []*http.Cookie, secureRules bool) {
	host, ok := jarHost(u)
	if ok {
		now := time.Now()
		insecure := secureRules && !secureOrigin(u, host)
		kept := make([]*http.Cookie, 0, len(cookies))
		for _, ck := range cookies {
			if insecure && j.blockedInsecure(host, u.Path, ck, now) {
				continue
			}
			j.recordEntry(host, u.Path, ck, now)
			kept = append(kept, ck)
		}
		cookies = kept
	}
	if len(cookies) > 0 {
		j.CookieJar.SetCookies(u, cookies)
	}
}

// secureOrigin reports whether u is a secure origin for cookies: https, or a
// localhost or loopback host, which browsers treat as secure (and which the send
// rule in visible already lets see Secure cookies).
func secureOrigin(u *url.URL, host string) bool {
	if u.Scheme == "https" || isLocalhost(host) {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// blockedInsecure reports whether an insecure origin's ck is ignored: it is
// Secure itself, or a live Secure entry has its name, a domain that
// domain-matches its domain or the other way round, and a path that covers
// its path. Callers hold j.mu.
func (j *trackingJar) blockedInsecure(host, reqPath string, ck *http.Cookie, now time.Time) bool {
	if ck.Secure {
		return true
	}
	key, _, ok := j.keyFor(host, reqPath, ck)
	if !ok {
		return false // the jar rejects it anyway
	}
	for k, e := range j.entries {
		if k.name != key.name || !e.secure || e.expired(now) {
			continue
		}
		related := k.domain == key.domain || hasDotSuffix(k.domain, key.domain) || hasDotSuffix(key.domain, k.domain)
		if related && cookiePathMatch(k.path, key.path) {
			return true
		}
	}
	return false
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
		j.setLocked(u, kept, true)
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
	j.entries[key] = entryInfo{hostOnly: hostOnly, secure: ck.Secure, httpOnly: ck.HttpOnly, value: ck.Value, sameSite: sameSiteName(ck.SameSite), expires: expires}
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
// its exact key; with names, only those of these names. Entries u cannot see
// (another path, a Secure cookie over plain http, the parent domain's own
// host-only cookie) are left alone.
func (j *trackingJar) clearVisible(u *url.URL, names map[string]bool) {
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
		if !e.visible(k, https, host, path) || (names != nil && !names[k.name]) {
			continue
		}
		c := &http.Cookie{Name: k.name, Path: k.path, MaxAge: -1}
		if !e.hostOnly {
			c.Domain = k.domain
		}
		expire = append(expire, c)
	}
	// The operator's delete of what u sees; the insecure-origin rules guard
	// against a page or server, not against this.
	j.setLocked(u, expire, false)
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
// send — only those named in names, when any are given — and returns how many of
// them are actually gone. Expiring each name at Path=/ is not enough: the jar keys
// entries by (domain, path, name), so a cookie stored under Path=/app or as a
// parent-domain cookie is a different entry and would survive.
func (c *Client) ClearCookies(u *url.URL, names ...string) int {
	jar := c.http.Jar
	if jar == nil {
		return 0
	}
	var only map[string]bool
	if len(names) > 0 {
		only = make(map[string]bool, len(names))
		for _, n := range names {
			only[n] = true
		}
	}
	count := func() int {
		n := 0
		for _, ck := range jar.Cookies(u) {
			if only == nil || only[ck.Name] {
				n++
			}
		}
		return n
	}
	before := count()
	if tj, ok := jar.(*trackingJar); ok {
		tj.clearVisible(u, only)
	}
	return before - count()
}

// CookieDetail is a cookie a request to some URL carries, with the attributes
// the jar stored it under. HttpOnly cookies are included: this is the operator's
// view, not document.cookie's.
type CookieDetail struct {
	Name, Value string
	// Domain is the cookie's domain; HostOnly means it was set without a Domain
	// attribute and is sent to that exact host only.
	Domain   string
	HostOnly bool
	Path     string
	Secure   bool
	HTTPOnly bool
	SameSite string    // as set ("Strict", "Lax", "None"), or empty; not enforced
	Expires  time.Time // zero for a session cookie
}

// CookieDetails returns the cookies a request to u would carry, in the order it
// would carry them, each with its stored attributes. A cookie the jar holds that
// the attribute record cannot account for is listed by name and value only.
func (c *Client) CookieDetails(u *url.URL) []CookieDetail {
	jar := c.http.Jar
	if jar == nil {
		return nil
	}
	tj, ok := jar.(*trackingJar)
	if !ok {
		var out []CookieDetail
		for _, ck := range jar.Cookies(u) {
			out = append(out, CookieDetail{Name: ck.Name, Value: ck.Value})
		}
		return out
	}
	host, ok := jarHost(u)
	if !ok {
		return nil
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	https := u.Scheme == "https"
	tj.mu.Lock()
	defer tj.mu.Unlock()
	now := time.Now()
	type nameValue struct{ name, value string }
	byPair := map[nameValue][]CookieDetail{}
	for k, e := range tj.entries {
		if e.expired(now) || !e.visible(k, https, host, path) {
			continue
		}
		nv := nameValue{k.name, e.value}
		byPair[nv] = append(byPair[nv], CookieDetail{
			Name: k.name, Value: e.value, Domain: k.domain, HostOnly: e.hostOnly, Path: k.path,
			Secure: e.secure, HTTPOnly: e.httpOnly, SameSite: e.sameSite, Expires: e.expires,
		})
	}
	// The jar sends a name's longer paths first; take entries in that order.
	for _, ds := range byPair {
		sort.Slice(ds, func(a, b int) bool { return len(ds[a].Path) > len(ds[b].Path) })
	}
	cks := tj.Cookies(u)
	out := make([]CookieDetail, 0, len(cks))
	for _, ck := range cks {
		nv := nameValue{ck.Name, ck.Value}
		if ds := byPair[nv]; len(ds) > 0 {
			out = append(out, ds[0])
			byPair[nv] = ds[1:]
			continue
		}
		out = append(out, CookieDetail{Name: ck.Name, Value: ck.Value})
	}
	return out
}

// SetCookiesChecked stores cookies as received from u after checking each the
// way a browser would accept it, and stores none when any fails: the name and
// value are valid, a Domain domain-matches u's host and is not a public suffix
// (nor, on an IP host, anything but the host itself), a Path starts with "/", a
// Secure cookie needs a secure origin, and an insecure origin may not overwrite
// or shadow a live Secure cookie. The error names the cookie and the rule.
func (c *Client) SetCookiesChecked(u *url.URL, cookies []*http.Cookie) error {
	jar := c.http.Jar
	if jar == nil {
		return errors.New("the session has no cookie jar")
	}
	host, ok := jarHost(u)
	if !ok {
		return fmt.Errorf("cookies need an http(s) URL, got %q", u.Scheme)
	}
	tj, _ := jar.(*trackingJar)
	if tj != nil {
		tj.mu.Lock()
		defer tj.mu.Unlock()
	}
	now := time.Now()
	for _, ck := range cookies {
		if err := checkCookie(u, host, ck); err != nil {
			return fmt.Errorf("cookie %q: %w", ck.Name, err)
		}
		if tj != nil && !secureOrigin(u, host) && tj.blockedInsecure(host, u.Path, ck, now) {
			return fmt.Errorf("cookie %q: a Secure cookie of that name covers it, and %s is not a secure origin, so it cannot overwrite it (RFC 6265bis): use an https URL", ck.Name, u.Scheme+"://"+u.Host)
		}
	}
	if tj != nil {
		tj.setLocked(u, cookies, true)
	} else {
		jar.SetCookies(u, cookies)
	}
	return nil
}

// checkCookie is SetCookiesChecked's per-cookie rule set, short of the jar state.
func checkCookie(u *url.URL, host string, ck *http.Cookie) error {
	if ck.Name == "" {
		return errors.New("name is required")
	}
	// Valid also checks Domain, but more loosely than the jar (it accepts a
	// public suffix and any host), so the domain rules follow separately.
	d := *ck
	d.Domain = ""
	if err := d.Valid(); err != nil {
		return err
	}
	if ck.Path != "" && ck.Path[0] != '/' {
		return fmt.Errorf("path %q must start with /", ck.Path)
	}
	if ck.Domain != "" {
		dom := strings.ToLower(strings.TrimPrefix(ck.Domain, "."))
		if _, _, ok := cookieDomain(host, ck.Domain); !ok {
			if net.ParseIP(host) != nil {
				return fmt.Errorf("domain %q does not domain-match the URL's host %q (an IP host's cookies take no other domain)", ck.Domain, host)
			}
			if ps := publicsuffix.List.PublicSuffix(dom); ps == dom {
				return fmt.Errorf("domain %q is a public suffix; a cookie for it would reach every site under it", ck.Domain)
			}
			return fmt.Errorf("domain %q does not domain-match the URL's host %q (it must be the host or a parent of it)", ck.Domain, host)
		}
	}
	if ck.Secure && !secureOrigin(u, host) {
		return fmt.Errorf("secure cookies can only be set from a secure origin; %s is not (RFC 6265bis): use an https URL", u.Scheme+"://"+u.Host)
	}
	return nil
}

// sameSiteName is the attribute value a SameSite mode was set with.
func sameSiteName(m http.SameSite) string {
	switch m {
	case http.SameSiteStrictMode:
		return "Strict"
	case http.SameSiteLaxMode:
		return "Lax"
	case http.SameSiteNoneMode:
		return "None"
	}
	return ""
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
