// The TypeScript parser as the DTO and tRPC comparers use it, and the helpers both need.
package contracts

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	// maxSourceBytes and maxBracketNesting bound the parser's recursion: a Go stack overflow ends the process, where
	// JavaScript throws a RangeError this reports in the same words.
	maxSourceBytes    = 1 << 20
	maxBracketNesting = 20_000
)

// contractPanic runs a comparison of untrusted text, turning any panic into an error so it cannot end the process.
func contractPanic(compare func()) (err error) {
	defer func() {
		switch failure := recover().(type) {
		case nil:
		case contractError:
			err = errors.New(failure.message)
		case operationDocumentError:
			err = failure
		default:
			err = fmt.Errorf("%v", failure)
		}
	}()
	compare()
	return nil
}

// parseTypeScript is ts.createSourceFile(name, text, ScriptTarget.Latest, true); it panics with a contractError for
// a text that is too large or too deeply nested to parse.
func parseTypeScript(name string, text string) *ast.SourceFile {
	if len(text) > maxSourceBytes || bracketNesting(text) > maxBracketNesting {
		panic(contractError{message: "Maximum call stack size exceeded"})
	}
	fileName := "/" + strings.TrimPrefix(name, "/")
	options := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/", false)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(strings.ToLower(fileName)))
}

// bracketNesting is the deepest run of open brackets, counting those in strings and comments too. A `<` can be a
// comparison, which never closes, so a statement end forgets the open ones.
func bracketNesting(text string) int {
	depth, angles, deepest := 0, 0, 0
	for index := 0; index < len(text); index++ {
		switch text[index] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth = max(depth-1, 0)
		case '<':
			angles++
		case '>':
			angles = max(angles-1, 0)
		case ';':
			angles = 0
		}
		deepest = max(deepest, depth+angles)
	}
	return deepest
}

func textOf(file *ast.SourceFile, node *ast.Node) string {
	return tsx.Text(file, node)
}

// positionOf is the line and column of getStart(), as the TypeScript comparers report them.
func positionOf(file *ast.SourceFile, node *ast.Node) position {
	line, character := tsx.ECMALineAndCharacter(file, tsx.Start(file, node))
	return position{line: line + 1, column: character + 1}
}

// posixJoin is path.posix.join(directory, specifier), which keeps a trailing slash.
func posixJoin(directory string, specifier string) string {
	joined := path.Join(directory, specifier)
	if strings.HasSuffix(specifier, "/") {
		joined += "/"
	}
	return joined
}

// moduleSource is ModuleSource: the module a relative import names.
type moduleSource struct {
	file string
	text string
}

// moduleReader is ModuleReader; ok is false for null.
type moduleReader func(side string, fromFile string, specifier string) (moduleSource, bool)

// sideFinding is a finding with the key order {ruleId, side, line, column, message}.
func sideFinding(ruleID string, side string, at position, message string) *rule.Finding {
	return rule.EmptyFinding().
		Set("ruleId", ruleID).
		Set("side", side).
		Set("line", at.line).
		Set("column", at.column).
		Set("message", message)
}

// locatedFinding is a finding with the key order {line, column, ruleId, side, message}.
func locatedFinding(at position, ruleID string, side string, message string) *rule.Finding {
	return rule.EmptyFinding().
		Set("line", at.line).
		Set("column", at.column).
		Set("ruleId", ruleID).
		Set("side", side).
		Set("message", message)
}
