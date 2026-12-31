package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A menu often closes itself in one place: the element around its items does it when the click on one of them arrives
// there. The other checks for this want every part to be a control the keyboard reaches. Here the items may be
// components that render a link, stand in conditions and loops, or be clickable elements that are reported themselves.

// The most parts of a menu whose content is not known, such as a preview beside the items.
const unknownParts = 1

// menuParts counts what the wrapper holds.
type menuParts struct {
	items, unknown int
	// own is something that is neither an item nor a label, such as a field or a panel that keeps its clicks.
	own bool
}

// One statement that says it closes, or that empties or lowers the state a menu is shown by. The head of a section folds
// it and a row drops its choice, which are actions of their own.
var shutsMenu = regexp.MustCompile(`^(?:\([^()]*\)\s*=>\s*)?\{?\s*(?:void\s+)?(?:` +
	`(?:[\w$]+\??\.)*(?:on|handle|do)?(?:[Cc]lose|[Dd]ismiss|[Hh]ide)\w*(?:\([^()]*\))?|` +
	`(?:[\w$]+\.)*set[A-Z]\w*\(\s*(?:false|null|undefined)\s*\)|` +
	`[\w$.]+\s*=\s*(?:false|null|undefined))\s*;?\s*\}?$`)
var otherThanShutting = regexp.MustCompile(`(?i)collaps|select|active|picked|\bset\w*(?:error|value)`)

// What a closing name closes or a lowered state shows. `setMuted(false)` and `closeAccount()` do something else, and
// `setMinimized(false)` opens.
var shownPart = regexp.MustCompile(`(?i)menu|open|show|visib|pop|drop|modal|dialog|tip|pick|panel|drawer|bar$|box$|complete|overlay|sheet|suggest|context|expand`)
var hiddenState = regexp.MustCompile(`(?i)hid|minimi|closed|dismissed|disabled|enabled|blocked|locked`)
var closedName = regexp.MustCompile(`(?:[Cc]lose|[Dd]ismiss|[Hh]ide)(\w*)(?:\([^()]*\))?\s*;?\s*\}?$`)
var loweredName = regexp.MustCompile(`(?:\bset([A-Z]\w*)\(|([\w$]+)(?:\.value)?\s*=[^=>])`)

// shutsShownPart: the statement closes a part of the page, not an account or a sound.
func shutsShownPart(handler string) bool {
	handler = strings.TrimSpace(handler)
	if !shutsMenu.MatchString(handler) || otherThanShutting.MatchString(handler) {
		return false
	}
	if lowered := loweredName.FindStringSubmatch(handler); lowered != nil {
		name := lowered[1] + lowered[2]
		return shownPart.MatchString(name) && !hiddenState.MatchString(name)
	}
	closed := closedName.FindStringSubmatch(handler)
	return closed != nil && (closed[1] == "" || closed[1] == "All" || shownPart.MatchString(closed[1]))
}

func closesAfterMenuItem(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	if len(element.Children) == 0 || !shutsShownPart(handler) || !closesSomething(handler, context, false) {
		return false
	}
	// A layer behind a panel also closes on its blank area, which is what the click is for.
	if isLayer(element, context) || holdsPanel(element, document) || !startsWithPart(element, document) {
		return false
	}
	parts := &menuParts{}
	reader := menuReader{wrapper: element, action: comparableCode(handler), context: context, parts: parts}
	reader.read(element.Children, append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element))
	return !parts.own && parts.items > 1 && parts.unknown <= unknownParts
}

// Nothing but conditions, loops and fragments before the first part: text of its own makes the element the control.
var menuLead = regexp.MustCompile(`(?s)^\s*(?:<!--.*-->\s*|(?:\{[^<>]*(?:=>[^<>]*)*|@(?:for|if)\b[^{}]*\{)\s*(?:<>\s*)?)*$`)

func startsWithPart(element *template.MarkupElement, document *template.MarkupDocument) bool {
	opened := document.Text[offsetOf(element, document):offsetOf(element.Children[0], document)]
	content := contentStart(opened)
	return content > 0 && menuLead.MatchString(opened[content:])
}

type menuReader struct {
	wrapper *template.MarkupElement
	// action is what the click on the wrapper does. An item that does the same is only another way to close.
	action  string
	context *RuleContext
	parts   *menuParts
}

var menuContent = map[string]bool{"div": true, "span": true, "ul": true, "ol": true, "li": true, "nav": true, "p": true, "hr": true, "b": true, "strong": true, "small": true, "section": true, "br": true}

var drawing = map[string]bool{"svg": true, "img": true, "i": true}

func (reader menuReader) read(parts, path []*template.MarkupElement) {
	for _, part := range parts {
		switch {
		case reader.keepsClick(part):
			reader.parts.own = true
		case reader.isItem(part, path):
			reader.parts.items++
			if reader.isRepeated(part) {
				reader.parts.items++
			}
		case isButtonOrLink(part):
			// An item that is turned off for now.
		case part.IsIntrinsic && menuContent[part.TagName]:
			reader.read(part.Children, append(path[:len(path):len(path)], part))
		case drawing[part.TagName] || labelComponent.MatchString(part.TagName) || strings.HasSuffix(part.TagName, "Icon"):
		case part.IsIntrinsic && !strings.Contains(part.TagName, "-"):
			reader.parts.own = true
		default:
			reader.parts.unknown++
		}
	}
}

// keepsClick: a click on the part never reaches the wrapper.
func (reader menuReader) keepsClick(part *template.MarkupElement) bool {
	click := template.AttributeNamed(part, "onclick")
	if click == nil {
		return false
	}
	document := reader.context.Document
	return click.NonActivating || strings.Contains(firstWord(template.TextFrom(document, click.Line, click.Column)), ".stop") ||
		strings.Contains(handlerSource(document, click), "stopPropagation") || strings.Contains(namedBody(reader.context, handlerSource(document, click)), "stopPropagation")
}

func (reader menuReader) isItem(part *template.MarkupElement, path []*template.MarkupElement) bool {
	if isButton(part) || isButtonOrLink(part) || part.RendersNativeButton {
		return canDelegateActivation(part, path)
	}
	if !part.IsIntrinsic {
		return slices.ContainsFunc(destinationProps, func(name string) bool {
			return (part.HasSpreadAttributes || template.HasAttribute(part, name)) && drawsLinkFrom(part.TagName, name, reader.context)
		})
	}
	click := template.AttributeNamed(part, "onclick")
	return click != nil && comparableCode(handlerSource(reader.context.Document, click)) != reader.action
}

var loopBefore = regexp.MustCompile(`\.map\(|@for\b|\{#each\b`)

// The room the head of a loop takes before what it repeats.
const loopLead = 120

func (reader menuReader) isRepeated(part *template.MarkupElement) bool {
	document := reader.context.Document
	at := offsetOf(part, document)
	return isRepeated(part, document) || loopBefore.MatchString(document.Text[max(offsetOf(reader.wrapper, document), at-loopLead):at])
}

var returnedLink = regexp.MustCompile(`(?:\breturn\b|=>)\s*\(?\s*(<(?:a|Nav[Ll]ink|Link|RouterLink|NuxtLink)\s)`)

// drawsLinkFrom also reads a component that is declared inside the one that uses it.
func drawsLinkFrom(component, prop string, context *RuleContext) bool {
	if rendersLinkFrom(component, prop, context) {
		return true
	}
	body := onlyBody(context, component)
	link := returnedLink.FindStringSubmatchIndex(body)
	if link == nil || branchWord.MatchString(body[:link[0]]) {
		return false
	}
	tag := body[link[2]:]
	tag = tag[:contentStart(tag)]
	return !unreachableLink.MatchString(tag) && template.DynamicPattern(`\s(?:href|to)=\{`+regexp.QuoteMeta(prop)+`\}`).MatchString(tag)
}
