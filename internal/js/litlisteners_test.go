package js_test

import (
	"strings"
	"testing"
)

// TestEventListenerObjects: a {handleEvent} object is a listener. Lit
// registers every @event binding as addEventListener(type, part, options),
// with the binding's part as the listener; the engine dropped objects, so every
// such binding was dead (caniuse's @rendered never ran).
func TestEventListenerObjects(t *testing.T) {
	out := renderWith(t, `<html><body><div id="t"></div><div id="out">x</div><script>
	  var o = [], el = document.getElementById('t');
	  var part = { name: 'part', handleEvent: function (e) { o.push('el:' + e.type + ':' + (this === part)); } };
	  el.addEventListener('ping', part, { capture: false });
	  el.addEventListener('ping', part); // same listener: not added twice
	  el.dispatchEvent(new Event('ping'));
	  part.handleEvent = function (e) { o.push('reassigned:' + e.type); };
	  el.dispatchEvent(new Event('ping'));
	  el.removeEventListener('ping', part);
	  el.dispatchEvent(new Event('ping'));
	  var d = { handleEvent: function (e) { o.push('doc:' + e.type); } };
	  document.addEventListener('pong', d);
	  var w = { handleEvent: function (e) { o.push('win:' + e.type); } };
	  window.addEventListener('pong', w);
	  document.dispatchEvent(new Event('pong', { bubbles: true }));
	  window.onerror = function (msg) { o.push('error:' + /handleEvent/.test(msg)); return true; };
	  el.addEventListener('bad', {});
	  el.addEventListener('bad', function () { o.push('next listener ran'); });
	  el.dispatchEvent(new Event('bad'));
	  el.addEventListener('nothing', null);
	  el.dispatchEvent(new Event('nothing'));
	  document.getElementById('out').textContent = o.join(' | ');
	</script></body></html>`, nil)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">el:ping:true | reassigned:ping | doc:pong | win:pong | error:true | next listener ran`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestCloneUpgradesCustomElements: importNode (and cloneNode outside a
// template's content) upgrades defined custom elements in the copy before it
// returns. Lit sets `.model` on a cloned element before inserting it; a copy
// not yet upgraded kept the value as an own property, and the element's
// connectedCallback read undefined (caniuse's usage panel threw).
func TestCloneUpgradesCustomElements(t *testing.T) {
	out := renderWith(t, `<html><body><template id="tpl"><x-el></x-el></template><x-el id="live"></x-el>
	<div id="out">x</div><script>
	  var o = [];
	  customElements.define('x-el', class extends HTMLElement {
	    constructor() { super(); this.built = true; }
	    set model(v) { this._m = v; }
	    get model() { return this._m; }
	    connectedCallback() { o.push('connected model=' + this._m); }
	  });
	  o.length = 0; // the live element's own connection
	  var tpl = document.getElementById('tpl');
	  var frag = document.importNode(tpl.content, true), el = frag.firstChild;
	  o.push('imported built=' + el.built + ' own=' + Object.prototype.hasOwnProperty.call(el, 'model'));
	  el.model = 7;
	  o.push('setter=' + el._m + ' own=' + Object.prototype.hasOwnProperty.call(el, 'model'));
	  document.body.appendChild(frag);
	  var copy = document.getElementById('live').cloneNode(true);
	  o.push('clone built=' + copy.built);
	  var inert = tpl.content.cloneNode(true).firstChild;
	  o.push('template clone built=' + inert.built);
	  document.getElementById('out').textContent = o.join(' | ');
	</script></body></html>`, nil)
	got := out[strings.Index(out, `<div id="out">`):]
	got = got[:strings.Index(got, "</div>")]
	want := `<div id="out">imported built=true own=false | setter=7 own=false | connected model=7 | clone built=true | template clone built=undefined`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
