package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var nativeToggleMarkup = regexp.MustCompile(`<button\b[^>]*\brole\s*=\s*["'](?:switch|checkbox)["'][^>]*>|<input\b[^>]*\btype\s*=\s*["']checkbox["'][^>]*>`)
var staticDisabledAttr = regexp.MustCompile(`(?:^|\s)disabled(?:\s*=\s*["']?(?:true|disabled)?["']?)?(?:\s|/?>)`)
var emitsModelToggle = regexp.MustCompile(`emit\(\s*["']update:model-?[vV]alue["']\s*,\s*!\s*[\w$.]+`)
var pointerEventsNoneBranch = regexp.MustCompile(`^\s*([^?]+?)\s*\?\s*['"][^'"]*\bpointer-events-none\b[^'"]*['"]\s*:`)

// vueBoundToggleFlag returns the state expression a sibling Vue toggle component is bound to via v-model when its
// imported source proves it renders a native switch/checkbox control and emits a toggled model update.
func vueBoundToggleFlag(part, element *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if part.IsIntrinsic || part.HasSpreadAttributes || part.IsConditional && !sameVueBranch(part, element, document) ||
		!isShownWith(part, document) || hasAnyAttribute(part, []string{"popover", "x-data", "inert"}) {
		return ""
	}
	model := template.AttributeNamed(part, "value")
	if model == nil || !model.TwoWayBinding {
		return ""
	}
	flag := strings.TrimSpace(template.WrittenValue(document, model))
	if flag == "" || !saysWhatItDoes(part, path, document) {
		return ""
	}
	candidate := part
	if disabled := template.AttributeNamed(part, "disabled"); disabled != nil {
		if !matchesDisabledBranch(disabled, element, document) {
			return ""
		}
		candidate = withoutDisabledAttr(part)
	}
	if !canDelegateActivation(candidate, path) {
		return ""
	}
	source := vueToggleSource(part.TagName, context)
	if !hasEnabledNativeToggle(source) {
		return ""
	}
	return flag
}

func hasEnabledNativeToggle(source string) bool {
	if source == "" {
		return false
	}
	stripped := comment.ReplaceAllString(htmlComment.ReplaceAllString(source, ""), "")
	if !emitsModelToggle.MatchString(stripped) {
		return false
	}
	for _, tag := range nativeToggleMarkup.FindAllString(stripped, -1) {
		if !staticDisabledAttr.MatchString(tag) {
			return true
		}
	}
	return false
}

func sameVueBranch(part, element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !element.IsConditional {
		return false
	}
	pCond := vueIfFlag.FindStringSubmatch(writtenOpeningTag(part, document))
	eCond := vueIfFlag.FindStringSubmatch(writtenOpeningTag(element, document))
	return pCond != nil && eCond != nil && pCond[1] == eCond[1]
}

// matchesDisabledBranch reports that a dynamic disabled binding uses the same condition under which the clickable
// element itself sets pointer-events-none.
func matchesDisabledBranch(disabled *template.MarkupAttribute, element *template.MarkupElement, document *template.MarkupDocument) bool {
	if disabled.Value.Kind != template.MarkupValueDynamic {
		return false
	}
	condition := strings.TrimSpace(template.WrittenValue(document, disabled))
	if condition == "" {
		return false
	}
	for _, attr := range element.Attributes {
		if attr.Name != "class" || attr.Value.Kind != template.MarkupValueDynamic {
			continue
		}
		match := pointerEventsNoneBranch.FindStringSubmatch(template.WrittenValue(document, attr))
		if match != nil && strings.TrimSpace(match[1]) == condition {
			return true
		}
	}
	return false
}

func withoutDisabledAttr(part *template.MarkupElement) *template.MarkupElement {
	copy := *part
	copy.Attributes = slices.DeleteFunc(slices.Clone(part.Attributes), func(attr *template.MarkupAttribute) bool {
		return attr.Name == "disabled"
	})
	return &copy
}

type vueToggleSourceKey struct{ component string }

// vueToggleSource reads an imported .vue component via a relative path or an `@/` src alias.
func vueToggleSource(component string, context *RuleContext) string {
	document := context.Document
	return document.Memo(vueToggleSourceKey{component}, func() any {
		if context.FileSystem == nil {
			return ""
		}
		file := document.SourcePath
		if file == "" {
			file = system.AbsolutePath(context.FileSystem, document.File)
		}
		if !tspath.IsRootedDiskPath(file) {
			return ""
		}
		pattern := regexp.MustCompile(`(?im)\bimport\s+` + regexp.QuoteMeta(component) + `\s+from\s+['"]((?:\.{1,2}/|@/)[^'"]+\.vue)['"]`)
		found := pattern.FindStringSubmatch(document.Text)
		if found == nil {
			return ""
		}
		spec := found[1]
		var target string
		normalized := tspath.NormalizePath(file)
		if rest, isAlias := strings.CutPrefix(spec, "@/"); isAlias {
			index := strings.LastIndex(normalized, "/src/")
			if index < 0 {
				return ""
			}
			target = tspath.NormalizePath(tspath.CombinePaths(normalized[:index+4], rest))
		} else {
			target = tspath.NormalizePath(tspath.CombinePaths(tspath.GetDirectoryPath(normalized), spec))
		}
		if !context.FileSystem.FileExists(target) {
			return ""
		}
		source, err := system.ReadBoundedSource(context.FileSystem, target, "Vue component source")
		if err != nil {
			return ""
		}
		return source
	}).(string)
}
