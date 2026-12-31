package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// An unscoped style block of a Vue file reaches the whole application, and the rest of the application reaches the
// component. A rule that also asks for a class around the element, as in `.comments .upload-input`, outweighs a shared
// rule for the class alone, so it settles the matter for a file picker that only a script opens.

type unscopedStylesKey struct{}

func unscopedStyleDeclarations(context *RuleContext) []styleDeclaration {
	return context.Document.Memo(unscopedStylesKey{}, func() any {
		var declarations []styleDeclaration
		if !strings.HasSuffix(context.Document.File, ".vue") {
			return declarations
		}
		blocks := styleBlock.FindAllStringSubmatch(context.Document.Text, -1)
		// With a scoped block the component's own styles are read already.
		if slices.ContainsFunc(blocks, isScopedBlock) {
			return declarations
		}
		for _, source := range styleBlockSources(blocks) {
			declarations = appendDeclarations(declarations, source)
		}
		return declarations
	}).([]styleDeclaration)
}

// hiddenByQualifiedStyle is hiddenByOwnStylesheet for the unscoped styles of a Vue component.
func hiddenByQualifiedStyle(chain []*template.MarkupElement, context *RuleContext) bool {
	element := chain[len(chain)-1]
	names := staticSelectorNames(element)
	if !isPlainFilePicker(element) || len(names) == 0 {
		return false
	}
	declarations := unscopedStyleDeclarations(context)
	hidden := false
	for _, declaration := range declarations {
		shows, hides := shownDeclaration.MatchString(declaration.text), !declaration.conditional && goneDeclaration.MatchString(declaration.text)
		if !shows && !hides {
			continue
		}
		for _, selector := range declaration.selectors {
			if shows && mayMatch(selector, element, names) {
				return false
			}
			hidden = hidden || hides && isQualifiedSelector(selector, chain, names, declarations)
		}
	}
	return hidden && opensUnseen(element, context)
}

// isQualifiedSelector: each part before the element's own is an element around it in this component, or the first part is
// the class that every style of this component asks for, the one for its root element too, so the component is never
// used without it. A state such as `.dark` stands beside styles that do without.
func isQualifiedSelector(selector string, chain []*template.MarkupElement, names []string, declarations []styleDeclaration) bool {
	outer, rest, qualified := strings.Cut(selector, " ")
	if !qualified {
		return false
	}
	return selectsInChain(selector, chain, names) ||
		selectsInChain(strings.TrimSpace(rest), chain, names) && stylesRootBelow(outer, chain, declarations)
}

func stylesRootBelow(outer string, chain []*template.MarkupElement, declarations []styleDeclaration) bool {
	if classOrID.FindString(outer) != outer {
		return false
	}
	root := slices.IndexFunc(chain, func(element *template.MarkupElement) bool { return element.TagName != "template" })
	names := staticSelectorNames(chain[root])
	if slices.ContainsFunc(declarations, func(declaration styleDeclaration) bool {
		return !declaration.conditional && slices.ContainsFunc(declaration.selectors, func(selector string) bool {
			return !strings.HasPrefix(selector, outer) || classOrID.FindString(selector) != outer
		})
	}) {
		return false
	}
	return slices.ContainsFunc(declarations, func(declaration styleDeclaration) bool {
		return !declaration.conditional && slices.ContainsFunc(declaration.selectors, func(selector string) bool {
			parts := strings.Fields(selector)
			return len(parts) == 2 && parts[0] == outer && isPlainSelector(parts[1], chain[root], names)
		})
	})
}

func isPlainFilePicker(element *template.MarkupElement) bool {
	return element.TagName == "input" && template.IsStaticValue(element, "type", "file") && !element.HasSpreadAttributes &&
		!bindsClassOrStyle(element) && !template.HasAttribute(element, "style")
}

// opensUnseen: a script clicks the picker and none puts it on the page.
func opensUnseen(element *template.MarkupElement, context *RuleContext) bool {
	source, class := context.Document.Text, componentClass(context)
	return clickedByScript(element, context.Document, source+"\n"+class) &&
		!scriptShows.MatchString(withoutOtherElements(source, element, context.Document)) && !scriptShows.MatchString(class)
}

var classListRead = regexp.MustCompile(`\.classList\.contains\(`)

// A style property that has nothing to do with whether the element shows.
var namedProperty = regexp.MustCompile(`\.style\[\s*['"]([\w-]+)['"]\s*\]`)
var showingProperty = regexp.MustCompile(`(?i)^(?:display|visibility|all|cssText)$`)

func withoutUnrelatedProperties(source string) string {
	var kept strings.Builder
	copied := 0
	for _, write := range namedProperty.FindAllStringSubmatchIndex(source, -1) {
		if !showingProperty.MatchString(source[write[2]:write[3]]) {
			kept.WriteString(source[copied:write[0]])
			kept.WriteByte(' ')
			copied = write[1]
		}
	}
	if copied == 0 {
		return source
	}
	kept.WriteString(source[copied:])
	return kept.String()
}

// A write to the style of an element that a name holds, or a Vue template reference, directly and not through what is
// inside it.
var namedStyle = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*)(\.value)?[?!]*\.(?:style|classList|className|setAttribute)\b`)

var writtenReference = regexp.MustCompile(`\sref\s*=\s*["']([A-Za-z_$][\w$]*)["']`)

// withoutOtherElements drops the reads of a class list, the writes of properties that show nothing, and the writes to
// elements of other template references and to those that the script has just created. Any other name may be an alias
// of the picker.
func withoutOtherElements(source string, element *template.MarkupElement, document *template.MarkupDocument) string {
	source = classListRead.ReplaceAllString(source, " ")
	source = withoutUnrelatedProperties(source)
	others := map[string]bool{}
	if strings.HasSuffix(document.File, ".vue") {
		for _, reference := range writtenReference.FindAllStringSubmatch(source, -1) {
			others[reference[1]] = true
		}
		delete(others, elementReference(element, document))
	}
	var kept strings.Builder
	copied := 0
	for _, write := range namedStyle.FindAllStringSubmatchIndex(source, -1) {
		name, isReference := source[write[2]:write[3]], write[4] >= 0
		if isReference && others[name] || !isReference && isJustCreated(name, source[:write[2]]) {
			kept.WriteString(source[copied:write[0]] + " ")
			copied = write[1]
		}
	}
	return kept.String() + source[copied:]
}

var startsFunction = regexp.MustCompile(`=>|\bfunction\b`)

// isJustCreated: the last value the name got before this point is a new element, in a block that is still open and with
// no function in between, which could take the name for a parameter.
func isJustCreated(name, before string) bool {
	assigned := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(name)+`(?:\s*:[^=\n;]*)?\s*=[^=>]`).FindAllStringIndex(before, -1)
	if assigned == nil {
		return false
	}
	since := before[assigned[len(assigned)-1][1]-1:]
	return strings.HasPrefix(strings.TrimSpace(since), "document.createElement(") && !startsFunction.MatchString(since) &&
		!leavesBlock(since)
}

func leavesBlock(code string) bool {
	depth := 0
	for _, character := range code {
		switch character {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth < 0 {
			return true
		}
	}
	return false
}
