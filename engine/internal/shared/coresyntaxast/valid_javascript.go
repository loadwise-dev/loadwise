package coresyntaxast

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// DiagnosticPosition is where a compiler diagnostic points: an offset, or a zero-based line and character.
// HasLineAndCharacter selects the second form.
type DiagnosticPosition struct {
	Offset              int
	HasLineAndCharacter bool
	Line                int
	Character           int
}

// LocatedFailure is a failure with its diagnostic code and position.
type LocatedFailure struct {
	Code     int
	Position DiagnosticPosition
}

// javaScript is `/\.[cm]?jsx?$/i`, with the `i` flag spelled out as ASCII classes: Go's (?i) also folds U+017F onto `s`,
// which JavaScript's does not.
var javaScript = regexp.MustCompile(`\.[cCmM]?[jJ][sS][xX]?$`)

// The compiler parses every file as strict code, so it rejects the legacy octal forms a sloppy-mode
// script may use: `0777`, `08`, and octal or `\8` escapes in a string.
func isLegacyOctalCode(code int) bool {
	return code == 1121 || code == 1487 || code == 1488 || code == 1489
}

const (
	expectedToken     = 1005
	matchingDelimiter = 1007
)

func readSource(fileSystem vfs.FS, filename string) string {
	text, _ := fileSystem.ReadFile(filename)
	return text
}

// offsetOf is the byte offset of a line and UTF-16 character, clamped to the line, since a position from another
// compiler may count characters differently.
func offsetOf(source *ast.SourceFile, line int, character int) int {
	text := source.Text()
	lineStarts := scanner.GetECMALineStarts(source)
	lineStart := len(text)
	if line >= 0 && line < len(lineStarts) {
		lineStart = int(lineStarts[line])
	}
	lineEnd := len(text)
	if line+1 >= 0 && line+1 < len(lineStarts) {
		lineEnd = int(lineStarts[line+1])
	}
	within := text[min(lineStart, lineEnd):lineEnd]
	return min(lineStart+tsx.ByteOffset(within, character), lineEnd)
}

// ancestorsAt lists the nodes and tokens that hold `offset`, innermost first: the reverse of ancestorsAt of the
// TypeScript, which walks down through getChildren. Nil when the tree around the offset is too broken to walk.
func ancestorsAt(source *ast.SourceFile, offset int) (ancestors []*ast.Node) {
	defer func() {
		if recover() != nil {
			ancestors = nil
		}
	}()
	for node := astnav.GetTokenAtPosition(source, offset); node != nil; node = node.Parent {
		ancestors = append(ancestors, node)
	}
	return ancestors
}

// insideComment takes the ancestors innermost first. The TypeScript walk ends at a JSDoc comment, so its last node is
// a JSDoc node exactly when one of these is.
func insideComment(source *ast.SourceFile, ancestors []*ast.Node, offset int) bool {
	for _, node := range ancestors {
		if ast.IsJSDocKind(node.Kind) {
			return true
		}
	}
	token := ancestors[0]
	if offset >= scanner.GetTokenPosOfNode(token, source, false) {
		return false
	}
	for comment := range scanner.GetLeadingCommentRanges(nil, source.Text(), token.Pos()) {
		if comment.Pos() <= offset && offset < comment.End() {
			return true
		}
	}
	return false
}

func hasUseStrictDirective(statements []*ast.Node) bool {
	for _, statement := range statements {
		if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindStringLiteral {
			return false
		}
		if statement.Expression().Text() == "use strict" {
			return true
		}
	}
	return false
}

func entersStrictCode(node *ast.Node) bool {
	if ast.IsClassLike(node) {
		return true
	}
	if node.Kind == ast.KindSourceFile {
		return hasUseStrictDirective(tsx.Statements(node))
	}
	return node.Kind == ast.KindBlock && node.Parent != nil && ast.IsFunctionLike(node.Parent) && hasUseStrictDirective(tsx.Statements(node))
}

func nearestPackageIsModule(fileSystem vfs.FS, filename string) bool {
	folder := tspath.GetDirectoryPath(filename)
	for {
		manifest := tspath.CombinePaths(folder, "package.json")
		// fs.existsSync is true for a folder too; reading it then fails and the manifest counts as unreadable.
		if fileSystem.FileExists(manifest) || fileSystem.DirectoryExists(manifest) {
			var manifestFields map[string]any
			if json.Unmarshal([]byte(readSource(fileSystem, manifest)), &manifestFields) != nil {
				return false
			}
			return manifestFields["type"] == "module"
		}
		parent := tspath.GetDirectoryPath(folder)
		if parent == folder {
			return false
		}
		folder = parent
	}
}

// isModuleCode: Node runs `.cjs` files, and `.js` files outside a `"type": "module"` package that have no `import` or
// `export`, as scripts; everything else is an ES module, which is always strict.
func isModuleCode(fileSystem vfs.FS, filename string, source *ast.SourceFile) bool {
	lowered := strings.ToLower(filename)
	if strings.HasSuffix(lowered, ".cjs") {
		return false
	}
	if strings.HasSuffix(lowered, ".mjs") {
		return true
	}
	return ast.IsExternalModule(source) || nearestPackageIsModule(fileSystem, filename)
}

// importAssertionCode is the compiler's refusal of `assert { ... }` after a module specifier.
const importAssertionCode = 2880

// IsImportAssertion reports whether a diagnostic only objects to an import assertion. Older runtimes run that syntax and
// the compiler builds the whole tree for it, so the file can be checked like any other.
func IsImportAssertion(code int) bool {
	return code == importAssertionCode
}

// RemainingSyntaxFailures is the syntax diagnostics that still mean a source file is invalid. An import assertion never
// does. In a JavaScript file two more are left out: a malformed type inside a JSDoc comment, which the native compiler
// reports as a syntax error, and a legacy octal form in sloppy-mode code, which the compiler rejects because it treats
// every file as strict. A nil text is the omitted argument (the file is read through fileSystem).
func RemainingSyntaxFailures[Failure any](fileSystem vfs.FS, filename string, failures []Failure, locate func(failure Failure) LocatedFailure, text *string) []Failure {
	failures = slices.DeleteFunc(slices.Clone(failures), func(failure Failure) bool { return IsImportAssertion(locate(failure).Code) })
	if len(failures) == 0 || !javaScript.MatchString(filename) {
		return failures
	}
	sourceText := ""
	if text != nil {
		sourceText = *text
	} else {
		sourceText = readSource(fileSystem, filename)
	}
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: tspath.Path(filename)}, sourceText, core.GetScriptKindFromFileName(filename))
	moduleCode, moduleCodeKnown := false, false
	remaining := []Failure{}
	for _, failure := range failures {
		located := locate(failure)
		offset := located.Position.Offset
		if located.Position.HasLineAndCharacter {
			offset = offsetOf(source, located.Position.Line, located.Position.Character)
		}
		ancestors := ancestorsAt(source, offset)
		if len(ancestors) == 0 {
			// The tree cannot place the diagnostic, so nothing shows that it is harmless.
			remaining = append(remaining, failure)
			continue
		}
		if insideComment(source, ancestors, offset) {
			continue
		}
		token := ancestors[0]
		if !isLegacyOctalCode(located.Code) || !(token.Kind == ast.KindStringLiteral || token.Kind == ast.KindNumericLiteral) {
			remaining = append(remaining, failure)
			continue
		}
		if !moduleCodeKnown {
			moduleCode, moduleCodeKnown = isModuleCode(fileSystem, filename, source), true
		}
		if moduleCode || slices.ContainsFunc(ancestors, entersStrictCode) {
			remaining = append(remaining, failure)
		}
	}
	return remaining
}

func LocateDiagnostic(diagnostic *ast.Diagnostic) LocatedFailure {
	return LocatedFailure{Code: int(diagnostic.Code()), Position: DiagnosticPosition{Offset: diagnostic.Pos()}}
}

// missingBindingAlias: in a shorthand binding such as { return }, TypeScript recovers a property with an empty local
// name and only reports a missing colon at the next token.
func missingBindingAlias(source *ast.SourceFile, start int) bool {
	text := source.Text()
	if start >= len(text) || (text[start] != '}' && text[start] != ',') {
		return false
	}
	previous := start
	for previous > 0 {
		character, size := utf8.DecodeLastRuneInString(text[:previous])
		if !jskit.IsWhitespace(character) {
			break
		}
		previous -= size
	}
	if previous == 0 {
		return false
	}
	_, size := utf8.DecodeLastRuneInString(text[:previous])
	for _, node := range ancestorsAt(source, previous-size) {
		if node.Kind != ast.KindBindingElement {
			continue
		}
		propertyName, name := node.PropertyName(), node.Name()
		if propertyName == nil || propertyName.Kind != ast.KindIdentifier || name == nil || name.Pos() != name.End() {
			return false
		}
		keyword := scanner.IdentifierToKeywordKind(propertyName.AsIdentifier())
		return keyword >= ast.KindFirstReservedWord && keyword <= ast.KindLastReservedWord
	}
	return false
}

// Loadwise's own refusals of a file (internal/parser/loadwise_limits.go) carry codes the compiler does not use.
const firstLoadwiseCode = 100_000

// IsLoadwiseRefusal reports whether a diagnostic code is one of Loadwise's refusals rather than a syntax error.
func IsLoadwiseRefusal(code int) bool {
	return code >= firstLoadwiseCode
}

// WithCompilerCode appends the diagnostic's TS code to its message, unless the message is one of Loadwise's refusals.
func WithCompilerCode(message string, code int32) string {
	if code >= firstLoadwiseCode {
		return message
	}
	return message + " (TS" + strconv.Itoa(int(code)) + ")"
}

// SyntaxFailureMessage is syntaxFailureMessage(source, diagnostic, reason). A nil reason is the omitted argument (the
// flattened message text followed by the TS code).
func SyntaxFailureMessage(source *ast.SourceFile, diagnostic *ast.Diagnostic, reason *string) string {
	var message string
	if reason != nil {
		message = *reason
	} else {
		flattened := diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), "\n", locale.Default)
		message = WithCompilerCode(flattened, diagnostic.Code())
	}
	for _, info := range diagnostic.RelatedInformation() {
		if info.Code() != matchingDelimiter || info.File() != source {
			continue
		}
		line, character := tsx.ECMALineAndCharacter(source, info.Pos())
		return message + " Check the opening delimiter at " + strconv.Itoa(line+1) + ":" + strconv.Itoa(character+1) + "."
	}
	if diagnostic.Code() == expectedToken && missingBindingAlias(source, diagnostic.Pos()) {
		return message + " Bind the reserved property name to a different local name using a colon."
	}
	return message
}
