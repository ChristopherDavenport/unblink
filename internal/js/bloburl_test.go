package js_test

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/unblink/internal/js"
)

// A blob: URL is answered from the page's own store on every path that loads
// one, and never reaches the transport.
func TestBlobURLs(t *testing.T) {
	const say = `function say(s) { document.getElementById('out').textContent += '[' + s + ']'; }`
	const script = `var u = URL.createObjectURL(new Blob(["say('ran')"], { type: 'text/javascript' }));`
	cases := []struct{ name, js, want string }{
		{"fetch", `var u = URL.createObjectURL(new Blob(['héllo'], { type: 'text/plain' }));
			fetch(u).then(function (r) { return r.text().then(function (t) { say([r.status, r.type, r.headers.get('content-type'), r.headers.get('content-length'), r.url === u, t].join()); }); });`,
			"[200,basic,text/plain,6,true,héllo]"},
		{"fetch, revoked right after", `var u = URL.createObjectURL(new Blob(['x'])); var p = fetch(u); URL.revokeObjectURL(u); p.then(function (r) { return r.text(); }).then(say);`, "[x]"},
		{"fetch of a revoked URL rejects", `var u = URL.createObjectURL(new Blob(['x'])); URL.revokeObjectURL(u); fetch(u).then(function () { say('resolved'); }, function () { say('rejected'); });`, "[rejected]"},
		{"fetch other than GET rejects", `fetch(URL.createObjectURL(new Blob(['x'])), { method: 'POST' }).then(function () { say('resolved'); }, function () { say('rejected'); });`, "[rejected]"},
		{"the page cannot write to the stored bytes", `var u = URL.createObjectURL(new Blob(['abc'])); var get = function () { return fetch(u).then(function (r) { return r.arrayBuffer(); }); };
			get().then(function (b) { new Uint8Array(b)[0] = 122; return get(); }).then(function (b) { say(new Uint8Array(b)[0]); });`, "[97]"},
		{"XHR arraybuffer", `var x = new XMLHttpRequest(); x.open('GET', URL.createObjectURL(new Blob([new Uint8Array([0, 200, 255])]))); x.responseType = 'arraybuffer';
			x.onload = function () { say(Array.from(new Uint8Array(x.response)).join()); }; x.send();`, "[0,200,255]"},
		{"inserted script, revoked right after", script + `var s = document.createElement('script'); s.src = u; s.onload = function () { say('load'); }; document.head.appendChild(s); URL.revokeObjectURL(u);`, "[ran][load]"},
		{"import(), revoked right after", `var u = URL.createObjectURL(new Blob(["export default 'mod'"], { type: 'text/javascript' })); import(u).then(function (m) { say(m.default); }); URL.revokeObjectURL(u);`, "[mod]"},
		{"URLs are unique and carry the origin", `var a = URL.createObjectURL(new Blob([])), b = URL.createObjectURL(new Blob([])); say(a !== b && new URL(a).origin === location.origin);`, "[true]"},
		{"fetch of a data: URL", `fetch('data:text/plain;base64,aGk=').then(function (r) { return r.text(); }).then(say);`, "[hi]"},
		{"the native hook is not left on window", `say(typeof window.__unblinkBlobURL);`, "[undefined]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := &dataTransport{}
			var diag js.RenderResult
			out := renderWithEnv(t, `<html><head></head><body><div id="out"></div><script>`+say+c.js+`</script></body></html>`, js.Env{Transport: tr, Diag: &diag})
			if !strings.Contains(out, `<div id="out">`+c.want+`</div>`) {
				t.Errorf("want %q in\n%s\nerrors: %v", c.want, out, diag.Errors)
			}
			if len(tr.urls) != 0 {
				t.Errorf("a local URL reached the transport: %v", tr.urls)
			}
		})
	}
}

// CSP governs blob: URLs by scheme: 'self' and hosts do not cover them.
func TestBlobURLsObeyCSP(t *testing.T) {
	const head = `<html><head></head><body><div id="out"></div><script nonce="n1">function say(s) { document.getElementById('out').textContent += '[' + s + ']'; }
		var u = URL.createObjectURL(new Blob(["export default 1; say('ran')"], { type: 'text/javascript' }));`
	imp := head + `import(u).catch(function () { say('blocked'); });</script></body></html>`
	fet := head + `fetch(u).then(function () { say('ran'); }, function () { say('blocked'); });</script></body></html>`
	cases := []struct{ name, page, policy, want string }{
		{"import blocked", imp, "script-src 'nonce-n1' 'self'", "[blocked]"},
		{"import allowed by blob:", imp, "script-src 'nonce-n1' blob:", "[ran]"},
		{"fetch blocked", fet, "connect-src 'self'", "[blocked]"},
		{"fetch allowed by blob:", fet, "connect-src blob:", "[ran]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := cspHeader(c.policy)
			doc, diag := renderCSP(t, c.page, "https://example.com/", h, &dataTransport{})
			if out := docHTML(t, doc); !strings.Contains(out, `<div id="out">`+c.want+`</div>`) {
				t.Errorf("want %q in\n%s\nerrors: %v", c.want, out, diag.Errors)
			}
		})
	}
}
