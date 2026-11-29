package js_test

import (
	"strings"
	"testing"
)

// TestBorrowedDocumentMethods covers the two engine bugs Swagger UI's
// DOMPurify hit. DOMPurify checks `el.attributes instanceof NamedNodeMap`, and
// threw while there was no NamedNodeMap. It also borrows the live document's
// query methods and calls them on its DOMParser document
// (getElementsByTagName.call(doc, 'body')), and those searched the live page:
// it sanitised the page itself, removing its form.
func TestBorrowedDocumentMethods(t *testing.T) {
	out := renderWith(t, `<html><body><form id="live"><input name="q"></form><p class="c" id="lp">live</p>
	<div id="out">x</div><script>
	  var o = [], div = document.createElement('div');
	  div.setAttribute('a', '1');
	  o.push('nnm=' + (typeof NamedNodeMap) + '/' + (div.attributes instanceof NamedNodeMap) + '/' +
	    (document.getElementById('live').attributes instanceof NamedNodeMap) + '/' +
	    Object.prototype.toString.call(div.attributes) + '/' + div.attributes.length + '/' + div.attributes[0].name);
	  var d = new DOMParser().parseFromString('<p id="x" class="c" name="n">hi</p><form></form>', 'text/html');
	  var byTag = document.getElementsByTagName, q = document.querySelector, qa = document.querySelectorAll,
	      byId = document.getElementById, byClass = document.getElementsByClassName, byName = document.getElementsByName;
	  var body = byTag.call(d, 'body')[0];
	  o.push('body=' + (body === d.body) + ' q=' + q.call(d, 'p').textContent + ' qa=' + qa.call(d, 'p').length +
	    ' id=' + (byId.call(d, 'x') !== null) + '/' + (byId.call(d, 'lp') === null) +
	    ' class=' + byClass.call(d, 'c').length + ' name=' + byName.call(d, 'n').length);
	  // DOMPurify-style: remove forbidden elements from the parsed document's body.
	  Array.prototype.slice.call(byTag.call(d, 'form')).forEach(function (f) { f.parentNode.removeChild(f); });
	  o.push('sanitised=' + body.innerHTML);
	  o.push('liveform=' + (document.getElementById('live') !== null) + ' unbound=' + byTag('form').length);
	  document.getElementById('out').textContent = o.join(' | ');
	</script></body></html>`, nil)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">nnm=function/true/true/[object NamedNodeMap]/1/a | body=true q=hi qa=1 id=true/true class=1 name=1` +
		` | sanitised=&lt;p id=&#34;x&#34; class=&#34;c&#34; name=&#34;n&#34;&gt;hi&lt;/p&gt; | liveform=true unbound=1`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
