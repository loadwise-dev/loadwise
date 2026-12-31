package corerules

import (
	"path"
	"regexp"
	"slices"
	"strings"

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
		return jsxComponent(before, document.Text, source.declarations)
	}
	return "", false
}

func jsxComponent(before, text string, declarations [][]int) (name string, localOnly bool) {
	following, _ := slices.BinarySearchFunc(declarations, len(before), func(found []int, offset int) int { return found[1] - offset })
	if following == 0 {
		return "", false
	}
	last := declarations[following-1]
	found := componentName.FindStringSubmatch(before[last[0]:last[1]])
	if found == nil {
		return "", false
	}
	name = found[1]
	markup, returned := returnedMarkup(withoutComments(before[last[1]:]))
	if !returned || firstLabelTaker(markup) >= 0 || insideRepetition(markup) {
		return "", false
	}
	// A default export has another name wherever a file imports it by one.
	if template.DynamicPattern(`\bexport\s+default\s+(?:async\s+)?(?:function\s+)?` + name + `\b`).MatchString(text) {
		return "", false
	}
	exported := template.DynamicPattern(`\bexport\s+(?:async\s+)?(?:function|const|let)\s+` + name + `\b|\bexport\s*\{[^}]*\b` + name + `\b`)
	return name, !exported.MatchString(text)
}

// returnedMarkup is what the component returns, up to the end of the text. returned is false when the text ends in a
// function inside the component or in a value it keeps, since either may stand after another control or repeat.
func returnedMarkup(component string) (markup string, returned bool) {
	functions, hasBlock := openFunctions(component)
	if functions > 1 {
		return "", false
	}
	start := strings.Index(component, "=>") + len("=>")
	if hasBlock {
		// What an earlier branch returns is not rendered beside this one.
		returns := returnStatement.FindAllStringIndex(component, -1)
		if returns == nil {
			return "", false
		}
		start = returns[len(returns)-1][1]
	} else if start < len("=>") {
		return "", false
	}
	markup = component[start:]
	return markup, !endsStatement(markup)
}

// openFunctions counts the functions that the end of a component's text is inside. hasBlock tells whether the outermost
// has statements rather than one expression.
func openFunctions(component string) (count int, hasBlock bool) {
	var open []bool
	for index, character := range component {
		switch character {
		case '(', '{', '[':
			header := strings.TrimSpace(component[max(0, index-maxFunctionHeader):index])
			isFunction := strings.HasSuffix(header, "=>") || character == '{' && (len(open) == 0 || functionHeader.MatchString(header))
			if isFunction && !slices.Contains(open, true) {
				hasBlock = character == '{'
			}
			open = append(open, isFunction)
		case ')', '}', ']':
			open = open[:max(0, len(open)-1)]
		}
	}
	for _, isFunction := range open {
		if isFunction {
			count++
		}
	}
	return count, hasBlock && count > 0
}

// How far before its brace the header of a nested function is looked for.
const maxFunctionHeader = 200

// endsStatement is true when the text leaves the expression it starts in.
func endsStatement(text string) bool {
	depth := 0
	for _, character := range text {
		switch character {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case ';':
			if depth == 0 {
				return true
			}
		}
		if depth < 0 {
			return true
		}
	}
	return false
}

// firstLabelTaker is where the markup first holds something that may take a label around it, -1 for nowhere.
func firstLabelTaker(markup string) int {
	for _, found := range mayTakeLabel.FindAllStringIndex(markup, -1) {
		if !takesNoLabel.MatchString(markup[found[0]:found[1]]) {
			return found[0]
		}
	}
	return -1
}

// insideRepetition is true while a list callback or an `{#each}` is still open at the end of the markup.
func insideRepetition(markup string) bool {
	for _, call := range repeatsMarkup.FindAllStringIndex(markup, -1) {
		rest := markup[call[1]:]
		if strings.Count(rest, "(")+1 > strings.Count(rest, ")") {
			return true
		}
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
