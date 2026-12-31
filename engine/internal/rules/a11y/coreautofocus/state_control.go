package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// stateChange is a handler that only flips one flag or turns it on, under the terms it asks for first.
type stateChange struct {
	flag  string
	terms []string
}

var arrowWrapper = regexp.MustCompile(`^(?s:(?:\(\s*[\w$]*\s*\)|[\w$]+)\s*=>\s*(.*))$`)
var guardedBlock = regexp.MustCompile(`^(?s:if\s*\(([^(){}]*)\)\s*\{(.*)\})$`)
var assignedFlag = regexp.MustCompile(`^([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)\s*=\s*(!\s*[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*|true)$`)
var setterCall = regexp.MustCompile(`^set([A-Z][\w$]*)\(\s*(true|!\s*[A-Za-z_$][\w$]*|\(?\s*([A-Za-z_$][\w$]*)\s*\)?\s*=>\s*!\s*([A-Za-z_$][\w$]*))\s*\)$`)

// readStateChange reads a handler; flips reports that it turns the flag back off too.
func readStateChange(handler string) (change stateChange, flips, ok bool) {
	code := unwrappedBody(handler)
	if guarded := guardedBlock.FindStringSubmatch(code); guarded != nil {
		// With an alternative in the condition no single term has to hold.
		if strings.ContainsAny(guarded[1], "|?") {
			return change, false, false
		}
		change.terms = splitTerms(guarded[1])
		code = unwrappedBody(guarded[2])
	} else if asked := andBlock.FindStringSubmatch(code); asked != nil {
		change.terms = splitTerms(asked[1])
		code = unwrappedBody(asked[2])
	}
	if assigned := assignedFlag.FindStringSubmatch(code); assigned != nil {
		change.flag = assigned[1]
		negated, flips := strings.CutPrefix(assigned[2], "!")
		return change, flips, !flips || strings.TrimSpace(negated) == change.flag
	}
	set := setterCall.FindStringSubmatch(code)
	if set == nil {
		return change, false, false
	}
	change.flag = strings.ToLower(set[1][:1]) + set[1][1:]
	switch negated, isNegation := strings.CutPrefix(set[2], "!"); {
	case set[2] == "true":
		return change, false, true
	case isNegation:
		return change, true, strings.TrimSpace(negated) == change.flag
	}
	return change, true, set[3] == set[4]
}

// `ready && (open = !open)` is the same question written as an expression.
var andBlock = regexp.MustCompile(`^([^(){}|?]*[^(){}|?&\s])\s*&&\s*\(([^()]*(?:\([^()]*\))?)\)$`)

func splitTerms(condition string) []string {
	var terms []string
	for _, term := range strings.Split(condition, "&&") {
		terms = append(terms, strings.TrimSpace(term))
	}
	return terms
}

// unwrappedBody drops an arrow head, the braces around the body and the final semicolon.
func unwrappedBody(handler string) string {
	code := strings.TrimSpace(handler)
	if arrow := arrowWrapper.FindStringSubmatch(code); arrow != nil {
		code = strings.TrimSpace(arrow[1])
	}
	if inner, rest, found := bracketed(code, '{', '}'); found && strings.TrimSpace(rest) == "" {
		code = strings.TrimSpace(inner)
	}
	return strings.TrimSpace(strings.TrimSuffix(code, ";"))
}

// anotherControlSetsState looks among the element's siblings and its own content for a native button that flips the
// same flag, or a checkbox bound to it, shown whenever the click does something.
func anotherControlSetsState(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	change, _, ok := readStateChange(handlerSource(document, template.AttributeNamed(element, "onclick")))
	if !ok {
		return false
	}
	// Alpine's `x-data` starts a state of its own, in which the same name is another flag.
	if template.HasAttribute(element, "x-data") {
		return false
	}
	leadsToControl := partsWithControls(document)[change.flag]
	vueToggle := len(leadsToControl) == 0 && strings.HasSuffix(document.File, ".vue")
	if len(leadsToControl) == 0 && !vueToggle || rendersOnServer(document) {
		return false
	}
	siblings := document.Roots
	if len(context.Ancestors) > 0 {
		siblings = context.Ancestors[len(context.Ancestors)-1].Children
	}
	// clickArrives: the click of a control here goes on to the element, which would flip the flag back.
	var search func(parts, path []*template.MarkupElement, clickArrives bool) bool
	search = func(parts, path []*template.MarkupElement, clickArrives bool) bool {
		return slices.ContainsFunc(parts, func(part *template.MarkupElement) bool {
			if vueToggle && part != element && !clickArrives && vueBoundToggleFlag(part, element, path, context) == change.flag {
				return true
			}
			if !leadsToControl[part] || !part.IsIntrinsic && !isKitToggle(part) || part.HasSpreadAttributes || part != element && !isShownWith(part, document) || hasAnyAttribute(part, []string{"popover", "x-data"}) ||
				!shownWheneverClickActs(part, element, change, document) {
				return false
			}
			inside := append(path[:len(path):len(path)], part)
			if part == element {
				return search(part.Children, inside, true)
			}
			arrives := clickArrives && !keepsClick(part, document)
			return !arrives && controlledFlag(part, document) == change.flag && canDelegateActivation(part, path) ||
				search(part.Children, inside, arrives)
		})
	}
	return search(siblings, context.Ancestors, false)
}

// The modifiers of a click written as `@click.stop.prevent` or `on:click|stopPropagation`.
var writtenClick = regexp.MustCompile(`^(?:@|v-on:|x-on:|on:)click([.|][\w.|-]*)?`)

func clickModifiers(click *template.MarkupAttribute, document *template.MarkupDocument) []string {
	written := writtenClick.FindStringSubmatch(template.TextFrom(document, click.Line, click.Column))
	if written == nil {
		return nil
	}
	return strings.FieldsFunc(written[1], func(character rune) bool { return character == '.' || character == '|' })
}

var stopsClick = regexp.MustCompile(`\.stopPropagation\(\s*\)`)
var mayDecide = regexp.MustCompile(`\bif\b|\breturn\b|&&|\|\||\?[^.]`)

// keepsClick is true for an element that always stops the clicks in it from travelling on.
func keepsClick(part *template.MarkupElement, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(part, "onclick")
	if click == nil {
		return false
	}
	handler, modifiers := handlerSource(document, click), clickModifiers(click, document)
	return slices.Contains(modifiers, "stop") || slices.Contains(modifiers, "stopPropagation") ||
		stopsClick.MatchString(handler) && !mayDecide.MatchString(handler)
}

// Vue 2 listens on the component's own element with `.native`.
var harmlessModifiers = []string{"stop", "prevent", "native", "stopPropagation", "preventDefault"}

// answersEveryClick leaves out a handler for the right mouse button or for a click with Control held.
func answersEveryClick(click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	return !slices.ContainsFunc(clickModifiers(click, document), func(modifier string) bool { return !slices.Contains(harmlessModifiers, modifier) })
}

// The parser does not read the conditions and loops of a server template, such as `{% if user.is_staff %}`.
var serverBlock = regexp.MustCompile(`\{%|<%|<\?php|\{\{-?\s*(?:[#^]|(?:if|range|with)\b)`)

type serverBlockKey struct{}

func rendersOnServer(document *template.MarkupDocument) bool {
	return document.Memo(serverBlockKey{}, func() any {
		return strings.HasSuffix(document.File, ".html") && serverBlock.MatchString(document.Text)
	}).(bool)
}

type controlPartsKey struct{}

// partsWithControls lists, for each flag, the controls that change it and the elements around them. It is collected
// once: few files have such a control, and every row of a long list asks.
func partsWithControls(document *template.MarkupDocument) map[string]map[*template.MarkupElement]bool {
	return document.Memo(controlPartsKey{}, func() any {
		parts := map[string]map[*template.MarkupElement]bool{}
		var collect func(elements, path []*template.MarkupElement)
		collect = func(elements, path []*template.MarkupElement) {
			for _, element := range elements {
				inside := append(path[:len(path):len(path)], element)
				if flag := controlledFlag(element, document); flag != "" {
					if parts[flag] == nil {
						parts[flag] = map[*template.MarkupElement]bool{}
					}
					for _, part := range inside {
						parts[flag][part] = true
					}
				}
				collect(element.Children, inside)
			}
		}
		collect(document.Roots, nil)
		return parts
	}).(map[string]map[*template.MarkupElement]bool)
}

// controlledFlag is the flag a native button flips or a checkbox is bound to, "" for any other element.
func controlledFlag(part *template.MarkupElement, document *template.MarkupDocument) string {
	switch {
	case isKitToggle(part):
		return toggledFlag(part, document)
	case part.TagName == "button":
		click := template.AttributeNamed(part, "onclick")
		change, flips, ok := readStateChange(handlerSource(document, click))
		if ok && flips && len(change.terms) == 0 && answersEveryClick(click, document) {
			return change.flag
		}
	case part.TagName == "input" && template.IsStaticValue(part, "type", "checkbox"):
		if model := template.AttributeNamed(part, "value"); model != nil && model.TwoWayBinding {
			return strings.TrimSpace(template.WrittenValue(document, model))
		}
	}
	return ""
}

// shownWheneverClickActs: every condition that applies to the part and not to the element is one the handler asks for.
func shownWheneverClickActs(part, element *template.MarkupElement, change stateChange, document *template.MarkupDocument) bool {
	asked := func(condition string) bool { return slices.Contains(change.terms, strings.TrimSpace(condition)) }
	switch {
	case strings.HasSuffix(document.File, ".svelte"):
		shared := openBlocks(element, document)
		for index, block := range openBlocks(part, document) {
			if index < len(shared) && shared[index] == block {
				continue
			}
			if block.kind != "if" || !asked(block.condition) {
				return false
			}
		}
		return true
	case strings.HasSuffix(document.File, ".vue"):
		tag := writtenOpeningTag(part, document)
		if unprovenRender.MatchString(tag) {
			return false
		}
		conditions := renderDirective.FindAllStringSubmatch(tag, -1)
		if len(conditions) == 0 {
			return !part.IsConditional || part == element
		}
		return part == element || len(conditions) == 1 && asked(conditions[0][1])
	}
	return !part.IsConditional || part == element
}

type svelteBlock struct {
	start           int
	kind, condition string
}

var svelteBlockTag = regexp.MustCompile(`\{([#:/])(\w+)((?:[^{}]|\{[^{}]*\})*)\}`)

type svelteBlockTagsKey struct{}

// openBlocks lists the Svelte blocks around the element, outermost first. An `{:else}` branch is a block of its own.
func openBlocks(element *template.MarkupElement, document *template.MarkupDocument) []svelteBlock {
	text := document.Text
	start := len(text) - len(template.TextFrom(document, element.Line, element.Column))
	tags := document.Memo(svelteBlockTagsKey{}, func() any { return svelteBlockTag.FindAllStringSubmatchIndex(text, -1) }).([][]int)
	var open []svelteBlock
	for _, tag := range tags {
		if tag[0] >= start {
			break
		}
		mark, word, rest := text[tag[2]:tag[3]], text[tag[4]:tag[5]], text[tag[6]:tag[7]]
		switch {
		case mark == "#":
			open = append(open, svelteBlock{tag[0], word, strings.TrimSpace(rest)})
		case len(open) == 0:
		case mark == "/":
			open = open[:len(open)-1]
		default:
			open[len(open)-1] = svelteBlock{tag[0], word, ""}
		}
	}
	return open
}
