package js_test

import (
	"strings"
	"testing"
)

// TestLoadWaitsForInsertedScript: window load waits for a script an inline
// script inserted, as in a browser. hackerweb's boot inserts its bundle, which
// ends with `window.onload = hw.init`; load had already fired by the time the
// bundle ran, so init never did.
func TestLoadWaitsForInsertedScript(t *testing.T) {
	tr := &stubTransport{routes: map[string]string{
		"/a.js": `log.push('a ran rs=' + document.readyState);
		  var s = document.createElement('script'); s.src = '/b.js'; document.head.appendChild(s);`,
		"/b.js": `log.push('b ran rs=' + document.readyState);
		  window.onload = function () { log.push('load rs=' + document.readyState); show(); };`,
	}}
	out := renderWith(t, `<html><head></head><body><div id="out">x</div><script>
	  var log = [];
	  function show() { document.getElementById('out').textContent = log.join(' | '); }
	  document.addEventListener('DOMContentLoaded', function () { log.push('dcl rs=' + document.readyState); });
	  var s = document.createElement('script'); s.src = '/a.js'; document.head.appendChild(s);
	</script></body></html>`, tr)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">dcl rs=interactive | a ran rs=interactive | b ran rs=interactive | load rs=complete`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestLoadNotDelayedAfterLoad: a script inserted after load does not re-fire
// it, and one that fails to load still releases the delay.
func TestLoadNotDelayedAfterLoad(t *testing.T) {
	tr := &stubTransport{routes: map[string]string{"/late.js": `log.push('late ran');`}}
	out := renderWith(t, `<html><head></head><body><div id="out">x</div><script>
	  var log = [], loads = 0;
	  var bad = document.createElement('script'); bad.src = '/missing.js';
	  bad.onerror = function () { log.push('missing error'); };
	  document.head.appendChild(bad);
	  window.addEventListener('load', function () {
	    loads++;
	    log.push('load');
	    var s = document.createElement('script'); s.src = '/late.js';
	    s.onload = function () { setTimeout(function () {
	      document.getElementById('out').textContent = log.join(' | ') + ' loads=' + loads;
	    }, 0); };
	    document.head.appendChild(s);
	  });
	</script></body></html>`, tr)
	if !strings.Contains(out, `<div id="out">missing error | load | late ran loads=1</div>`) {
		i := strings.Index(out, `<div id="out">`)
		t.Errorf("unexpected order:\n%s", out[i:min(len(out), i+200)])
	}
}
