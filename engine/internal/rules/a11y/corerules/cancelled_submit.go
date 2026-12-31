package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var alwaysTrueDisabled = regexp.MustCompile(`\|\|\s*true\s*$`)
var singleHandlerCall = regexp.MustCompile(`^\s*(?:return\s+)?([A-Za-z_$][\w$]*)\(\s*(\$event\b|event\b)?[^;]*\)\s*;?\s*$`)
var returnWord = regexp.MustCompile(`\breturn\b`)

func alwaysDisabled(element *template.MarkupElement, document *template.MarkupDocument) bool {
	disabled := template.AttributeNamed(element, "disabled")
	return disabled != nil && alwaysTrueDisabled.MatchString(template.WrittenValue(document, disabled))
}

type componentClassKey struct{ path string }

// componentClass is the text of the class behind an Angular `x.component.html`, read once per document.
func componentClass(context *RuleContext) string {
	document := context.Document
	stem, found := strings.CutSuffix(document.File, ".component.html")
	if !found || context.FileSystem == nil || !isAbsolutePath(document.File) {
		return ""
	}
	return adjacentScript(context, stem+".component.ts")
}

// Both cancellation checks and template ownership need the same script, even when it is missing.
func adjacentScript(context *RuleContext, path string) string {
	return context.Document.Memo(componentClassKey{path}, func() any {
		text, _ := context.FileSystem.ReadFile(path)
		return text
	}).(string)
}

// handlerCancelsSubmit reports that the function a template handler calls, declared in the document's own script or
// its component class, always calls preventDefault on the click.
func handlerCancelsSubmit(click *template.MarkupAttribute, context *RuleContext) bool {
	if click.HandlerText != "" {
		return false
	}
	call := singleHandlerCall.FindStringSubmatch(template.WrittenValue(context.Document, click))
	if call == nil {
		return false
	}
	return functionCancels(context.Document.Text, call[1], call[2] != "") ||
		functionCancels(componentClass(context), call[1], call[2] != "")
}

// functionCancels reads the declaration of the name: preventDefault at the top level of its body with no return
// before it. Without an event argument only the global `event` of an inline handler counts.
func functionCancels(source, name string, passesEvent bool) bool {
	if !strings.Contains(source, "preventDefault") {
		return false
	}
	header := regexp.MustCompile(`(?m)^[ \t]*(?:(?:public|private|protected|async|export)\s+)*(?:function\s+)?` +
		regexp.QuoteMeta(name) + `\s*\(\s*([\w$]*)[^()]*\)\s*(?::\s*[\w.<>\[\] |]+)?\{`)
	found := header.FindStringSubmatchIndex(source)
	if found == nil {
		return false
	}
	receiver := "event"
	if passesEvent {
		receiver = source[found[2]:found[3]]
	}
	if receiver == "" {
		return false
	}
	cancel := receiver + ".preventDefault()"
	body, depth := source[found[1]:], 0
	for index := 0; index < len(body) && depth >= 0; index++ {
		switch body[index] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 && strings.HasPrefix(body[index:], cancel) {
			return !returnWord.MatchString(body[:index])
		}
	}
	return false
}
