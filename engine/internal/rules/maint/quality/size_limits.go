// Port of lib/maintainability/quality/size-limits.ts.
package quality

import (
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/scanner"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/analysis"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/architecturequalitydata"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var (
	migrationsFolder     = jsre.MustCompile(`(?:^|\/)migrations\/`, "i")
	vendoredScriptFolder = jsre.MustCompile(`(?:^|\/)(?:vendors?|third[-_]party|assets\/private)\/.*\.js$`, "i")
)

// tokenLines adds the lines a token covers, from its first character to its end.
func tokenLines(codeLines map[int]bool, sourceFile *ast.SourceFile, start int, end int) {
	first, _ := tsx.ECMALineAndCharacter(sourceFile, start)
	last, _ := tsx.ECMALineAndCharacter(sourceFile, end)
	for line := first; line <= last; line++ {
		codeLines[line] = true
	}
}

// Lines that hold at least one token, so comments and blank lines are not counted.
// root is the source file's own node in the TS default.
func linesOfCode(sourceFile *ast.SourceFile, root *ast.Node) int {
	codeLines := map[int]bool{}
	pending := []*ast.Node{root}
	tokenScanner := scanner.NewScanner()
	tokenScanner.SetText(sourceFile.Text())
	tokenScanner.SetLanguageVariant(sourceFile.LanguageVariant)
	// gapTokens is addSyntheticNodes of getChildren: the tokens between pos and end, which the parser keeps no node for.
	var gapTokens func(position int, end int) []tokenSpan
	gapTokens = func(position int, end int) []tokenSpan {
		var tokens []tokenSpan
		tokenScanner.ResetPos(position)
		for position < end {
			token := tokenScanner.Scan()
			textPosition := tokenScanner.TokenEnd()
			if textPosition <= end {
				tokens = append(tokens, tokenSpan{start: tokenScanner.TokenStart(), end: textPosition})
			}
			position = textPosition
			if token == ast.KindEndOfFile {
				break
			}
		}
		return tokens
	}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if node.Kind == ast.KindJSDoc || node.Kind == ast.KindEndOfFile {
			continue
		}
		if node.Kind <= ast.KindLastToken {
			tokenLines(codeLines, sourceFile, tsx.Start(sourceFile, node), node.End())
			continue
		}
		// Collect the children in order, then push them reversed so the walk keeps the source order of the TS stack.
		// Tokens between the children are not nodes in typescript-go: scan them.
		var children []childOrToken
		position := node.Pos()
		tsx.ForEachChild(node, func(child *ast.Node) {
			for _, token := range gapTokens(position, child.Pos()) {
				children = append(children, childOrToken{token: token, isToken: true})
			}
			children = append(children, childOrToken{node: child})
			position = child.End()
		})
		for _, token := range gapTokens(position, node.End()) {
			children = append(children, childOrToken{token: token, isToken: true})
		}
		// A node of a kind that has children but none present (an empty block) still holds its tokens.
		for _, child := range children {
			if child.isToken {
				tokenLines(codeLines, sourceFile, child.token.start, child.token.end)
			} else {
				pending = append(pending, child.node)
			}
		}
	}
	return len(codeLines)
}

type tokenSpan struct{ start, end int }

type childOrToken struct {
	node    *ast.Node
	token   tokenSpan
	isToken bool
}

func literalRows(initializer *ast.Node) *ast.Node {
	rows := initializer
	if ast.IsCallExpression(initializer) && ast.IsPropertyAccessExpression(tsx.Unreparse(initializer.Expression())) &&
		tsx.Unreparse(initializer.Expression()).Name().Text() == "map" {
		rows = tsx.Unreparse(initializer.Expression()).Expression()
	}
	if !ast.IsArrayLiteralExpression(rows) {
		return nil
	}
	for _, element := range rows.Elements() {
		if !ast.IsObjectLiteralExpression(element) {
			return nil
		}
	}
	dynamic := maintanalysis.SearchNodes(rows, func(node *ast.Node) model.WalkStep {
		if ast.IsArrayLiteralExpression(node) || ast.IsObjectLiteralExpression(node) || ast.IsPropertyAssignment(node) {
			return model.WalkStepContinue
		}
		if ast.IsIdentifier(node) && ast.IsPropertyAssignment(tsx.Parent(node)) && tsx.Parent(node).Name() == node {
			return model.WalkStepContinue
		}
		if ast.IsNumericLiteral(node) || ast.IsStringLiteralLike(node) || node.Kind == ast.KindNullKeyword {
			return model.WalkStepContinue
		}
		if node.Kind != ast.KindTrueKeyword && node.Kind != ast.KindFalseKeyword {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
	if !dynamic {
		return rows
	}
	return nil
}

// Keeping a migration's data snapshot beside its rollback can be intentional.
// Count the mapping callback and all other executable code against the limit.
// Returns "" where the TS returns undefined.
func migrationTableContext(source *ast.SourceFile, file string, lines int, limit int) string {
	if limit != DefaultLimits.LargeModuleLines || !migrationsFolder.Test(system.NormalizeSlashes(file)) {
		return ""
	}
	var exports []string
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsFunctionDeclaration(statement) || statement.Body() == nil || !maintanalysis.HasModifier(statement, ast.KindExportKeyword) {
			continue
		}
		name := statement.Name()
		if name != nil {
			exports = append(exports, name.Text())
		} else {
			// An unnamed export contributes `undefined`, which matches no name.
			exports = append(exports, "")
		}
	}
	if !containsName(exports, "up") || !containsName(exports, "down") {
		return ""
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		declarationList := statement.AsVariableStatement().DeclarationList
		if !coresyntaxast.HasBitMask(declarationList.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
			continue
		}
		for _, declaration := range declarationList.AsVariableDeclarationList().Declarations.Nodes {
			initializer := declaration.Initializer()
			if initializer == nil {
				continue
			}
			rows := literalRows(initializer)
			if rows == nil {
				continue
			}
			tableLines := linesOfCode(source, rows)
			// The opening and closing brackets can share lines with other statements.
			const sharedBoundaryLines = 2
			if tableLines > limit && lines-tableLines+sharedBoundaryLines <= limit {
				return "A static table accounts for the excess lines in this migration. Keeping historical data with the rollback can be intentional."
			}
		}
	}
	return ""
}

func containsName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}

// Count implementations. Overload signatures and abstract members have no body. A getter
// and setter with their own bodies each contribute one implementation.
func behaviourMembers(classNode *ast.Node) int {
	count := 0
	for _, member := range classNode.Members() {
		if ast.IsPropertyDeclaration(member) {
			initializer := member.Initializer()
			if initializer == nil {
				continue
			}
			value := ast.SkipOuterExpressions(initializer, ast.OEKAll)
			if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
				count++
			}
			continue
		}
		if (ast.IsMethodDeclaration(member) || ast.IsGetAccessorDeclaration(member) || ast.IsSetAccessorDeclaration(member) ||
			ast.IsConstructorDeclaration(member)) && member.Body() != nil {
			count++
		}
	}
	return count
}

// modifiersOf is ts.getModifiers(node): the modifier keywords, without the decorators.
func modifiersOf(node *ast.Node) []*ast.Node {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return nil
	}
	var keywords []*ast.Node
	for _, modifier := range modifiers.Nodes {
		// typescript-go adds modifiers it synthesizes from JSDoc tags; ts.getModifiers has none.
		if !ast.IsDecorator(modifier) && !tsx.IsReparsed(modifier) {
			keywords = append(keywords, modifier)
		}
	}
	return keywords
}

// Constructor parameter lists are injection lists when a decorator or parameter property is
// involved.
func isInjectionConstructor(node *ast.Node) bool {
	if !ast.IsConstructorDeclaration(node) {
		return false
	}
	if len(tsx.Parent(node).Decorators()) > 0 {
		return true
	}
	for _, parameter := range tsx.Parameters(node) {
		if len(parameter.Decorators()) > 0 || len(modifiersOf(parameter)) > 0 {
			return true
		}
	}
	return false
}

// Decorated parameters (`@Body()`, `@Param()`) are filled in by a framework rather than chosen by a
// caller.
func callerSuppliedParameters(node *ast.Node) []*ast.Node {
	var parameters []*ast.Node
	for _, parameter := range tsx.Parameters(node) {
		if len(parameter.Decorators()) == 0 && !(ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == "this") {
			parameters = append(parameters, parameter)
		}
	}
	return parameters
}

// False when a parameter is not a plain injected property, so the class keeps other state.
func collectInjectedNames(constructor *ast.Node, injected map[string]bool) bool {
	for _, parameter := range tsx.Parameters(constructor) {
		if len(modifiersOf(parameter)) == 0 || !ast.IsIdentifier(parameter.Name()) {
			return false
		}
		injected[parameter.Name().Text()] = true
	}
	return true
}

// A `*Repository` whose only state is its injected clients and whose methods are separate queries
// over them has no shared mutable state to split along, so a long list of queries can be cohesive.
// Returns "" where the TS returns undefined.
func statelessRepositoryContext(classNode *ast.Node) string {
	if classNode.Name() == nil || !strings.HasSuffix(classNode.Name().Text(), "Repository") {
		return ""
	}
	injected := map[string]bool{}
	ownMethods := map[string]bool{}
	for _, member := range classNode.Members() {
		if ast.IsConstructorDeclaration(member) {
			if !collectInjectedNames(member, injected) {
				return ""
			}
		} else if ast.IsMethodDeclaration(member) && ast.IsIdentifier(member.Name()) {
			ownMethods[member.Name().Text()] = true
		} else if !ast.IsSemicolonClassElement(member) {
			return ""
		}
	}
	if len(injected) == 0 {
		return ""
	}
	touchesOtherState := maintanalysis.SearchNodes(classNode, func(node *ast.Node) model.WalkStep {
		if !ast.IsPropertyAccessExpression(node) || node.Expression().Kind != ast.KindThisKeyword {
			return model.WalkStepContinue
		}
		name := node.Name().Text()
		if injected[name] || ownMethods[name] {
			return model.WalkStepContinue
		}
		return model.WalkStepStop
	})
	if touchesOtherState {
		return ""
	}
	return "A repository that keeps no state beyond its injected clients groups independent queries over one data source. Splitting it only helps if the queries serve separate responsibilities."
}

// CheckSizeLimits reports large modules, large classes and long parameter lists. limits is nil for DefaultLimits;
// isGenerated is nil when the caller has not decided. It reads the file system (test-path probes), so it takes the
// leading fileSystem parameter.
func CheckSizeLimits(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, limits *model.AnalysisLimits, isGenerated *bool) []model.LocatedFinding {
	limitValues := model.AnalysisLimits{SizeLimits: DefaultLimits}
	if limits != nil {
		limitValues = *limits
	}
	if sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file }) != sharedmisc.TestPathNone {
		return []model.LocatedFinding{}
	}
	generated := false
	if isGenerated != nil {
		generated = *isGenerated
	} else {
		generated = analysis.GeneratedSource(sourceFile, file)
	}
	if generated {
		return []model.LocatedFinding{}
	}
	findings := []model.LocatedFinding{}
	report := func(node *ast.Node, ruleID string, message string, contextualReason string) {
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
		finding := rule.NewFinding(file, line+1, character+1, ruleID, message)
		finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
		findings = append(findings, finding)
	}

	if sharedmisc.IsVendoredMinified(file) || vendoredScriptFolder.Test(system.NormalizeSlashes(file)) {
		return findings
	}
	lineCount := len(sourceFile.ECMALineMap())
	if lineCount > limitValues.LargeModuleLines {
		lines := linesOfCode(sourceFile, sourceFile.AsNode())
		if lines > limitValues.LargeModuleLines {
			contextualReason := migrationTableContext(sourceFile, file, lines, limitValues.LargeModuleLines)
			finding := rule.EmptyFinding()
			finding.Set("file", file).Set("line", 1).Set("column", 1).Set("ruleId", "large-module")
			finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
			finding.Set("message", "This module has "+strconv.Itoa(lines)+" lines of code (limit "+strconv.Itoa(limitValues.LargeModuleLines)+", comments and blank lines excluded). A file this long mixes responsibilities and is hard to navigate. Split it by responsibility into modules that each have one reason to change, and keep the current file as the entry point that re-exports them if callers depend on it.")
			findings = append(findings, finding)
		}
	}

	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsClassLike(node) {
			count := behaviourMembers(node)
			anchor := node
			if node.Name() != nil {
				anchor = node.Name()
			}
			if count > limitValues.LargeClassMembers {
				report(
					anchor,
					"large-class",
					"This class has "+strconv.Itoa(count)+" methods and accessors (limit "+strconv.Itoa(limitValues.LargeClassMembers)+"). A class this wide usually owns several responsibilities. Group the methods that share state into their own classes and have this one delegate to them.",
					statelessRepositoryContext(node),
				)
			} else if limitValues.MaxClassLines != nil {
				lines := linesOfCode(sourceFile, node)
				if lines > *limitValues.MaxClassLines {
					report(
						anchor,
						"large-class",
						"This class has "+strconv.Itoa(lines)+" lines of code (limit "+strconv.Itoa(*limitValues.MaxClassLines)+", comments and blank lines excluded). Split responsibilities into smaller classes.",
						"",
					)
				}
			}
			return
		}
		if !ast.IsFunctionLike(node) || node.Body() == nil || isInjectionConstructor(node) {
			return
		}
		count := len(callerSuppliedParameters(node))
		if count > limitValues.LongParameterCount {
			report(
				architecturequalitydata.FunctionAnchor(node, tsx.Parent(node)),
				"long-parameter-list",
				"This function takes "+strconv.Itoa(count)+" parameters (limit "+strconv.Itoa(limitValues.LongParameterCount)+"). Long positional lists are easy to call in the wrong order. Group related parameters into one options object, and make the call sites name each value.",
				"",
			)
		}
	})
	return findings
}
