package js_test

import (
	"strings"
	"testing"
)

// TestIntersectionObserverOptions: root, rootMargin and thresholds reflect the
// constructor's options as in a browser. usehooks-ts' useIntersectionObserver
// counts an entry as visible only when intersectionRatio >= one of
// observer.thresholds; with thresholds undefined it never did, so owid's
// charts never mounted.
func TestIntersectionObserverOptions(t *testing.T) {
	out := renderWith(t, `<html><body><div id="t">t</div><div id="out">x</div><script>
	  var o = [];
	  function throws(f) { try { f(); return 'no'; } catch (e) { return e.name; } }
	  var d = new IntersectionObserver(function () {});
	  o.push('default=' + JSON.stringify(d.thresholds) + '/' + d.rootMargin + '/' + d.root + '/' + Object.isFrozen(d.thresholds));
	  var two = new IntersectionObserver(function () {}, { rootMargin: '10px 20%', threshold: 0.25 });
	  o.push('two=' + two.rootMargin + '/' + JSON.stringify(two.thresholds));
	  o.push('bad=' + throws(function () { new IntersectionObserver(function () {}, { threshold: 2 }); }) + '/' +
	    throws(function () { new IntersectionObserver(function () {}, { rootMargin: '10em' }); }));
	  var root = document.body;
	  var io = new IntersectionObserver(function (entries, observer) {
	    var th = Array.isArray(observer.thresholds) ? observer.thresholds : [observer.thresholds];
	    var visible = entries[0].isIntersecting && th.some(function (t) { return entries[0].intersectionRatio >= t; });
	    o.push('io=' + JSON.stringify(observer.thresholds) + '/' + observer.rootMargin + '/' + (observer.root === root) + ' visible=' + visible);
	    document.getElementById('out').textContent = o.join(' | ');
	  }, { root: root, rootMargin: '400px', threshold: [0.5, 0] });
	  io.observe(document.getElementById('t'));
	</script></body></html>`, nil)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">default=[0]/0px 0px 0px 0px/null/true | two=10px 20% 10px 20%/[0.25] | bad=RangeError/SyntaxError` +
		` | io=[0,0.5]/400px 400px 400px 400px/true visible=true`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
