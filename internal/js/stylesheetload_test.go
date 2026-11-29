package js_test

import (
	"strings"
	"testing"
)

// TestInsertedStylesheetFiresLoad: Vite's preload helper inserts a
// <link rel=stylesheet> per CSS dependency of a route and awaits its load
// before it calls import(). The event never fired, so crates.io never
// requested its route chunk and rendered nothing.
func TestInsertedStylesheetFiresLoad(t *testing.T) {
	out := renderWith(t, `<html><head></head><body><div id="out">x</div><script>
	  var o = [];
	  function preload(href, rel) {
	    var l = document.createElement('link');
	    l.rel = rel; l.href = href;
	    var p = new Promise(function (res, rej) {
	      l.addEventListener('load', function () { res(href); });
	      l.addEventListener('error', function () { rej(new Error(href)); });
	    });
	    document.head.appendChild(l);
	    return p;
	  }
	  var sync = true;
	  Promise.all([preload('/a.css', 'stylesheet'), preload('/b.css', 'Alternate StyleSheet')]).then(function (hrefs) {
	    o.push('loaded=' + hrefs.join(',') + ' async=' + !sync);
	    var icon = document.createElement('link');
	    icon.rel = 'icon'; icon.href = '/i.png';
	    icon.onload = function () { o.push('icon-load'); };
	    var detached = document.createElement('link');
	    detached.rel = 'stylesheet'; detached.href = '/d.css';
	    detached.onload = function () { o.push('detached-load'); };
	    document.head.appendChild(icon);
	    setTimeout(function () { document.getElementById('out').textContent = o.join(' | ') + ' done'; }, 50);
	  });
	  sync = false;
	</script></body></html>`, nil)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	if want := `<div id="out">loaded=/a.css,/b.css async=true done`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
