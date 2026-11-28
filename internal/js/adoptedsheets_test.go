package js_test

import (
	"strings"
	"testing"
	"time"
)

// Every document and shadow root has its own adoptedStyleSheets list: present
// before anything is assigned, never shared, and replaced by a copy on
// assignment. Nothing is cascaded; it is a store.
func TestAdoptedStyleSheetsArePerRoot(t *testing.T) {
	out, diag := renderDiagBudget(t, `<html><body><div id="a"></div><div id="b"></div><div id="out"></div>
		<script>
		  var r = [];
		  var s1 = new CSSStyleSheet(), s2 = new CSSStyleSheet();
		  var ra = document.getElementById('a').attachShadow({ mode: 'open' });
		  var rb = document.getElementById('b').attachShadow({ mode: 'closed' });
		  r.push('proto=' + ('adoptedStyleSheets' in ShadowRoot.prototype));
		  r.push('fresh=' + Array.isArray(ra.adoptedStyleSheets) + ra.adoptedStyleSheets.length);
		  r.push('stable=' + (ra.adoptedStyleSheets === ra.adoptedStyleSheets));
		  ra.adoptedStyleSheets.push(s1);
		  r.push('pushed=' + ra.adoptedStyleSheets.length + rb.adoptedStyleSheets.length + document.adoptedStyleSheets.length);
		  var list = [s2];
		  rb.adoptedStyleSheets = list;
		  list.push(s1);
		  r.push('assigned=' + rb.adoptedStyleSheets.length + (rb.adoptedStyleSheets[0] === s2) + (rb.adoptedStyleSheets === list));
		  rb.adoptedStyleSheets = [...rb.adoptedStyleSheets, ...ra.adoptedStyleSheets];
		  r.push('spread=' + rb.adoptedStyleSheets.length);
		  document.adoptedStyleSheets.push(s2);
		  var other = new DOMParser().parseFromString('<p>x</p>', 'text/html');
		  r.push('docs=' + document.adoptedStyleSheets.length + other.adoptedStyleSheets.length);
		  try { ra.adoptedStyleSheets = 5; r.push('bad=accepted'); } catch (e) { r.push('bad=' + e.name); }
		  r.push('kept=' + ra.adoptedStyleSheets.length);
		  document.getElementById('out').textContent = r.join(' ');
		</script></body></html>`, 5*time.Second)
	want := "proto=true fresh=true0 stable=true pushed=100 assigned=1truefalse spread=2 docs=10 bad=TypeError kept=1"
	if !strings.Contains(out, `<div id="out">`+want+`<`) {
		t.Errorf("want %q in:\n%s", want, out)
	}
	if len(diag.Errors) > 0 {
		t.Errorf("js_errors: %q", diag.Errors)
	}
}

// lit.dev's playground editor prepends its styles to whatever its shadow root
// already adopted, in createRenderRoot. Reading the list used to throw, which
// (now that reaction exceptions are reported) showed up in js_errors and left
// the component empty.
func TestShadowRootAdoptedStyleSheetsSpreadInConnectedCallback(t *testing.T) {
	out, diag := renderDiagBudget(t, `<html><body><x-editor></x-editor>
		<script>
		  var styles = [new CSSStyleSheet()];
		  customElements.define('x-editor', class extends HTMLElement {
		    connectedCallback() {
		      var root = this.attachShadow({ mode: 'open' });
		      root.adoptedStyleSheets = [...styles, ...root.adoptedStyleSheets];
		      root.innerHTML = '<pre>editor ' + 'ready</pre>';
		    }
		  });
		</script></body></html>`, 5*time.Second)
	if !strings.Contains(out, "editor ready") {
		t.Errorf("component did not render:\n%s", out)
	}
	if len(diag.Errors) > 0 {
		t.Errorf("js_errors: %q", diag.Errors)
	}
}
