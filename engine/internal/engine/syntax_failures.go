package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Finds the syntax failures that remain in a file and words their messages. Every failure's code, line and reason goes
// on the reply; flowskips.RecordUnparsedFile classifies Flow and test locations and decides how the file is listed and
// noted.

// Go's regexp is enough here: the pattern has no class or assertion that differs from JavaScript.
var javaScriptFile = regexp.MustCompile(`(?i)\.[cm]?jsx?$`)

// The compiler parses every file as strict code, so it rejects the legacy octal forms a sloppy-mode
// script may use: `0777`, `08`, and octal or `\8` escapes in a string.
var legacyOctalCodes = map[int32]bool{1121: true, 1487: true, 1488: true, 1489: true}

const (
	expectedToken     = 1005
	matchingDelimiter = 1007
)

// ancestorsAt lists the nodes and tokens that hold `offset`, innermost first: the reverse of ancestorsAt of the
// TypeScript, which walks down through getChildren. Nil when the tree around the offset is too broken to walk.
func ancestorsAt(file *ast.SourceFile, offset int) (ancestors []*ast.Node) {
	defer func() {
		if recover() != nil {
			ancestors = nil
		}
	}()
	for node := astnav.GetTokenAtPosition(file, offset); node != nil; node = node.Parent {
		ancestors = append(ancestors, node)
	}
	return ancestors
}

// insideComment takes the ancestors innermost first. The TypeScript walk ends at a JSDoc comment, so its last node is
// a JSDoc node exactly when one of these is.
func insideComment(file *ast.SourceFile, ancestors []*ast.Node, offset int) bool {
	for _, node := range ancestors {
		if ast.IsJSDocKind(node.Kind) {
			return true
		}
	}
	token := ancestors[0]
	if offset >= scanner.GetTokenPosOfNode(token, file, false) {
		return false
	}
	for comment := range scanner.GetLeadingCommentRanges(nil, file.Text(), token.Pos()) {
		if comment.Pos() <= offset && offset < comment.End() {
			return true
		}
	}
	return false
}

func hasUseStrictDirective(statements []*ast.Node) bool {
	for _, statement := range statements {
		if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(statement.Expression()) {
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
	if ast.IsSourceFile(node) {
		return hasUseStrictDirective(tsx.Statements(node))
	}
	return ast.IsBlock(node) && node.Parent != nil && ast.IsFunctionLike(node.Parent) && hasUseStrictDirective(tsx.Statements(node))
}

func nearestPackageIsModule(fileSystem vfs.FS, fileName string) bool {
	folder := tspath.GetDirectoryPath(fileName)
	for {
		manifest := tspath.CombinePaths(folder, "package.json")
		if fileSystem.FileExists(manifest) {
			text, _ := fileSystem.ReadFile(manifest)
			var manifestFields map[string]any
			if json.Unmarshal([]byte(text), &manifestFields) != nil {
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

// isProbablyExternalModule is ts.isExternalModule on a file parsed without compiler options, as the TypeScript
// parses it here: an import, an export or `import.meta` makes the file a module, and nothing else does.
func isProbablyExternalModule(file *ast.SourceFile) bool {
	for _, statement := range file.Statements.Nodes {
		if ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) ||
			ast.IsImportEqualsDeclaration(statement) && ast.IsExternalModuleReference(statement.AsImportEqualsDeclaration().ModuleReference) ||
			ast.IsImportDeclaration(statement) || ast.IsExportAssignment(statement) || ast.IsExportDeclaration(statement) {
			return true
		}
	}
	if file.AsNode().LoadFlags()&ast.NodeFlagsPossiblyContainsImportMeta == 0 {
		return false
	}
	var holdsImportMeta func(node *ast.Node) bool
	holdsImportMeta = func(node *ast.Node) bool {
		return ast.IsImportMeta(node) || node.ForEachChild(holdsImportMeta)
	}
	return holdsImportMeta(file.AsNode())
}

// Node runs `.cjs` files, and `.js` files outside a `"type": "module"` package that have no
// `import` or `export`, as scripts; everything else is an ES module, which is always strict.
func isModuleCode(fileSystem vfs.FS, file *ast.SourceFile) bool {
	fileName := strings.ToLower(file.FileName())
	if strings.HasSuffix(fileName, ".cjs") {
		return false
	}
	if strings.HasSuffix(fileName, ".mjs") {
		return true
	}
	return isProbablyExternalModule(file) || nearestPackageIsModule(fileSystem, file.FileName())
}

// remainingSyntaxFailures keeps the syntax diagnostics that still mean a source file is invalid. An import assertion
// never does. In a JavaScript file two more are left out: a malformed type inside a JSDoc comment, which the native
// compiler reports as a syntax error, and a legacy octal form in sloppy-mode code, which the compiler rejects because
// it treats every file as strict.
func remainingSyntaxFailures(fileSystem vfs.FS, file *ast.SourceFile, failures []*ast.Diagnostic) []*ast.Diagnostic {
	failures = slices.DeleteFunc(slices.Clone(failures), func(failure *ast.Diagnostic) bool {
		return coresyntaxast.IsImportAssertion(int(failure.Code()))
	})
	if len(failures) == 0 || !javaScriptFile.MatchString(file.FileName()) {
		return failures
	}
	moduleCode, moduleCodeKnown := false, false
	var remaining []*ast.Diagnostic
	for _, failure := range failures {
		offset := failure.Pos()
		ancestors := ancestorsAt(file, offset)
		if len(ancestors) == 0 {
			// The tree cannot place the diagnostic, so nothing shows that it is harmless.
			remaining = append(remaining, failure)
			continue
		}
		if insideComment(file, ancestors, offset) {
			continue
		}
		token := ancestors[0]
		if !legacyOctalCodes[failure.Code()] || !(ast.IsStringLiteral(token) || ast.IsNumericLiteral(token)) {
			remaining = append(remaining, failure)
			continue
		}
		if !moduleCodeKnown {
			moduleCode, moduleCodeKnown = isModuleCode(fileSystem, file), true
		}
		strict := moduleCode
		for index := 0; !strict && index < len(ancestors); index++ {
			strict = entersStrictCode(ancestors[index])
		}
		if strict {
			remaining = append(remaining, failure)
		}
	}
	return remaining
}

// In a shorthand binding such as { return }, TypeScript recovers a property
// with an empty local name and only reports a missing colon at the next token.
func missingBindingAlias(file *ast.SourceFile, start int) bool {
	text := file.Text()
	if start >= len(text) || text[start] != '}' && text[start] != ',' {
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
	for _, node := range ancestorsAt(file, previous-size) {
		if !ast.IsBindingElement(node) {
			continue
		}
		propertyName, name := node.PropertyName(), node.Name()
		if propertyName == nil || !ast.IsIdentifier(propertyName) || name == nil || name.Pos() != name.End() {
			return false
		}
		keyword := scanner.IdentifierToKeywordKind(propertyName.AsIdentifier())
		return keyword >= ast.KindFirstReservedWord && keyword <= ast.KindLastReservedWord
	}
	return false
}

func syntaxFailureMessage(file *ast.SourceFile, diagnostic *ast.Diagnostic) string {
	reason := coresyntaxast.WithCompilerCode(flattenedMessage(diagnostic), diagnostic.Code())
	for _, info := range diagnostic.RelatedInformation() {
		if info.Code() != matchingDelimiter || info.File() != file {
			continue
		}
		line, character := tsx.ECMALineAndCharacter(file, info.Pos())
		return reason + " Check the opening delimiter at " + strconv.Itoa(line+1) + ":" + strconv.Itoa(character+1) + "."
	}
	if diagnostic.Code() == expectedToken && missingBindingAlias(file, diagnostic.Pos()) {
		return reason + " Bind the reserved property name to a different local name using a colon."
	}
	return reason
}

// unparsedFile describes a source file that does not parse, or returns nil when it does: every remaining syntax
// failure with the code and zero-based line Node classifies it by and the reason Node reports it with.
func unparsedFile(program *rule.Program, file *ast.SourceFile) *protocol.Unparsed {
	syntaxErrors := remainingSyntaxFailures(program.FS, file, program.TS.GetSyntacticDiagnostics(context.Background(), file))
	if len(syntaxErrors) == 0 {
		return nil
	}
	unparsed := &protocol.Unparsed{
		Failures: make([]protocol.SyntaxFailure, len(syntaxErrors)),
		Reasons:  make([]string, len(syntaxErrors)),
	}
	for index, syntaxError := range syntaxErrors {
		unparsed.Failures[index] = protocol.SyntaxFailure{Code: int(syntaxError.Code()), Line: tsx.ECMALine(file, syntaxError.Pos())}
		unparsed.Reasons[index] = withDiagnosticLocation(syntaxError, syntaxFailureMessage(file, syntaxError))
	}
	return unparsed
}
