package corerules

import (
	"path"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A component that is only a field gets its name from the `<label>` each caller puts around it. The proof needs the
// field to be the first control the component renders, and every mention of the component to be a labelled use.

const callerLabelReason = "Every use of this component found in the project puts it inside a <label> with text, which names this field. Check any use outside the project."

var (
	topLevelDeclaration = regexp.MustCompile(`(?m)^(?:export[ \t]+)?(?:default[ \t]+)?(?:async[ \t]+)?(?:function|const|let|var|class)\b[ \t]*\*?[ \t]*[\w$]*`)
	componentName       = regexp.MustCompile(`(?:function|const|let)[ \t]+([A-Z][A-Za-z0-9]{3,})$`)
	componentStem       = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{3,}$`)
	// A control, or what may render one, takes the label before a later field does.
	mayTakeLabel = regexp.MustCompile(`<(?:(?:input|select|textarea|button|meter|output|progress|slot|component)\b|svelte:|[A-Z]|[a-z]+-)[^<>]*|\{\s*(?:props\.)?children\b|\{@render\b`)
	// These take no label: hidden inputs, and components that by their name render text, an icon or nothing of their own.
	takesNoLabel    = regexp.MustCompile(`^<(?:input\b[^<>]*\btype=["']hidden["']|(?:Trans|Translate|T|FormattedMessage|Fragment|React\.Fragment|Icon|\w+Icon)\b)`)
	scriptAndStyle  = regexp.MustCompile(`(?is)<script\b.*?</script\s*>|<style\b.*?</style\s*>|<!--.*?-->`)
	returnStatement = regexp.MustCompile(`\breturn\b`)
	movesElsewhere  = regexp.MustCompile(`createPortal|<Teleport\b|<teleport\b|<Portal\b`)
	repeatsMarkup   = regexp.MustCompile(`\.(?:map|flatMap)\(`)
	functionHeader  = regexp.MustCompile(`\bfunction\b[\w$\s*]*\([^()]*\)$`)
)

type callerLabelsKey struct{ name string }

// labelledByCallers is true for the field of a component whose every use in the project is inside a label with text.
func labelledByCallers(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if isRepeatedMarkup(element, context) {
		return false
	}
	name, localOnly := renderingComponent(element, document)
	if name == "" {
		return false
	}
	return document.Memo(callerLabelsKey{name}, func() any {
		if localOnly {
			uses, proven := labelledUses(document.Text, newCallerPatterns(name, ""))
			return proven && uses > 0
		}
		return everyProjectUseIsLabelled(context, name)
	}).(bool)
}

// componentSource is what every field of one document asks, read once.
type componentSource struct {
	movesElsewhere bool
	// firstControl is where a template component first renders something that may take a label, -1 for none.
	firstControl int
	declarations [][]int
}

type componentSourceKey struct{}

func componentSourceOf(document *template.MarkupDocument) componentSource {
	return document.Memo(componentSourceKey{}, func() any {
		source := componentSource{movesElsewhere: movesElsewhere.MatchString(document.Text), firstControl: -1}
		switch path.Ext(document.File) {
		case ".vue", ".svelte":
			// Blanks keep the positions of what follows a script, a style or a comment.
			source.firstControl = firstLabelTaker(scriptAndStyle.ReplaceAllStringFunc(document.Text, func(block string) string { return strings.Repeat(" ", len(block)) }))
		case ".tsx", ".jsx":
			source.declarations = topLevelDeclaration.FindAllStringIndex(document.Text, -1)
		}
		return source
	}).(componentSource)
}

// renderingComponent is the component whose first control the element is, "" when that is not proven. localOnly is true
// for a component that no other file can import.
func renderingComponent(element *template.MarkupElement, document *template.MarkupDocument) (name string, localOnly bool) {
	source := componentSourceOf(document)
	if source.movesElsewhere {
		return "", false
	}
	before := document.Text[:len(document.Text)-len(template.TextFrom(document, element.Line, element.Column))]
	switch extension := path.Ext(document.File); extension {
	case ".vue", ".svelte":
		stem := strings.TrimSuffix(tspath.GetBaseFileName(tspath.NormalizePath(document.File)), extension)
		if !componentStem.MatchString(stem) || source.firstControl >= 0 && source.firstControl < len(before) || insideRepetition(before) {
			return "", false
		}
		return stem, false
	case ".tsx", ".jsx":
		return jsxComponent(document, len(before), source.declarations)
	}
	return "", false
}

func jsxComponent(document *template.MarkupDocument, offset int, declarations [][]int) (name string, localOnly bool) {
	following, _ := slices.BinarySearchFunc(declarations, offset, func(found []int, offset int) int { return found[1] - offset })
	if following == 0 {
		return "", false
	}
	last, end := declarations[following-1], len(document.Text)
	if following < len(declarations) {
		end = declarations[following][1]
	}
	found := componentName.FindStringSubmatch(document.Text[last[0]:last[1]])
	if found == nil {
		return "", false
	}
	component := document.Memo(componentReadingKey{last[1]}, func() any {
		return readComponent(found[1], document.Text, document.Text[last[1]:end])
	}).(*componentReading)
	if component.isDefaultExport() || !component.isFirstControl(document, offset-last[1]) {
		return "", false
	}
	return component.name, !component.isExported()
}

type componentReadingKey struct{ start int }

// componentReading is one JSX component, read once for all fields in it.
type componentReading struct {
	name string
	// code is the component from its name to the next declaration, each comment replaced by one space.
	code                        string
	comments                    []commentSpan
	brackets                    []openBracket
	returns                     [][]int
	isDefaultExport, isExported func() bool
}

type returnedMarkupKey struct {
	component *componentReading
	start     int
}

// returnedMarkup is one value a component returns: where it ends and where it first holds something that may take a
// label, -1 for neither.
type returnedMarkup struct{ end, firstControl int }

func readComponent(name, text, component string) *componentReading {
	code := withoutComments(component)
	return &componentReading{
		name: name, code: code, comments: commentsOf(component), brackets: openBrackets(code),
		returns: returnStatement.FindAllStringIndex(code, -1),
		// A default export has another name wherever a file imports it by one.
		isDefaultExport: sync.OnceValue(func() bool {
			return template.DynamicPattern(`\bexport\s+default\s+(?:async\s+)?(?:function\s+)?` + name + `\b`).MatchString(text)
		}),
		isExported: sync.OnceValue(func() bool {
			return template.DynamicPattern(`\bexport\s+(?:async\s+)?(?:function|const|let)\s+` + name + `\b|\bexport\s*\{[^}]*\b` + name + `\b`).MatchString(text)
		}),
	}
}

// isFirstControl is true when what stands at the offset of the component is the first control of what it returns.
func (component *componentReading) isFirstControl(document *template.MarkupDocument, offset int) bool {
	offset = component.codeOffset(offset)
	start := component.returnedBefore(offset)
	if start < 0 {
		return false
	}
	markup := document.Memo(returnedMarkupKey{component, start}, func() any {
		return returnedMarkup{end: statementEnd(component.code[start:]), firstControl: firstLabelTaker(component.code[start:])}
	}).(returnedMarkup)
	length := offset - start
	isBefore := func(position int) bool { return position >= 0 && position < length }
	return !isBefore(markup.end) && !isBefore(markup.firstControl) && !insideRepetition(component.code[start:offset])
}

// codeOffset is where an offset of the component's text lies in its code.
func (component *componentReading) codeOffset(offset int) int {
	removed := 0
	for _, comment := range component.comments {
		if comment.start >= offset {
			break
		}
		removed += min(comment.end, offset) - comment.start - len(" ")
	}
	return offset - removed
}

// returnedBefore is where the value starts that the component returns at the offset, -1 inside a function of the
// component or a value it keeps, since either may stand after another control or repeat.
func (component *componentReading) returnedBefore(offset int) int {
	following, _ := slices.BinarySearchFunc(component.brackets, offset, func(bracket openBracket, offset int) int { return bracket.position - offset })
	var within openBracket
	if following > 0 {
		within = component.brackets[following-1]
	}
	switch {
	case within.functions > 1:
		return -1
	case within.functions == 1 && within.hasBlock:
		// What an earlier branch returns is not rendered beside this one.
		later, _ := slices.BinarySearchFunc(component.returns, offset+1, func(found []int, offset int) int { return found[1] - offset })
		if later == 0 {
			return -1
		}
		return component.returns[later-1][1]
	}
	arrow := strings.Index(component.code[:offset], "=>")
	if arrow < 0 {
		return -1
	}
	return arrow + len("=>")
}

// openBracket is the state after one bracket: how many functions are open there, and whether the outermost has
// statements rather than one expression.
type openBracket struct {
	position, functions int
	hasBlock            bool
}

func openBrackets(code string) []openBracket {
	var brackets []openBracket
	var open []bool
	functions, hasBlock := 0, false
	for index, character := range code {
		switch character {
		case '(', '{', '[':
			header := strings.TrimSpace(code[max(0, index-maxFunctionHeader):index])
			isFunction := strings.HasSuffix(header, "=>") || character == '{' && (len(open) == 0 || functionHeader.MatchString(header))
			if isFunction {
				if functions == 0 {
					hasBlock = character == '{'
				}
				functions++
			}
			open = append(open, isFunction)
		case ')', '}', ']':
			if len(open) > 0 {
				if open[len(open)-1] {
					functions--
				}
				open = open[:len(open)-1]
			}
		default:
			continue
		}
		brackets = append(brackets, openBracket{index, functions, hasBlock})
	}
	return brackets
}

// How far before its brace the header of a nested function is looked for.
const maxFunctionHeader = 200

// statementEnd is where the text leaves the expression it starts in, -1 when it does not.
func statementEnd(text string) int {
	depth := 0
	for index, character := range text {
		switch character {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case ';':
			if depth == 0 {
				return index
			}
		}
		if depth < 0 {
			return index
		}
	}
	return -1
}

// firstLabelTaker is where the markup first holds something that may take a label around it, -1 for nowhere.
func firstLabelTaker(markup string) int {
	for start := 0; ; {
		found := mayTakeLabel.FindStringIndex(markup[start:])
		if found == nil {
			return -1
		}
		if !takesNoLabel.MatchString(markup[start+found[0] : start+found[1]]) {
			return start + found[0]
		}
		start += found[1]
	}
}

// insideRepetition is true while a list callback or an `{#each}` is still open at the end of the markup.
func insideRepetition(markup string) bool {
	unclosed, end := 1, len(markup)
	for _, call := range slices.Backward(repeatsMarkup.FindAllStringIndex(markup, -1)) {
		rest := markup[call[1]:end]
		unclosed += strings.Count(rest, "(") - strings.Count(rest, ")")
		if unclosed > 0 {
			return true
		}
		end = call[1]
	}
	return strings.Count(markup, "{#each") > strings.Count(markup, "{/each}")
}

func isRepeatedMarkup(element *template.MarkupElement, context *RuleContext) bool {
	for _, held := range append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element) {
		if !held.IsIntrinsic && held.TagName != "template" || template.HasAttribute(held, "v-for") {
			return true
		}
	}
	return false
}
