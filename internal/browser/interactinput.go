package browser

import (
	"strings"
	"unicode/utf8"

	"github.com/christopherdavenport/unblink/internal/js"
)

// Bounds on one interact action's input. Each typed character is a handful of
// dispatched events on the session's runtime, so a long text belongs in
// event=input (one write) rather than type.
const (
	maxInteractKeys      = 256  // entries in keys
	maxInteractKeyLen    = 64   // bytes in one key / chord
	maxInteractValues    = 256  // entries in values
	maxInteractTypeChars = 2048 // characters typed by event=type
)

// validateInteract checks an interact request's action fields and turns them
// into the engine's js.Action. Errors are ErrBadInput naming the field to fix.
func validateInteract(req InteractRequest) (js.Action, error) {
	event := strings.TrimSpace(req.Event)
	if event == "" {
		event = "click"
		if len(req.Keys) > 0 {
			event = "keydown"
		}
	}
	a := js.Action{
		Selector: strings.TrimSpace(req.Selector), Type: event, Value: req.Value, Values: req.Values,
		Key: req.Key, Keys: req.Keys, Clear: req.Clear, PressEnter: req.PressEnter,
	}
	focusEvent := event == "keydown" || event == "keyup" || event == "keypress" || event == "type"
	if a.Selector == "" && !focusEvent {
		return a, errf(ErrBadInput, "selector is required for event=%s (discover selectors with the controls tool; only keyboard events and type may omit it to act on the focused element)", event)
	}
	for _, m := range req.Modifiers {
		if !a.Modifiers.ParseModifier(m) {
			return a, errf(ErrBadInput, "unknown modifier %q (use Shift, Control, Alt or Meta)", m)
		}
	}
	if len(req.Keys) > 0 {
		if req.Key != "" {
			return a, errf(ErrBadInput, "pass key or keys, not both")
		}
		if event != "keydown" {
			return a, errf(ErrBadInput, "keys applies to event=keydown (each entry is a full key press); got event=%s", event)
		}
		if len(req.Keys) > maxInteractKeys {
			return a, errf(ErrBadInput, "keys has %d entries; at most %d", len(req.Keys), maxInteractKeys)
		}
		for i, k := range req.Keys {
			if len(k) > maxInteractKeyLen {
				return a, errf(ErrBadInput, "keys[%d] is longer than %d bytes", i, maxInteractKeyLen)
			}
			if err := js.ParseKeyChord(k); err != nil {
				return a, errf(ErrBadInput, "keys[%d]: %v", i, err)
			}
		}
	}
	if len(req.Key) > maxInteractKeyLen {
		return a, errf(ErrBadInput, "key is longer than %d bytes", maxInteractKeyLen)
	}
	if len(req.Values) > 0 {
		if req.Value != "" {
			return a, errf(ErrBadInput, "pass value or values, not both")
		}
		if len(req.Values) > maxInteractValues {
			return a, errf(ErrBadInput, "values has %d entries; at most %d", len(req.Values), maxInteractValues)
		}
		if event == "type" {
			return a, errf(ErrBadInput, "values selects <select multiple> options; event=type types value")
		}
	}
	if (req.Clear || req.PressEnter) && event != "type" {
		return a, errf(ErrBadInput, "clear and press_enter apply to event=type; got event=%s", event)
	}
	if event == "type" {
		if n := utf8.RuneCountInString(req.Value); n > maxInteractTypeChars {
			return a, errf(ErrBadInput, "value has %d characters; event=type types at most %d (use event=input to set a long value in one write)", n, maxInteractTypeChars)
		}
	}
	return a, nil
}
