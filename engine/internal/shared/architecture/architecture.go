package architecture

import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A module specifier the walk found, with whether loading it is immediate or deferred.
type loaderReference struct {
	literal *ast.Node
	kind    model.ImportKind
	// constEnumNames is nil when the TS field is undefined; an empty non-nil slice is the TS `[]`.
	constEnumNames []string
	typesOnly      bool
}

// An import whose bindings are only loaded if one of them is read at run time.
type importRecord struct {
	literal  *ast.Node
	bindings []string
	// Local name to exported name of each named value import. Nil when the TS field is undefined.
	named map[string]string
}

type importCollections struct {
	references []loaderReference
	candidates map[string]bool
	imports    []importRecord
	kept       []keptImport
	used       map[string]bool
}

type ArchitectureFile struct {
	SourceFile      *ast.SourceFile
	File            string
	CompilerOptions *core.CompilerOptions
}

type ArchitectureInput struct {
	Files      []ArchitectureFile
	Resolve    model.SpecifierResolver
	Boundaries []model.FolderBoundary
}

func importBindings(clause *ast.Node) []string {
	if clause.IsTypeOnly() {
		return []string{}
	}
	bindings := []string{}
	if clause.Name() != nil {
		bindings = append(bindings, clause.Name().Text())
	}
	namedBindings := clause.AsImportClause().NamedBindings
	if namedBindings == nil {
		return bindings
	}
	if ast.IsNamespaceImport(namedBindings) {
		bindings = append(bindings, namedBindings.Name().Text())
	} else {
		for _, item := range namedBindings.Elements() {
			if !item.IsTypeOnly() {
				bindings = append(bindings, item.Name().Text())
			}
		}
	}
	return bindings
}

// The name a declaration statement gives, whichever kind of statement it is. Nil when the TS returns undefined.
func DeclaredName(node *ast.Node) *ast.Node {
	return node.Name()
}

// Whether `parent` declares `node` as its name or as the imported name it renames.
func namesBinding(parent *ast.Node, node *ast.Node) bool {
	return parent.Name() == node || parent.PropertyName() == node
}

func isClassBase(node *ast.Node) bool {
	return ast.IsExpressionWithTypeArguments(node) &&
		ast.IsHeritageClause(node.Parent) &&
		node.Parent.AsHeritageClause().Token == ast.KindExtendsKeyword &&
		ast.IsClassLike(node.Parent.Parent)
}

func IntroducesBinding(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return parent.Name() == node &&
		(ast.IsParameterDeclaration(parent) ||
			ast.IsBindingElement(parent) ||
			ast.IsVariableDeclaration(parent) ||
			ast.IsFunctionDeclaration(parent) ||
			ast.IsFunctionExpression(parent) ||
			ast.IsClassDeclaration(parent) ||
			ast.IsClassExpression(parent) ||
			ast.IsImportClause(parent) ||
			ast.IsImportEqualsDeclaration(parent) ||
			ast.IsImportSpecifier(parent) ||
			ast.IsNamespaceImport(parent))
}

// BindingScope returns nil when the TS returns undefined.
func BindingScope(name *ast.Node) *ast.Node {
	current := tsx.Parent(name)
	for ast.IsBindingElement(current) {
		current = current.Parent.Parent
	}
	declaration := current
	if ast.IsParameterDeclaration(declaration) {
		return declaration.Parent
	}
	if ast.IsFunctionExpression(declaration) || ast.IsClassExpression(declaration) {
		return declaration
	}
	variable := ast.IsVariableDeclaration(declaration)
	if variable && ast.IsCatchClause(declaration.Parent) {
		return declaration.Parent
	}
	blockScoped := !variable || declaration.Parent.LoadFlags()&ast.NodeFlagsBlockScoped != 0
	for scope := declaration.Parent; scope != nil; scope = scope.Parent {
		if ast.IsFunctionLike(scope) ||
			ast.IsSourceFile(scope) ||
			(blockScoped &&
				(ast.IsBlock(scope) ||
					ast.IsCaseBlock(scope) ||
					ast.IsModuleBlock(scope) ||
					ast.IsForStatement(scope) ||
					ast.IsForInStatement(scope) ||
					ast.IsForOfStatement(scope))) {
			return scope
		}
	}
	return nil
}

func isCallChain(node *ast.Node) bool {
	return ast.IsCallExpression(node) && node.LoadFlags()&ast.NodeFlagsOptionalChain != 0
}

func isElementAccessChain(node *ast.Node) bool {
	return ast.IsElementAccessExpression(node) && node.LoadFlags()&ast.NodeFlagsOptionalChain != 0
}

func conditionallyExecuted(node *ast.Node) bool {
	if ast.IsFunctionLike(node) ||
		ast.IsIfStatement(node) ||
		ast.IsSwitchStatement(node) ||
		ast.IsTryStatement(node) ||
		ast.IsConditionalExpression(node) ||
		ast.IsForStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsForOfStatement(node) ||
		ast.IsWhileStatement(node) ||
		ast.IsDoStatement(node) ||
		ast.IsPropertyDeclaration(node) ||
		isCallChain(node) ||
		isElementAccessChain(node) {
		return true
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	operator := node.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindAmpersandAmpersandToken ||
		operator == ast.KindBarBarToken ||
		operator == ast.KindQuestionQuestionToken ||
		operator == ast.KindAmpersandAmpersandEqualsToken ||
		operator == ast.KindBarBarEqualsToken ||
		operator == ast.KindQuestionQuestionEqualsToken
}

func isTypeThunk(argument *ast.Node) bool {
	return ast.IsArrowFunction(argument) || ast.IsFunctionExpression(argument)
}

func anyNode(nodes []*ast.Node, test func(node *ast.Node) bool) bool {
	for _, node := range nodes {
		if test(node) {
			return true
		}
	}
	return false
}

func anyString(values []string, test func(value string) bool) bool {
	for _, value := range values {
		if test(value) {
			return true
		}
	}
	return false
}

// A relation decorator callback and Nest's forwardRef callback both name their type lazily.
func hasLazyTypeDecorator(node *ast.Node) bool {
	return anyNode(node.Decorators(), func(decorator *ast.Node) bool {
		expression := decorator.Expression()
		return ast.IsCallExpression(expression) &&
			anyNode(tsx.Arguments(expression), func(argument *ast.Node) bool {
				return isTypeThunk(argument) || (ast.IsCallExpression(argument) && anyNode(tsx.Arguments(argument), isTypeThunk))
			})
	})
}

// Types TypeScript copies into emitted design:type / design:paramtypes metadata, which runs at
// load. A decorator that receives a type thunk, such as a TypeORM relation callback, makes that
// metadata redundant. Entries may be nil (the TS `undefined`).
func metadataTypes(node *ast.Node) []*ast.Node {
	switch node.Kind {
	case ast.KindClassDeclaration,
		ast.KindPropertyDeclaration,
		ast.KindMethodDeclaration,
		ast.KindGetAccessor,
		ast.KindSetAccessor:
	default:
		return nil
	}
	if ast.IsClassDeclaration(node) {
		if len(node.Decorators()) == 0 {
			return []*ast.Node{}
		}
		var constructor *ast.Node
		for _, member := range node.Members() {
			if ast.IsConstructorDeclaration(member) {
				constructor = member
				break
			}
		}
		if constructor == nil {
			return []*ast.Node{}
		}
		types := []*ast.Node{}
		for _, parameter := range tsx.Parameters(constructor) {
			if !hasLazyTypeDecorator(parameter) {
				types = append(types, tsx.DeclaredType(parameter))
			}
		}
		return types
	}
	if len(node.Decorators()) == 0 || hasLazyTypeDecorator(node) {
		return []*ast.Node{}
	}
	if ast.IsMethodDeclaration(node) || ast.IsSetAccessorDeclaration(node) {
		types := []*ast.Node{tsx.DeclaredType(node)}
		for _, parameter := range tsx.Parameters(node) {
			types = append(types, tsx.DeclaredType(parameter))
		}
		return types
	}
	return []*ast.Node{tsx.DeclaredType(node)}
}

// `(() => { ... })()` and `(function () { ... })()` run their body while the enclosing code runs. An
// async or generator body may pause before reading anything, so only plain functions count.
func immediatelyInvoked(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	if node.BodyData().AsteriskToken != nil || tsx.HasModifier(node, ast.KindAsyncKeyword) {
		return false
	}
	callee := node
	for ast.IsParenthesizedExpression(tsx.Parent(callee)) {
		callee = tsx.Parent(callee)
	}
	parent := tsx.Parent(callee)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == callee && parent.AsCallExpression().QuestionDotToken == nil
}

// Whether a statement may leave its block through `return`, `throw`, `break` or `continue`. Only
// statements can do that, so expressions, functions and classes are not searched. An unlabeled
// `break` inside a nested loop or switch, `continue` inside a nested loop, and a `throw` inside a
// nested `try` with a `catch` stay in the block.
func mayExitEarly(node *ast.Node, breakable bool, loop bool, caught bool) bool {
	if ast.IsReturnStatement(node) {
		return true
	}
	if ast.IsThrowStatement(node) {
		return !caught
	}
	if ast.IsBreakStatement(node) {
		return !breakable || node.AsBreakStatement().Label != nil
	}
	if ast.IsContinueStatement(node) {
		return !loop || node.AsContinueStatement().Label != nil
	}
	if ast.IsExpression(node) || ast.IsFunctionLike(node) || ast.IsClassLike(node) {
		return false
	}
	nestedLoop := loop || ast.IsIterationStatement(node, false)
	nestedBreakable := breakable || nestedLoop || ast.IsSwitchStatement(node)
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		childCaught := caught || (ast.IsTryStatement(node) && child == node.AsTryStatement().TryBlock && node.AsTryStatement().CatchClause != nil)
		return mayExitEarly(child, nestedBreakable, nestedLoop, childCaught)
	})
}

// Where the first statement of a block that may exit early ends. Statements after it may never run,
// as in `(() => { if (!enabled) return; require('./b'); })()`.
func earlyExitEnd(node *ast.Node) int {
	if !ast.IsBlock(node) {
		return math.MaxInt
	}
	for _, statement := range node.Statements() {
		if mayExitEarly(statement, false, false, false) {
			return statement.End()
		}
	}
	return math.MaxInt
}

func alwaysEvaluatedChild(node *ast.Node, child *ast.Node) bool {
	// A try block and its finally block always start; only the catch clause is conditional.
	if ast.IsTryStatement(node) {
		tryStatement := node.AsTryStatement()
		return child == tryStatement.TryBlock || child == tryStatement.FinallyBlock
	}
	if ast.IsDoStatement(node) {
		return child == node.Statement()
	}
	if ast.IsIfStatement(node) ||
		ast.IsSwitchStatement(node) ||
		ast.IsWhileStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsForOfStatement(node) ||
		isCallChain(node) ||
		isElementAccessChain(node) {
		return child == tsx.Unreparse(node.Expression())
	}
	if ast.IsPropertyDeclaration(node) {
		return child != tsx.Unreparse(node.Initializer()) || tsx.HasModifier(node, ast.KindStaticKeyword)
	}
	if ast.IsFunctionLike(node) {
		return ast.IsDecorator(child) || ast.IsComputedPropertyName(child) || (immediatelyInvoked(node) && child == node.Body())
	}
	if ast.IsForStatement(node) {
		forStatement := node.AsForStatement()
		return child == forStatement.Initializer || child == forStatement.Condition
	}
	if ast.IsConditionalExpression(node) {
		return child == tsx.Unreparse(node.AsConditionalExpression().Condition)
	}
	return ast.IsBinaryExpression(node) && child == tsx.Unreparse(node.AsBinaryExpression().Left)
}

func collectReexport(statement *ast.Node, preserveImports bool, references *[]loaderReference, used map[string]bool) {
	declaration := statement.AsExportDeclaration()
	clause := declaration.ExportClause
	if declaration.ModuleSpecifier != nil && ast.IsStringLiteralLike(declaration.ModuleSpecifier) {
		exportsValues := clause == nil || !ast.IsNamedExports(clause) ||
			anyNode(clause.Elements(), func(item *ast.Node) bool { return !item.IsTypeOnly() })
		if preserveImports || exportsValues {
			*references = append(*references, loaderReference{
				literal: declaration.ModuleSpecifier, kind: model.ImportKindEager,
				typesOnly: !exportsValues && len(clause.Elements()) > 0,
			})
		}
	} else if clause != nil && ast.IsNamedExports(clause) {
		for _, item := range clause.Elements() {
			if !item.IsTypeOnly() {
				used[item.PropertyNameOrName().Text()] = true
			}
		}
	}
}

func collectImportDeclarations(sourceFile *ast.SourceFile, preserveImports bool, collections *importCollections) {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteralLike(statement.ModuleSpecifier()) {
			importClause := statement.ImportClause()
			if importClause != nil && importClause.IsTypeOnly() {
				continue
			}
			if preserveImports && importClause != nil && !scriptFileName.MatchString(sourceFile.FileName()) {
				collections.addKeptImport(statement)
				continue
			}
			if preserveImports || importClause == nil {
				collections.references = append(collections.references, loaderReference{literal: statement.ModuleSpecifier(), kind: model.ImportKindEager})
				continue
			}
			bindings := importBindings(importClause)
			for _, binding := range bindings {
				collections.candidates[binding] = true
			}
			collections.imports = append(collections.imports, importRecord{literal: statement.ModuleSpecifier(), bindings: bindings, named: namedImports(importClause)})
		} else if ast.IsImportEqualsDeclaration(statement) &&
			!statement.IsTypeOnly() &&
			ast.IsExternalModuleReference(statement.AsImportEqualsDeclaration().ModuleReference) &&
			statement.AsImportEqualsDeclaration().ModuleReference.Expression() != nil &&
			ast.IsStringLiteralLike(statement.AsImportEqualsDeclaration().ModuleReference.Expression()) {
			literal := statement.AsImportEqualsDeclaration().ModuleReference.Expression()
			if preserveImports || astkit.HasExportModifier(statement) {
				collections.references = append(collections.references, loaderReference{literal: literal, kind: model.ImportKindEager})
			} else {
				collections.candidates[statement.Name().Text()] = true
				collections.imports = append(collections.imports, importRecord{literal: literal, bindings: []string{statement.Name().Text()}})
			}
		} else if ast.IsExportDeclaration(statement) && !statement.IsTypeOnly() {
			collectReexport(statement, preserveImports, &collections.references, collections.used)
		}
	}
}

// Local name → exported name of each named value import, the only form a const enum can be imported
// in.
func namedImports(clause *ast.Node) map[string]string {
	named := map[string]string{}
	bindings := clause.AsImportClause().NamedBindings
	if bindings != nil && ast.IsNamedImports(bindings) {
		for _, item := range bindings.Elements() {
			if !item.IsTypeOnly() {
				named[item.Name().Text()] = item.PropertyNameOrName().Text()
			}
		}
	}
	return named
}

// `Name.Member` or `Name['member']`: the only value reads TypeScript inlines for a const enum.
func memberRead(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsPropertyAccessExpression(parent) {
		return tsx.Unreparse(parent.Expression()) == node
	}
	return ast.IsElementAccessExpression(parent) &&
		tsx.Unreparse(parent.Expression()) == node &&
		ast.IsStringLiteralLike(parent.AsElementAccessExpression().ArgumentExpression)
}

// The exported names an import reads only as `Name.Member`. When each is a const enum of the
// target, tsc inlines the members and drops the import, unless the compiler options keep value
// imports or compile files one at a time. ok=false is the TS `undefined`.
// maintinputs sets isolatedModules for preserveValueImports, an option typescript-go no longer declares.
func constEnumCandidates(item importRecord, read func(binding string) bool, nonMemberReads map[string]bool, compilerOptions *core.CompilerOptions) ([]string, bool) {
	if item.named == nil || compilerOptions.IsolatedModules == core.TSTrue {
		return nil, false
	}
	names := []string{}
	for _, binding := range item.bindings {
		if !read(binding) {
			continue
		}
		exported, found := item.named[binding]
		if nonMemberReads[binding] || !found {
			return nil, false
		}
		names = append(names, exported)
	}
	return names, true
}

func collectLoaderCall(node *ast.Node, deferred bool, references *[]loaderReference, requires *[]loaderReference) {
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 || !ast.IsStringLiteralLike(arguments[0]) {
		return
	}
	literal := arguments[0]
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	if callee.Kind == ast.KindImportKeyword {
		*references = append(*references, loaderReference{literal: literal, kind: model.ImportKindDeferred})
	} else if ast.IsIdentifier(callee) &&
		callee.Text() == "require" &&
		len(arguments) == 1 &&
		node.AsCallExpression().QuestionDotToken == nil {
		kind := model.ImportKindEager
		if deferred {
			kind = model.ImportKindDeferred
		}
		*requires = append(*requires, loaderReference{literal: literal, kind: kind})
	}
}

// Go's regexp is enough here: the pattern has no \s \d \w \b or unescaped dot, only an escaped literal dot.
var scriptFileName = regexp.MustCompile(`(?i)\.[cm]?jsx?$`)

func PreservesImportDeclarations(sourceFile *ast.SourceFile, compilerOptions *core.CompilerOptions) bool {
	return scriptFileName.MatchString(sourceFile.FileName()) || compilerOptions.VerbatimModuleSyntax == core.TSTrue
}

type nameUse struct {
	name     string
	node     *ast.Node
	deferred bool
}

// declaredImportNames lists the names an import declaration or `import x =` binds; an entry is nil where the clause
// has no default name.
func declaredImportNames(node *ast.Node) []*ast.Node {
	if ast.IsImportEqualsDeclaration(node) {
		return []*ast.Node{node.Name()}
	}
	var names []*ast.Node
	clause := node.ImportClause()
	var bindings *ast.Node
	if clause != nil {
		bindings = clause.AsImportClause().NamedBindings
		names = append(names, clause.Name())
	}
	if bindings != nil && ast.IsNamespaceImport(bindings) {
		names = append(names, bindings.Name())
	}
	if bindings != nil && ast.IsNamedImports(bindings) {
		for _, item := range bindings.Elements() {
			names = append(names, item.Name())
		}
	}
	return names
}

// CollectEdges: a nil compilerOptions is the TS default {}.
func CollectEdges(sourceFile *ast.SourceFile, file string, resolve model.SpecifierResolver, compilerOptions *core.CompilerOptions) []model.ModuleEdge {
	if compilerOptions == nil {
		compilerOptions = &core.CompilerOptions{}
	}
	if sourceFile.IsDeclarationFile {
		return []model.ModuleEdge{}
	}
	preserveImports := PreservesImportDeclarations(sourceFile, compilerOptions)
	var elementFactories *jskit.Set[string]
	var fragmentFactories *jskit.Set[string]
	collections := &importCollections{candidates: map[string]bool{}, used: map[string]bool{}}
	uses := []nameUse{}
	deferredUsed := map[string]bool{}
	metadataUsed := map[string]bool{}
	requires := []loaderReference{}
	shadowScopes := map[string]map[*ast.Node]bool{}
	addShadow := func(name string, scope *ast.Node) {
		scopes := shadowScopes[name]
		if scopes == nil {
			scopes = map[*ast.Node]bool{}
			shadowScopes[name] = scopes
		}
		scopes[scope] = true
	}
	shadowed := func(name string, node *ast.Node) bool {
		scopes := shadowScopes[name]
		if scopes != nil {
			for scope := node; scope != nil; scope = scope.Parent {
				if scopes[scope] {
					return true
				}
			}
		}
		return false
	}
	collectImportDeclarations(sourceFile, preserveImports, collections)
	// Programs run on parallel goroutines here, so each walk owns its buffer.
	var childBuffer []*ast.Node
	candidates := collections.candidates
	used := collections.used

	// Parallel slices stand for the TS's parallel arrays that never shrink.
	stackNodes := []*ast.Node{}
	stackDeferred := []bool{}
	pushNode := func(node *ast.Node, deferred bool) {
		stackNodes = append(stackNodes, node)
		stackDeferred = append(stackDeferred, deferred)
	}
	// Handles one node and queues its children with their deferred flags. The explicit stack below
	// keeps long operator chains off the call stack.
	// loadwise-reviewed high-branch-complexity -- ordered early-return dispatch over node kinds; each guard consumes one kind and the order decides which rule wins, so splitting would scatter that ordering
	visit := func(node *ast.Node, deferred bool) {
		if ast.IsIdentifier(node) {
			text := node.Text()
			if (text == "require" || candidates[text]) && IntroducesBinding(node) {
				if text == "require" && maintanalysis.IsFileRequireBinding(node) {
					return
				}
				addShadow(text, BindingScope(node))
				return
			}
			parent := tsx.Parent(node)
			if candidates[text] && (!namesBinding(parent, node) || ast.IsShorthandPropertyAssignment(parent)) {
				uses = append(uses, nameUse{name: text, node: node, deferred: deferred})
			}
			return
		}
		if ast.IsImportDeclaration(node) || ast.IsImportEqualsDeclaration(node) {
			if anyNode(declaredImportNames(node), func(name *ast.Node) bool { return name != nil && name.Text() == "require" }) {
				addShadow("require", sourceFile.AsNode())
			}
			if preserveImports {
				collections.readAliasedNamespace(node)
			}
			return
		}
		if ast.IsExportDeclaration(node) {
			return
		}
		// Other tools than the compiler read the types of decorated members too, and need the imports kept for that.
		if preserveImports || compilerOptions.EmitDecoratorMetadata == core.TSTrue {
			target := metadataUsed
			if deferred {
				target = deferredUsed
			}
			collectDecoratorMetadataUses(node, target)
		}
		if isClassBase(node) {
			pushNode(tsx.Unreparse(node.Expression()), deferred)
			return
		}
		if ast.IsTypeNode(node) ||
			ast.IsInterfaceDeclaration(node) ||
			ast.IsTypeAliasDeclaration(node) ||
			(ast.IsModuleDeclaration(node) && ast.IsStringLiteral(node.Name())) ||
			tsx.HasModifier(node, ast.KindDeclareKeyword) {
			return
		}
		if ast.IsCallExpression(node) {
			collectLoaderCall(node, deferred, &collections.references, &requires)
		}
		if ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node) || ast.IsJsxFragment(node) {
			var factories *jskit.Set[string]
			if ast.IsJsxFragment(node) {
				if fragmentFactories == nil {
					fragmentFactories = maintanalysis.JsxFactoryNames(sourceFile, compilerOptions, true)
				}
				factories = fragmentFactories
			} else {
				if elementFactories == nil {
					elementFactories = maintanalysis.JsxFactoryNames(sourceFile, compilerOptions, false)
				}
				factories = elementFactories
			}
			for _, name := range factories.Values() {
				if candidates[name] {
					uses = append(uses, nameUse{name: name, node: node, deferred: deferred})
				}
			}
		}
		conditional := !deferred && conditionallyExecuted(node)
		exitEnd := math.MaxInt
		if !deferred {
			exitEnd = earlyExitEnd(node)
		}
		childBuffer = maintanalysis.BufferChildren(childBuffer, node)
		for index := len(childBuffer) - 1; index >= 0; index-- {
			child := childBuffer[index]
			// No other token has children or names a binding.
			if child.Kind <= ast.KindLastToken && !ast.IsIdentifier(child) {
				continue
			}
			pushNode(child, deferred || child.Pos() >= exitEnd || (conditional && !alwaysEvaluatedChild(node, child)))
			// Decorators run when the class is defined, even for members whose bodies run later.
			if conditional && ast.IsParameterDeclaration(child) {
				for _, decorator := range child.Decorators() {
					pushNode(decorator, false)
				}
			}
		}
	}
	text := sourceFile.Text()
	if len(candidates) > 0 || strings.Contains(text, "require") || strings.Contains(text, "import") {
		pushNode(sourceFile.AsNode(), false)
		for len(stackNodes) > 0 {
			top := len(stackNodes) - 1
			node, deferred := stackNodes[top], stackDeferred[top]
			stackNodes, stackDeferred = stackNodes[:top], stackDeferred[:top]
			visit(node, deferred)
		}
	}
	uses = slices.DeleteFunc(uses, func(use nameUse) bool { return shadowed(use.name, use.node) })
	nonMemberReads := map[string]bool{}
	for _, use := range uses {
		if use.deferred {
			deferredUsed[use.name] = true
		} else {
			used[use.name] = true
		}
		if ast.IsIdentifier(use.node) && !memberRead(use.node) {
			nonMemberReads[use.name] = true
		}
	}
	read := func(binding string) bool {
		return used[binding] || deferredUsed[binding] || metadataUsed[binding]
	}
	collections.markTypesOnly(read)
	// A binding read only inside function bodies (for example a TypeORM entity callback) is not
	// evaluated while the module loads, so it cannot close a load-time cycle.
	for _, item := range collections.imports {
		var kind model.ImportKind
		if anyString(item.bindings, func(binding string) bool { return used[binding] || metadataUsed[binding] }) {
			kind = model.ImportKindEager
		} else if anyString(item.bindings, func(binding string) bool { return deferredUsed[binding] }) {
			kind = model.ImportKindDeferred
		} else {
			continue
		}
		reference := loaderReference{literal: item.literal, kind: kind}
		if constEnumNames, ok := constEnumCandidates(item, read, nonMemberReads, compilerOptions); ok {
			reference.constEnumNames = constEnumNames
		}
		collections.references = append(collections.references, reference)
	}
	for _, item := range requires {
		if !shadowed("require", item.literal) {
			collections.references = append(collections.references, item)
		}
	}
	return resolveEdges(sourceFile, file, resolve, collections.references)
}

func resolveEdges(sourceFile *ast.SourceFile, file string, resolve model.SpecifierResolver, references []loaderReference) []model.ModuleEdge {
	edges := []model.ModuleEdge{}
	forwardReferences := nestForwardReferences(sourceFile, resolve)
	for _, reference := range references {
		target, resolved := resolve(reference.literal.Text(), sourceFile.FileName(), reference.literal, nil)
		if !resolved || target == "" || target == file && namesPackage(sourceFile, reference.literal) {
			continue
		}
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, reference.literal))
		edge := model.ModuleEdge{From: file, To: target, Line: line + 1, Column: character + 1, Kind: reference.kind, TypesOnly: reference.typesOnly}
		if reference.constEnumNames != nil {
			edge.ConstEnumNames = reference.constEnumNames
		}
		// Nest forwardRef cycles stay reported, with their contextual reason, rather than disappearing.
		if forwardReferences != nil && forwardReferences[reference.literal] {
			edge.NestForwardRef = true
			edge.Kind = model.ImportKindEager
		}
		edges = append(edges, edge)
	}
	return edges
}

func collectDecoratorMetadataUses(node *ast.Node, metadataUsed map[string]bool) {
	for _, typeNode := range metadataTypes(node) {
		var name *ast.Node
		if typeNode != nil && ast.IsTypeReferenceNode(typeNode) {
			name = typeNode.AsTypeReferenceNode().TypeName
		}
		for name != nil && ast.IsQualifiedName(name) {
			name = name.AsQualifiedName().Left
		}
		if name != nil {
			metadataUsed[name.Text()] = true
		}
	}
}

var constEnumModifiers = map[ast.Kind]bool{
	ast.KindConstKeyword:   true,
	ast.KindExportKeyword:  true,
	ast.KindDeclareKeyword: true,
}

// Top-level names a statement gives a runtime value (or an alias that may hold one).
func valueNames(statement *ast.Node) []string {
	if ast.IsVariableStatement(statement) {
		names := []string{}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) {
				names = append(names, declaration.Name().Text())
			}
		}
		return names
	}
	if ast.IsImportDeclaration(statement) {
		clause := statement.ImportClause()
		if clause == nil {
			return []string{}
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil {
			if clause.Name() != nil {
				return []string{clause.Name().Text()}
			}
			return []string{}
		}
		var names []*ast.Node
		if ast.IsNamespaceImport(bindings) {
			names = []*ast.Node{bindings.Name()}
		} else {
			for _, item := range bindings.Elements() {
				names = append(names, item.Name())
			}
		}
		texts := []string{}
		for _, name := range append([]*ast.Node{clause.Name()}, names...) {
			if name != nil {
				texts = append(texts, name.Text())
			}
		}
		return texts
	}
	if ast.IsInterfaceDeclaration(statement) || ast.IsTypeAliasDeclaration(statement) {
		return []string{}
	}
	name := DeclaredName(statement)
	if name != nil && ast.IsIdentifier(name) {
		return []string{name.Text()}
	}
	return []string{}
}

func recordNamedExports(statement *ast.Node, exported *jskit.Map[string, string]) {
	declaration := statement.AsExportDeclaration()
	clause := declaration.ExportClause
	if declaration.ModuleSpecifier != nil || declaration.IsTypeOnly || clause == nil || !ast.IsNamedExports(clause) {
		return
	}
	for _, item := range clause.Elements() {
		exported.Set(item.Name().Text(), item.PropertyNameOrName().Text())
	}
}

// Names the module exports that are declared only as const enums, so no runtime value backs them. A
// name that also merges with a namespace, function, class or variable, or that a re-export
// forwards, does not count.
func ExportedConstEnums(sourceFile *ast.SourceFile) []string {
	constEnums := map[string]bool{}
	values := map[string]bool{}
	exported := jskit.NewMap[string, string]()
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsEnumDeclaration(statement) && tsx.HasModifier(statement, ast.KindConstKeyword) {
			name := statement.Name().Text()
			if hasOtherModifier(statement) {
				values[name] = true
			}
			constEnums[name] = true
			if tsx.HasModifier(statement, ast.KindExportKeyword) {
				exported.Set(name, name)
			}
		} else if ast.IsExportDeclaration(statement) {
			recordNamedExports(statement, exported)
		} else {
			for _, name := range valueNames(statement) {
				values[name] = true
			}
		}
	}
	names := []string{}
	exported.Each(func(name string, local string) {
		if constEnums[local] && !values[local] {
			names = append(names, name)
		}
	})
	return names
}

// `ts.getModifiers(statement)?.some((modifier) => !constEnumModifiers.has(modifier.kind))`: decorators are not modifiers.
func hasOtherModifier(statement *ast.Node) bool {
	modifiers := statement.Modifiers()
	return modifiers != nil && anyNode(modifiers.Nodes, func(modifier *ast.Node) bool {
		return !ast.IsDecorator(modifier) && !constEnumModifiers[modifier.Kind]
	})
}

func AnalyzeArchitecture(input ArchitectureInput) []model.LocatedFinding {
	names := []string{}
	edges := []model.ModuleEdge{}
	constEnums := jskit.NewMap[string, []string]()
	for _, entry := range input.Files {
		names = append(names, entry.File)
		constEnums.Set(entry.File, ExportedConstEnums(entry.SourceFile))
		edges = append(edges, CollectEdges(entry.SourceFile, entry.File, input.Resolve, entry.CompilerOptions)...)
	}
	return analysis.CheckGraph(analysis.GraphInput{Files: names, Edges: edges, Boundaries: input.Boundaries, ConstEnums: constEnums})
}
