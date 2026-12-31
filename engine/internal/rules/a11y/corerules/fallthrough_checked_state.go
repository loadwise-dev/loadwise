package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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
	name := fallthroughComponent(element, context)
	if name == "" || declaresCheckedState.MatchString(context.Document.Text) {
		return false
	}
	return context.Document.Memo(fallthroughMemo{}, func() any {
		uses := vueComponentUses(context, name, func(tag string) bool {
			return passesCheckedState.MatchString(tag) && !passesNoState.MatchString(tag)
		})
		return uses.allFound && uses.passing > 0 && uses.lacking == 0
	}).(bool)
}

// fallthroughComponent is the Vue component whose only root the element is, or "" when Vue hands the element nothing.
func fallthroughComponent(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	file := tspath.NormalizePath(document.File)
	name, isVue := strings.CutSuffix(file[strings.LastIndex(file, "/")+1:], ".vue")
	// A name such as "index" or "Switch" does not tell this component's tags from another's.
	if !isVue || context.FileSystem == nil || !isAbsolutePath(file) || !isDistinctiveComponentName(name) {
		return ""
	}
	if len(context.Ancestors) > 1 || isRepeatedOrBesideText(element, document) || inheritsNoAttributes.MatchString(document.Text) {
		return ""
	}
	return name
}

// isDistinctiveComponentName asks for two capitals, as in "ToggleSwitch" and "VPSwitch".
func isDistinctiveComponentName(name string) bool {
	return distinctiveName.MatchString(name)
}

var distinctiveName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*[A-Z][A-Za-z0-9]*$`)

// componentUses counts the tags of a component by whether they pass an attribute. allFound is false when another mention
// of the component, such as a dynamic component, a render function or another local name, may be a use too.
type componentUses struct {
	passing, lacking int
	allFound         bool
}

// vueComponentUses reads every mention of the component's name in the package.
func vueComponentUses(context *RuleContext, name string, passes func(tag string) bool) componentUses {
	return vueComponentUsesInSource(context, name, true, func(tag, _ string) bool { return passes(tag) })
}

// vueComponentUsesInSource reads every mention of the component's name in the package and passes the full source text
// to the predicate so callers can verify companion elements (such as a matching <label for="...">). When matchKebab is
// false, only the PascalCase tag is matched so a wrapper named after a native tag (like Select) is not confused with it.
func vueComponentUsesInSource(context *RuleContext, name string, matchKebab bool, passes func(tag, source string) bool) componentUses {
	directory := nearestPackage(context.FileSystem, context.Document.File)
	if directory == "" {
		return componentUses{}
	}
	manifest, readable := context.FileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !readable || publishedEntry.MatchString(manifest) {
		return componentUses{}
	}
	either := name
	if matchKebab {
		kebab := strings.ToLower(componentWordStart.ReplaceAllString(name, "${1}-${2}"))
		either = `(?:` + name + `|` + kebab + `)`
	}
	tags := regexp.MustCompile(`<` + either + `(?:\s(?:[^"'<>]|"[^"]*"|'[^']*')*)?/?>`)
	harmless := regexp.MustCompile(`(?s)<!--.*?-->|</` + either + `\s*>|\bexport\s+default\s+` + name + `\b|` +
		`\bexport\s*\{\s*default\s+as\s+` + name + `\s*\}\s*from\s*['"](?:[^'"]*/)?` + name + `(?:\.vue)?['"]|` +
		`\bimport\s+` + name + `\s+from\s*['"](?:[^'"]*/)?` + name + `(?:\.vue)?['"]|` +
		`\bimport\s*(?:type\s*)?\{[^{}]*\b` + name + `\b[^{}]*\}\s*from\s*['"](?:[./~#$]|@/|src/)[^'"\n]*['"]`)
	mention := regexp.MustCompile(either + `\b`)
	kebab := ""
	if matchKebab {
		kebab = strings.ToLower(componentWordStart.ReplaceAllString(name, "${1}-${2}"))
	}
	uses, unproven := componentUses{}, false
	read := func(source string) bool {
		if source == context.Document.Text || !strings.Contains(source, name) && (!matchKebab || !strings.Contains(source, kebab)) {
			return false
		}
		cleaned := withoutComments(harmless.ReplaceAllString(source, " "))
		rest := tags.ReplaceAllStringFunc(cleaned, func(tag string) string {
			if passes(tag, source) {
				uses.passing++
			} else {
				uses.lacking++
			}
			return " "
		})
		if !matchKebab {
			rest = withoutTemplateProse(rest)
		}
		unproven = mention.MatchString(rest)
		return unproven
	}
	remaining := maxLanguageSources
	hasNamesake := false
	excluded := func(path string, entry vfs.DirEntry) bool {
		// The tags of another component with the same file name would count as uses of this one.
		if entry.Name() == name+".vue" && !strings.EqualFold(tspath.NormalizePath(path), tspath.NormalizePath(context.Document.File)) {
			hasNamesake = true
		}
		// A committed bundle repeats the uses that its sources show.
		return entry.IsDir() && entry.Name() == "dist"
	}
	_, complete := searchSourceFolderExcept(context.FileSystem, directory, &remaining, excluded, read)
	uses.allFound = complete && !unproven && !hasNamesake && remaining > 0
	return uses
}

var componentWordStart = regexp.MustCompile(`([a-z0-9]|[A-Z])([A-Z][a-z])`)
