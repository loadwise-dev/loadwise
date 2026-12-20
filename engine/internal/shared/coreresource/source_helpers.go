// Port of lib/reliability/source-helpers.ts.
package coreresource

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// How many `const` aliases are followed before giving up.
const MAX_ALIAS_DEPTH = 3

// AccessExpression is `PropertyAccessExpression | ElementAccessExpression`: a node of either kind.
type AccessExpression = ast.Node

// Static assets and bundled third-party code are copied as they are, not maintained here.
var VendoredFolder = jsre.MustCompile(`(?:^|\/)(?:vendors?|vendored|third[-_]party|assets|compiled)\/`, "i")

// Vendored and generated sources are not the project's own code to fix.
func IsVendoredOrGenerated(sourceFile *ast.SourceFile, file string) bool {
	return VendoredFolder.Test(system.NormalizeSlashes(file)) || analysis.GeneratedSource(sourceFile, file)
}

// A program runs all reliability rules for one file before moving to the next. Keep just the last
// decision, since callers can report the same tree under different project-relative paths.
type sourceDecision struct {
	sourceFile *ast.SourceFile
	file       string
	ignored    bool
}

var ignoredSourceKey = rule.NewKey[*sourceDecision]("coreresource.ignored-source")

// Test, vendored and generated sources are not the project's own code to fix.
func IsIgnoredSource(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	program := rule.ProgramOfFS(fileSystem)
	if program == nil || program.FS != fileSystem {
		return classifyIgnoredSource(fileSystem, sourceFile, file)
	}
	last := ignoredSourceKey.InProgram(program, func() *sourceDecision { return &sourceDecision{} })
	if last.sourceFile != sourceFile || last.file != file {
		*last = sourceDecision{
			sourceFile: sourceFile,
			file:       file,
			ignored:    classifyIgnoredSource(fileSystem, sourceFile, file),
		}
	}
	return last.ignored
}

func classifyIgnoredSource(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	kind := sharedmisc.TestPathKindOf(file)
	if kind == sharedmisc.TestPathNone {
		kind = sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), nil)
	}
	return kind != sharedmisc.TestPathNone || IsVendoredOrGenerated(sourceFile, file)
}

func FindingAt(sourceFile *ast.SourceFile, file string, node *ast.Node, ruleID string, message string) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return rule.NewFinding(file, line+1, character+1, ruleID, message)
}

func IsAccess(node *ast.Node) bool {
	return ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)
}

func Within(node *ast.Node, container *ast.Node) bool {
	return node.Pos() >= container.Pos() && node.End() <= container.End() &&
		ast.GetSourceFileOfNode(node) == ast.GetSourceFileOfNode(container)
}

// A truth test or comparison observes a resource without giving it to another owner.
func InspectsOnly(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsIfStatement(parent) {
		return tsx.Unreparse(parent.Expression()) == node
	}
	if ast.IsConditionalExpression(parent) {
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == node
	}
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	if ast.IsTypeOfExpression(parent) {
		return true
	}
	return ast.IsBinaryExpression(parent) && IsEqualityOperator(parent.AsBinaryExpression().OperatorToken.Kind)
}

func IsAssignmentOperator(kind ast.Kind) bool {
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

func IsEqualityOperator(kind ast.Kind) bool {
	return kind == ast.KindEqualsEqualsEqualsToken ||
		kind == ast.KindEqualsEqualsToken ||
		kind == ast.KindExclamationEqualsEqualsToken ||
		kind == ast.KindExclamationEqualsToken
}

func IsNegatedEquality(kind ast.Kind) bool {
	return kind == ast.KindExclamationEqualsEqualsToken || kind == ast.KindExclamationEqualsToken
}

// ConstInitializerOf returns nil where the TS returns undefined.
func ConstInitializerOf(declaration *ast.Node) *ast.Node {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	// The native compiler has no getCombinedNodeFlags; a const declaration's list carries the flag.
	declarationList := declaration.Parent
	if !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsConst) {
		return nil
	}
	return tsx.Unreparse(declaration.Initializer())
}

func ConstInitializer(node *ast.Node, checker *checker.Checker) *ast.Node {
	symbol := checker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	return ConstInitializerOf(symbol.ValueDeclaration)
}
