package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var staticFileTag = regexp.MustCompile(`^\{%-?\s*static\s+['"]([^'"]+)['"]\s*-?%\}$`)

// Libraries do not know the elements of this page. Another script, also a minified one, may be the project's own.
var libraryScript = regexp.MustCompile(`(?i)^(?:https?:)?//(?:[\w.-]*\.)?(?:cdnjs\.cloudflare\.com|unpkg\.com|jsdelivr\.net|googleapis\.com|gstatic\.com|code\.jquery\.com|bootstrapcdn\.com|googletagmanager\.com)/` +
	`|(?:^|/)(?:jquery|bootstrap|popper|vue|react|react-dom|alpine|htmx|lodash|moment|d3)(?:[.-](?:\d[\w.-]*?|slim|ui|migrate|bundle|umd|global|prod|production))*\.min\.js(?:\?|$)`)

// A module that these forms name is not followed, so what it does stays unknown.
var unfollowedModule = regexp.MustCompile(`(?:\bfrom|\bimport)\s*['"](?:[@~#][\w-]*/|src/|/)|\bexport\s[^'"\n;]*\sfrom\s*['"]\.|\b(?:import|require)\(\s*['"\x60][./@~]`)

var wholePage = regexp.MustCompile(`(?i)<html[\s>]`)

// scriptsMatch looks for a pattern in every script of the page, and in its markup without the attributes that hide.
// A script that could not be read counts as a match.
func scriptsMatch(context *RuleContext, written *regexp.Regexp, kept string, pattern *regexp.Regexp) bool {
	return context.Document.Memo(scriptsMatchKey{pattern}, func() any {
		scripts, complete := everyPageScript(context)
		return !complete || pattern.MatchString(written.ReplaceAllString(context.Document.Text, kept)) || slices.ContainsFunc(scripts, pattern.MatchString)
	}).(bool)
}

type scriptsMatchKey struct{ pattern *regexp.Regexp }

// onlyReadScriptsReach is false when code in a file this check does not read can find the element: another module of a
// component, or a script of the layout around a partial page. A partial whose own script handles the element is settled.
func onlyReadScriptsReach(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if !isFoundFromOutside(element, document) && !isHandedOn(element) {
		return true
	}
	if !plainHtmlFile.Test(document.File) {
		return false
	}
	return wholePage.MatchString(document.Text) && !template.ServerTemplateMarker.Test(document.Text) || isLookedUpHere(element, context)
}

// isHandedOn: a reference, a directive or passed attributes give the element to code that can be anywhere.
func isHandedOn(element *template.MarkupElement) bool {
	return element.HasSpreadAttributes || slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "bind:this" || strings.HasPrefix(attribute.Name, "use:") ||
			attribute.Name == "ref" && attribute.Value.Kind == template.MarkupValueStatic || strings.HasPrefix(attribute.Name, "#")
	})
}

func isLookedUpHere(element *template.MarkupElement, context *RuleContext) bool {
	id, _ := template.StaticAttributeText(element, "id")
	if id == "" {
		return false
	}
	lookup := regexp.MustCompile(`\(\s*['"\x60]#?` + regexp.QuoteMeta(id) + `['"\x60]\s*\)`)
	scripts, _ := everyPageScript(context)
	return lookup.MatchString(context.Document.Text) || slices.ContainsFunc(scripts, lookup.MatchString)
}

type everyPageScriptKey struct{}

type readScripts struct {
	sources  []string
	complete bool
}

// everyPageScript is the text of the scripts outside the document that can change it. complete is false when one could
// not be read.
func everyPageScript(context *RuleContext) (sources []string, complete bool) {
	document := context.Document
	read := document.Memo(everyPageScriptKey{}, func() any {
		component := []string{coreautofocus.ComponentScript(context)}
		if !plainHtmlFile.Test(document.File) {
			return readScripts{component, true}
		}
		files, found := linkedPageScripts(context)
		if !found || unfollowedModule.MatchString(document.Text) {
			return readScripts{}
		}
		if len(files) == 0 {
			return readScripts{component, true}
		}
		linked := readWithImports(context.FileSystem, files)
		return readScripts{append(component, linked...), len(linked) < maxPageScripts && !slices.ContainsFunc(linked, unfollowedModule.MatchString)}
	}).(readScripts)
	return read.sources, read.complete
}

// linkedPageScripts are the files the page loads and the modules its inline scripts import.
func linkedPageScripts(context *RuleContext) (files []string, found bool) {
	document := context.Document
	for _, element := range template.WalkElements(document.Roots) {
		source := template.AttributeNamed(element, "src")
		if element.TagName != "script" || source == nil {
			continue
		}
		address := source.Value.Text
		if source.Value.Kind == template.MarkupValueDynamic {
			address = strings.Trim(template.WrittenValue(document, source), `"'`)
		}
		if libraryScript.MatchString(address) {
			continue
		}
		path := pageScriptFile(context, element, address)
		if path == "" {
			return nil, false
		}
		files = append(files, path)
	}
	for _, imported := range relativeImport.FindAllStringSubmatch(document.Text, -1) {
		path := ""
		if context.FileSystem != nil && isAbsolutePath(document.File) {
			path = firstModule(context.FileSystem, []string{tspath.CombinePaths(tspath.GetDirectoryPath(tspath.NormalizePath(document.File)), imported[1])})
		}
		if path == "" {
			return nil, false
		}
		files = append(files, path)
	}
	return files, true
}

// pageScriptFile also follows a server template's `{% static %}` to the static folder above the template.
func pageScriptFile(context *RuleContext, element *template.MarkupElement, address string) string {
	file := tspath.NormalizePath(context.Document.File)
	if context.FileSystem == nil || !isAbsolutePath(file) {
		return ""
	}
	named := staticFileTag.FindStringSubmatch(strings.TrimSpace(address))
	if named == nil {
		return linkedScript(context.FileSystem, file, element)
	}
	root := projectRoot(context)
	for directory := tspath.GetDirectoryPath(file); len(directory) >= len(root) && root != ""; directory = tspath.GetDirectoryPath(directory) {
		path := tspath.CombinePaths(directory, "static", named[1])
		if _, err := system.ReadBoundedSource(context.FileSystem, path, "Page script"); err == nil {
			return path
		}
		if directory == tspath.GetDirectoryPath(directory) {
			break
		}
	}
	return ""
}
