// Port of lib/accessibility/component-settings.ts.
// The "accessibility" section of loadwise.config.json: `components` maps a design-system component to the native
// element it renders, so the JSX rules read `<Image>` as `<img>`.
package a11ycore

import (
	"sort"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// A capitalized identifier (`Button`) or a dotted member (`UI.Button`); a lower-case bare name is an intrinsic element.
var (
	componentNameShape   = jsre.MustCompile(`^(?:[A-Z][\w$]*|[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+)$`, "")
	htmlElementNameShape = jsre.MustCompile(`^[a-z][a-z0-9]*$`, "")
)

var accessibilityKeys = []string{"components"}

// recordEntry is one `[key, value]` of Object.entries.
type recordEntry struct {
	key   string
	value any
}

// recordEntries is `isRecord(value)` followed by `Object.entries(value)`. A record is a decoded JSON object: a
// *rule.Object (insertion order) or a map[string]any (no insertion order is known, so integer-like keys come first in
// ascending order and the rest sorted, which is a deterministic stand-in). isRecord of system/is-record.ts is true for
// a non-null object that is not an array.
func recordEntries(value any) ([]recordEntry, bool) {
	switch record := value.(type) {
	case *rule.Object:
		if record == nil {
			return nil, false
		}
		entries := []recordEntry{}
		for _, key := range record.Keys() {
			entryValue, _ := record.Get(key)
			entries = append(entries, recordEntry{key: key, value: entryValue})
		}
		return entries, true
	case map[string]any:
		if record == nil {
			return nil, false
		}
		keys := make([]string, 0, len(record))
		for key := range record {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		entries := make([]recordEntry, 0, len(keys))
		for _, key := range keys {
			entries = append(entries, recordEntry{key: key, value: record[key]})
		}
		return entries, true
	}
	return nil, false
}

func validateComponents(components any, problems *[]string) {
	entries, isRecord := recordEntries(components)
	if !isRecord {
		*problems = append(*problems, "accessibility.components must be an object mapping component names to HTML element names.")
		return
	}
	for _, entry := range entries {
		if !componentNameShape.Test(entry.key) {
			*problems = append(*problems, "accessibility.components key \""+entry.key+"\" must be a JSX component name such as Button or UI.Button.")
		}
		element, isString := entry.value.(string)
		if !isString || !htmlElementNameShape.Test(element) {
			*problems = append(*problems, "accessibility.components."+entry.key+" must be a lower-case HTML element name such as \"button\".")
		}
	}
}

// ValidateAccessibilityPolicy appends to *problems (TS pushes onto the array argument).
func ValidateAccessibilityPolicy(accessibility any, problems *[]string) {
	entries, isRecord := recordEntries(accessibility)
	if !isRecord {
		*problems = append(*problems, "accessibility must be an object.")
		return
	}
	var components any
	hasComponents := false
	for _, entry := range entries {
		known := false
		for _, accessibilityKey := range accessibilityKeys {
			if accessibilityKey == entry.key {
				known = true
				break
			}
		}
		if !known {
			*problems = append(*problems, "unknown key \""+entry.key+"\" in accessibility.")
		}
		if entry.key == "components" {
			hasComponents = true
			components = entry.value
		}
	}
	if hasComponents {
		validateComponents(components, problems)
	}
}
