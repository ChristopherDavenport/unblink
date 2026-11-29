package js_test

import (
	"strings"
	"testing"
)

// FileList is a real interface: not constructible by page code, and what a
// file input's files returns (empty: the engine has no file picker). Lit
// components declare `{type: FileList}` properties at module evaluation, so a
// missing global aborted the whole bundle (consumerfinance.gov's common.js).
func TestFileListInterface(t *testing.T) {
	out := render(t, `<html><body><div id="out"></div>
		<input id="f" type="file"><input id="t" type="text">
		<script>
		  var r = [];
		  var threw = false;
		  try { new FileList(); } catch (e) { threw = e instanceof TypeError; }
		  r.push('ctor=' + threw);
		  var f = document.getElementById('f'), t = document.getElementById('t');
		  var l = f.files;
		  r.push('inst=' + (l instanceof FileList));
		  r.push('len=' + l.length);
		  r.push('item=' + (l.item(0) === null));
		  r.push('same=' + (f.files === l));
		  r.push('tag=' + Object.prototype.toString.call(l));
		  r.push('iter=' + Array.from(l).length + ',' + [...l].length);
		  r.push('text=' + (t.files === null));
		  var g = document.createElement('input'); g.type = 'file';
		  g.files = l; r.push('set=' + (g.files === l));
		  g.files = null; r.push('setnull=' + (g.files === l));
		  r.push('lit=' + ({ files: { type: FileList } }.files.type === FileList));
		  document.getElementById('out').textContent = r.join(' ');
		</script></body></html>`)
	for _, want := range []string{"ctor=true", "inst=true", "len=0", "item=true", "same=true",
		"tag=[object FileList]", "iter=0,0", "text=true", "set=true", "setnull=true", "lit=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("FileList missing %q:\n%s", want, out)
		}
	}
}
