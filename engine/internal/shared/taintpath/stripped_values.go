package taintpath

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `value.replace(/[^a-z0-9_]/gi, '')`: every character outside the kept class is removed, so the result can hold only
// the class. Without the `g` flag only the first one goes.

// Everything but letters, digits and `_`: the rest can end or extend an SQL identifier (`--`, `/*`, a quote, a space).
const sqlTextSyntax = " \t\r\n\v\f!\"#$%&'()*+,-./:;<=>?@[\\]^`{|}~"

// Tags, quotes, entities, attributes and the `javascript:` scheme.
const htmlTextSyntax = "<>&\"'`=:/\\%"

var (
	keptClassPattern     = jsre.MustCompile(`^\/\[\^((?:\\.|[^\]\\])+)\]\+?\/([gimsu]*)$`, "")
	keptShorthandPattern = jsre.MustCompile(`^\/\\([WD])\+?\/([gimsu]*)$`, "")
)

// strippedSyntax is what the kept class must leave out for a sink; ok is false for a sink where no alphabet is enough:
// letters alone spell `__proto__`, and digits alone are an address (`http://2130706433`).
func strippedSyntax(sinkKind model.SinkKind) (syntax string, ok bool) {
	switch sinkKind {
	case model.SinkKindSQL:
		return sqlTextSyntax, true
	case model.SinkKindHTML:
		return htmlTextSyntax, true
	case model.SinkKindShell, model.SinkKindLdap, model.SinkKindXpath, model.SinkKindPath:
		// `%` can stand for any other character once the value is decoded.
		syntax, listed := sinkSyntax(sinkKind)
		return syntax + "%", listed
	}
	return "", false
}

// keptClass is the body of the class a global replacement keeps, or "" for any other pattern.
func keptClass(literal string) string {
	kept := keptClassPattern.Exec(literal)
	if kept != nil {
		body, _ := kept.Group(1)
		if flags, _ := kept.Group(2); strings.Contains(flags, "g") {
			return body
		}
		return ""
	}
	if shorthand := keptShorthandPattern.Exec(literal); shorthand != nil {
		complement, _ := shorthand.Group(1)
		if flags, _ := shorthand.Group(2); strings.Contains(flags, "g") {
			return "\\" + strings.ToLower(complement)
		}
	}
	return ""
}

// replacementCall is the pattern and replacement of `text.replace(pattern, 'literal')` or `text.replaceAll(...)`.
func replacementCall(call *ast.Node, typeChecker *checker.Checker) (pattern *ast.Node, replacement string, ok bool) {
	if call == nil || !ast.IsCallExpression(call) {
		return nil, "", false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	arguments := callArguments(call)
	if !ast.IsPropertyAccessExpression(callee) || len(arguments) != 2 ||
		(callee.Name().Text() != "replace" && callee.Name().Text() != "replaceAll") ||
		!CouldBeString(callee.Expression(), typeChecker) {
		return nil, "", false
	}
	written := ast.SkipOuterExpressions(tsx.Unreparse(arguments[1]), ast.OEKAll)
	// `$&` and `$1` write the removed text back.
	if !ast.IsStringLiteralLike(written) || strings.Contains(written.Text(), "$") {
		return nil, "", false
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll), written.Text(), true
}

// StripsSinkSyntax is true for a replacement that leaves only characters the sink gives no meaning.
func StripsSinkSyntax(call *ast.Node, sinkKind model.SinkKind, typeChecker *checker.Checker) bool {
	forbidden, bounded := strippedSyntax(sinkKind)
	if !bounded {
		return false
	}
	pattern, replacement, ok := replacementCall(call, typeChecker)
	if !ok || strings.ContainsAny(replacement, forbidden) {
		return false
	}
	literal := immutableRegexLiteral(pattern, typeChecker)
	if literal == nil {
		return false
	}
	kept := keptClass(literal.Text())
	if kept == "" {
		return false
	}
	if allows, readable := classAllows(kept, forbidden); !readable || allows {
		return false
	}
	// A kept `.` leaves `..`, which is a path segment of its own.
	if sinkKind != model.SinkKindPath {
		return true
	}
	allowsDot, _ := classAllows(kept, ".")
	return !allowsDot && !strings.Contains(replacement, ".")
}

// StripsParentSegments is true for a replacement of every `..`, which leaves no two dots side by side. Removing `../`
// instead is not enough: `..././` becomes `../`.
func StripsParentSegments(call *ast.Node, typeChecker *checker.Checker) bool {
	pattern, replacement, ok := replacementCall(call, typeChecker)
	if !ok || strings.Contains(replacement, ".") {
		return false
	}
	if ast.IsStringLiteralLike(pattern) {
		return pattern.Text() == ".." && ast.SkipOuterExpressions(call.Expression(), ast.OEKAll).Name().Text() == "replaceAll"
	}
	literal := immutableRegexLiteral(pattern, typeChecker)
	if literal == nil {
		return false
	}
	switch literal.Text() {
	case `/\.\./g`, `/\.\.+/g`, `/\.{2,}/g`:
		return true
	}
	return false
}
