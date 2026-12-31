package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A delegating handler first looks for what was clicked and then does nothing unless that is a button or a link,
// which send their click from the keyboard too.

var passesEventOn = regexp.MustCompile(`^\(?\s*([\w$]+)\s*\)?\s*=>\s*(?:this\.)?([A-Za-z_$][\w$]*)\(\s*([\w$]+)\s*\)$`)

var foundTarget = regexp.MustCompile(`^(?:const|let)\s+([\w$]+)\s*=\s*[\w$]+(?:\??\.[\w$]+)*\??\.target\??\.closest(?:<[^<>()]*>)?\(\s*(?:'([^']*)'|"([^"]*)")\s*\)$`)

// Each part of the selector names a button, or a link with or without further qualifiers. `a:not([href])` asks for the opposite.
var controlSelector = regexp.MustCompile(`^\s*(?:button|a)(?:[\[.#][^\s,>+~:]*)?\s*$`)

var takenAddress = regexp.MustCompile(`^(?:const|let)\s*\{([^{}=:]*\bhref\b[^{}=:]*)\}\s*=\s*[\w$]+\.target$`)

// delegatedHandlerName is the function that gets the click, also through an arrow that only passes the event on.
func delegatedHandlerName(element *template.MarkupElement, document *template.MarkupDocument) string {
	if name := clickHandlerName(element, document); name != "" {
		return name
	}
	handler := strings.TrimSpace(handlerSource(document, template.AttributeNamed(element, "onclick")))
	passed := passesEventOn.FindStringSubmatch(handler)
	if passed == nil || passed[1] != passed[3] {
		return ""
	}
	return passed[2]
}

func handlerStatementList(body string) []string {
	_, inside, opened := strings.Cut(comment.ReplaceAllString(body, ""), "{")
	if !opened {
		return nil
	}
	inside = strings.TrimSpace(inside)
	if strings.Count(inside, "}") > strings.Count(inside, "{") {
		inside = strings.TrimSuffix(inside, "}")
	}
	return topLevelStatements(inside)
}

// actsOnlyOnFoundControl: `const hit = event.target.closest("button[data-action]")`, then only branches that ask for it.
func actsOnlyOnFoundControl(body string) bool {
	statements := handlerStatementList(body)
	if len(statements) < 2 {
		return false
	}
	found := foundTarget.FindStringSubmatch(strings.TrimSuffix(statements[0], ";"))
	if found == nil || slices.ContainsFunc(strings.Split(found[2]+found[3], ","), func(part string) bool {
		return !controlSelector.MatchString(part)
	}) {
		return false
	}
	// With `?.` a comparison to a variable also holds when both sides are undefined, so it has to be to a written value.
	hit := regexp.QuoteMeta(found[1])
	asksForIt := template.DynamicPattern(`^` + hit + `(?:\s*&&[^!|]*|\.[^!|]*|(?:\??\.[\w$]+)+(?:\([^()]*\))?(?:\s*===?\s*(?:['"][^'"]*['"]|\d+))?(?:\s*&&[^!|]*)?)?$`)
	// An `else` on its own line or after a brace belongs to the chain that starts above it.
	return branchesAllAsk(strings.Join(statements[1:], "\n"), asksForIt.MatchString)
}

// branchesAllAsk reads `if (a) {..} else if (b) {..} if (c) {..}`; an `else` without a condition runs for any click.
func branchesAllAsk(chain string, asksForIt func(condition string) bool) bool {
	for rest := strings.TrimSpace(chain); rest != ""; {
		if chained := elseOpening.FindString(rest); chained != "" {
			rest = rest[len(chained):]
		}
		opening := ifOpening.FindString(rest)
		if opening == "" {
			return false
		}
		condition, after, found := bracketed(rest[len(opening)-1:], '(', ')')
		// `hit?.id === undefined` is also true when nothing was found.
		if !found || !asksForIt(strings.TrimSpace(condition)) || asksAgainst.MatchString(condition) {
			return false
		}
		_, after, found = bracketed(strings.TrimSpace(after), '{', '}')
		if !found {
			return false
		}
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), ";"))
	}
	return true
}

// takesOverLinks: the handler reads the address of what was clicked and, only for a marked target, cancels following
// it and uses the address in all it does. Only a link has both, and a link sends its click from the keyboard.
func takesOverLinks(body string) bool {
	statements := handlerStatementList(body)
	if len(statements) != 2 || !takenAddress.MatchString(strings.TrimSuffix(statements[0], ";")) {
		return false
	}
	condition, inner, ok := wholeBranch(statements[1])
	if !ok || strings.ContainsAny(condition, "!|") || !strings.Contains(inner, ".preventDefault()") {
		return false
	}
	actions := slices.DeleteFunc(topLevelStatements(inner), func(statement string) bool {
		return eventOnlyStatement.MatchString(statement)
	})
	return len(actions) > 0 && !slices.ContainsFunc(actions, func(action string) bool { return !mentionsName(action, "href") })
}

func servesDelegatedControls(element *template.MarkupElement, context *RuleContext) bool {
	body := ownHandlerBody(element, delegatedHandlerName(element, context.Document), context)
	return body != "" && (actsOnlyOnFoundControl(body) || takesOverLinks(body))
}
