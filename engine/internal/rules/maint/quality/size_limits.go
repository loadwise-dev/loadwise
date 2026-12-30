package quality

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	migrationsFolder     = jsre.MustCompile(`(?:^|\/)migrations\/`, "i")
	vendoredScriptFolder = jsre.MustCompile(`(?:^|\/)(?:vendors?|third[-_]party|assets\/private)\/.*\.js$`, "i")
)

// codeLines is the set of lines that hold a token, indexed by zero-based ECMAScript line.
type codeLines struct {
	lineStarts []core.TextPos
	marked     []bool
	count      int
}

// add marks the lines a token covers, from its first character to its end.
func (lines *codeLines) add(start int, end int) {
	first := scanner.ComputeLineOfPosition(lines.lineStarts, start)
	last := scanner.ComputeLineOfPosition(lines.lineStarts, end)
	for line := first; line <= last; line++ {
		lines.mark(line)
	}
}

func (lines *codeLines) mark(line int) {
	if !lines.marked[line] {
		lines.marked[line] = true
		lines.count++
	}
}

// A JSX text token includes blank lines and the indentation of the next comment.
func (lines *codeLines) addJSXText(text string, start, end int) {
	for line := scanner.ComputeLineOfPosition(lines.lineStarts, start); start < end; line++ {
		next := end
		if line+1 < len(lines.lineStarts) {
			next = min(end, int(lines.lineStarts[line+1]))
		}
		if jskit.Trim(text[start:next]) != "" {
			lines.mark(line)
		}
		start = next
	}
}

// Lines that hold at least one token, so comments and blank lines are not counted.
// root is the source file's own node in the TS default.
func linesOfCode(sourceFile *ast.SourceFile, root *ast.Node) int {
	lineStarts := sourceFile.ECMALineMap()
	codeLines := &codeLines{lineStarts: lineStarts, marked: make([]bool, len(lineStarts))}
	pending := []*ast.Node{root}
	tokenScanner := scanner.NewScanner()
	tokenScanner.SetText(sourceFile.Text())
	tokenScanner.SetLanguageVariant(sourceFile.LanguageVariant)
	// gapTokens is addSyntheticNodes of getChildren: the tokens between pos and end, which the parser keeps no node for.
	gapTokens := func(position int, end int) []tokenSpan {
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
		// The braces around a JSX comment are an empty expression, with no code of their own.
		if ast.IsJsxExpression(node) && node.Expression() == nil {
			continue
		}
		if ast.IsJsxText(node) {
			codeLines.addJSXText(sourceFile.Text(), node.Pos(), node.End())
			continue
		}
		if node.Kind <= ast.KindLastToken {
			codeLines.add(tsx.Start(sourceFile, node), node.End())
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
				codeLines.add(child.token.start, child.token.end)
			} else {
				pending = append(pending, child.node)
			}
		}
	}
	return codeLines.count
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
	if literalTable(rows, nil) {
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
		if !ast.IsFunctionDeclaration(statement) || statement.Body() == nil || !tsx.HasModifier(statement, ast.KindExportKeyword) {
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
		if !coresyntaxast.HasBitMask(declarationList.LoadFlags(), ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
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

// A spread or computed key can replace any of the fields that identify a provider.
func nestFields(object *ast.Node) map[string]*ast.Node {
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	fields := make(map[string]*ast.Node, len(object.Properties()))
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		name := property.Name()
		if !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) || fields[name.Text()] != nil {
			return nil
		}
		fields[name.Text()] = property.Initializer()
	}
	return fields
}

func isNestModuleMetadata(source *ast.SourceFile, metadata *ast.Node) bool {
	call := metadata.Parent
	if !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil ||
		!ast.IsIdentifier(call.Expression()) || !ast.IsDecorator(call.Parent) {
		return false
	}
	if arguments := tsx.Arguments(call); len(arguments) != 1 || arguments[0] != metadata {
		return false
	}
	// A nested class could see a local binding shadowing the imported decorator.
	declaration := call.Parent.Parent
	local := call.Expression().Text()
	if !ast.IsClassDeclaration(declaration) || declaration.Parent != source.AsNode() ||
		(declaration.Name() != nil && declaration.Name().Text() == local) {
		return false
	}
	return hasNamedValueImport(source, local, "@nestjs/common", "Module")
}

func hasNamedValueImport(source *ast.SourceFile, local, module, member string) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) ||
			statement.ModuleSpecifier().Text() != module {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		named := clause.AsImportClause().NamedBindings
		if named == nil || !ast.IsNamedImports(named) {
			continue
		}
		for _, item := range named.Elements() {
			if !item.IsTypeOnly() && item.Name().Text() == local && item.PropertyNameOrName().Text() == member {
				return true
			}
		}
	}
	return false
}

func isNestToken(token *ast.Node) bool {
	return token != nil && (ast.IsStringLiteral(token) || (ast.IsIdentifier(token) && token.Text() != "undefined"))
}

func plainPositionalParameter(parameter *ast.Node) bool {
	info := parameter.AsParameterDeclaration()
	return ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() != "this" &&
		info.Initializer == nil && info.DotDotDotToken == nil && tsx.QuestionToken(parameter) == nil &&
		len(parameter.Decorators()) == 0 && len(modifiersOf(parameter)) == 0
}

// A top-level initializer cannot see a nested binding shadowing the named import.
func computedCallbackContext(source *ast.SourceFile, node *ast.Node) string {
	call := node.Parent
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.QuestionDotToken() != nil {
		return ""
	}
	declaration := call.Parent
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() != call ||
		!ast.IsVariableStatement(declaration.Parent.Parent) || declaration.Parent.Parent.Parent != source.AsNode() {
		return ""
	}
	arguments := tsx.Arguments(call)
	if len(arguments) != 2 || arguments[1] != node || !ast.IsArrayLiteralExpression(arguments[0]) {
		return ""
	}
	stores, parameters := arguments[0].Elements(), tsx.Parameters(node)
	if len(stores) != len(parameters) {
		return ""
	}
	for index, store := range stores {
		if !ast.IsIdentifier(store) || store.Text() == "undefined" || !plainPositionalParameter(parameters[index]) {
			return ""
		}
	}
	if !hasNamedValueImport(source, call.Expression().Text(), "nanostores", "computed") {
		return ""
	}
	return "Nanostores computed passes one argument for each source store. Changing the callback alone would break that mapping."
}

// Nest calls a factory with one positional argument for each entry in its inject array.
func isInjectedFactory(source *ast.SourceFile, node *ast.Node) bool {
	if !(ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)) || !ast.IsPropertyAssignment(node.Parent) {
		return false
	}
	provider := node.Parent.Parent
	providers := provider.Parent
	if !ast.IsArrayLiteralExpression(providers) || !ast.IsPropertyAssignment(providers.Parent) {
		return false
	}
	fields := nestFields(provider)
	if fields["useFactory"] != node || !isNestToken(fields["provide"]) ||
		fields["useClass"] != nil || fields["useValue"] != nil || fields["useExisting"] != nil {
		return false
	}
	for _, entry := range providers.Elements() {
		if ast.IsSpreadElement(entry) || ast.IsOmittedExpression(entry) {
			return false
		}
	}
	inject := fields["inject"]
	parameters := tsx.Parameters(node)
	if inject == nil || !ast.IsArrayLiteralExpression(inject) || len(inject.Elements()) != len(parameters) {
		return false
	}
	for index, parameter := range parameters {
		if !isNestToken(inject.Elements()[index]) || !plainPositionalParameter(parameter) {
			return false
		}
	}
	metadata := providers.Parent.Parent
	return nestFields(metadata)["providers"] == providers && isNestModuleMetadata(source, metadata)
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
		if !ast.IsAccessExpression(node) || node.Expression().Kind != ast.KindThisKeyword {
			return model.WalkStepContinue
		}
		if ast.IsAssignmentTarget(node) || ast.IsDeleteExpression(node.Parent) {
			return model.WalkStepStop
		}
		name := ast.GetElementOrPropertyAccessName(node)
		if name != nil && (injected[name.Text()] || ownMethods[name.Text()]) {
			return model.WalkStepContinue
		}
		return model.WalkStepStop
	})
	if touchesOtherState {
		return ""
	}
	return "A repository that keeps no state beyond its injected clients groups independent queries over one data source. Splitting it only helps if the queries serve separate responsibilities."
}

// largeModuleContext is why a module over the limit may be long on purpose, or "".
func largeModuleContext(source *ast.SourceFile, file string, lines int, limit int) string {
	reason := migrationTableContext(source, file, lines, limit)
	if reason != "" || limit != DefaultLimits.LargeModuleLines {
		return reason
	}
	if reason := literalTableContext(source); reason != "" {
		return reason
	}
	if staticDrawingModule(source, limit) {
		return staticDrawingReason
	}
	return storyModuleContext(source, file, lines, limit)
}

// CheckSizeLimits reports large modules, large classes and long parameter lists. limits is nil for DefaultLimits;
// isGenerated is nil when the caller has not decided. It reads the file system (test-path probes), so it takes the
// leading fileSystem parameter.
func CheckSizeLimits(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, limits *model.AnalysisLimits, isGenerated *bool) []model.LocatedFinding {
	return CheckSizeLimitsIn(analysis.TestProbe{FileSystem: fileSystem}, sourceFile, file, limits, isGenerated, nil)
}

// CheckSizeLimitsIn is CheckSizeLimits that answers its test-path probe through probe.
func CheckSizeLimitsIn(probe analysis.TestProbe, sourceFile *ast.SourceFile, file string, limits *model.AnalysisLimits, isGenerated *bool, declarations []*ast.Node) []model.LocatedFinding {
	limitValues := model.AnalysisLimits{SizeLimits: DefaultLimits}
	if limits != nil {
		limitValues = *limits
	}
	if probe.Paths.Kind(probe.FileSystem, sourceFile.FileName(), file) != sharedmisc.TestPathNone {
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
			contextualReason := largeModuleContext(sourceFile, file, lines, limitValues.LargeModuleLines)
			if contextualReason == "" {
				contextualReason = packageTestScriptContext(probe.FileSystem, sourceFile.FileName())
			}
			finding := rule.EmptyFinding()
			finding.Set("file", file).Set("line", 1).Set("column", 1).Set("ruleId", "large-module")
			finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
			finding.Set("message", "This module has "+strconv.Itoa(lines)+" lines of code (limit "+strconv.Itoa(limitValues.LargeModuleLines)+", comments and blank lines excluded). A file this long mixes responsibilities and is hard to navigate. Split it by responsibility into modules that each have one reason to change, and keep the current file as the entry point that re-exports them if callers depend on it.")
			findings = append(findings, finding)
		}
	}

	checkDeclaration := func(node *ast.Node) {
		if ast.IsClassLike(node) {
			count := behaviourMembers(node)
			anchor := node
			if node.Name() != nil {
				anchor = node.Name()
			}
			if count > limitValues.LargeClassMembers {
				reason := statelessRepositoryContext(node)
				if reason == "" && limitValues.LargeClassMembers == DefaultLimits.LargeClassMembers {
					reason = simpleMembersContext(sourceFile, node, count)
				}
				report(
					anchor,
					"large-class",
					"This class has "+strconv.Itoa(count)+" methods and accessors (limit "+strconv.Itoa(limitValues.LargeClassMembers)+"). A class this wide usually owns several responsibilities. Group the methods that share state into their own classes and have this one delegate to them.",
					reason,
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
		if count > limitValues.LongParameterCount && !isInjectedFactory(sourceFile, node) {
			reason := ""
			if limitValues.LongParameterCount == DefaultLimits.LongParameterCount {
				reason = computedCallbackContext(sourceFile, node)
			}
			if reason == "" {
				reason = angularInjectionContext(node)
			}
			if reason == "" {
				reason = dictatedSignatureContext(sourceFile, node)
			}
			if reason == "" {
				reason = fixedCallbackContext(node)
			}
			report(
				architecturequalitydata.FunctionAnchor(node, tsx.Parent(node)),
				"long-parameter-list",
				"This function takes "+strconv.Itoa(count)+" parameters (limit "+strconv.Itoa(limitValues.LongParameterCount)+"). Long positional lists are easy to call in the wrong order. Group related parameters into one options object, and make the call sites name each value.",
				reason,
			)
		}
	}
	if declarations == nil {
		maintanalysis.WalkNodes(sourceFile.AsNode(), checkDeclaration)
	} else {
		for _, declaration := range declarations {
			checkDeclaration(declaration)
		}
	}
	return findings
}
