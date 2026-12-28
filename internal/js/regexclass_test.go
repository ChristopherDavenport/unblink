package js_test

import (
	"strings"
	"testing"
)

// A regex character class with a hyphen right after a \s/\d/\w shorthand — e.g.
// the ubiquitous camelCase/slugify helper /[\s-_]+/ — is valid ECMAScript.
// goja once rejected it at compile time, which aborted the whole enclosing
// script or module and silently broke SPA hydration (ADR 0017). These assert it
// end-to-end on the classic and module paths.

func TestShorthandHyphenRegexClassicScript(t *testing.T) {
	out := renderWith(t, `<html><body><div id="out">x</div>
		<script>
		  var camel = function(s){
		    return s.replace(/^([A-Z])|[\s-_]+(\w)/g, function(t,n,r){ return r?r.toUpperCase():n.toLowerCase(); });
		  };
		  document.getElementById('out').textContent = camel('foo bar-baz_qux');
		</script></body></html>`, nil)
	if !strings.Contains(out, "fooBarBazQux") {
		t.Errorf("classic script with /[\\s-_]/ regex did not run to completion\n--- output ---\n%s", out)
	}
}

// The poe.ninja failure path: the offending regex lived in a dynamically
// imported cross-origin module. This mirrors it — a classic script import()s a
// module whose body contains /[\s-_]/, then calls its export.
func TestShorthandHyphenRegexDynamicImport(t *testing.T) {
	tr := &stubTransport{routes: map[string]string{
		"/slug.mjs": `export const camel = (s) => s.replace(/^([A-Z])|[\s-_]+(\w)/g, (t,n,r) => r ? r.toUpperCase() : n.toLowerCase());`,
	}}
	out := renderWith(t, `<html><body><div id="out">x</div>
		<script>
		  import('https://cdn.example.org/slug.mjs').then(function(m){
		    document.getElementById('out').textContent = m.camel('foo bar-baz_qux');
		  });
		</script></body></html>`, tr)
	if !strings.Contains(out, "fooBarBazQux") {
		t.Errorf("dynamically imported module with /[\\s-_]/ regex did not run to completion\n--- output ---\n%s", out)
	}
}

// Page source reaches goja unedited. A source rewrite once turned every \d-
// into \d\-; outside a character class that is a syntax error under the u flag,
// so ajv's date-time format, compiled by the bundle at load, took the whole
// script with it.
func TestShorthandHyphenUnderUnicodeFlag(t *testing.T) {
	const ajv = `^\d\d\d\d-[0-1]\d-[0-3]\d[t\s](?:[0-2]\d:[0-5]\d:[0-5]\d|23:59:60)(?:\.\d+)?(?:z|[+-]\d\d(?::?\d\d)?)$`
	out := renderWith(t, `<html><body><div id="out">x</div><script>
		var lit = /`+ajv+`/iu, s = '2026-12-27T19:43:57Z';
		document.getElementById('out').textContent = [lit.test(s), new RegExp(lit.source, 'iu').test(s), lit.test('nope'),
			String.raw`+"`\\d-`"+`.length].join();
		</script></body></html>`, nil)
	if !strings.Contains(out, ">true,true,false,3<") {
		t.Errorf("unicode-flag regex did not compile and match, or source was rewritten:\n%s", out)
	}
}
