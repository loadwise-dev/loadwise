// JSONC config reading. Kept in step with lib/shared/system/jsonc-config.ts, which the Node API and the GitHub Action
// use.
package template

import (
	"errors"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// An unfinished string still consumes its contents so escaped quotes are never rescanned.
const jsonStringToken = `"(?:\\[\s\S]|[^"\\])*(?:"|\\?$)`

var commentsAndStrings = jsre.MustCompile(jsonStringToken+`|//[^\r\n]*|/\*[\s\S]*?(?:\*/|$)`, "g")
var trailingCommasAndStrings = jsre.MustCompile(jsonStringToken+`|,\s*([}\]])`, "g")
var syntaxErrorPosition = jsre.MustCompile(` at position (\d+)(?: \(line \d+ column \d+\))?$`, "")
var lineBreaks = jsre.MustCompile(`\r\n|\r|\n`, "")

// jsoncError is jsoncError: offset is a byte offset into source, or nil where the TS passes undefined.
func jsoncError(format string, filename string, source string, offset *int, detail string) error {
	if offset == nil {
		return errors.New("Invalid " + format + " in " + filename)
	}
	lines := lineBreaks.Split(source[:*offset])
	column := jskit.Length(lines[len(lines)-1]) + 1
	return errors.New("Invalid " + format + " in " + filename + ":" + strconv.Itoa(len(lines)) + ":" + strconv.Itoa(column) + ": " + detail)
}

// MaskJsonComments is maskJsonComments: spacing keeps V8 and duplicate-key offsets in the original text, including
// escaped quotes. A masked character becomes one space per UTF-16 unit.
func MaskJsonComments(filename string, source string) (string, error) {
	var failure error
	masked := commentsAndStrings.Replace(source, func(match *jsre.Match) string {
		token := match.Groups[0]
		if strings.HasPrefix(token, "\"") {
			return token
		}
		if strings.HasPrefix(token, "/*") && (len(token) < len("/**/") || !strings.HasSuffix(token, "*/")) {
			if failure == nil {
				offset := match.Index
				failure = jsoncError("JSONC", filename, source, &offset, "Unterminated block comment")
			}
			return token
		}
		return maskNonLineBreaks(token)
	})
	if failure != nil {
		return "", failure
	}
	return masked, nil
}

// compilerSyntaxErrorOffset is `parseConfigFileTextToJson(normalizeSlashes(filename), source).error?.start`.
func compilerSyntaxErrorOffset(filename string, source string) (int, bool) {
	name := system.NormalizeSlashes(filename)
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, source, core.ScriptKindJSON)
	diagnostics := file.Diagnostics()
	if len(diagnostics) == 0 {
		return 0, false
	}
	return diagnostics[0].Pos(), true
}

// JsoncSyntaxError is jsoncSyntaxError. message is the SyntaxError message of `JSON.parse`; format names the file kind
// in the message ("JSONC" in the TS default), and a plain JSON file reuses this helper for its line and column.
func JsoncSyntaxError(filename string, source string, message string, format string) error {
	if position := syntaxErrorPosition.Exec(message); position != nil {
		digits, _ := position.Group(1)
		utf16Position, _ := jskit.ParseInt(digits, 10)
		offset := tsx.ByteOffset(source, int(utf16Position))
		return jsoncError(format, filename, source, &offset, "Invalid JSON syntax")
	}
	if message == "Unexpected end of JSON input" {
		offset := len(source)
		return jsoncError(format, filename, source, &offset, "Invalid JSON syntax")
	}

	// Some V8 diagnostics include a snippet of policy data and no position. Use the already
	// installed compiler only for those failures, and never include the input text in the error.
	if offset, found := compilerSyntaxErrorOffset(filename, source); found {
		return jsoncError(format, filename, source, &offset, "Invalid JSON syntax")
	}

	// TypeScript accepts trailing commas in its configuration format. JSON.parse still rejects them.
	for _, match := range trailingCommasAndStrings.All(source) {
		if closer, matched := match.Group(1); matched && closer != "" {
			offset := match.Index + len(match.Groups[0]) - 1
			return jsoncError(format, filename, source, &offset, "Trailing comma")
		}
	}
	return jsoncError(format, filename, source, nil, "Invalid JSON syntax")
}
