package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const returnsFalseReason = "The click handler returns false, which cancels the default action, so the click does not submit the form."

// Only a plain HTML handler and Angular's `(click)` cancel the event when they return false.
var returnFalseCancels = regexp.MustCompile(`^(?i:onclick|\(click\)|on-click)\s*=`)
var angularClick = regexp.MustCompile(`^(?:\(click\)|on-click)\s*=`)
var leavesEarlier = regexp.MustCompile(`\b(?:return|throw)\b`)

// The last statement of the code. What stands before it ends with `;` or a block, so no `if` or `else` leads to it.
var endsReturningFalse = regexp.MustCompile(`(?:^|[;}])\s*return[ \t]+false\s*;?\s*$`)

// inlineCancelReason says how the code written in the attribute, or a function it runs, always cancels the click, "" when
// it does not show that.
func inlineCancelReason(click *template.MarkupAttribute, context *RuleContext) string {
	document := context.Document
	if click.HandlerText != "" {
		return ""
	}
	code := template.WrittenValue(document, click)
	if code == "" && click.Value.Kind == staticValueKind {
		code = click.Value.Text
	}
	if alwaysCancels(code, "event") || alwaysCancels(code, "$event") {
		return "The click handler calls preventDefault, so the click does not submit the form."
	}
	written := template.TextFrom(document, click.Line, click.Column)
	if returnFalseCancels.MatchString(written) && alwaysReturnsFalse(code) {
		return returnsFalseReason
	}
	// Angular returns the value of the last call in the attribute by itself.
	if call := singleHandlerCall.FindStringSubmatch(code); call != nil && angularClick.MatchString(written) &&
		methodReturnsFalse(componentClass(context), call[1]) {
		return returnsFalseReason
	}
	return ""
}

// alwaysReturnsFalse: `return false` is the last statement of the code, and nothing before it leaves the function.
func alwaysReturnsFalse(code string) bool {
	code = withoutText(code)
	end := endsReturningFalse.FindStringIndex(code)
	return end != nil && !leavesEarlier.MatchString(code[:end[0]])
}

// withoutText drops the comments and what stands between quotes, neither of which runs.
func withoutText(code string) string {
	var written strings.Builder
	for index := 0; index < len(code); index++ {
		if end := commentEnd(code, index); end > index {
			index = end - 1
			continue
		}
		written.WriteByte(code[index])
		if strings.IndexByte("'\"`", code[index]) >= 0 {
			index = quotedEnd(code, index) - 1
		}
	}
	return written.String()
}

func methodReturnsFalse(source, name string) bool {
	if !strings.Contains(source, "return false") {
		return false
	}
	source = withoutText(source)
	header := regexp.MustCompile(`(?m)^[ \t]*(?:(?:public|private|protected)\s+)*` + regexp.QuoteMeta(name) +
		`\s*\([^()]*\)\s*(?::\s*[\w.<>\[\] |]+)?\{`).FindStringIndex(source)
	return header != nil && alwaysReturnsFalse(blockBody(source[header[1]:]))
}

// blockBody is the code up to the brace that closes the block the text starts in, "" when none does. The text holds
// no comments or strings.
func blockBody(code string) string {
	depth := 0
	for index, character := range code {
		switch {
		case character == '{':
			depth++
		case character == '}' && depth == 0:
			return code[:index]
		case character == '}':
			depth--
		}
	}
	return ""
}
