package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// What an inner control has to prove before its keyboard activation counts as doing what the wrapper's click does.

var vueCondition = regexp.MustCompile(`\sv-(?:else-)?if\s*=\s*"([^"]*)"`)

// shownWithTheClick: a choice that renders only in some mode stands in for the click only when the click asks about
// that mode too.
func shownWithTheClick(choice, element *template.MarkupElement, action string, document *template.MarkupDocument) bool {
	path := pathTo(element, choice)
	parent := element
	for _, part := range path {
		if template.BlocksFocusBranch(parent, part) || isHiddenPart(part, nil) {
			return false
		}
		parent = part
	}
	var conditions []string
	switch {
	case strings.HasSuffix(document.File, ".vue"):
		for _, part := range path {
			if condition := vueCondition.FindStringSubmatch(ownTag(part, document)); condition != nil {
				conditions = append(conditions, condition[1])
			}
		}
	case isScriptFile(document.File) && slices.ContainsFunc(path, func(part *template.MarkupElement) bool { return part.IsConditional }):
		// A condition too involved to read is left to the reader of the hidden finding.
		conditions, _ = renderConditions(document, element, choice)
	}
	return !slices.ContainsFunc(conditions, func(condition string) bool { return !asksAbout(action, condition) })
}

var memberPath = regexp.MustCompile(`[A-Za-z_$][\w$]*(?:\??\.[A-Za-z_$][\w$]*)*`)

// asksAbout compares the last part of each name: `item.locked` is about `locked`, and a click that only passes the
// item on does not ask for that.
func asksAbout(action, condition string) bool {
	names := namesInCode.FindAllString(action, -1)
	return slices.ContainsFunc(memberPath.FindAllString(addressString.ReplaceAllString(condition, ""), -1), func(path string) bool {
		return slices.Contains(names, path[strings.LastIndexByte(path, '.')+1:])
	})
}

var namesInCode = regexp.MustCompile(`[A-Za-z_$][\w$]*`)

// pathTo lists the elements from below the parent down to the target, nil when it is not inside.
func pathTo(parent, target *template.MarkupElement) []*template.MarkupElement {
	for _, child := range parent.Children {
		if child == target {
			return []*template.MarkupElement{child}
		}
		if below := pathTo(child, target); below != nil {
			return append([]*template.MarkupElement{child}, below...)
		}
	}
	return nil
}

var firstArgument = regexp.MustCompile(`([A-Za-z_$][\w$]*)\(\s*([\w$]+(?:\??\.[\w$]+)*|'[^']*'|"[^"]*")\s*[,)]`)
var memberState = regexp.MustCompile(`^\{?\s*([A-Za-z_$][\w$]*)(?:\??\.[\w$]+)+\s*\}?$`)
var stateNames = []string{"checked", "modelvalue", "value", "v-model"}

// Arguments that pass on what happened, not which item it happened to.
var eventArguments = map[string]bool{"$event": true, "e": true, "ev": true, "evt": true, "event": true, "checked": true, "value": true, "true": true, "false": true}

// Roots that say where state is kept, not whose it is.
var stateHolders = map[string]bool{"this": true, "props": true, "state": true, "$props": true, "$data": true}

// choosesAnotherItem reports a choice that its own change handler or state ties to another item than the click picks.
func choosesAnotherItem(choice *template.MarkupElement, action string, document *template.MarkupDocument) bool {
	clicked := map[string]string{}
	for _, call := range firstArgument.FindAllStringSubmatch(action, -1) {
		if !eventArguments[call[2]] {
			clicked[call[1]] = argumentRoot(call[2])
		}
	}
	if len(clicked) == 0 {
		return false
	}
	for _, attribute := range choice.Attributes {
		if !strings.HasPrefix(attribute.Name, "on") {
			continue
		}
		handler := handlerSource(document, attribute)
		if (changeEvent.MatchString(attribute.Name) || strings.HasPrefix(attribute.Name, "onupdate:")) &&
			changesSeparateSelection(handler, action, clicked) {
			return true
		}
		for _, call := range firstArgument.FindAllStringSubmatch(handler, -1) {
			if root, same := clicked[call[1]]; same && !eventArguments[call[2]] && argumentRoot(call[2]) != root {
				return true
			}
		}
	}
	return bindsForeignState(choice, clicked, document)
}

// A checkbox may toggle membership while the row toggles a preview of
// that very same item. Matching argument names alone do not link them.
func changesSeparateSelection(handler, action string, clicked map[string]string) bool {
	update := oneItemCall.FindStringSubmatch(strings.TrimSpace(handler))
	if update == nil || !changesSelection(update[1]) || mentionsName(action, update[1]) {
		return false
	}
	item := argumentRoot(strings.TrimSpace(update[2]))
	for name, root := range clicked {
		if root == item && togglingName.MatchString(name) {
			return true
		}
	}
	return false
}

// bindsForeignState: `checked={settings.enabled}` beside `toggle(item.id)` shows a state the item has no part in.
func bindsForeignState(choice *template.MarkupElement, clicked map[string]string, document *template.MarkupDocument) bool {
	tag := ownTag(choice, document)
	return slices.ContainsFunc(choice.Attributes, func(attribute *template.MarkupAttribute) bool {
		if !slices.Contains(stateNames, attribute.Name) {
			return false
		}
		state := memberState.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, attribute)))
		if state == nil || stateHolders[state[1]] {
			return false
		}
		for _, root := range clicked {
			// A key such as `'autoLogin'` names a field, not an item.
			if strings.ContainsAny(root, `'"`) || root == state[1] || stateHolders[root] || mentionsName(tag, root) {
				return false
			}
		}
		return true
	})
}

func argumentRoot(argument string) string {
	root, _, _ := strings.Cut(argument, ".")
	return strings.TrimSuffix(root, "?")
}

var branches = regexp.MustCompile(`\bif\s*\(|\bswitch\s*\(|&&|\|\||\?[^.?]`)
var conditionStart = regexp.MustCompile(`\b(?:if|switch)\s*\(`)

// Calls that do nothing a user would miss next to a navigation.
var besidesNavigating = map[string]bool{
	"stopPropagation": true, "preventDefault": true, "useCallback": true, "encodeURIComponent": true, "encodeURI": true,
	"String": true, "closest": true, "contains": true, "includes": true, "matches": true,
	"push": true, "replace": true, "navigate": true, "goto": true, "open": true,
}

// linkHandlerCode is the declaration of a named handler, also one wrapped in a hook call over several lines.
func linkHandlerCode(document *template.MarkupDocument, name string) string {
	if name == "" || namesInCode.FindString(name) != name {
		return ""
	}
	declared := regexp.MustCompile(`(?m)^[ \t]*(?:const|let|(?:async\s+)?function)\s+` + regexp.QuoteMeta(name) + `\b`).FindStringIndex(document.Text)
	if declared == nil {
		return ""
	}
	return ownDeclaration(document.Text[declared[0]:])
}

var declarationStart = regexp.MustCompile(`^([ \t]*)(?:const|let|(?:async\s+)?function)\b`)

// ownDeclaration cuts off what follows a declaration, at the bracket that closes it on a line of its own.
func ownDeclaration(code string) string {
	declared := declarationStart.FindStringSubmatch(code)
	if declared == nil {
		return code
	}
	for _, closing := range []string{"\n" + declared[1] + "}", "\n" + declared[1] + ")"} {
		code, _, _ = strings.Cut(code, closing)
	}
	return code
}

// linkGoesAsClicked reports that activating the link does all that the wrapper's handler does. A link that keeps its
// click to itself never runs that handler, so its own handler has to do the rest, and a handler with branches can take
// one that leads elsewhere.
func linkGoesAsClicked(link *template.MarkupElement, body, target string, document *template.MarkupDocument) bool {
	body = ownDeclaration(body)
	source, stops, prevented := "", false, false
	if click := template.AttributeNamed(link, "onclick"); click != nil {
		source = handlerSource(document, click)
		source += "\n" + linkHandlerCode(document, strings.TrimSpace(source))
		tag := ownTag(link, document)
		stops = click.NonActivating || strings.Contains(source, "stopPropagation") || stopModifier.MatchString(tag)
		prevented = strings.Contains(source, "preventDefault") || preventModifier.MatchString(tag)
	}
	switch {
	case stops && prevented && !(navigationStart.MatchString(source) && goesTo(source, target)):
		return false
	case stops:
		return goesTo(body, target) && !assignsState(body) &&
			!slices.ContainsFunc(otherCalls(body), func(name string) bool { return !mentionsName(source, name) })
	case branches.MatchString(body):
		return goesTo(body, target) && !assignsState(body) && len(otherCalls(body)) == 0
	}
	return true
}

var writtenText = regexp.MustCompile(`'[^'\n]*'|"[^"\n]*"|\x60[^\x60]*\x60`)
var newVariable = regexp.MustCompile(`\b(?:const|let|var)\s+[^=;]+=`)

// assignsState reports work done without a call: `expanded = true`, or an address given to `location`.
func assignsState(body string) bool {
	rest := writtenText.ReplaceAllString(withoutTests(body), "''")
	return assignment.MatchString(newVariable.ReplaceAllString(rest, ""))
}

// withoutTests leaves out what only decides which way the handler goes.
func withoutTests(body string) string {
	return withoutConditions(functionHeader.ReplaceAllString(withoutComments(body), ""))
}

// goesTo reports that every place the handler goes to is the target.
func goesTo(body, target string) bool {
	rest := withoutTests(body)
	for _, start := range navigationStart.FindAllStringIndex(rest, -1) {
		if tail, ok := strings.CutPrefix(rest[start[1]:], target); !ok || !navigationEnd.MatchString(tail) {
			return false
		}
	}
	return true
}

// otherCalls are the calls of the handler that do more than navigate.
func otherCalls(body string) []string {
	var names []string
	for _, call := range functionCall.FindAllStringSubmatch(withoutTests(body), -1) {
		if !besidesNavigating[call[1]] {
			names = append(names, call[1])
		}
	}
	return names
}

func withoutConditions(body string) string {
	for {
		found := conditionStart.FindStringIndex(body)
		if found == nil {
			return body
		}
		_, after, closed := bracketed(body[found[1]-1:], '(', ')')
		if !closed {
			return body
		}
		body = body[:found[0]] + after
	}
}

var stopModifier = regexp.MustCompile(`(?:@|v-on:)click[\w.]*\.stop\b|on:click[|\w]*\|stopPropagation\b`)
var preventModifier = regexp.MustCompile(`(?:@|v-on:)click[\w.]*\.prevent\b|on:click[|\w]*\|preventDefault\b`)

var declaredNames = regexp.MustCompile(`\b(?:const|let|var)\s+(?:([A-Za-z_$][\w$]*)|[\[{]([^;]*?)[\]}])\s*(?::[^=;]+)?(?:=|;|\bof\b)`)
var parameterLists = regexp.MustCompile(`(?:\b(if|while|for|switch|catch)\s*)?\(([^()]*)\)\s*(?::[^=(){]+)?(?:=>|\{)|(?:^|[^\w$.])([A-Za-z_$][\w$]*)\s*=>`)
var addressString = regexp.MustCompile(`'[^']*'|"[^"]*"`)

// shadowsTarget reports that a name in the address means something else inside the handler than at the link.
func shadowsTarget(body, target string) bool {
	body = ownDeclaration(body)
	root := namesInCode.FindString(addressString.ReplaceAllString(target, ""))
	if root == "" {
		return false
	}
	for _, declared := range declaredNames.FindAllStringSubmatch(body, -1) {
		if declared[1] == root || bindsName(declared[2], root, true) {
			return true
		}
	}
	for _, list := range parameterLists.FindAllStringSubmatch(body, -1) {
		// `if (url) {` asks for the name instead of declaring it.
		isCondition := list[1] != "" && list[1] != "catch"
		if list[3] == root || !isCondition && bindsName(list[2], root, false) {
			return true
		}
	}
	return false
}

// bindsName looks for the name among the ones a list binds. What follows a colon is the new name in a pattern
// (`{ url: address }`) and a type in a parameter list.
func bindsName(list, name string, isPattern bool) bool {
	return slices.ContainsFunc(strings.Split(list, ","), func(entry string) bool {
		bound, _, _ := strings.Cut(entry, "=")
		before, after, renamed := strings.Cut(bound, ":")
		if renamed && isPattern {
			before = after
		}
		return strings.Trim(before, " {}[].?\t\r\n") == name
	})
}
