package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// An early return, with or without the `return` that a line break cut off, only narrows what follows.
var earlyReturn = regexp.MustCompile(`(?s)^if\s*\(.*\)\s*(?:return;?)?$`)
var targetAlias = regexp.MustCompile(`^(?:const|let)\s+[\w$]+\s*=\s*[\w$]+\.(?:currentTarget|target)(?:\s+as\s+\w+)?;?$`)

// guardedStatement is the only thing the handler does once it has left the clicks it does not want, "" when it does more.
func guardedStatement(statements []string) string {
	statements = slices.DeleteFunc(slices.Clone(statements), func(statement string) bool {
		return statement == "}" || targetAlias.MatchString(statement) || earlyReturn.MatchString(statement) && bracketsBalance(statement)
	})
	if len(statements) != 1 {
		return ""
	}
	return strings.TrimSuffix(statements[0], ";")
}

// bracketsBalance leaves out `if (a) { save() }`: only the condition may hold brackets.
func bracketsBalance(statement string) bool {
	_, after, found := bracketed(statement[strings.Index(statement, "("):], '(', ')')
	after = strings.TrimSpace(after)
	return found && (after == "" || after == "return" || after == "return;")
}

var innerClick = regexp.MustCompile(`^[\w$]+\.currentTarget\.querySelector(?:<[^<>]*>)?\(\s*['"](\.[\w-]+|a|button)['"]\s*\)\??\.click\(\s*\)$`)

// forwardsClickToInnerControl accepts `event.currentTarget.querySelector('.open').click()` with that control inside.
func forwardsClickToInnerControl(element *template.MarkupElement, statements []string, context *RuleContext) bool {
	forwarded := innerClick.FindStringSubmatch(guardedStatement(statements))
	if forwarded == nil {
		return false
	}
	class, byClass := strings.CutPrefix(forwarded[1], ".")
	return rendersInside(element, context.Ancestors, context.Document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		if byClass && !layerClasses(part)[class] || !byClass && part.TagName != forwarded[1] {
			return false
		}
		return (part.TagName == "button" || part.TagName == "a" && template.HasAttribute(part, "href")) && canDelegateActivation(part, path)
	})
}

var toggledValue = regexp.MustCompile(`^([\w$]+(?:\.[\w$]+)*)\(\s*!\s*([\w$]+(?:\.[\w$]+)*)\s*\)$`)
var changeHandlerNames = []string{"oncheckedchange", "onchange"}

// repeatsInnerToggle accepts `onChange(!on)` on a wrapper around the switch or checkbox that is given `on` and
// `onChange`.
func repeatsInnerToggle(element *template.MarkupElement, handler string, statements []string, context *RuleContext) bool {
	toggle := toggledValue.FindStringSubmatch(guardedStatement(statements))
	if toggle == nil {
		return false
	}
	document := context.Document
	written := func(control *template.MarkupElement, name string) string {
		return strings.TrimSpace(template.WrittenValue(document, template.AttributeNamed(control, name)))
	}
	return rendersInside(element, context.Ancestors, document, func(control *template.MarkupElement, path []*template.MarkupElement) bool {
		// A radio button only selects, it does not switch back.
		if !choiceName.MatchString(control.TagName) || strings.Contains(strings.ToLower(control.TagName), "radio") ||
			control.HasSpreadAttributes || template.HasAttribute(control, "readonly") || written(control, "checked") != toggle[2] {
			return false
		}
		// While disabled, the wrapper must do nothing either.
		disabled := written(control, "disabled")
		if disabled != "" && !strings.Contains(handler, disabled) {
			return false
		}
		return canDelegateActivation(withoutComputedDisabled(control), path) &&
			slices.ContainsFunc(changeHandlerNames, func(name string) bool { return written(control, name) == toggle[1] })
	})
}

var anchorQuery = regexp.MustCompile(`(?:const|let)\s+([\w$]+)\s*=\s*([\w$.]+)\.querySelector(?:<[^<>]*>)?\(\s*['"]a(?:\[href\])?['"]\s*\)`)

// What a handler may call and still only follow the link it looked up.
var anchorFollowing = map[string]bool{"querySelector": true, "getAttribute": true, "open": true, "stopPropagation": true, "preventDefault": true, "if": true}

var openedAddress = regexp.MustCompile(`\bwindow\.open\(\s*([\w$]+)(\??\.href|\??\.getAttribute\(\s*['"]href['"]\s*\))?\s*[,)]`)
var writesOutside = regexp.MustCompile(`(?m)(?:^|[;{)])\s*[\w$.\[\]]+\s*(?:[-+*/|&?]{0,2}=[^=>]|\+\+|--)`)

// opensOnlyInnerAnchor accepts the handler of injected HTML that opens the address of an anchor inside what was
// clicked and does nothing else.
func opensOnlyInnerAnchor(element *template.MarkupElement, context *RuleContext) bool {
	name := clickHandlerName(element, context.Document)
	_, body, found := strings.Cut(handlerBody(context, name), "{")
	if !found {
		return false
	}
	anchor := anchorQuery.FindStringSubmatch(body)
	if anchor == nil || anchor[2] == "document" || !holdsReachableAnchor(element, context) || writesOutside.MatchString(body) {
		return false
	}
	return opensAddressOf(anchor[1], body) && !slices.ContainsFunc(statementCall.FindAllStringSubmatch(body, -1), func(call []string) bool {
		return !anchorFollowing[call[1]]
	})
}

// opensAddressOf reports that all the code opens is the anchor's address, read in place or into a name of its own.
func opensAddressOf(anchor, body string) bool {
	opened := openedAddress.FindAllStringSubmatch(body, -1)
	if len(opened) == 0 || len(opened) != strings.Count(body, "open(") {
		return false
	}
	return !slices.ContainsFunc(opened, func(open []string) bool {
		if open[2] != "" {
			return open[1] != anchor
		}
		return !regexp.MustCompile(`\b(?:const|let)\s+` + regexp.QuoteMeta(open[1]) + `\s*=\s*` + regexp.QuoteMeta(anchor) +
			`\??\.(?:href|getAttribute\(\s*['"]href['"]\s*\))\s*(?:;|\n)`).MatchString(body)
	})
}

// holdsReachableAnchor: the anchors of injected HTML are not in the source; one written in the template must be a Tab
// stop.
func holdsReachableAnchor(element *template.MarkupElement, context *RuleContext) bool {
	if len(element.Children) == 0 {
		return hasAnyAttribute(element, rawHtmlAttributes)
	}
	return rendersInside(element, context.Ancestors, context.Document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		return part.TagName == "a" && template.HasAttribute(part, "href") && canDelegateActivation(part, path)
	})
}

var vuePreventedClick = regexp.MustCompile(`^(?:@|v-on:)click(?:\.stop)?\.prevent`)

// bubblesFromPlaceholderLink accepts a wrapper around `<a href="#">`, or around any link when the wrapper cancels the
// navigation: the link is a Tab stop whose click reaches the handler.
func bubblesFromPlaceholderLink(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	// A handler that looks at what was clicked may leave the link out, and a click beside the box of an overlay is how
	// the overlay closes.
	if fillsContainer(element) || coversScreen(element) || readsTarget.MatchString(handler+namedBody(context, handler)) {
		return false
	}
	click := template.AttributeNamed(element, "onclick")
	prevented := vuePreventedClick.MatchString(template.TextFrom(document, click.Line, click.Column))
	return rendersInside(element, context.Ancestors, document, func(link *template.MarkupElement, path []*template.MarkupElement) bool {
		if link.TagName != "a" || hasAnyAttribute(link, ownActionNames) || link.HasSpreadAttributes || writtenEmpty(link, document) {
			return false
		}
		address := template.AttributeNamed(link, "href")
		if address == nil || !prevented && !isPlaceholderAddress(address.Value.Text) {
			return false
		}
		return canDelegateActivation(link, path) && !slices.ContainsFunc(path[len(context.Ancestors)+1:], mayStopClick)
	})
}

func isPlaceholderAddress(address string) bool {
	return address == "#" || strings.HasPrefix(address, "javascript:")
}

// The callback a menu is given to close itself once one of its links is followed.
var navigationCallback = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:(?:this|props)\.)*onNavigate\w*(?:(?:\?\.)?\(\s*\))?$`)

// observesNavigation accepts a wrapper that holds nothing but links and only tells its owner that one was followed. A
// project component counts when its source shows the link.
func observesNavigation(element *template.MarkupElement, handler string, context *RuleContext) bool {
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	if len(element.Children) == 0 || !navigationCallback.MatchString(strings.TrimSpace(handler)) || fillsContainer(element) || coversScreen(element) {
		return false
	}
	if !holdsOnlyControls(element, ancestors, context.Document) || endsWithText(element, context.Document) {
		return false
	}
	return !slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		// Its own handler may keep the click from the wrapper.
		if hasAnyAttribute(child, ownActionNames) || child.HasSpreadAttributes {
			return true
		}
		if isButtonOrLink(child) && !isButton(child) {
			return !canDelegateActivation(child, ancestors)
		}
		return child.IsIntrinsic || !slices.ContainsFunc(destinationProps, func(name string) bool {
			return template.HasAttribute(child, name) && rendersLinkFrom(child.TagName, name, context)
		})
	})
}

// endsWithText reports text of the element's own after its last child.
func endsWithText(element *template.MarkupElement, document *template.MarkupDocument) bool {
	last := element.Children[len(element.Children)-1]
	source := template.TextFrom(document, last.Line, last.Column)
	start := contentStart(source)
	after := source[start:]
	if !strings.HasSuffix(source[:start], "/>") {
		_, after, _ = strings.Cut(after, "</"+last.TagName+">")
	}
	after = strings.TrimSpace(after)
	return after == "" || strings.IndexByte("<})", after[0]) < 0
}

var keyedCall = regexp.MustCompile(`^\(\s*([\w$]+)\s*\)\s*=>\s*([\w$]+)\(\s*([\w$]+)\s*,\s*([\w$.]+)\s*\)$`)
var plainCall = regexp.MustCompile(`^([\w$]+)\([\w$., ]*\);?$`)
var leavesOtherKeys = regexp.MustCompile(`\.key\s*!==?\s*['"]Enter['"]\s*&&\s*[\w$]+\.key\s*!==?\s*['"] ['"]`)

// lastCall is the call that ends the named handler's body, "" when it ends otherwise.
func lastCall(body string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !plainCall.MatchString(last) {
		return ""
	}
	return strings.TrimSuffix(last, ";")
}

// What a click handler may do before its call without adding to it.
var preparation = regexp.MustCompile(`^(?:(?:const|let)\s.*|if\s*\(.*\)\s*(?:return)?|(?:if\s*\(.*\)\s*)?[\w$.?]+\.focus\([^()]*\))$`)

// onlyPreparesFor reports that the handler only looks things up, leaves early or moves focus before its last call.
func onlyPreparesFor(action, body string) bool {
	head := functionHead.FindStringIndex(body)
	return head != nil && !slices.ContainsFunc(topLevelStatements(comment.ReplaceAllString(body[head[1]:], "")), func(statement string) bool {
		return statement != action && !eventOnlyStatement.MatchString(statement) && !preparation.MatchString(onOneLine(statement))
	})
}

// repeatsKeyedChild accepts a wrapper around an element with `role="button"` whose key handler ends in the call the
// click handler ends in, for the same item.
func repeatsKeyedChild(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	click := keyedCall.FindStringSubmatch(onOneLine(handlerSource(document, template.AttributeNamed(element, "onclick"))))
	if click == nil || click[1] != click[3] {
		return false
	}
	clicked := handlerBody(context, click[2])
	action := lastCall(clicked)
	if action == "" || !onlyPreparesFor(action, clicked) {
		return false
	}
	return rendersInside(element, context.Ancestors, document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		if template.ExplicitRole(part) != "button" || !template.IsStaticValue(part, "tabindex", "0") || !canDelegateActivation(part, path) {
			return false
		}
		key := keyedCall.FindStringSubmatch(onOneLine(handlerSource(document, template.AttributeNamed(part, "onkeydown"))))
		if key == nil || key[1] != key[3] || key[4] != click[4] {
			return false
		}
		body := handlerBody(context, key[2])
		called, _, _ := strings.Cut(action, "(")
		return lastCall(body) == action && (leavesOtherKeys.MatchString(body) || answersKeys(body, called))
	})
}
