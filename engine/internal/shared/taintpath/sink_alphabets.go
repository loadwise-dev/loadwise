package taintpath

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Which allowlist patterns close a value for a sink. The general closed-alphabet check
// (pg-identifier-guards) rejects a dot or a space because some sinks give them meaning, but accepts
// `*`, `(` and `)`. For the sinks below a pattern closes the value only when it can match none of the
// characters that sink treats as syntax, and a single character class such as `/^[a-zA-Z0-9_.%]+$/`
// qualifies even when the general check rejects it.
//
// The pattern text below is scanned by byte, not by UTF-16 unit: every character with a meaning here is ASCII, and a
// byte of a longer UTF-8 sequence never equals one, so each scan step reaches the same verdict as the TypeScript one.

// Shell metacharacters, quotes, globs, whitespace (argument splitting) and cmd.exe's `^`.
const shellSyntax = " \t\r\n\v\f;&|`$()<>\\'\"*?[]{}~!#^"

// RFC 4515 filter syntax.
const ldapFilterSyntax = "*()\\\x00"

// Calls and template literals in evaluated code.
const codeSyntax = "()`"

// A value stored in application-wide state has no syntax: any readable anchored allowlist bounds it.
// Path separators, drive colon and NUL: without them a value stays one path segment, so it cannot
// leave the directory it is appended to (a lone `..` names a directory, not a file).
const pathSyntax = "/\\:\x00"

// Whitespace, quotes, brackets, parentheses, operators, union, attribute and variable markers start
// new expression or operator syntax.
const xpathSyntax = " \t\r\n\v\f'\"[]()/@=|<>$,*!:"

// sinkSyntax is `sinkSyntax[sinkKind]`: the listed syntax of a sink, with listed false for a sink with none.
func sinkSyntax(sinkKind model.SinkKind) (syntax string, listed bool) {
	switch sinkKind {
	case model.SinkKindShell:
		return shellSyntax, true
	case model.SinkKindLdap:
		return ldapFilterSyntax, true
	case model.SinkKindCode:
		return codeSyntax, true
	case model.SinkKindTrustBoundary:
		return "", true
	case model.SinkKindPath:
		return pathSyntax, true
	case model.SinkKindXpath:
		return xpathSyntax, true
	}
	return "", false
}

// Sinks whose listed syntax is complete, so a single class that leaves it out closes the value even
// with a dot or a space. Evaluated code has more syntax than its list (property access, operators).
func isSingleClassSink(sinkKind model.SinkKind) bool {
	switch sinkKind {
	case model.SinkKindShell, model.SinkKindLdap, model.SinkKindTrustBoundary, model.SinkKindPath, model.SinkKindXpath:
		return true
	}
	return false
}

// `^[class]+$`, `^[class]*$` or `^[class]{n,m}$`, with no flag other than `i`.
var singleClassPattern = jsre.MustCompile(`^\/\^\[([^\]^][^\]]*)\](?:[+*]|\{\d+(?:,\d*)?\})\$\/i?$`, "")

const patternSyntax = "^$()|?*+"

// escapedLiteral is `/[\\^$.*+?()[\]{}|/-]/` tested on one character.
const escapedLiteral = "\\^$.*+?()[]{}|/-"

func classEscape(escaped byte) (characters string, ok bool) {
	switch escaped {
	case 'd':
		return "0123456789", true
	case 'w':
		return "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_", true
	case 's':
		return " \t\r\n\v\f", true
	}
	return "", false
}

// classItem is the characters of one class item and the index after it, or ok false for an escape it cannot
// bound (`\S`, `\x41`, `\p{L}`, `\b`).
func classItem(body string, index int) (characters string, next int, ok bool) {
	if body[index] != '\\' {
		return body[index : index+1], index + 1, true
	}
	if index+1 >= len(body) {
		return "", 0, false
	}
	escaped := body[index+1]
	if characters, found := classEscape(escaped); found {
		return characters, index + 2, true
	}
	if strings.IndexByte(escapedLiteral, escaped) >= 0 {
		return body[index+1 : index+2], index + 2, true
	}
	return "", 0, false
}

// classAllows is whether the class can match any of `forbidden`; readable is false when the class cannot be read.
func classAllows(body string, forbidden string) (allows bool, readable bool) {
	for index := 0; index < len(body); {
		start, next, ok := classItem(body, index)
		if !ok {
			return false, false
		}
		if next < len(body) && body[next] == '-' && next+1 < len(body) && len(start) == 1 {
			end, afterEnd, endOk := classItem(body, next+1)
			if !endOk || len(end) != 1 {
				return false, false
			}
			if hasByteBetween(forbidden, start[0], end[0]) {
				return true, true
			}
			index = afterEnd
			continue
		}
		if strings.ContainsAny(start, forbidden) {
			return true, true
		}
		index = next
	}
	return false, true
}

func hasByteBetween(text string, low byte, high byte) bool {
	for position := 0; position < len(text); position++ {
		if text[position] >= low && text[position] <= high {
			return true
		}
	}
	return false
}

// classEnd is the index of the `]` closing the class opened at `start`, skipping escapes.
func classEnd(source string, start int) int {
	for index := start + 1; index < len(source); index++ {
		if source[index] == '\\' {
			index++
		} else if source[index] == ']' {
			return index
		}
	}
	return -1
}

// groupEnd is the index after the `)` closing the group opened at `start`, skipping escapes and classes.
func groupEnd(source string, start int) int {
	depth := 0
	index := start
	for index < len(source) {
		if source[index] == '\\' {
			index++
		} else if source[index] == '[' {
			index = classEnd(source, index)
		} else if source[index] == '(' {
			depth++
		} else if source[index] == ')' {
			depth--
			if depth == 0 {
				return index + 1
			}
		}
		if index < 0 {
			return -1
		}
		index++
	}
	return -1
}

// namedGroupOpenLength is the length of the match of `/^\(\?<[A-Za-z_$][\w$]*>/` on source.slice(start), or -1.
func namedGroupOpenLength(source string, start int) int {
	position := start
	if !strings.HasPrefix(source[position:], "(?<") {
		return -1
	}
	position += 3
	isNameStart := func(character byte) bool {
		return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z' || character == '_' || character == '$'
	}
	if position >= len(source) || !isNameStart(source[position]) {
		return -1
	}
	position++
	for position < len(source) && (isNameStart(source[position]) || source[position] >= '0' && source[position] <= '9') {
		position++
	}
	if position >= len(source) || source[position] != '>' {
		return -1
	}
	return position + 1 - start
}

// specialGroupNext is the index after the `(?` group opening at `start`, or ok false for a group that cannot be
// read. A lookahead such as `(?!root$)` consumes nothing, so the characters it names never reach the value
// and the whole group is skipped. A non-capturing or named group is read from its body on;
// lookbehinds are not read.
func specialGroupNext(source string, start int) (next int, ok bool) {
	if start+2 >= len(source) {
		return 0, false
	}
	kind := source[start+2]
	if kind == ':' {
		return start + 3, true
	}
	if kind == '<' {
		if length := namedGroupOpenLength(source, start); length >= 0 {
			return start + length, true
		}
	}
	if kind != '=' && kind != '!' {
		return 0, false
	}
	end := groupEnd(source, start)
	if end < 0 {
		return 0, false
	}
	return end, true
}

// startsQuantifierBraces is `/^\{\d+(?:,\d*)?\}/.test(source.slice(index))`.
func startsQuantifierBraces(source string, index int) bool {
	position := index
	if position >= len(source) || source[position] != '{' {
		return false
	}
	position++
	isDigit := func(character byte) bool { return character >= '0' && character <= '9' }
	digits := 0
	for position < len(source) && isDigit(source[position]) {
		position++
		digits++
	}
	if digits == 0 {
		return false
	}
	if position < len(source) && source[position] == ',' {
		position++
		for position < len(source) && isDigit(source[position]) {
			position++
		}
	}
	return position < len(source) && source[position] == '}'
}

// sourceAllows is whether a pattern source can match any of `forbidden`; readable is false when it cannot be read.
func sourceAllows(source string, forbidden string) (allows bool, readable bool) {
	for index := 0; index < len(source); {
		character := source[index]
		if character == '[' {
			end := classEnd(source, index)
			if end < 0 {
				return false, false
			}
			body := source[index+1 : end]
			if strings.HasPrefix(body, "^") {
				return false, false
			}
			classAllowed, classReadable := classAllows(body, forbidden)
			if !classReadable || classAllowed {
				return classAllowed, classReadable
			}
			index = end + 1
		} else if character == '\\' {
			item, next, ok := classItem(source, index)
			if !ok {
				return false, false
			}
			if strings.ContainsAny(item, forbidden) {
				return true, true
			}
			index = next
		} else if character == '(' && index+1 < len(source) && source[index+1] == '?' {
			next, ok := specialGroupNext(source, index)
			if !ok {
				return false, false
			}
			index = next
		} else if character == '{' && startsQuantifierBraces(source, index) {
			index = index + strings.IndexByte(source[index:], '}') + 1
		} else if strings.IndexByte(patternSyntax, character) >= 0 {
			index++
		} else {
			if strings.IndexByte(forbidden, character) >= 0 {
				return true, true
			}
			index++
		}
	}
	return false, true
}

func immutableRegexLiteral(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	pattern := sharedmisc.UnwrapExpression(node)
	if !ast.IsIdentifier(pattern) {
		if ast.IsRegularExpressionLiteral(pattern) {
			return pattern
		}
		return nil
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(pattern); symbol != nil {
		for _, candidate := range symbol.Declarations {
			if ast.IsVariableDeclaration(candidate) {
				declaration = candidate
				break
			}
		}
	}
	if declaration == nil || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) || !taint.OnlyRegexCalls(declaration, typeChecker) {
		return nil
	}
	if initializer := sharedmisc.ConstInitializer(pattern, typeChecker); initializer != nil {
		pattern = initializer
	}
	if ast.IsRegularExpressionLiteral(pattern) {
		return pattern
	}
	return nil
}

// ClosesForSink reports whether an allowlist pattern closes the value for `sinkKind`: a closed anchored pattern, and
// for a sink with listed syntax, one that can match none of that syntax (for shell, LDAP and trust-boundary sinks,
// also a single class the closed check rejects). sinkKind "" is the TS `undefined`.
func ClosesForSink(node *ast.Node, sinkKind model.SinkKind, typeChecker *checker.Checker) bool {
	// A format check does not make comparing an authentication secret constant time.
	if sinkKind == model.SinkKindSecretComparison {
		return false
	}
	forbidden, listed := sinkSyntax(sinkKind)
	if sinkKind == "" || !listed {
		return seccore.IsClosedAnchoredRegex(node, typeChecker, nil)
	}
	pattern := immutableRegexLiteral(node, typeChecker)
	if pattern == nil || !ast.IsRegularExpressionLiteral(pattern) {
		return false
	}
	literal := pattern.Text()
	readable := seccore.IsClosedAnchoredRegex(pattern, typeChecker, nil) || (isSingleClassSink(sinkKind) && singleClassPattern.Test(literal))
	if !readable {
		return false
	}
	allows, sourceReadable := sourceAllows(literal[1:strings.LastIndexByte(literal, '/')], forbidden)
	if !sourceReadable || allows {
		return false
	}
	if sinkKind != model.SinkKindPath {
		return true
	}
	if typeChecker == nil {
		return matchesNoDotSegment(literal)
	}
	verdicts := dotSegmentVerdicts.InChecker(typeChecker, func() *rule.Memo[string, bool] {
		return &rule.Memo[string, bool]{}
	})
	return verdicts.Get(literal, func() bool { return matchesNoDotSegment(literal) })
}

var dotSegmentVerdicts = rule.NewKey[*rule.Memo[string, bool]]("dot-segment-verdicts")

// A lone `.` or `..` is a path segment that climbs or stays, so `path.join(base, '..')` escapes one
// level. A pattern that cannot be built, or that matches either, does not close the value.
func matchesNoDotSegment(literal string) bool {
	flagStart := strings.LastIndexByte(literal, '/')
	flags := strings.ReplaceAll(strings.ReplaceAll(literal[flagStart+1:], "g", ""), "y", "")
	pattern, err := jsre.Compile(literal[1:flagStart], flags)
	if err != nil {
		return false
	}
	return !pattern.Test(".") && !pattern.Test("..")
}

// KeepsMatchMeaning reports whether a schema `pattern(regex, options)` call keeps the allowlist meaning: no options, a
// name or message, or an options object without `invert` (Joi's `{ invert: true }` means "must not match"). A
// `const` is judged by its initializer. options is nil when omitted.
func KeepsMatchMeaning(options *ast.Node, typeChecker *checker.Checker) bool {
	var value *ast.Node
	if options != nil {
		value = sharedmisc.UnwrapExpression(options)
	}
	if value != nil && ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
			value = initializer
		}
	}
	if value == nil || ast.IsStringLiteralLike(value) || ast.IsTemplateExpression(value) {
		return true
	}
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		key := property.Name()
		// A spread or computed key can hide `invert`.
		if key == nil || !(ast.IsIdentifier(key) || ast.IsStringLiteral(key)) {
			return false
		}
		if key.Text() != "invert" {
			continue
		}
		if !ast.IsPropertyAssignment(property) || tsx.Unreparse(property.Initializer()).Kind != ast.KindFalseKeyword {
			return false
		}
	}
	return true
}

// sinkValidation is `pattern.test(name)` with a pattern that closes the value for `sinkKind`, or a literal-list check.
func sinkValidation(condition *ast.Node, name string, sinkKind model.SinkKind, typeChecker *checker.Checker) bool {
	call := sharedmisc.UnwrapExpression(condition)
	var callee *ast.Node
	if ast.IsCallExpression(call) {
		callee = sharedmisc.UnwrapExpression(call.Expression())
	}
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "test" {
		return seccore.IsValidation(condition, name, nil, typeChecker)
	}
	return ast.IsCallExpression(call) && len(callArguments(call)) == 1 && ClosesForSink(tsx.Unreparse(callee.Expression()), sinkKind, typeChecker)
}
