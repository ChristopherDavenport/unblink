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
	maxInteractActions   = 20   // actions in one batch
	maxInteractPromptLen = 8192 // bytes in prompt_text
	maxInteractScrolls   = 20   // steps in one event=scroll (times)
)

// validateInteract checks an interact request and turns it into the engine's
// actions: the single action its own fields describe, or its Actions batch.
// Errors are ErrBadInput naming the field to fix.
func validateInteract(req InteractRequest) ([]js.Action, error) {
	var policy js.DialogPolicy
	switch strings.ToLower(strings.TrimSpace(req.Dialog)) {
	case "":
	case "accept":
		policy.Accept = true
	case "dismiss":
		policy.Dismiss = true
	default:
		return nil, errf(ErrBadInput, "dialog must be accept or dismiss, got %q", req.Dialog)
	}
	if req.PromptText != nil {
		if policy.Dismiss {
			return nil, errf(ErrBadInput, "prompt_text answers a prompt with OK; it cannot be used with dialog=dismiss")
		}
		if len(*req.PromptText) > maxInteractPromptLen {
			return nil, errf(ErrBadInput, "prompt_text is %d bytes; at most %d", len(*req.PromptText), maxInteractPromptLen)
		}
		policy.PromptText = req.PromptText
	}
	acts, err := validateActions(req)
	for i := range acts {
		acts[i].Dialogs = policy
	}
	return acts, err
}

func validateActions(req InteractRequest) ([]js.Action, error) {
	if len(req.Actions) == 0 {
		a, err := validateAction(req.single())
		if err != nil {
			return nil, err
		}
		return []js.Action{a}, nil
	}
	if s := req.single(); s.Selector != "" || s.Event != "" || s.Value != "" || len(s.Values) > 0 ||
		s.Key != "" || len(s.Keys) > 0 || len(s.Modifiers) > 0 || s.Clear || s.PressEnter || s.Times != 0 {
		return nil, errf(ErrBadInput, "pass actions or the single-action fields (selector, event, value, values, key, keys, modifiers, clear, press_enter, times), not both")
	}
	if len(req.Actions) > maxInteractActions {
		return nil, errf(ErrBadInput, "actions has %d entries; at most %d", len(req.Actions), maxInteractActions)
	}
	out := make([]js.Action, len(req.Actions))
	for i, ra := range req.Actions {
		a, err := validateAction(ra)
		if err != nil {
			return nil, errf(ErrBadInput, "actions[%d]: %s", i, err.Error())
		}
		out[i] = a
	}
	return out, nil
}

// validateAction checks one action's fields and turns them into a js.Action.
func validateAction(req InteractAction) (js.Action, error) {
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
	if event == "scroll" || req.Times != 0 {
		a.Times = req.Times
		return a, validateScroll(req, a)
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

// validateScroll checks an event=scroll action, whose selector is optional (the
// page scrolls without one) and which takes times and nothing else.
func validateScroll(req InteractAction, a js.Action) error {
	if a.Type != "scroll" {
		return errf(ErrBadInput, "times applies to event=scroll; got event=%s", a.Type)
	}
	if req.Times < 0 || req.Times > maxInteractScrolls {
		return errf(ErrBadInput, "times must be 1 to %d, got %d", maxInteractScrolls, req.Times)
	}
	if req.Value != "" || len(req.Values) > 0 || req.Key != "" || len(req.Keys) > 0 || len(req.Modifiers) > 0 || req.Clear || req.PressEnter {
		return errf(ErrBadInput, "event=scroll takes selector and times only")
	}
	return nil
}
