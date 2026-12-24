package corerules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const cancelsClickReason = "The function the button calls cancels the default action, so the click does not submit the form."

// clickTypeReason says why a click cannot submit the form by accident, "" when it can.
func clickTypeReason(click *template.MarkupAttribute, context *RuleContext) string {
	source := context.Document.Text
	switch handler := strings.TrimSpace(click.HandlerText); {
	case handler != "" && scriptCancels(source, handler):
		return cancelsClickReason
	case handler != "" && handsEventToOwner(handler):
		return "The handler passes the click event to a function of the component's owner, which can cancel it. Check whether that function calls preventDefault."
	}
	return ""
}

var functionReference = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)(?:\.bind\(this\))?$`)
var arrowHandler = regexp.MustCompile(`^(?:async\s+)?\(?\s*([A-Za-z_$][\w$]*)?\s*(?::[^()=]*)?\)?\s*=>\s*`)
var forwardedCall = regexp.MustCompile(`^\{?\s*(?:return\s+|void\s+)?(?:this\.)?([A-Za-z_$][\w$]*)\(([^()]*)\)\s*;?\s*\}?$`)
var eitherHandler = regexp.MustCompile(`^[^?{}=]+\?([^:?{}=]+):([^:?{}=]+)$`)

// scriptCancels follows a JSX handler to the function of the same file that runs and always cancels the click.
func scriptCancels(source, handler string) bool {
	if !strings.Contains(source, "preventDefault") {
		return false
	}
	if either := eitherHandler.FindStringSubmatch(handler); either != nil {
		return scriptCancels(source, strings.TrimSpace(either[1])) && scriptCancels(source, strings.TrimSpace(either[2]))
	}
	if name := functionReference.FindStringSubmatch(handler); name != nil {
		return declarationsCancel(source, name[1], 0)
	}
	head := arrowHandler.FindStringSubmatch(handler)
	if head == nil || head[1] == "" {
		return false
	}
	body := handler[len(head[0]):]
	if call := forwardedCall.FindStringSubmatch(body); call != nil {
		position := slices.IndexFunc(strings.Split(call[2], ","), func(argument string) bool { return strings.TrimSpace(argument) == head[1] })
		return position >= 0 && declarationsCancel(source, call[1], position)
	}
	return false
}

// declarationsCancel requires every function the file declares under the name to cancel the event it receives at the
// position, because the text does not show which of two scopes a button uses.
func declarationsCancel(source, name string, position int) bool {
	quoted := regexp.QuoteMeta(name)
	const parameters = `(?:\(([^()]*)\)|([\w$]+))`
	const result = `\s*(?::\s*[\w$.<>\[\] |]+)?\s*`
	header := regexp.MustCompile(`(?m)(?:` +
		`\b(?:const|let|var)\s+` + quoted + `\s*=\s*(?:(?:React\.)?useCallback\(\s*)?(?:async\s*)?` + parameters + result + `=>\s*\{|` +
		`\bfunction\s+` + quoted + `\s*(?:<[^>]*>)?\(([^()]*)\)` + result + `\{|` +
		`^[ \t]*(?:(?:public|private|protected|readonly|async)\s+)*` + quoted + `\s*(?:=\s*(?:async\s*)?)?` + parameters + result + `(?:=>\s*)?\{)`)
	found := header.FindAllStringSubmatchIndex(source, -1)
	for _, match := range found {
		written := ""
		for group := 2; group < len(match); group += 2 {
			if match[group] >= 0 {
				written = source[match[group]:match[group+1]]
			}
		}
		received := strings.Split(written, ",")
		if position >= len(received) {
			return false
		}
		event, _, _ := strings.Cut(strings.TrimSpace(received[position]), ":")
		event = strings.TrimSuffix(strings.TrimSpace(event), "?")
		if !identifierName.MatchString(event) || !alwaysCancels(source[match[1]:], event) {
			return false
		}
	}
	return len(found) > 0
}

var identifierName = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// Anything that can end the function, or let the browser act, before a later statement runs.
var leavesEarly = regexp.MustCompile(`\b(?:return|throw|await|yield)\b`)

// alwaysCancels reads a function body after its opening brace: preventDefault on the event as a statement of its own at
// the top level, with nothing before it that could leave the function.
func alwaysCancels(body, event string) bool {
	depth, statement := 0, true
	for index := 0; index < len(body); index++ {
		switch character := body[index]; character {
		case '{', '(', '[':
			depth++
			statement = false
		case '}', ')', ']':
			depth--
			if depth < 0 {
				return false
			}
			statement = character == '}'
		case ';', '\n':
			statement = true
		case ' ', '\t', '\r':
		default:
			if depth == 0 && statement {
				if rest, found := strings.CutPrefix(body[index:], event); found &&
					(strings.HasPrefix(rest, ".preventDefault()") || strings.HasPrefix(rest, "?.preventDefault()")) {
					return !leavesEarly.MatchString(body[:index])
				}
			}
			statement = false
		}
	}
	return false
}

var ownersCall = regexp.MustCompile(`^\(?\s*([A-Za-z_$][\w$]*)\s*(?::[^()=]*)?\)?\s*=>\s*\{?\s*(?:this\.)?props\??\.[\w$]+(?:\?\.)?\(\s*([\w$]+)\s*[,)]`)

// handsEventToOwner accepts `(e) => props.onSwitch(e)`: passing the event on by hand has no use but to let the other
// function read or cancel it.
func handsEventToOwner(handler string) bool {
	call := ownersCall.FindStringSubmatch(handler)
	return call != nil && call[1] == call[2]
}
