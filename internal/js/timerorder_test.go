package js_test

import (
	"strings"
	"testing"
	"time"
)

// renderLog renders a page whose script appends to log via note(s) and returns
// the log as it stood when the render settled.
func renderLog(t *testing.T, script string) string {
	t.Helper()
	out, _ := renderDiagBudget(t, `<html><body><div id="out"></div><script>
		var log = [];
		function note(s) { log.push(s); document.getElementById('out').textContent = log.join(','); }
		`+script+`
	</script></body></html>`, 5*time.Second)
	i := strings.Index(out, `<div id="out">`)
	if i < 0 {
		t.Fatalf("no #out in:\n%s", out)
	}
	rest := out[i+len(`<div id="out">`):]
	return rest[:strings.Index(rest, "<")]
}

func seqUpTo(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = itoa(i)
	}
	return strings.Join(parts, ",")
}

// Timers due at the same time run in the order they were scheduled (HTML
// timer initialization steps). goja arms one native timer each, and those
// race; XenForo's ready queue depends on the order.
func TestTimersWithEqualDelaysRunInSchedulingOrder(t *testing.T) {
	for _, ms := range []string{"0", "5", "undefined", "-10"} {
		got := renderLog(t, `for (var i = 0; i < 40; i++) (function (i) { setTimeout(function () { note(i); }, `+ms+`); })(i);`)
		if want := seqUpTo(40); got != want {
			t.Errorf("delay %s: ran %s, want %s", ms, got, want)
		}
	}
}

// Different delays run by due time, equal ones by scheduling order.
func TestTimersWithInterleavedDelaysRunByDueTime(t *testing.T) {
	got := renderLog(t, `
		setTimeout(function () { note('a40'); }, 40);
		setTimeout(function () { note('b0'); }, 0);
		setTimeout(function () { note('c40'); }, 40);
		setTimeout(function () { note('d0'); }, 0);
		setTimeout(function () { note('e20'); }, 20);
		setTimeout(function () { note('f20'); }, 20);`)
	if want := "b0,d0,e20,f20,a40,c40"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// A timer cleared while it waits behind others never runs, and the ones after
// it keep their order — whichever native timer happened to fire first.
func TestClearingAQueuedTimerKeepsTheRestInOrder(t *testing.T) {
	for i := 0; i < 5; i++ {
		got := renderLog(t, `
			var ids = [];
			for (var i = 0; i < 10; i++) (function (i) {
			  ids[i] = setTimeout(function () {
			    note(i);
			    if (i === 2) { clearTimeout(ids[3]); clearTimeout(ids[7]); }
			  }, 0);
			})(i);
			clearTimeout(ids[5]);
			clearTimeout('constructor'); clearTimeout({}); clearTimeout();`)
		if want := "0,1,2,4,6,8,9"; got != want {
			t.Fatalf("run %d: ran %s, want %s", i, got, want)
		}
	}
}

// A timer scheduled from inside a callback queues behind everything already
// due, and microtasks drain after each callback, before the next one runs.
func TestNestedTimersQueueBehindDueOnes(t *testing.T) {
	got := renderLog(t, `
		setTimeout(function () {
		  note('a');
		  setTimeout(function () { note('a2'); }, 0);
		  Promise.resolve().then(function () { note('a-micro'); });
		}, 0);
		setTimeout(function () { note('b'); }, 0);
		setTimeout(function () { note('c'); }, 0);`)
	if want := "a,a-micro,b,c,a2"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// Intervals and timeouts share one queue: an interval tick and a timeout due
// together run in scheduling order, and an interval's next tick is scheduled
// before its callback runs.
func TestIntervalsAndTimeoutsShareOneOrder(t *testing.T) {
	got := renderLog(t, `
		setTimeout(function () { note('t1'); }, 10);
		var n = 0, iv = setInterval(function () {
		  n++; note('i' + n);
		  if (n === 1) setTimeout(function () { note('t2'); }, 10);
		  if (n === 2) clearInterval(iv);
		}, 10);
		setTimeout(function () { note('t3'); }, 10);`)
	if want := "t1,i1,t3,i2,t2"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// clearTimeout and clearInterval share the id space, as in a browser.
func TestClearTimeoutCancelsAnInterval(t *testing.T) {
	got := renderLog(t, `
		var iv = setInterval(function () { note('tick'); }, 5);
		setTimeout(function () { clearTimeout(iv); note('cleared'); }, 1);
		setTimeout(function () { note('done'); }, 30);`)
	if want := "cleared,done"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// Queued tasks (setImmediate, postMessage, MessageChannel) run first in, first
// out, and take their place among timers already due.
func TestQueuedTasksRunInOrder(t *testing.T) {
	got := renderLog(t, `
		for (var i = 0; i < 20; i++) (function (i) { setImmediate(function () { note('i' + i); }); })(i);`)
	want := make([]string, 20)
	for i := range want {
		want[i] = "i" + itoa(i)
	}
	if got != strings.Join(want, ",") {
		t.Errorf("immediates ran %s", got)
	}

	got = renderLog(t, `
		setTimeout(function () { note('t0'); }, 0);
		setImmediate(function () { note('imm'); });
		window.addEventListener('message', function (e) { note(e.data); });
		window.postMessage('msg', '*');
		setTimeout(function () { note('t1'); }, 0);
		var cleared = setImmediate(function () { note('never'); });
		clearImmediate(cleared);`)
	if want := "t0,imm,msg,t1"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// Pulled-in timers fast-forwarded by the settle keep their order, ties
// included.
func TestFastForwardedTimersKeepSchedulingOrder(t *testing.T) {
	got := renderLog(t, `
		setTimeout(function () { note('a'); }, 8000);
		setTimeout(function () { note('b'); }, 7000);
		setTimeout(function () { note('c'); }, 8000);
		setTimeout(function () { note('d'); }, 7000);`)
	if want := "b,d,a,c"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}
