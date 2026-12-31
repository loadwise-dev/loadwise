package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var returnedCall = regexp.MustCompile(`^\s*return\s+!?[A-Za-z_$][\w$.]*\(`)

// buttonTypeReason says why the click's effect on the form is already decided by the code, or "".
func buttonTypeReason(click *template.MarkupAttribute, context *RuleContext) string {
	if reason := inlineCancelReason(click, context); reason != "" {
		return reason
	}
	if click.HandlerText == "" && returnedCall.MatchString(template.WrittenValue(context.Document, click)) {
		return "The handler returns a value that decides whether the form submits, so the submit is deliberate. Check what the function returns."
	}
	if namedClassCancels(click, context) {
		return cancelsClickReason
	}
	return clickTypeReason(click, context)
}

type templateClassKey struct{}

// namedClassCancels follows a handler into a component class whose file is not named after the template.
func namedClassCancels(click *template.MarkupAttribute, context *RuleContext) bool {
	document := context.Document
	if click.HandlerText != "" || context.FileSystem == nil || !isAbsolutePath(document.File) ||
		!strings.HasSuffix(document.File, ".html") {
		return false
	}
	call := singleHandlerCall.FindStringSubmatch(template.WrittenValue(document, click))
	if call == nil || call[2] == "" {
		return false
	}
	class := document.Memo(templateClassKey{}, func() any {
		return classUsingTemplate(context, tspath.NormalizeSlashes(document.File))
	}).(string)
	return functionCancels(class, call[1], true)
}

// classUsingTemplate is the text of the sibling script whose templateUrl names the file.
func classUsingTemplate(context *RuleContext, file string) string {
	directory := tspath.GetDirectoryPath(file)
	named := regexp.MustCompile(`templateUrl\s*:\s*['"\x60](?:\./)?` + regexp.QuoteMeta(tspath.GetBaseFileName(file)) + `['"\x60]`)
	for _, name := range context.FileSystem.GetAccessibleEntries(directory).Files {
		if !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".spec.ts") {
			continue
		}
		if text, ok := context.FileSystem.ReadFile(tspath.CombinePaths(directory, name)); ok && named.MatchString(text) {
			return text
		}
	}
	return ""
}
