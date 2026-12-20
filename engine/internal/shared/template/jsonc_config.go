// Port of lib/shared/system/jsonc-config.ts.
package template

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// An unfinished string still consumes its contents so escaped quotes are never rescanned.
const jsonStringToken = `"(?:\\[\s\S]|[^"\\])*(?:"|\\?$)`

var commentsAndStrings = jsre.MustCompile(jsonStringToken+`|//[^\r\n]*|/\*[\s\S]*?(?:\*/|$)`, "g")
var trailingCommasAndStrings = jsre.MustCompile(jsonStringToken+`|,\s*([}\]])`, "g")
var syntaxErrorPosition = jsre.MustCompile(` at position (\d+)(?: \(line \d+ column \d+\))?$`, "")
var lineBreaks = jsre.MustCompile(`\r\n|\r|\n`, "")

// JSONSyntaxError is the SyntaxError `JSON.parse` throws. Message is the text V8 would give; the Go decoder has no
// position in V8's wording, so a message from here never carries ` at position N`.
type JSONSyntaxError struct {
	Message string
}

func (e *JSONSyntaxError) Error() string {
	return e.Message
}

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

// parseJSON is `JSON.parse`: the decoded value (`map[string]any`, `[]any`, `string`, `float64`, `bool`, nil). Object
// key order is not kept.
func parseJSON(text string) (any, error) {
	var parsed any
	decoder := json.NewDecoder(strings.NewReader(text))
	if err := decoder.Decode(&parsed); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, &JSONSyntaxError{Message: "Unexpected end of JSON input"}
		}
		return nil, &JSONSyntaxError{Message: err.Error()}
	}
	// JSON.parse rejects anything after the value, but allows whitespace.
	if decoder.More() {
		return nil, &JSONSyntaxError{Message: "Unexpected non-whitespace character after JSON"}
	}
	return parsed, nil
}

// pathExtension is `path.extname(filename)` for the separators of either platform.
func pathExtension(filename string) string {
	base := filename
	if index := strings.LastIndexAny(base, "/\\"); index != -1 {
		base = base[index+1:]
	}
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return ""
	}
	return base[dot:]
}

// ReadPolicyJsonFile reads a user-authored policy file. Like loadwise.config, a file named `*.jsonc` may hold comments
// and its syntax errors carry a line and column; a strict JSON file's syntax error stays a *JSONSyntaxError so each
// caller keeps its own message. contents is the comment-masked text, with the original offsets.
func ReadPolicyJsonFile(fileSystem vfs.FS, filename string) (value any, contents string, err error) {
	text, found := fileSystem.ReadFile(filename)
	if !found {
		return nil, "", &fs.PathError{Op: "open", Path: filename, Err: fs.ErrNotExist}
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	jsonc := jskit.ToLowerCase(pathExtension(filename)) == ".jsonc"
	contents = text
	if jsonc {
		contents, err = MaskJsonComments(filename, text)
		if err != nil {
			return nil, "", err
		}
	}
	value, err = parseJSON(contents)
	if err != nil {
		var syntaxError *JSONSyntaxError
		if jsonc && errors.As(err, &syntaxError) {
			return nil, "", JsoncSyntaxError(filename, contents, syntaxError.Message, "JSONC")
		}
		return nil, "", err
	}
	return value, contents, nil
}
