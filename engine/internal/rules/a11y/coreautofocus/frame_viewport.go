// Port of lib/accessibility/frame-viewport.ts.
package coreautofocus

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func defaultComponent(file *ast.SourceFile, typeChecker *checker.Checker) *ast.Node {
	for _, statement := range tsx.Statements(file.AsNode()) {
		if (ast.IsClassDeclaration(statement) || ast.IsFunctionDeclaration(statement)) &&
			ast.HasSyntacticModifier(statement, ast.ModifierFlagsDefault) {
			return statement
		}
		if !ast.IsExportAssignment(statement) {
			continue
		}
		exported := tsx.Unreparse(statement.Expression())
		if !ast.IsIdentifier(exported) {
			continue
		}
		symbol := typeChecker.GetSymbolAtLocation(exported)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return nil
		}
		declaration := symbol.ValueDeclaration
		if ast.GetSourceFileOfNode(declaration) != file {
			return nil
		}
		if ast.IsClassDeclaration(declaration) || ast.IsFunctionDeclaration(declaration) {
			return declaration
		}
		if !ast.IsVariableDeclaration(declaration) {
			return nil
		}
		initializer := tsx.Unreparse(declaration.Initializer())
		if initializer == nil {
			return nil
		}
		if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
			return initializer
		}
		if !ast.IsCallExpression(initializer) {
			return nil
		}
		wrapper := securitybindings.ImportedFrom(tsx.Unreparse(initializer.Expression()), typeChecker)
		arguments := tsx.Arguments(initializer)
		var render *ast.Node
		if len(arguments) > 0 {
			render = tsx.Unreparse(arguments[0])
		}
		if wrapper == nil || wrapper.Module != "react" || wrapper.Exported == nil || *wrapper.Exported != "forwardRef" ||
			render == nil || !ast.IsFunctionExpression(render) {
			return nil
		}
		renderStatements := tsx.Statements(render.Body())
		if len(renderStatements) != 1 || !ast.IsReturnStatement(renderStatements[0]) || renderStatements[0].Expression() == nil {
			return nil
		}
		element := ast.SkipOuterExpressions(tsx.Unreparse(renderStatements[0].Expression()), ast.OEKAll)
		if !ast.IsJsxSelfClosingElement(element) || !ast.IsIdentifier(element.TagName()) {
			return nil
		}
		innerSymbol := typeChecker.GetSymbolAtLocation(element.TagName())
		if innerSymbol != nil && innerSymbol.ValueDeclaration != nil {
			inner := innerSymbol.ValueDeclaration
			if ast.GetSourceFileOfNode(inner) == file && (ast.IsClassDeclaration(inner) || ast.IsFunctionDeclaration(inner)) {
				return inner
			}
		}
		return nil
	}
	return nil
}

func belongsToComponent(node *ast.Node, component *ast.Node) bool {
	for parent := tsx.Parent(node); parent != nil && parent != component; parent = tsx.Parent(parent) {
		if ast.IsFunctionDeclaration(parent) || ast.IsClassLike(parent) {
			return false
		}
		if (ast.IsFunctionExpression(parent) || ast.IsArrowFunction(parent)) && ast.IsVariableDeclaration(tsx.Parent(parent)) {
			return false
		}
	}
	return true
}

const viewportRule = "a11y-viewport-zoom-disabled"

var sourceExtension = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")

// relativeFrameSource is nil where the TS returns undefined.
func relativeFrameSource(module string, sourceFile *ast.SourceFile, program *compiler.Program) *ast.SourceFile {
	// path.resolve(path.dirname(sourceFile.fileName), module) is the file key of the joined path: `module` starts with '.'.
	target := sourceExtension.Replace(system.FileKey(tspath.GetDirectoryPath(sourceFile.FileName())+"/"+module), func(match *jsre.Match) string { return "" })
	index := ""
	hasIndex := !sourceExtension.Test(module)
	if hasIndex {
		// path.join in the platform's flavour, as the TS does.
		index = filepath.Join(target, "index")
	}
	var directoryEntry *ast.SourceFile
	for _, candidate := range program.GetSourceFiles() {
		key := sourceExtension.Replace(system.FileKey(candidate.FileName()), func(match *jsre.Match) string { return "" })
		if key == target {
			return candidate
		}
		if hasIndex && key == index && directoryEntry == nil {
			directoryEntry = candidate
		}
	}
	return directoryEntry
}

func isFrameModule(module string, sourceFile *ast.SourceFile, program *compiler.Program, typeChecker *checker.Checker) bool {
	if module == "react-frame-component" {
		return true
	}
	if !strings.HasPrefix(module, ".") {
		return false
	}
	implementation := relativeFrameSource(module, sourceFile, program)
	if implementation == nil || !strings.Contains(implementation.Text(), "iframe") {
		return false
	}
	component := defaultComponent(implementation, typeChecker)
	if component == nil {
		return false
	}
	hasIframe := false
	rendersHead := false
	relmisc.WalkNodes(component, func(node *ast.Node) bool {
		if !belongsToComponent(node, component) {
			return false
		}
		if (ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node)) &&
			ast.IsIdentifier(node.TagName()) &&
			node.TagName().Text() == "iframe" {
			hasIframe = true
		}
		if !ast.IsCallExpression(node) {
			return false
		}
		arguments := tsx.Arguments(node)
		if len(arguments) < 2 {
			return false
		}
		head, container := tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[1])
		if !ast.IsIdentifier(head) || head.Text() != "head" || !isFrameHead(container, component, typeChecker) {
			return false
		}
		render := securitybindings.ImportedFrom(tsx.Unreparse(node.Expression()), typeChecker)
		if render != nil && render.Exported != nil &&
			((render.Module == "react-dom" && *render.Exported == "createPortal") ||
				(render.Module == "preact" && *render.Exported == "render")) {
			rendersHead = true
		}
		return false
	}, nil)
	return hasIframe && rendersHead
}

// Common head slots contain a JSX literal, a local fragment variable, or a local method/component result.
// headSource is nil where the TS returns undefined.
func headSource(value *ast.Node, typeChecker *checker.Checker, sourceFile *ast.SourceFile) *ast.Node {
	expression := ast.SkipOuterExpressions(value, ast.OEKAll)
	if ast.IsJsxSelfClosingElement(expression) && ast.IsIdentifier(expression.TagName()) && expression.TagName().Text() == "meta" {
		return expression
	}
	reference := expression
	if ast.IsCallExpression(expression) {
		reference = expression.Expression()
	} else if ast.IsJsxSelfClosingElement(expression) {
		reference = expression.TagName()
	}
	name := reference
	if ast.IsPropertyAccessExpression(reference) {
		name = reference.Name()
	}
	if !ast.IsIdentifier(name) {
		return expression
	}
	nameSymbol := typeChecker.GetSymbolAtLocation(name)
	if nameSymbol == nil || len(nameSymbol.Declarations) == 0 {
		return nil
	}
	declaration := nameSymbol.Declarations[0]
	if ast.GetSourceFileOfNode(declaration) != sourceFile {
		return nil
	}
	// A value also consumed by ordinary page code is not exclusively a frame head.
	shared := false
	relmisc.WalkNodes(sourceFile.AsNode(), func(use *ast.Node) bool {
		if shared || use == name || tsx.Parent(use) == declaration || !ast.IsIdentifier(use) || use.Text() != name.Text() {
			return false
		}
		useSymbol := typeChecker.GetSymbolAtLocation(use)
		if useSymbol != nil && slices.Contains(useSymbol.Declarations, declaration) {
			shared = true
		}
		return false
	}, nil)
	if shared {
		return nil
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return tsx.Unreparse(declaration.Initializer())
	}
	if ast.IsMethodDeclaration(declaration) || ast.IsFunctionDeclaration(declaration) {
		body := declaration.Body()
		if body == nil {
			return nil
		}
		var returned []*ast.Node
		for _, statement := range tsx.Statements(body) {
			if ast.IsReturnStatement(statement) {
				returned = append(returned, statement)
			}
		}
		if len(returned) == 1 {
			return tsx.Unreparse(returned[0].Expression())
		}
	}
	return nil
}

// ContextualizeFrameViewports acquires the program's checker itself. The program's checker pool locks that checker,
// so a caller that already holds it (the scan holds one per program job) must call
// ContextualizeFrameViewportsWithChecker with the context's checker instead.
func ContextualizeFrameViewports(findings []*rule.Finding, sourceFile *ast.SourceFile, program *compiler.Program) {
	viewports := viewportFindings(findings)
	if len(viewports) == 0 || !strings.Contains(sourceFile.Text(), "head") {
		return
	}
	typeChecker, release := program.GetTypeChecker(context.Background())
	defer release()
	contextualizeFrameViewports(viewports, sourceFile, program, typeChecker)
}

// ContextualizeFrameViewportsWithChecker is ContextualizeFrameViewports for a caller that holds the checker
// (`context.Checker`); TS gets it from `program.getTypeChecker()`, which has no lock.
func ContextualizeFrameViewportsWithChecker(findings []*rule.Finding, sourceFile *ast.SourceFile, program *compiler.Program, typeChecker *checker.Checker) {
	viewports := viewportFindings(findings)
	if len(viewports) == 0 || !strings.Contains(sourceFile.Text(), "head") {
		return
	}
	contextualizeFrameViewports(viewports, sourceFile, program, typeChecker)
}

func viewportFindings(findings []*rule.Finding) []*rule.Finding {
	viewports := []*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() == viewportRule {
			viewports = append(viewports, finding)
		}
	}
	return viewports
}

func contextualizeFrameViewports(viewports []*rule.Finding, sourceFile *ast.SourceFile, program *compiler.Program, typeChecker *checker.Checker) {
	headSources := []*ast.Node{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsJsxAttribute(node) || tsx.Text(sourceFile, node.Name()) != "head" {
			return false
		}
		owner := tsx.Parent(tsx.Parent(node)).TagName()
		binding := securitybindings.ImportedFrom(owner, typeChecker)
		if binding == nil || binding.Exported == nil || *binding.Exported != "default" ||
			!isFrameModule(binding.Module, sourceFile, program, typeChecker) {
			return false
		}
		value := node.Initializer()
		if value == nil || !ast.IsJsxExpression(value) || value.Expression() == nil {
			return false
		}
		if head := headSource(tsx.Unreparse(value.Expression()), typeChecker, sourceFile); head != nil {
			headSources = append(headSources, head)
		}
		return false
	}, nil)
	for _, finding := range viewports {
		if finding.Line() == 0 || finding.Column() == 0 {
			continue
		}
		position := positionOfLineAndCharacter(sourceFile, finding.Line()-1, finding.Column()-1)
		covered := slices.ContainsFunc(headSources, func(head *ast.Node) bool {
			return head.Pos() <= position && position < head.End()
		})
		if !covered {
			continue
		}
		finding.Set("contextualReason", "This viewport declaration is supplied to a frame component’s head.")
		finding.Set("message", finding.String("message")+
			" This head is passed to a frame component. Check the embedded document independently of its host page.")
	}
}

// positionOfLineAndCharacter is sourceFile.getPositionOfLineAndCharacter(line, character) as a byte offset: the
// character counts UTF-16 units from the line start of the compiler's line map.
func positionOfLineAndCharacter(sourceFile *ast.SourceFile, line int, character int) int {
	lineStarts := sourceFile.ECMALineMap()
	lineStart := int(lineStarts[line])
	return lineStart + tsx.ByteOffset(sourceFile.Text()[lineStart:], character)
}
