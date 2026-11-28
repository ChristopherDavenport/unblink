package js

import (
	"unicode/utf8"

	"github.com/dop251/goja"
)

// alert(), confirm() and prompt(). A page never blocks on them: each returns
// at once, answered by the current operation's DialogPolicy, and is recorded so
// the caller sees what the page asked and what it was told. By default a
// confirm is accepted (a blocked confirm dead-ends a flow, so one guarding a
// destructive action goes through) and a prompt is dismissed, so no user input
// is made up; the caller can accept prompts or dismiss everything.

// maxDialogs bounds the calls recorded between drains; maxDialogText bounds
// each message and default value, in runes.
const (
	maxDialogs    = 20
	maxDialogText = 500
)

// Dialog is one alert/confirm/prompt call the page made.
type Dialog struct {
	Type     string  // "alert", "confirm" or "prompt"
	Message  string  // the message shown (truncated)
	Default  string  // prompt's default value (truncated)
	Accepted bool    // answered with OK (confirm returned true; prompt returned text)
	Response *string // what an accepted prompt returned
}

// DialogPolicy is how dialogs raised during an operation are answered. The
// zero value is the default: confirm returns true, prompt null unless
// PromptText is set.
type DialogPolicy struct {
	Dismiss    bool    // Cancel everything: confirm returns false, prompt null
	Accept     bool    // OK everything: a prompt returns PromptText, else its default value
	PromptText *string // what a prompt returns (accepting it)
}

// installUserPrompts exposes the hook the prelude's alert/confirm/prompt call
// (consumed and deleted by it, like the console hook). It reads the policy
// at call time, so it is page-independent at install.
func (b *bridge) installUserPrompts() {
	_ = b.vm.Set("__unblinkDialog", func(call goja.FunctionCall) goja.Value {
		typ := call.Argument(0).String()
		d := Dialog{Type: typ, Message: clipText(call.Argument(1).String()), Accepted: !b.dialogPolicy.Dismiss}
		ret := goja.Undefined()
		switch typ {
		case "confirm":
			ret = b.vm.ToValue(d.Accepted)
		case "prompt":
			def := call.Argument(2).String()
			d.Default = clipText(def)
			p := b.dialogPolicy
			d.Accepted = !p.Dismiss && (p.Accept || p.PromptText != nil)
			ret = goja.Null()
			if d.Accepted {
				answer := def
				if p.PromptText != nil {
					answer = *p.PromptText
				}
				ret = b.vm.ToValue(answer)
				clipped := clipText(answer)
				d.Response = &clipped
			}
		}
		if len(b.dialogs) < maxDialogs {
			b.dialogs = append(b.dialogs, d)
		} else {
			b.dialogsDropped++
		}
		return ret
	})
}

// drainDialogs returns the dialogs recorded since the last drain, and how many
// more there were past the cap, and forgets them.
func (b *bridge) drainDialogs() ([]Dialog, int) {
	out, dropped := b.dialogs, b.dialogsDropped
	b.dialogs, b.dialogsDropped = nil, 0
	return out, dropped
}

// endDialogs ends an operation: its dialogs are drained and later ones are
// answered by the default policy again.
func (b *bridge) endDialogs() ([]Dialog, int) {
	b.dialogPolicy = DialogPolicy{}
	return b.drainDialogs()
}

func clipText(s string) string {
	if utf8.RuneCountInString(s) <= maxDialogText {
		return s
	}
	r := []rune(s)
	return string(r[:maxDialogText]) + "…"
}
