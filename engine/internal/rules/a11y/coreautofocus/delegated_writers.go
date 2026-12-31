package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// controlFinder answers which elements a selector of the handler finds.
type controlFinder struct {
	element *template.MarkupElement
	context *RuleContext
	// addressRead: the handler reads `href`, so a link it finds in content from elsewhere has one.
	addressRead bool
}

func readsHref(function *ast.Node) bool {
	reads := false
	tsx.ForEachDescendant(function, func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == "href" || ast.IsStringLiteralLike(node) && strings.Contains(node.Text(), "href") {
			reads = true
		}
	})
	return reads
}

func (finder controlFinder) isControlTag(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) && finder.reachesTag(strings.ToLower(value.Text()))
}

// reachesTag: Enter on such a control sends the click here.
func (finder controlFinder) reachesTag(tag string) bool {
	return (tag == "button" || tag == "a") && keyboardSendsClick(finder.element, tag, finder.addressRead, finder.context)
}

var selectorTag = regexp.MustCompile(`^(?:button|a)(?:$|[^\w-])`)
var selectorQuestion = regexp.MustCompile(`:[\w-]+\([^()]*\)`)
var selectorMark = regexp.MustCompile(`\[data-[\w-]+|\.[A-Za-z_][\w-]*`)

// selectsControls: whatever part of the selector matches, it finds a native button or link.
func (finder controlFinder) selectsControls(selector string) bool {
	return selector != "" && !slices.ContainsFunc(splitOutsideBrackets(selector, ","), func(part string) bool {
		return !finder.selectsControl(lastCompound(part))
	})
}

func (finder controlFinder) selectsControl(compound string) bool {
	// `a:not([href])` asks for the opposite of a link.
	if _, excluded, negated := strings.Cut(compound, ":not("); negated && strings.Contains(excluded, "href") {
		return false
	}
	// What stands in brackets describes other elements, as in `li:has(.save)`, or only narrows the choice.
	for narrower := ""; narrower != compound; {
		narrower, compound = compound, selectorQuestion.ReplaceAllString(compound, "")
	}
	if tag := selectorTag.FindString(compound); tag != "" {
		return finder.reachesTag(strings.TrimRight(tag, "[:.#"))
	}
	return slices.ContainsFunc(selectorMark.FindAllString(compound, -1), func(mark string) bool {
		if mark[0] == '[' {
			mark += "]"
		}
		return finder.marksControls(mark)
	})
}

// lastCompound is the part of a selector that describes the found element itself: `button` in `.bar > button`.
func lastCompound(selector string) string {
	selector = strings.TrimSpace(selector)
	depth := 0
	for index := len(selector) - 1; index >= 0; index-- {
		switch selector[index] {
		case ']', ')':
			depth++
		case '[', '(':
			depth--
		case ' ', '>', '+', '~':
			if depth == 0 {
				return selector[index+1:]
			}
		}
	}
	return selector
}

type markedControlsKey struct{ mark string }

// marksControls: every element that the component and the files it imports write with this class or data attribute is a
// native button or link, and they write at least one.
func (finder controlFinder) marksControls(mark string) bool {
	context := finder.context
	return !finder.holdsUnreadPart() && context.Document.Memo(markedControlsKey{mark}, func() any {
		controls, others := countWriters(context.Document.Text+"\n"+ComponentScript(context), mark)
		for _, source := range importedSources(context) {
			if others > 0 {
				break
			}
			moreControls, moreOthers := countWriters(source, mark)
			controls, others = controls+moreControls, others+moreOthers
		}
		return controls > 0 && others == 0
	}).(bool)
}

// A module of the project that is imported through an alias, whose file is not looked up here.
var aliasedModule = regexp.MustCompile(`^(?:/?[@~]/|~|/|#|src/|\$lib/)`)

// holdsUnreadPart: the element shows a component of the project that could write the mark on anything. An icon draws.
func (finder controlFinder) holdsUnreadPart() bool {
	imports := codeOf(finder.context).imports
	return slices.ContainsFunc(template.WalkElements(finder.element.Children), func(part *template.MarkupElement) bool {
		name, _, _ := strings.Cut(part.TagName, ".")
		return !strings.HasSuffix(name, "Icon") && aliasedModule.MatchString(imports[name].module)
	})
}

// countWriters counts the elements that carry the mark, in markup, in JSX and in HTML held in a string.
func countWriters(source, mark string) (controls, others int) {
	name := strings.Trim(mark, ".[]")
	// A script writes `data-save-row` as `line.dataset.saveRow = id`, on an element that is not looked up.
	if property, isData := strings.CutPrefix(name, "data-"); isData && strings.Contains(source, "dataset.") &&
		regexp.MustCompile(`\bdataset\.`+camelCased(property)+`\s*=[^=]`).MatchString(withoutComments(source)) {
		return 0, 1
	}
	if !strings.Contains(source, name) {
		return 0, 0
	}
	source = withoutComments(source)
	for _, place := range regexp.MustCompile(`[^\w-]`+regexp.QuoteMeta(name)+`(?:[^\w-]|$)`).FindAllStringIndex(source, -1) {
		// Selectors and stylesheets only name it. `[class.save]="ready"` writes it.
		if source[place[0]] == mark[0] && !strings.HasSuffix(source[:place[0]], "[class") {
			continue
		}
		switch at := place[0] + 1; {
		case onNativeControl(source, at) || onCreatedButton(source, at):
			controls++
		default:
			others++
		}
	}
	return controls, others
}

var dashedPart = regexp.MustCompile(`-[a-z]`)

func camelCased(name string) string {
	return dashedPart.ReplaceAllStringFunc(name, func(part string) string { return strings.ToUpper(part[1:]) })
}

var outOfTabOrder = regexp.MustCompile(`(?i)\stabindex=["'{]*-`)
var openedTag = regexp.MustCompile(`^<([A-Za-z][\w.-]*)`)

func onNativeControl(source string, at int) bool {
	for start := at; start > max(0, at-longestTag); {
		start = strings.LastIndexByte(source[:start], '<')
		if start < 0 {
			return false
		}
		opened := openedTag.FindStringSubmatch(source[start:min(len(source), start+longestTag)])
		if opened == nil {
			continue
		}
		if contentStart(source[start:at]) > 0 || at-start >= longestTag {
			continue
		}
		tag := source[start:min(len(source), start+longestTag)]
		if end := contentStart(tag); end > 0 {
			tag = tag[:end]
		}
		return !outOfTabOrder.MatchString(tag) && (opened[1] == "button" || opened[1] == "a" && strings.Contains(tag, "href="))
	}
	return false
}

var assignedClass = regexp.MustCompile(`([\w$]+)\.(?:className\s*=\s*|classList\.add\(\s*)['"\x60][\w -]*$`)

// The room `button.className = 'toolbar ` takes before a class.
const assignmentLead = 120

// onCreatedButton reads `button.className = 'copy'` after `const button = document.createElement('button')`.
func onCreatedButton(source string, at int) bool {
	assigned := assignedClass.FindStringSubmatch(source[max(0, at-assignmentLead):at])
	if assigned == nil {
		return false
	}
	created := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(assigned[1])+`\s*=\s*document\.createElement\(\s*['"]([\w-]+)['"]`).FindAllStringSubmatch(source[:at], -1)
	return len(created) > 0 && created[len(created)-1][1] == "button"
}

// The most files that are read for one mark.
const importedFiles = 40

var relativeImport = regexp.MustCompile(`(?m)^\s*(?:import|export)\b[^'";]*?['"](\.{1,2}/[^'"]+)['"]`)
var sourceEndings = []string{"", ".tsx", ".ts", ".jsx", ".js", ".vue", ".svelte", "/index.tsx", "/index.ts", "/index.jsx", "/index.js"}

type importedSourcesKey struct{}

// importedSources are the project files the component imports by a relative path, read once per document.
func importedSources(context *RuleContext) []string {
	document := context.Document
	return document.Memo(importedSourcesKey{}, func() any {
		if context.FileSystem == nil {
			return []string(nil)
		}
		file := system.AbsolutePath(context.FileSystem, document.File)
		if document.SourcePath != "" {
			file = document.SourcePath
		}
		if !tspath.IsRootedDiskPath(file) {
			return []string(nil)
		}
		var sources []string
		folder := tspath.GetDirectoryPath(tspath.NormalizePath(file))
		for _, imported := range relativeImport.FindAllStringSubmatch(document.Text+"\n"+ComponentScript(context), importedFiles) {
			if source := readModule(context, tspath.NormalizePath(tspath.CombinePaths(folder, imported[1]))); source != "" {
				sources = append(sources, source)
			}
		}
		return sources
	}).([]string)
}

func readModule(context *RuleContext, stem string) string {
	for _, ending := range sourceEndings {
		if ending == "" && !strings.Contains(tspath.GetBaseFileName(stem), ".") || !context.FileSystem.FileExists(stem+ending) {
			continue
		}
		source, err := system.ReadBoundedSource(context.FileSystem, stem+ending, "Component source")
		if err != nil {
			return ""
		}
		return source
	}
	return ""
}
