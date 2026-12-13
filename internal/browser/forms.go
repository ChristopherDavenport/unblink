package browser

import (
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/christopherdavenport/unblink/internal/page"
)

func isSubmitControl(f page.Field) bool {
	return strings.EqualFold(f.Type, "submit") || strings.EqualFold(f.Type, "image")
}

// formSubmitter selects one enabled control belonging to this form. A values
// entry resolves to a submitter only if an enabled button has that name
// and value. An enabled ordinary field can otherwise take the override.
func formSubmitter(fields []page.Field, ref string, overrides map[string]string) (int, error) {
	byName := make(map[string][]int)
	editable := make(map[string]bool)
	selected := -1
	for i, f := range fields {
		if !isSubmitControl(f) {
			switch strings.ToLower(f.Type) {
			case "button", "reset":
			default:
				if !f.Disabled && f.Name != "" {
					editable[f.Name] = true
				}
			}
			continue
		}
		if f.Name != "" {
			byName[f.Name] = append(byName[f.Name], i)
		}
		if ref != "" && !f.Disabled && (ref == f.Name || ref == f.Selector) {
			if selected != -1 {
				return -1, errf(ErrBadInput, "ambiguous submitter %q; use its selector from forms", ref)
			}
			selected = i
		}
	}
	if ref != "" && selected == -1 {
		return -1, errf(ErrBadInput, "no enabled submitter %q in this form; list its controls with forms", ref)
	}
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		indices := byName[name]
		if len(indices) == 0 {
			continue
		}
		value := overrides[name]
		if selected != -1 && fields[selected].Name == name && fields[selected].Value == value {
			continue // Explicit selection can disambiguate equal button values.
		}
		match := -1
		for _, i := range indices {
			if fields[i].Disabled || fields[i].Value != value {
				continue
			}
			if match != -1 {
				return -1, errf(ErrBadInput, "ambiguous submitter value for %q; use its selector from forms", name)
			}
			match = i
		}
		if match == -1 {
			if editable[name] {
				continue
			}
			return -1, errf(ErrBadInput, "no enabled submitter for the supplied value of %q", name)
		}
		if selected != -1 {
			return -1, errf(ErrBadInput, "submitter conflicts with values for %q", name)
		}
		selected = match
	}
	if selected != -1 && fields[selected].SubmitOverrides {
		return -1, errf(ErrBadInput, "submitter overrides the form action, method or encoding; use interact to activate it")
	}
	return selected, nil
}

func imageFieldNames(name string) (x, y string) {
	if name == "" {
		return "x", "y"
	}
	return name + ".x", name + ".y"
}

// successfulFormValues keeps each name's entries in form order. Overrides for
// enabled data controls (and caller-supplied names absent from the form) keep
// their existing replace-by-name behavior.
func successfulFormValues(fields []page.Field, selected int, overrides map[string]string) url.Values {
	vals := url.Values{}
	known := make(map[string]bool)
	applied := make(map[string]bool)
	imageCoordinates := make(map[string]bool)
	var selectedName, selectedValue, selectedX, selectedY string
	if selected != -1 {
		f := fields[selected]
		selectedName, selectedValue = f.Name, f.Value
		if strings.EqualFold(f.Type, "image") {
			selectedX, selectedY = imageFieldNames(f.Name)
		}
	}
	for i, f := range fields {
		known[f.Name] = true
		switch strings.ToLower(f.Type) {
		case "image":
			x, y := imageFieldNames(f.Name)
			imageCoordinates[x], imageCoordinates[y] = true, true
			if i == selected {
				vals.Add(x, "0")
				vals.Add(y, "0")
			}
		case "submit":
			if i == selected && f.Name != "" {
				vals.Add(f.Name, f.Value)
			}
		case "button", "reset":
		default:
			if f.Disabled || f.Name == "" {
				continue
			}
			value, override := overrides[f.Name]
			selectsButton := f.Name == selectedName && value == selectedValue
			if override && !selectsButton &&
				f.Name != selectedX && f.Name != selectedY {
				if !applied[f.Name] {
					vals.Add(f.Name, value)
					applied[f.Name] = true
				}
				continue
			}
			for _, value := range f.SubmitValues {
				vals.Add(f.Name, value)
			}
		}
	}
	for name, value := range overrides {
		if name != "" && !known[name] && !imageCoordinates[name] {
			vals.Add(name, value)
		}
	}
	return vals
}

// Keep explicit inline uploads for enabled or caller-supplied names, while
// refusing an attachment to a known name with only disabled file controls.
func validateFormFiles(fields []page.Field, files []FilePart) error {
	for _, file := range files {
		var known, enabled, disabledFile, enabledFile bool
		for _, field := range fields {
			if field.Name != file.Field {
				continue
			}
			known = true
			enabled = enabled || !field.Disabled
			if strings.EqualFold(field.Type, "file") {
				disabledFile = disabledFile || field.Disabled
				enabledFile = enabledFile || !field.Disabled
			}
		}
		if (known && !enabled) || (disabledFile && !enabledFile) {
			return errf(ErrBadInput, "file field %q is disabled", file.Field)
		}
	}
	return nil
}
