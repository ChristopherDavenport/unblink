package js_test

import (
	"strings"
	"testing"
	"time"
)

// errorsMention reports whether one of the render's js_errors contains s.
func errorsMention(errs []string, s string) bool {
	for _, e := range errs {
		if strings.Contains(e, s) {
			return true
		}
	}
	return false
}

// Callbacks the engine invokes itself — custom element reactions, observer and
// form-associated callbacks — report what they throw ("invoke ... with
// report") and the caller carries on: the exception reaches window.onerror
// and js_errors, and the next callback still runs.
func TestCallbackExceptionsAreReported(t *testing.T) {
	cases := []struct {
		name, script, msg, want string
	}{
		{
			name: "connectedCallback",
			script: `
				customElements.define('x-a', class extends HTMLElement {
				  connectedCallback() { if (this.id === 'one') throw new Error('boom-connected'); note('connected ' + this.id); }
				});
				var a = document.createElement('x-a'); a.id = 'one'; document.body.appendChild(a);
				var b = document.createElement('x-a'); b.id = 'two'; document.body.appendChild(b);
				note('after');`,
			msg:  "boom-connected",
			want: "onerror boom-connected,connected two,after",
		},
		{
			name: "disconnectedCallback",
			script: `
				customElements.define('x-a', class extends HTMLElement {
				  disconnectedCallback() { throw new Error('boom-disconnected'); }
				});
				var a = document.createElement('x-a'); document.body.appendChild(a);
				a.remove();
				note('after');`,
			msg:  "boom-disconnected",
			want: "onerror boom-disconnected,after",
		},
		{
			name: "attributeChangedCallback",
			script: `
				customElements.define('x-a', class extends HTMLElement {
				  static get observedAttributes() { return ['v']; }
				  attributeChangedCallback(n, o, v) { if (v === 'bad') throw new Error('boom-attr'); note('attr ' + v); }
				});
				var a = document.createElement('x-a'); document.body.appendChild(a);
				a.setAttribute('v', 'bad');
				a.setAttribute('v', 'good');`,
			msg:  "boom-attr",
			want: "onerror boom-attr,attr good",
		},
		{
			name: "constructor",
			script: `
				customElements.define('x-a', class extends HTMLElement {
				  constructor() { super(); if (this.id === 'one') throw new Error('boom-ctor'); note('built ' + this.id); }
				});
				document.body.innerHTML += '<x-a id="one"></x-a><x-a id="two"></x-a>';
				note('after');`,
			msg:  "boom-ctor",
			want: "onerror boom-ctor,built two,after",
		},
		{
			name: "MutationObserver",
			script: `
				new MutationObserver(function () { throw new Error('boom-observer'); }).observe(document.body, { childList: true });
				new MutationObserver(function () { note('second observer'); }).observe(document.body, { childList: true });
				document.body.appendChild(document.createElement('p'));`,
			msg:  "boom-observer",
			want: "onerror boom-observer,second observer",
		},
		{
			name: "formResetCallback",
			script: `
				customElements.define('x-f', class extends HTMLElement {
				  static get formAssociated() { return true; }
				  constructor() { super(); this.attachInternals(); }
				  formResetCallback() { if (this.id === 'one') throw new Error('boom-reset'); note('reset ' + this.id); }
				});
				var f = document.createElement('form');
				f.innerHTML = '<x-f id="one"></x-f><x-f id="two"></x-f>';
				document.body.appendChild(f);
				f.reset();
				note('after');`,
			msg:  "boom-reset",
			want: "onerror boom-reset,reset two,after",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, diag := renderDiagBudget(t, `<html><body><div id="out"></div><script>
				var log = [];
				function note(s) { log.push(s); document.getElementById('out').textContent = log.join(','); }
				window.onerror = function (m) { note('onerror ' + String(m).replace(/^(Uncaught )?Error: /, '')); };
				`+tc.script+`
			</script></body></html>`, 5*time.Second)
			if !strings.Contains(out, `<div id="out">`+tc.want+`<`) {
				t.Errorf("log: want %q in\n%s", tc.want, out)
			}
			if !errorsMention(diag.Errors, tc.msg) {
				t.Errorf("js_errors %q do not mention %q", diag.Errors, tc.msg)
			}
		})
	}
}

// window.onerror returning true takes responsibility for the exception: it
// does not also land in js_errors, as for an event listener.
func TestCallbackExceptionHandledByOnerror(t *testing.T) {
	_, diag := renderDiagBudget(t, `<html><body><script>
		window.onerror = function () { return true; };
		customElements.define('x-a', class extends HTMLElement {
		  connectedCallback() { throw new Error('boom-handled'); }
		});
		document.body.appendChild(document.createElement('x-a'));
	</script></body></html>`, 5*time.Second)
	if errorsMention(diag.Errors, "boom-handled") {
		t.Errorf("handled exception still in js_errors: %q", diag.Errors)
	}
}

// A reaction that never returns is interrupted by the render watchdog: the
// interrupt is not an exception the page can see, and it still unwinds the
// script that triggered the reaction.
func TestRunawayCallbackIsInterruptedNotReported(t *testing.T) {
	start := time.Now()
	out, _ := renderDiagBudget(t, `<html><body><div id="out"></div><script>
		window.onerror = function (m) { document.getElementById('out').setAttribute('data-onerror', String(m)); };
		customElements.define('x-a', class extends HTMLElement {
		  connectedCallback() { for (;;) {} }
		});
		document.body.appendChild(document.createElement('x-a'));
		document.getElementById('out').textContent = 'continued';
	</script></body></html>`, time.Second)
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("render took %v; the runaway reaction was not stopped", el)
	}
	if strings.Contains(out, `<div id="out" data-onerror`) {
		t.Errorf("the interrupt reached window.onerror:\n%s", out)
	}
	if strings.Contains(out, ">continued<") {
		t.Errorf("the script that triggered the runaway reaction kept running:\n%s", out)
	}
}
