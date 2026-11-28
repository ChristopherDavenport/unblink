package js_test

import (
	"strings"
	"testing"
)

// TestAttributeNS: Ember's renderer sets an SVG icon's xlink:href through
// setAttributeNS; without the method its first render threw and the
// emberobserver corpus page rendered nothing.
func TestAttributeNS(t *testing.T) {
	out := renderWith(t, `<html><body><div id="out">x</div>
	<svg id="parsed"><use xlink:href="#parsed-icon"></use></svg>
	<script>
	  var X = 'http://www.w3.org/1999/xlink', o = [];
	  var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
	  var use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
	  svg.appendChild(use);
	  document.body.appendChild(svg);
	  var recs = [];
	  new MutationObserver(function (rs) {
	    rs.forEach(function (r) { recs.push(r.attributeName); });
	    o.push('records=' + recs.join(','));
	    document.getElementById('out').textContent = o.join(' | ');
	  }).observe(use, {attributes: true});
	  use.setAttributeNS(X, 'xlink:href', '#icon');
	  o.push('get=' + use.getAttributeNS(X, 'href'));
	  o.push('has=' + use.hasAttributeNS(X, 'href') + '/' + use.hasAttributeNS(null, 'href'));
	  o.push('qualified=' + use.getAttribute('xlink:href'));
	  o.push('html=' + svg.outerHTML);
	  use.setAttributeNS(X, 'xlink:href', '#icon2');
	  o.push('names=' + use.getAttributeNames().join(','));
	  use.setAttributeNS(null, 'width', '10');
	  o.push('plain=' + use.getAttribute('width') + '/' + use.getAttributeNS(null, 'width') + '/' + use.getAttributeNS(X, 'width'));
	  var p = document.querySelector('#parsed use');
	  o.push('parsed=' + p.getAttributeNS(X, 'href'));
	  p.setAttributeNS(X, 'xlink:href', '#changed');
	  o.push('parsedset=' + p.getAttributeNS(X, 'href') + '/' + p.getAttributeNames().length);
	  p.removeAttributeNS(X, 'href');
	  use.removeAttributeNS(X, 'href');
	  use.removeAttributeNS(X, 'missing');
	  o.push('removed=' + use.hasAttributeNS(X, 'href') + '/' + p.hasAttributeNS(X, 'href'));
	</script></body></html>`, nil)
	for _, want := range []string{
		"get=#icon |", "has=true/false", "qualified=#icon |",
		`html=&lt;svg&gt;&lt;use xlink:href=&#34;#icon&#34;&gt;&lt;/use&gt;&lt;/svg&gt;`,
		"names=xlink:href |", "plain=10/10/null", "parsed=#parsed-icon",
		"parsedset=#changed/1", "removed=false/false",
		"records=xlink:href,xlink:href,width,xlink:href",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if t.Failed() {
		i := strings.Index(out, `<div id="out">`)
		t.Logf("%s", out[i:min(len(out), i+800)])
	}
}
