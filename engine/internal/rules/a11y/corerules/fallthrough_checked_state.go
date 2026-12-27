package corerules

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Vue passes a caller's attributes on to the single root element of a component. When every use of the component
// writes the checked state, the root has it.

const fallthroughCheckedStateReason = "Every use of this component found in the package passes aria-checked, and Vue passes it on to this root element. Check any use outside the package."

var inheritsNoAttributes = regexp.MustCompile(`\binheritAttrs\s*:\s*false\b`)

// An empty or undefined value leaves the attribute without a state.
var passesCheckedState = regexp.MustCompile(`\s(?::|v-bind:)?aria-checked\s*=\s*["']\s*[^"'\s]`)
var passesNoState = regexp.MustCompile(`\s(?::|v-bind:)aria-checked\s*=\s*["']\s*(?:undefined|null|''|"")\s*["']`)

// Vue takes a declared prop out of the attributes it passes on.
var declaresCheckedState = regexp.MustCompile(`\bariaChecked\b|['"]aria-checked['"]`)

// What other packages import has uses that this package does not show.
var publishedEntry = regexp.MustCompile(`"(?:main|module|exports|types|typings)"\s*:`)

type fallthroughMemo struct{}

func checkedByCallers(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	file := tspath.NormalizePath(document.File)
	name, isVue := strings.CutSuffix(file[strings.LastIndex(file, "/")+1:], ".vue")
	// A name such as "index" or "Switch" does not tell this component's tags from another's.
	if !isVue || context.FileSystem == nil || !isAbsolutePath(file) || !isDistinctiveComponentName(name) {
		return false
	}
	if len(context.Ancestors) > 1 || isRepeatedOrBesideText(element, document) || inheritsNoAttributes.MatchString(document.Text) ||
		declaresCheckedState.MatchString(document.Text) {
		return false
	}
	return document.Memo(fallthroughMemo{}, func() any { return everyUsePassesCheckedState(context, name) }).(bool)
}

// isDistinctiveComponentName asks for two capitals, as in "ToggleSwitch" and "VPSwitch".
func isDistinctiveComponentName(name string) bool {
	return distinctiveName.MatchString(name)
}

var distinctiveName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*[A-Z][A-Za-z0-9]*$`)

// everyUsePassesCheckedState reads every mention of the component's name in the package. A mention other than its import
// and a tag with the state, such as a dynamic component, a render function or another local name, may be a use without it.
func everyUsePassesCheckedState(context *RuleContext, name string) bool {
	directory := nearestPackage(context.FileSystem, context.Document.File)
	if directory == "" {
		return false
	}
	manifest, readable := context.FileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !readable || publishedEntry.MatchString(manifest) {
		return false
	}
	kebab := strings.ToLower(componentWordStart.ReplaceAllString(name, "${1}-${2}"))
	either := `(?:` + name + `|` + kebab + `)`
	tags := regexp.MustCompile(`<` + either + `(?:\s(?:[^"'<>]|"[^"]*"|'[^']*')*)?/?>`)
	harmless := regexp.MustCompile(`(?s)<!--.*?-->|</` + either + `\s*>|\bexport\s+default\s+` + name + `\b|` +
		`\bimport\s+` + name + `\s+from\s+['"](?:[^'"]*/)?` + name + `(?:\.vue)?['"]`)
	mention := regexp.MustCompile(either + `\b`)
	uses, unproven := 0, false
	read := func(source string) bool {
		if source == context.Document.Text || !strings.Contains(source, name) && !strings.Contains(source, kebab) {
			return false
		}
		rest := tags.ReplaceAllStringFunc(harmless.ReplaceAllString(source, " "), func(tag string) string {
			if !passesCheckedState.MatchString(tag) || passesNoState.MatchString(tag) {
				return tag
			}
			uses++
			return " "
		})
		unproven = mention.MatchString(rest)
		return unproven
	}
	remaining := maxLanguageSources
	_, complete := searchSourceFolder(context.FileSystem, directory, &remaining, read)
	return complete && uses > 0 && !unproven && remaining > 0
}

var componentWordStart = regexp.MustCompile(`([a-z0-9]|[A-Z])([A-Z][a-z])`)
