package js_test

import (
	"strings"
	"testing"
)

// The outerHTML setter replaces the element with the parsed markup. Before it
// existed the property was getter-only, so a strict-mode assignment threw a
// TypeError: docsify mounts with `el.outerHTML = html` and never loaded its
// content.
func TestOuterHTMLSetter(t *testing.T) {
	cases := []struct{ name, body, script, want string }{
		{"strict mode replaces in place", `<div id="h"><i></i><p id="p">old</p><u></u></div>`, `'use strict';
			document.getElementById('p').outerHTML = '<b>1</b>text<s>2</s>';
			return document.getElementById('h').innerHTML;`, "<i></i><b>1</b>text<s>2</s><u></u>"},
		{"the old element is detached", `<div id="h"><p id="p">old</p></div>`, `
			var p = document.getElementById('p'); p.outerHTML = '<b>n</b>';
			return [p.parentNode, p.textContent, document.getElementById('p')].join(',');`, ",old,"},
		{"empty markup removes the element", `<div id="h"><i></i><p id="p"></p></div>`, `
			document.getElementById('p').outerHTML = '';
			return document.getElementById('h').innerHTML;`, "<i></i>"},
		{"null is the empty string", `<div id="h"><p id="p"></p></div>`, `
			document.getElementById('p').outerHTML = null;
			return document.getElementById('h').innerHTML;`, ""},
		{"parent is the parsing context", `<table><tbody id="tb"><tr id="r"><td>a</td></tr></tbody></table>`, `
			document.getElementById('r').outerHTML = '<tr><td>b</td><td>c</td></tr>';
			return document.getElementById('tb').innerHTML;`, "<tr><td>b</td><td>c</td></tr>"},
		{"a fragment parent parses as body", `<p></p>`, `
			var f = document.createDocumentFragment(), p = document.createElement('p'); f.appendChild(p);
			p.outerHTML = '<tr><td>x</td></tr><em>y</em>';
			return f.childNodes.length + ':' + f.firstChild.nodeType + ':' + f.firstChild.textContent + ':' + f.lastChild.tagName;`, "2:3:x:EM"},
		{"detached element is a no-op", `<p></p>`, `'use strict';
			var p = document.createElement('p'); p.textContent = 'k';
			p.outerHTML = '<b>n</b>';
			return p.outerHTML;`, "<p>k</p>"},
		{"document parent throws NoModificationAllowedError", `<p></p>`, `
			try { document.documentElement.outerHTML = '<html></html>'; } catch (e) {
				return e.name + ',' + (e instanceof DOMException) + ',' + !!document.body; }
			return 'no throw';`, "NoModificationAllowedError,true,true"},
		{"template contents are sealed", `<div id="h"><p id="p"></p></div>`, `
			document.getElementById('p').outerHTML = '<template id="t"><b>1</b></template>';
			var t = document.getElementById('t');
			return t.childNodes.length + ',' + t.content.childNodes.length + ',' + document.querySelectorAll('b').length;`, "0,1,0"},
		{"custom elements in the markup upgrade", `<div id="h"><p id="p"></p></div>`, `
			var n = 0; customElements.define('x-oh', class extends HTMLElement { connectedCallback() { n++; } });
			document.getElementById('p').outerHTML = '<x-oh></x-oh><div><x-oh></x-oh></div>';
			return n;`, "2"},
		{"inline script in the markup does not run", `<div id="h"><p id="p"></p></div>`, `
			window.__ran = 'no';
			document.getElementById('p').outerHTML = '<script>window.__ran = "yes";<\/script>';
			return window.__ran + ',' + document.querySelectorAll('#h script').length;`, "no,1"},
		{"mutation observer sees removal and insertion", `<div id="h"><p id="p"></p></div>`, `
			var h = document.getElementById('h'), old = document.getElementById('p');
			new MutationObserver(function (recs) {
				var added = 0, removed = [];
				recs.forEach(function (r) { added += r.addedNodes.length; for (var i = 0; i < r.removedNodes.length; i++) removed.push(r.removedNodes[i] === old); });
				done(recs[0].type + ',' + (recs[0].target === h) + ',' + added + ',' + removed.join('/'));
			}).observe(h, { childList: true });
			old.outerHTML = '<b></b><i></i>';`, "childList,true,2,true"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantJS(t, c.body, c.script, c.want) })
	}
}

// A <script src> that arrives as markup is never fetched, through any of the
// markup setters, and not when it is moved into the document afterwards: the
// fragment parser marks it already started.
func TestMarkupScriptsAreNotFetched(t *testing.T) {
	cases := []struct{ name, script string }{
		{"outerHTML", `document.getElementById('p').outerHTML = '<script src="/x.js"><\/script>';`},
		{"insertAdjacentHTML", `document.getElementById('p').insertAdjacentHTML('afterend', '<script src="/x.js"><\/script>');`},
		{"innerHTML then moved", `var d = document.createElement('div'); d.innerHTML = '<script src="/x.js"><\/script>';
			document.head.appendChild(d.firstChild);`},
		{"insertAdjacentHTML then moved", `var d = document.createElement('div'); document.body.appendChild(d);
			d.insertAdjacentHTML('beforeend', '<script src="/x.js"><\/script>'); document.head.appendChild(d.firstChild);`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := &stubTransport{routes: map[string]string{"/x.js": "document.getElementById('out').textContent = 'RAN';"}}
			out := renderWith(t, `<html><head></head><body><div id="out">safe</div><p id="p"></p><script>`+c.script+`</script></body></html>`, tr)
			if !strings.Contains(out, `id="out">safe<`) {
				t.Errorf("a markup-inserted script ran:\n%s", out)
			}
		})
	}
	// The control: the same script inserted as an element still loads.
	tr := &stubTransport{routes: map[string]string{"/x.js": "document.getElementById('out').textContent = 'RAN';"}}
	out := renderWith(t, `<html><head></head><body><div id="out">safe</div><script>
		var s = document.createElement('script'); s.src = '/x.js'; document.head.appendChild(s);</script></body></html>`, tr)
	if !strings.Contains(out, `id="out">RAN<`) {
		t.Errorf("an element-inserted script did not run:\n%s", out)
	}
}
