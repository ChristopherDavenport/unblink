package js_test

import (
	"strings"
	"testing"
)

func TestGeometryStubs(t *testing.T) {
	out := render(t, `<html><body><div id="out"></div>
		<script>
		  var el = document.getElementById('out');
		  var r = el.getBoundingClientRect();
		  var cs = getComputedStyle(el);
		  var ok = (r.width === 1280) && (r.height === 0) && (r.top === 0) && (el.offsetWidth === 1280) &&
		           (el.clientHeight === 0) && (cs.display !== 'none') &&
		           (cs.getPropertyValue('color') === '');
		  el.textContent = ok ? 'PASS' : 'FAIL';
		</script></body></html>`)
	if !strings.Contains(out, ">PASS<") {
		t.Errorf("geometry/CSSOM stubs not satisfied:\n%s", out)
	}
}

func TestIntersectionObserverFires(t *testing.T) {
	// Content revealed only when an IntersectionObserver reports visibility must render.
	out := render(t, `<html><body><div id="lazy">placeholder</div>
		<script>
		  var io = new IntersectionObserver(function (entries) {
		    if (entries[0].isIntersecting) {
		      document.getElementById('lazy').textContent = 'revealed';
		    }
		  });
		  io.observe(document.getElementById('lazy'));
		</script></body></html>`)
	if !strings.Contains(out, ">revealed<") {
		t.Errorf("IntersectionObserver did not reveal content:\n%s", out)
	}
}

// TestNominalGeometry: an element that would be rendered is a viewport-wide
// block of no height on every geometry API; one that would not (hidden, inline display:none,
// a closed dialog, a closed details' content, metadata, detached) has an empty
// one. owid's chart waits for its container to have a size, and jQuery's
// :visible test reads offsetWidth/offsetHeight/getClientRects.
func TestNominalGeometry(t *testing.T) {
	out := render(t, `<html><head><title>t</title></head><body>
	  <div id="shown"><span id="inner">x</span></div>
	  <div hidden><p id="hid">h</p></div>
	  <p id="none" style="color: red; display: none">n</p>
	  <dialog id="dlg">d</dialog>
	  <details><summary id="sum">s</summary><p id="closed">c</p></details>
	  <div id="out"></div>
	  <script>
	    var o = [];
	    function box(e) {
	      var r = e.getBoundingClientRect();
	      return r.width + 'x' + r.height + '/' + e.offsetWidth + '/' + e.getClientRects().length + '/' + (e.offsetParent === document.body);
	    }
	    function visible(e) { return !!(e.offsetWidth || e.offsetHeight || e.getClientRects().length); } // jQuery's :visible
	    o.push('shown=' + box(document.getElementById('shown')) + ' inner=' + box(document.getElementById('inner')));
	    ['hid', 'none', 'dlg', 'closed'].forEach(function (id) { o.push(id + '=' + box(document.getElementById(id))); });
	    o.push('sum=' + visible(document.getElementById('sum')) + ' title=' + visible(document.querySelector('title')) +
	      ' detached=' + visible(document.createElement('div')) + ' bodyParent=' + document.body.offsetParent);
	    new ResizeObserver(function (es) {
	      o.push('ro=' + es[0].contentRect.width + 'x' + es[0].contentRect.height + '/' + es[0].borderBoxSize[0].blockSize);
	      new IntersectionObserver(function (es2) {
	        o.push('io=' + es2.map(function (e) { return e.isIntersecting + ':' + e.boundingClientRect.width; }).join(','));
	        document.getElementById('out').textContent = o.join(' | ');
	      }).observe(document.getElementById('hid'));
	    }).observe(document.getElementById('shown'));
	  </script></body></html>`)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">shown=1280x0/1280/1/true inner=1280x0/1280/1/true | hid=0x0/0/0/false | none=0x0/0/0/false` +
		` | dlg=0x0/0/0/false | closed=0x0/0/0/false | sum=true title=false detached=false bodyParent=null | ro=1280x0/0 | io=false:0`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
