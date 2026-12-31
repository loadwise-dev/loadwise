package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A click on a time stamp or a card often repeats a button beside it, written in the other branch of a condition. The
// parser only says that both are conditional, so the conditions are read from the source.

// How far around the element the button is searched: its parent and the part around that.
const twinSearchDepth = 2

func repeatsTwinButton(element *template.MarkupElement, handler string, context *RuleContext) bool {
	handler = onOneLine(handler)
	// A backdrop is judged with the other dismissing layers, which need more evidence.
	if fillsContainer(element) || coversScreen(element) || !isScriptFile(context.Document.File) || !reference.MatchString(handler) {
		return false
	}
	if readsItsElement(element, handler, context) {
		return false
	}
	ancestors := context.Ancestors
	for depth := len(ancestors) - 1; depth >= max(len(ancestors)-twinSearchDepth, 0); depth-- {
		if twinButtonWithin(ancestors[depth], element, handler, context) {
			return true
		}
	}
	return false
}

var elementRead = regexp.MustCompile(`\b(?:currentTarget|target|dataset)\b`)

// readsItsElement: one handler serves several items when it reads which of them was clicked from the element.
func readsItsElement(element *template.MarkupElement, handler string, context *RuleContext) bool {
	if body := namedBody(context, handler); body != "" {
		return elementRead.MatchString(body)
	}
	if isZeroArgCallback(context, handler) {
		return false
	}
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := attribute.Name
		return name == "id" || name == "name" || name == "value" || strings.HasPrefix(name, "data-") && !strings.HasPrefix(name, "data-test")
	})
}

type zeroArgCallbackKey struct{ name string }

type sourceWithoutCommentsKey struct{}

// isZeroArgCallback reports a TypeScript property or parameter signature declaring name as a zero-parameter function,
// which cannot receive or inspect the click event or clicked element.
func isZeroArgCallback(context *RuleContext, name string) bool {
	file := context.Document.File
	if !identifier.MatchString(name) || (!strings.HasSuffix(file, ".ts") && !strings.HasSuffix(file, ".tsx")) {
		return false
	}
	// Many controls share a few handlers, and each search reads the whole file.
	return context.Document.Memo(zeroArgCallbackKey{name}, func() any {
		source := context.Document.Memo(sourceWithoutCommentsKey{}, func() any {
			return comment.ReplaceAllString(context.Document.Text, "")
		}).(string)
		quoted := regexp.QuoteMeta(name)
		zeroArg := regexp.MustCompile(`\b` + quoted + `\??\s*:\s*\(\s*\)\s*=>\s*[^\s{]`)
		if !zeroArg.MatchString(source) {
			return false
		}
		conflicting := regexp.MustCompile(`\b` + quoted + `\??\s*:\s*(?:\(\s*[^)\s]|\w*(?:Event|Handler)\w*\b|Function\b)`)
		return !conflicting.MatchString(source)
	}).(bool)
}

type clickedButtonsKey struct{ around *template.MarkupElement }

// clickedButtons are the native buttons with a click handler around the element, found once for all rows of a list.
func clickedButtons(around *template.MarkupElement, document *template.MarkupDocument) []*template.MarkupElement {
	return document.Memo(clickedButtonsKey{around}, func() any {
		return slices.DeleteFunc(plainDescendants(around, document), func(part *template.MarkupElement) bool {
			return part.TagName != "button" || !template.HasAttribute(part, "onclick")
		})
	}).([]*template.MarkupElement)
}

// twinButtonWithin finds buttons with the handler that are there whenever the element is: under no condition the
// element lacks, or in both branches of one condition.
func twinButtonWithin(around, element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	buttons := slices.DeleteFunc(slices.Clone(clickedButtons(around, document)), func(button *template.MarkupElement) bool {
		return !isTwinButton(button, handler, document)
	})
	if len(buttons) == 0 {
		return false
	}
	// Inside a loop the same name may be the handler of one item.
	own, known := renderConditions(document, around, element)
	if !known {
		return false
	}
	missing := map[string]bool{}
	for _, button := range buttons {
		conditions, known := renderConditions(document, around, button)
		if !known || button.IsConditional && len(conditions) == 0 {
			continue
		}
		lacking := slices.DeleteFunc(conditions, func(condition string) bool { return slices.Contains(own, condition) })
		switch {
		case len(lacking) == 0:
			return true
		case len(lacking) == 1:
			if missing[negated(lacking[0])] {
				return true
			}
			missing[lacking[0]] = true
		}
	}
	return false
}

// plainDescendants are the elements reached through shown native elements only: a component may keep what it is given
// closed, as a popover does.
func plainDescendants(around *template.MarkupElement, document *template.MarkupDocument) []*template.MarkupElement {
	var found []*template.MarkupElement
	for _, child := range around.Children {
		found = append(found, child)
		if child.IsIntrinsic && isShownWith(child, document) {
			found = append(found, plainDescendants(child, document)...)
		}
	}
	return found
}

func isTwinButton(button *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(button, "onclick")
	if button.TagName != "button" || click == nil || click.CapturePhase || onOneLine(click.HandlerText) != handler ||
		button.HasSpreadAttributes && !spreadsOnlyDescriptions(button, document) {
		return false
	}
	return !template.HasAttribute(button, "disabled") && !template.HasAttribute(button, "tabindex") &&
		!template.IsPossiblyHidden(button) && !hiddenByClass(button) && (!styleMayHide(button) || onlyColours(button, document)) &&
		!template.HasAttribute(button, "inert")
}

var colourStyle = regexp.MustCompile(`^\{(?:\s*(?:background|backgroundColor|borderColor|color)\s*:\s*[\w$.'"#-]+\s*,?)+\s*\}$`)

// onlyColours: a written style object that sets nothing but colours leaves the button where the keyboard finds it.
func onlyColours(button *template.MarkupElement, document *template.MarkupDocument) bool {
	style := template.AttributeNamed(button, "style")
	return style != nil && colourStyle.MatchString(strings.TrimSpace(template.WrittenValue(document, style)))
}

var describingSpread = regexp.MustCompile(`\{\.\.\.\(\s*[\w$!.]+\s*\?\s*\{([^{}]*)\}\s*:\s*\{\s*\}\s*\)\s*\}`)
var objectKey = regexp.MustCompile(`(?:^|,)\s*["']?([\w$-]+)["']?\s*:`)
var describingKey = regexp.MustCompile(`^(?:role|title|aria-[\w-]+|data-[\w-]+)$`)

// spreadsOnlyDescriptions reports that every spread of the tag is a written object of roles, names and data.
func spreadsOnlyDescriptions(button *template.MarkupElement, document *template.MarkupDocument) bool {
	tag := template.TextFrom(document, button.Line, button.Column)
	tag = tag[:contentStart(tag)]
	spreads := describingSpread.FindAllStringSubmatch(tag, -1)
	if len(spreads) != strings.Count(tag, "{...") {
		return false
	}
	return !slices.ContainsFunc(spreads, func(spread []string) bool {
		return slices.ContainsFunc(objectKey.FindAllStringSubmatch(spread[1], -1), func(key []string) bool {
			return !describingKey.MatchString(key[1])
		})
	})
}

var andCondition = regexp.MustCompile(`^\{\s*(!?[\w$.]+(?:\s*&&\s*!?[\w$.]+)*)\s*&&\s*\(?\s*<`)
var ternaryCondition = regexp.MustCompile(`^\{\s*(!?[\w$.]+)\s*\?\s*\(?\s*<`)

var elseElement = regexp.MustCompile(`^:\s*\(?\s*<`)

type openBracket struct {
	at, elseAt int
}

// renderConditions lists what must hold for the part to render inside the element around it, false when a brace on the
// way is anything but `{a && <…>}` or `{a ? <…> : <…>}`.
func renderConditions(document *template.MarkupDocument, around, part *template.MarkupElement) ([]string, bool) {
	source := template.TextFrom(document, around.Line, around.Column)
	tail := template.TextFrom(document, part.Line, part.Column)
	if len(tail) >= len(source) {
		return nil, false
	}
	var conditions []string
	for _, open := range openBrackets(source[:len(source)-len(tail)]) {
		if source[open.at] != '{' {
			continue
		}
		expression := source[open.at:]
		if both := andCondition.FindStringSubmatch(expression); both != nil {
			for _, condition := range strings.Split(both[1], "&&") {
				conditions = append(conditions, strings.TrimSpace(condition))
			}
			continue
		}
		either := ternaryCondition.FindStringSubmatch(expression)
		if either == nil {
			return nil, false
		}
		condition := either[1]
		if open.elseAt > 0 {
			// `: ready && <…>` asks for more than the first condition failing, and a colon among unclosed tags is text.
			if !elseElement.MatchString(source[open.elseAt:]) || !tagsBalance(source[open.at:open.elseAt]) {
				return nil, false
			}
			condition = negated(condition)
		}
		conditions = append(conditions, condition)
	}
	return conditions, true
}

var openingTagStart = regexp.MustCompile(`<[A-Za-z>]`)

func tagsBalance(markup string) bool {
	closings := strings.Count(markup, "</") + strings.Count(markup, "/>") - strings.Count(markup, "</>")
	return len(openingTagStart.FindAllString(markup, -1)) == closings
}

func negated(condition string) string {
	if positive, found := strings.CutPrefix(condition, "!"); found {
		return positive
	}
	return "!" + condition
}

// openBrackets are the brackets still open at the end of the code.
func openBrackets(code string) []openBracket {
	var open []openBracket
	scanCode(code, func(index int, character byte) {
		switch {
		case strings.IndexByte("([{", character) >= 0:
			open = append(open, openBracket{at: index})
		case strings.IndexByte(")]}", character) >= 0 && len(open) > 0:
			open = open[:len(open)-1]
		case character == ':' && len(open) > 0:
			open[len(open)-1].elseAt = index
		}
	})
	return open
}

// unclosedCode is the code without strings and without what stands in brackets that are closed again.
func unclosedCode(code string) string {
	var kept []byte
	var starts []int
	scanCode(code, func(_ int, character byte) {
		if strings.IndexByte(")]}", character) >= 0 && len(starts) > 0 {
			kept, starts = kept[:starts[len(starts)-1]], starts[:len(starts)-1]
			return
		}
		if strings.IndexByte("([{", character) >= 0 {
			starts = append(starts, len(kept))
		}
		kept = append(kept, character)
	})
	return string(kept)
}

// scanCode visits every character outside a string. A quote only starts a string where an expression or attribute
// value may start, so an apostrophe in JSX text is text.
func scanCode(code string, visit func(index int, character byte)) {
	quote, previous := byte(0), byte(0)
	for index := 0; index < len(code); index++ {
		character := code[index]
		switch {
		case quote != 0:
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
			continue
		case strings.IndexByte("'\"`", character) >= 0 && strings.IndexByte("=({[,:?&|+", previous) >= 0:
			quote = character
		default:
			visit(index, character)
		}
		if strings.IndexByte(" \t\r\n", character) < 0 {
			previous = character
		}
	}
}
