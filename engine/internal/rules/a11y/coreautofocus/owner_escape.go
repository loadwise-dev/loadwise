package coreautofocus

import (
	"maps"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const ownerEscapeReason = "This empty backdrop only runs the function it was handed, and the file that hands it over runs the same one on Escape."

var pageBehindName = regexp.MustCompile(`(?i)(?:modal|dialog|popup|drawer|sheet|menu)[-_]?(?:bg|background|shade|cover)\b`)

// escapeRunsBackdrop reads an empty backdrop whose click is only the name of a received function. What that function does
// need not be known: the file that hands it in runs the same one on Escape.
func escapeRunsBackdrop(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if !isEmptyLayer(element, document) {
		return ""
	}
	names := ownNames(element, document)
	if !isLayer(element, context) && (!pageBehindName.MatchString(names) || smallControlName.MatchString(names)) {
		return ""
	}
	name := clickHandlerName(element, document)
	if name == "" || usesLoopEntry(element, name, document) {
		return ""
	}
	if isReceived(name, document) && ownerRunsOnEscape(name, context) {
		return ownerEscapeReason
	}
	return ""
}

// The most files of one folder that are looked at for the owner of a component.
const mostSiblings = 60

type siblingFilesKey struct{}

// siblingFiles are the scripts beside the document, by their name without the ending.
func siblingFiles(context *RuleContext) map[string]string {
	document := context.Document
	return document.Memo(siblingFilesKey{}, func() any {
		sources := map[string]string{}
		if context.FileSystem == nil || document.SourcePath == "" {
			return sources
		}
		directory := tspath.GetDirectoryPath(tspath.NormalizePath(document.SourcePath))
		names := context.FileSystem.GetAccessibleEntries(directory).Files
		if len(names) > mostSiblings {
			return sources
		}
		for _, name := range names {
			if !isScriptFile(name) || strings.Contains(name, ".test.") || name == path.Base(tspath.NormalizePath(document.SourcePath)) {
				continue
			}
			if source, err := system.ReadBoundedSource(context.FileSystem, tspath.CombinePaths(directory, name), "Component source"); err == nil {
				sources[strings.TrimSuffix(name, path.Ext(name))] = source
			}
		}
		return sources
	}).(map[string]string)
}

// ownerRunsOnEscape looks beside the component for the file that renders it, directly or through one component that
// hands its props on, gives the prop a function and runs that function on Escape.
func ownerRunsOnEscape(prop string, context *RuleContext) bool {
	siblings := maps.Clone(siblingFiles(context))
	component := strings.TrimSuffix(path.Base(tspath.NormalizePath(context.Document.File)), path.Ext(context.Document.File))
	rendered := []string{component}
	handsOn := regexp.MustCompile(givesPropsTo(rendered) + `(?:\b` + regexp.QuoteMeta(prop) + `=\{\s*(?:props\.)?` + regexp.QuoteMeta(prop) + `\s*\}|\{\s*\.\.\.props\s*\})`)
	for _, name := range slices.Sorted(maps.Keys(siblings)) {
		if identifier.MatchString(name) && handsOn.MatchString(siblings[name]) {
			rendered = append(rendered, name)
		}
	}
	for name, source := range siblings {
		// A kit or another folder may have a component of the same name.
		if !importsBeside(source, rendered) {
			delete(siblings, name)
		}
	}
	handed := givesPropsTo(rendered) + `\b` + regexp.QuoteMeta(prop) + `\s*(?:=\{|:)`
	anyValue, given := regexp.MustCompile(handed), regexp.MustCompile(handed+`\s*((?:\(\s*\)\s*=>\s*)?(?:this\.)?[\w$]+(?:\(\s*\))?)\s*[,})\n]`)
	owned := false
	for name, source := range siblings {
		values := given.FindAllStringSubmatch(source, -1)
		if closesOnEscape(source, values, context) && len(values) == len(anyValue.FindAllString(source, -1)) {
			owned = true
			continue
		}
		onlyHandsOn := slices.Contains(rendered, name) && !slices.ContainsFunc(values, func(value []string) bool { return value[1] != prop })
		// Every owner has to close it on Escape, not only one of them.
		if anyValue.MatchString(source) && !onlyHandsOn {
			return false
		}
	}
	return owned
}

// closesOnEscape reports that the owner runs each of the functions it hands over on Escape.
func closesOnEscape(source string, values [][]string, context *RuleContext) bool {
	if len(values) == 0 || len(escapeMentions(source)) == 0 {
		return false
	}
	owner := &RuleContext{Document: &template.MarkupDocument{File: context.Document.File, Text: source}}
	return !slices.ContainsFunc(values, func(value []string) bool { return !runsOnEscape(owner, value[1]) })
}

func runsOnEscape(owner *RuleContext, function string) bool {
	action := soleAction(owner, function, actionDepth)
	return action != "" && slices.ContainsFunc(escapeCodes(owner), func(escape escapeCode) bool { return runsAction(owner, escape.code, action) })
}

func importsBeside(source string, components []string) bool {
	return slices.ContainsFunc(components, func(component string) bool {
		return regexp.MustCompile(`['"]\./` + regexp.QuoteMeta(component) + `(?:\.\w+)?['"]`).MatchString(source)
	})
}

// givesPropsTo is how code hands props to one of the components, up to some prop: `<Name a={b} ` or `Name({ a: b, `.
func givesPropsTo(components []string) string {
	names := make([]string, len(components))
	for index, component := range components {
		names[index] = regexp.QuoteMeta(component)
	}
	return `(?:<(?:` + strings.Join(names, "|") + `)\s|\b(?:` + strings.Join(names, "|") + `)\s*[(,]\s*\{)[^<;]*?`
}
