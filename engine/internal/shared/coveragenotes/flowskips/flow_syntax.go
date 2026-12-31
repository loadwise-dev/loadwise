package flowskips

import (
	"strings"
	"unicode"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Flow-only type syntax, each with its TypeScript spelling. None of these rewrites can mend code that is broken
// for another reason, so a file that parses afterwards failed on Flow syntax alone.
var flowRewrites = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	// A maybe type: an expression cannot start with `?`, so valid JavaScript never matches.
	{regexp.MustCompile(`([:|&,(<]|=>)(\s*)\?(\s*[\w$({\[])`), "$1$2$3"},
	// An exact object type.
	{regexp.MustCompile(`(\{)\||\|(\})`), "$1$2"},
	// A function type with one unnamed parameter: `any => void`. After `)` it is an arrow's return type instead.
	{regexp.MustCompile(`([^)\s]\s*:\s*|[(|&]\s*)([\w$.]+(?:\[\])*)(\s*=>)`), "$1($2)$3"},
	// An arrow's return type written in parentheses: `(a): (Type) => {}`.
	{regexp.MustCompile(`(\)\s*:\s*)\(([\w$.]+)\)(\s*=>)`), "$1$2$3"},
	// A bounded type parameter: `<T: Object>`.
	{regexp.MustCompile(`(<\s*[A-Z]\w*)\s*:`), "$1 extends "},
	{regexp.MustCompile(`(?m)^(\s*)import\s+typeof\s`), "${1}import type "},
	{regexp.MustCompile(`(?m)^(\s*(?:export\s+)?)(?:declare\s+)?opaque\s+type\s`), "${1}type "},
	{regexp.MustCompile(`(?m)^(\s*)declare\s+export\s`), "${1}export declare "},
}

// An unnamed parameter of a function type may be an array type, `(any[], string) => void`, which TypeScript
// reads as a parameter name. Only the element type is kept: nothing but the syntax is checked.
var functionType = regexp.MustCompile(`:\s*\([^()]*\)\s*=>`)

// A repair costs a parse, so a file that needs more of them than any real one keeps its diagnostic.
const maxCastRepairs = 200

// failsOnlyOnFlowSyntax reports whether the file parses as TypeScript once its Flow type syntax is respelled.
func failsOnlyOnFlowSyntax(filename string, text string) bool {
	text = strings.TrimPrefix(text, "\ufeff")
	for _, rewrite := range flowRewrites {
		text = rewrite.pattern.ReplaceAllString(text, rewrite.replacement)
	}
	text = functionType.ReplaceAllStringFunc(text, func(signature string) string {
		return strings.ReplaceAll(signature, "[]", "")
	})
	return parsesAfterCastRepairs(filename, text, core.ScriptKindTSX) || parsesAfterCastRepairs(filename, text, core.ScriptKindTS)
}

// parsesAfterCastRepairs turns each Flow cast `(value: Type)` the parser stops at into `(value as Type)`. The
// parser finds them one at a time, and only it can tell a cast from a parameter list or a ternary.
func parsesAfterCastRepairs(filename string, text string, kind core.ScriptKind) bool {
	options := ast.SourceFileParseOptions{FileName: "/" + tspath.GetBaseFileName(filename), Path: tspath.Path("/" + tspath.GetBaseFileName(filename))}
	for range maxCastRepairs {
		diagnostics := parser.ParseSourceFile(options, text, kind).Diagnostics()
		if len(diagnostics) == 0 {
			return true
		}
		position := diagnostics[0].Pos()
		colon := strings.IndexFunc(text[position:], func(character rune) bool { return !unicode.IsSpace(character) })
		if colon < 0 || text[position+colon] != ':' || !insideCastParentheses(text[:position+colon]) {
			return false
		}
		text = text[:position+colon] + " as " + text[position+colon+1:]
	}
	return false
}

var endsWithCallee = regexp.MustCompile(`(?:[\w$\])]|\?\.)$`)
var endsWithReturn = regexp.MustCompile(`(?:^|[^\w$.])(?:return|yield|await|typeof|case)$`)

// insideCastParentheses reports whether the innermost bracket still open is a parenthesis that opens a group, not
// an argument list: `f(a: b)` is no more Flow than it is JavaScript.
func insideCastParentheses(before string) bool {
	depth := 0
	for index := len(before) - 1; index >= 0; index-- {
		switch before[index] {
		case ')', ']', '}':
			depth++
		case '[', '{':
			if depth == 0 {
				return false
			}
			depth--
		case '(':
			if depth == 0 {
				callee := strings.TrimRightFunc(before[:index], unicode.IsSpace)
				return !endsWithCallee.MatchString(callee) || endsWithReturn.MatchString(callee)
			}
			depth--
		}
	}
	return false
}
