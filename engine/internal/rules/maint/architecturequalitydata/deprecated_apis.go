package architecturequalitydata

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A Node module member that is deprecated, and what to use instead.
type deprecatedMember struct {
	modules               []string
	member                string
	message               string
	when                  func(call *ast.Node) bool
	onFsPromises          bool
	requiresStableBinding bool
}

// Where one module is bound in a file: names for the whole module, and names for the member itself.
type moduleBindings struct {
	namespaces *jskit.Map[string, string]
	members    *jskit.Map[string, string]
}

const (
	bufferName          = "Buffer"
	importedFsPromises  = "node:fs/promises"
	bufferMessage       = "`new Buffer()` is deprecated (DEP0005) and can expose uninitialized memory depending on its argument. Use `Buffer.alloc(size)` for a zero-filled buffer or `Buffer.from(value)` to copy existing data."
	punycodeMessage     = "Built-in `node:punycode` is deprecated (DEP0040). Use a maintained userland package or appropriate WHATWG URL host conversion API."
	urlParseMessage     = "`url.parse()` is deprecated and mis-parses some hostnames, which has led to spoofing bugs. Use `new URL(input, base)` and read `hostname`, `pathname` and `searchParams` from it."
	domainModuleMessage = "Built-in `node:domain` is deprecated (DEP0032). Migrate error handling explicitly and use AsyncLocalStorage where context propagation is needed."
)

var (
	bufferModules     = []string{"buffer", "node:buffer"}
	fsModules         = []string{"fs", "node:fs"}
	fsPromisesModules = []string{"fs/promises", importedFsPromises}
	cryptoModules     = []string{"crypto", "node:crypto"}
	deprecatedModules = map[string]string{"punycode": punycodeMessage, "domain": domainModuleMessage}
)

// Node shipped rm and rmSync together. After this feature check and return,
// the recursive rmdirSync call is reached only on older runtimes.
func legacyRemoveFallback(call *ast.Node) bool {
	member, ok := coresyntaxast.MemberAccess(call.Expression())
	if !ok || member.Name != "rmdirSync" ||
		!ast.IsIdentifier(member.Receiver) || !ast.IsExpressionStatement(call.Parent) || !ast.IsBlock(call.Parent.Parent) {
		return false
	}
	statements := tsx.Statements(call.Parent.Parent)
	index := slices.Index(statements, call.Parent)
	if index <= 0 || !ast.IsIfStatement(statements[index-1]) {
		return false
	}
	guard := statements[index-1].AsIfStatement()
	if guard.ElseStatement != nil || !ast.IsBlock(guard.ThenStatement) {
		return false
	}
	namespace := member.Receiver.Text()
	check, ok := coresyntaxast.MemberAccess(guard.Expression)
	if !ok || !identifierName(check.Receiver).equals(namespace) || (check.Name != "rm" && check.Name != "rmSync") {
		return false
	}
	body := tsx.Statements(guard.ThenStatement)
	if len(body) != 2 || !ast.IsExpressionStatement(body[0]) || !ast.IsReturnStatement(body[1]) {
		return false
	}
	remove := body[0].Expression()
	if !ast.IsCallExpression(remove) {
		return false
	}
	replacement, ok := coresyntaxast.MemberAccess(remove.Expression())
	target := firstArgumentAt(tsx.Arguments(call), 0)
	return ok && replacement.Name == "rmSync" && identifierName(replacement.Receiver).equals(namespace) &&
		target != nil && ast.IsIdentifier(target) && identifierName(firstArgumentAt(tsx.Arguments(remove), 0)).equals(target.Text()) &&
		recursiveRmdir(remove)
}

func recursiveRmdir(call *ast.Node) bool {
	options := sharedmisc.UnwrapExpression(firstArgumentAt(tsx.Arguments(call), 1))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	value, unknown := coresyntaxast.EffectiveProperty(options, "recursive", nil, 0)
	return value != nil &&
		!unknown &&
		ast.IsPropertyAssignment(value) &&
		sharedmisc.UnwrapExpression(value.Initializer()).Kind == ast.KindTrueKeyword
}

// firstArgumentAt is `arguments[index]`: nil when undefined.
func firstArgumentAt(arguments []*ast.Node, index int) *ast.Node {
	if index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

var deprecatedMembers = []deprecatedMember{
	{
		modules: []string{"url", "node:url"},
		member:  "parse",
		message: urlParseMessage,
	},
	{
		modules: []string{"fs", "node:fs"},
		member:  "exists",
		message: "`fs.exists()` is deprecated because its callback has no error argument. Use `fs.existsSync(path)`, or `fs.promises.access(path)` when the check must not block.",
	},
	{
		modules:               cryptoModules,
		member:                "createCipher",
		requiresStableBinding: true,
		message:               "`crypto.createCipher()` was removed in Node.js 22 (DEP0106). Review key derivation and IV handling before migrating to `createCipheriv()`.",
	},
	{
		modules:               cryptoModules,
		member:                "createDecipher",
		requiresStableBinding: true,
		message:               "`crypto.createDecipher()` was removed in Node.js 22 (DEP0106). Preserve the existing data format and review key derivation and IV handling before migrating to `createDecipheriv()`.",
	},
	{
		modules:               slices.Concat(fsModules, fsPromisesModules),
		member:                "rmdir",
		onFsPromises:          true,
		requiresStableBinding: true,
		when:                  recursiveRmdir,
		message:               "Recursive `rmdir()` was removed in Node.js 25 (DEP0147). Use the matching `rm(..., { recursive: true })` API and choose whether missing paths should fail.",
	},
	{
		modules:               fsModules,
		member:                "rmdirSync",
		requiresStableBinding: true,
		when:                  func(call *ast.Node) bool { return recursiveRmdir(call) && !legacyRemoveFallback(call) },
		message:               "Recursive `rmdirSync()` was removed in Node.js 25 (DEP0147). Use `rmSync(..., { recursive: true })` and choose whether missing paths should fail.",
	},
}

// PhantomJS and CasperJS run their own programs, where `require('fs')` is not Node's module.
var phantomProgram = jsre.MustCompile("\\bphantom\\.exit\\s*\\(|\\brequire\\s*\\(\\s*['\"`](?:webpage|casper)['\"`]", "")

const phantomReason = "This is a PhantomJS or CasperJS program, whose modules are its own and not Node's."

// A file naming none of the deprecated APIs cannot hold a finding, so it is never walked.
const watchedNameMarks = maintanalysis.MarkBuffer | maintanalysis.MarkDeprecatedMember | maintanalysis.MarkDeprecatedModule

// stringArgument returns the text, or ok=false for undefined.
func stringArgument(call *ast.Node) (string, bool) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) {
		return arguments[0].Text(), true
	}
	return "", false
}

// requiredModule returns the module name, or ok=false for undefined.
func requiredModule(node *ast.Node) (string, bool) {
	if node == nil || !ast.IsCallExpression(node) {
		return "", false
	}
	if ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "require" {
		return stringArgument(node)
	}
	return "", false
}

func isPromisesAccess(node *ast.Node) bool {
	if node == nil {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(node)
	return ok && name == "promises"
}

// requiredNamespace returns the module name, or ok=false for undefined.
func requiredNamespace(node *ast.Node) (string, bool) {
	if isPromisesAccess(node) {
		module, found := requiredModule(node.Expression())
		if found && module != "" && slices.Contains(fsModules, module) {
			return importedFsPromises, true
		}
		return "", false
	}
	return requiredModule(node)
}

func addMemberBinding(original string, local string, module string, deprecated *deprecatedMember, bindings *moduleBindings) {
	if original == deprecated.member {
		bindings.members.Set(local, module)
	}
	if deprecated.onFsPromises && original == "promises" && slices.Contains(fsModules, module) {
		bindings.namespaces.Set(local, importedFsPromises)
	}
}

func importedBindings(declaration *ast.Node, module string, deprecated *deprecatedMember, bindings *moduleBindings) {
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil || clause.IsTypeOnly() {
		return
	}
	if clause.Name() != nil {
		bindings.namespaces.Set(clause.Name().Text(), module)
	}
	named := clause.AsImportClause().NamedBindings
	if named != nil && ast.IsNamespaceImport(named) {
		bindings.namespaces.Set(named.Name().Text(), module)
	}
	if named == nil || !ast.IsNamedImports(named) {
		return
	}
	for _, element := range named.Elements() {
		if !element.IsTypeOnly() {
			addMemberBinding(element.PropertyNameOrName().Text(), element.Name().Text(), module, deprecated, bindings)
		}
	}
}

func requiredBindings(name *ast.Node, module string, deprecated *deprecatedMember, bindings *moduleBindings) {
	if ast.IsIdentifier(name) {
		bindings.namespaces.Set(name.Text(), module)
	}
	if !ast.IsObjectBindingPattern(name) {
		return
	}
	for _, element := range name.Elements() {
		source := element.PropertyNameOrName()
		binding := element.AsBindingElement()
		if binding.DotDotDotToken == nil && binding.Initializer == nil && ast.IsIdentifier(element.Name()) && ast.IsIdentifier(source) {
			addMemberBinding(source.Text(), element.Name().Text(), module, deprecated, bindings)
		}
	}
}

type memberBindings struct {
	deprecated *deprecatedMember
	bindings   *moduleBindings
}

// What one pass learns: where each deprecated module is bound, and how often each name is declared.
type fileBindings struct {
	memberBindings    []memberBindings
	declarationCounts map[string]int
	writtenNames      map[string]bool
	namespaceWrites   []*ast.Node
}

func recordWrite(node *ast.Node, writtenNames map[string]bool, namespaceWrites *[]*ast.Node) {
	if !(ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) {
		return
	}
	target := node
	for ast.IsParenthesizedExpression(tsx.Parent(target)) {
		target = tsx.Parent(target)
	}
	if !ast.IsAssignmentTarget(target) && !ast.IsDeleteExpression(tsx.Parent(target)) {
		return
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		*namespaceWrites = append(*namespaceWrites, node.Expression())
	}
	receiver := node
	for ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver) {
		receiver = sharedmisc.UnwrapExpression(receiver.Expression())
	}
	if ast.IsIdentifier(receiver) {
		writtenNames[receiver.Text()] = true
	}
}

func usesNodeRequire(bindings *fileBindings) bool {
	_, declared := bindings.declarationCounts["require"]
	return !declared && !bindings.writtenNames["require"]
}

// The nodes that declaredIdentifier, recordWrite and the imports of a file are read from.
var bindingKinds = maintanalysis.KindsOf(
	ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration,
	ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindFunctionDeclaration,
	ast.KindFunctionExpression, ast.KindClassDeclaration, ast.KindClassExpression, ast.KindImportDeclaration,
	ast.KindIdentifier, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression,
)

func collectFileBindings(reading *maintanalysis.SourceReading) *fileBindings {
	memberBindingList := make([]memberBindings, len(deprecatedMembers))
	for index := range deprecatedMembers {
		memberBindingList[index] = memberBindings{
			deprecated: &deprecatedMembers[index],
			bindings:   &moduleBindings{namespaces: jskit.NewMap[string, string](), members: jskit.NewMap[string, string]()},
		}
	}
	declarationCounts := map[string]int{}
	writtenNames := map[string]bool{}
	namespaceWrites := []*ast.Node{}
	type requiredBinding struct {
		module  string
		binding *ast.Node
	}
	requires := []requiredBinding{}
	reading.EachNode(bindingKinds, func(node *ast.Node) {
		if declared := declaredIdentifier(node); declared != nil {
			declarationCounts[declared.Text()]++
		}
		recordWrite(node, writtenNames, &namespaceWrites)
		if ast.IsImportDeclaration(node) && ast.IsStringLiteral(node.AsImportDeclaration().ModuleSpecifier) {
			for _, entry := range memberBindingList {
				module := node.AsImportDeclaration().ModuleSpecifier.Text()
				if slices.Contains(entry.deprecated.modules, module) {
					importedBindings(node, module, entry.deprecated, entry.bindings)
				}
			}
		} else if ast.IsVariableDeclaration(node) {
			if moduleName, found := requiredNamespace(node.Initializer()); found {
				requires = append(requires, requiredBinding{module: moduleName, binding: node.Name()})
			}
		}
	})
	result := &fileBindings{
		memberBindings:    memberBindingList,
		declarationCounts: declarationCounts,
		writtenNames:      writtenNames,
		namespaceWrites:   namespaceWrites,
	}
	unshadowedRequire := usesNodeRequire(result)
	for _, required := range requires {
		for _, entry := range memberBindingList {
			if slices.Contains(entry.deprecated.modules, required.module) &&
				(!entry.deprecated.requiresStableBinding || unshadowedRequire) {
				requiredBindings(required.binding, required.module, entry.deprecated, entry.bindings)
			}
		}
	}
	return result
}

// Without a type checker a callee cannot be traced to its binding, so a name declared a second time
// anywhere (a parameter or local that shadows the import) is not trusted to mean the import.
func withoutUnprovenBindings(file *fileBindings) []memberBindings {
	result := make([]memberBindings, len(file.memberBindings))
	for index, entry := range file.memberBindings {
		trusted := func(name string) bool {
			return file.declarationCounts[name] == 1 && (!entry.deprecated.requiresStableBinding || !file.writtenNames[name])
		}
		namespaces := jskit.NewMap[string, string]()
		entry.bindings.namespaces.Each(func(name string, module string) {
			if trusted(name) {
				namespaces.Set(name, module)
			}
		})
		members := jskit.NewMap[string, string]()
		entry.bindings.members.Each(func(name string, module string) {
			if trusted(name) {
				members.Set(name, module)
			}
		})
		result[index] = memberBindings{deprecated: entry.deprecated, bindings: &moduleBindings{namespaces: namespaces, members: members}}
	}
	return result
}

func canonicalModule(module string) string {
	return strings.TrimPrefix(module, "node:")
}

func changedBuiltinModules(file *fileBindings, allowRequire bool) *jskit.Set[string] {
	if len(file.namespaceWrites) == 0 {
		return jskit.NewSet[string]()
	}
	namespaces := jskit.NewMap[string, string]()
	for _, entry := range file.memberBindings {
		if !entry.deprecated.requiresStableBinding {
			continue
		}
		entry.bindings.namespaces.Each(func(name string, module string) {
			if file.declarationCounts[name] == 1 {
				namespaces.Set(name, module)
			}
		})
	}
	// moduleOf returns the module name, or ok=false for undefined.
	moduleOf := func(expression *ast.Node) (string, bool) {
		receiver := sharedmisc.UnwrapExpression(expression)
		if ast.IsIdentifier(receiver) {
			return namespaces.Get(receiver.Text())
		}
		if isPromisesAccess(receiver) {
			base := sharedmisc.UnwrapExpression(receiver.Expression())
			var module string
			var found bool
			if ast.IsIdentifier(base) {
				module, found = namespaces.Get(base.Text())
			} else if allowRequire {
				module, found = requiredModule(base)
			}
			if found && module != "" && slices.Contains(fsModules, module) {
				return importedFsPromises, true
			}
			return "", false
		}
		if allowRequire {
			return requiredModule(receiver)
		}
		return "", false
	}
	// A write through a trusted alias changes what a later require of either spelling can see.
	changed := jskit.NewSet[string]()
	for _, receiver := range file.namespaceWrites {
		if module, found := moduleOf(receiver); found && module != "" {
			changed.Add(canonicalModule(module))
		}
	}
	return changed
}

type callBindingContext struct {
	unshadowedRequire bool
	changedModules    *jskit.Set[string]
}

func callsMember(call *ast.Node, deprecated *deprecatedMember, bindings *moduleBindings, context callBindingContext) bool {
	provenModule := func(module string, found bool) bool {
		return found && (!deprecated.requiresStableBinding || !context.changedModules.Has(canonicalModule(module)))
	}
	callee := call.Expression()
	if ast.IsIdentifier(callee) {
		return provenModule(bindings.members.Get(callee.Text()))
	}
	if ast.IsElementAccessExpression(callee) && deprecated.member != "rmdirSync" && deprecated.member != "rmdir" {
		return false
	}
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != deprecated.member {
		return false
	}
	receiver := callee.Expression()
	if ast.IsIdentifier(receiver) {
		return provenModule(bindings.namespaces.Get(receiver.Text()))
	}
	if deprecated.onFsPromises && isPromisesAccess(receiver) {
		base := receiver.Expression()
		var module string
		var found bool
		if ast.IsIdentifier(base) {
			module, found = bindings.namespaces.Get(base.Text())
		} else if context.unshadowedRequire {
			module, found = requiredModule(base)
		}
		return provenModule(module, found) && slices.Contains(fsModules, module) && provenModule(importedFsPromises, true)
	}
	var moduleName string
	var found bool
	if context.unshadowedRequire || !deprecated.requiresStableBinding {
		moduleName, found = requiredModule(receiver)
	}
	return provenModule(moduleName, found) && slices.Contains(deprecated.modules, moduleName)
}

func declaredIdentifier(node *ast.Node) *ast.Node {
	named := ast.IsImportSpecifier(node) ||
		ast.IsImportClause(node) ||
		ast.IsNamespaceImport(node) ||
		ast.IsImportEqualsDeclaration(node) ||
		ast.IsVariableDeclaration(node) ||
		ast.IsParameterDeclaration(node) ||
		ast.IsBindingElement(node) ||
		ast.IsFunctionDeclaration(node) ||
		ast.IsFunctionExpression(node) ||
		ast.IsClassDeclaration(node) ||
		ast.IsClassExpression(node)
	if named && node.Name() != nil && ast.IsIdentifier(node.Name()) {
		return node.Name()
	}
	return nil
}

// Whether a file declares `name` itself, so a use of it is not the global. Importing `Buffer` or
// `URL` from the Node module that defines it still names the same class.
func declaresName(sourceFile *ast.SourceFile, name string, definingModules []string) bool {
	declared := false
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if declared {
			return
		}
		identifier := declaredIdentifier(node)
		if identifier == nil || identifier.Text() != name {
			return
		}
		importDeclaration := tsx.FindAncestor(node, ast.IsImportDeclaration)
		fromDefiningModule := ast.IsImportSpecifier(node) && node.PropertyNameOrName().Text() == name &&
			!ast.IsTypeOnlyImportDeclaration(node) && importDeclaration != nil &&
			ast.IsStringLiteral(importDeclaration.AsImportDeclaration().ModuleSpecifier) &&
			slices.Contains(definingModules, importDeclaration.AsImportDeclaration().ModuleSpecifier.Text())
		if !fromDefiningModule {
			declared = true
		}
	})
	return declared
}

// BufferShadowed keeps the detector and rewriter on the same binding. The module
// also exports unrelated functions that a named import may alias to Buffer.
func BufferShadowed(source *ast.SourceFile) bool {
	return strings.Contains(source.Text(), bufferName) && declaresName(source, bufferName, bufferModules)
}

func isBufferConstruction(node *ast.Node) bool {
	return (ast.IsNewExpression(node) || ast.IsCallExpression(node)) &&
		ast.IsIdentifier(node.Expression()) &&
		node.Expression().Text() == bufferName
}

func bufferFactory(node *ast.Node) string {
	if ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == bufferName {
		return node.Name().Text()
	}
	return ""
}

// !Buffer.alloc && Buffer(size).slice(...).length < 0 tests an old runtime's behavior.
// Follow the probe's receiver chain, never calls taking the buffer as an argument.
func isBufferAllocationProbe(node *ast.Node) bool {
	for (ast.IsPropertyAccessExpression(node.Parent) || ast.IsCallExpression(node.Parent)) && node.Parent.Expression() == node {
		node = node.Parent
	}
	if !ast.IsBinaryExpression(node.Parent) {
		return false
	}
	check := node.Parent.AsBinaryExpression()
	if check.Left != node || !(ast.IsRelationalOperator(check.OperatorToken.Kind) || ast.IsEqualityOperator(check.OperatorToken.Kind)) {
		return false
	}
	guard := node.Parent.Parent
	if !ast.IsBinaryExpression(guard) {
		return false
	}
	condition := guard.AsBinaryExpression()
	if condition.OperatorToken.Kind != ast.KindAmpersandAmpersandToken || condition.Right != node.Parent || !ast.IsPrefixUnaryExpression(condition.Left) {
		return false
	}
	test := condition.Left.AsPrefixUnaryExpression()
	return test.Operator == ast.KindExclamationToken && bufferFactory(test.Operand) == "alloc"
}

// A replacement API cannot be used inside the fallback selected when it is absent.
func isLegacyBufferFallback(node *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) == 0 {
		return false
	}
	if len(args) == 1 && ast.IsNumericLiteral(args[0]) {
		return isBufferAllocationProbe(node)
	}
	if !ast.IsIdentifier(args[0]) {
		return false
	}
	owner := enclosingFunction(node)
	if owner == nil || !(ast.IsFunctionExpression(owner) || ast.IsArrowFunction(owner)) {
		return false
	}
	parameters := tsx.Parameters(owner)
	if len(parameters) == 0 || !identifierName(parameters[0]).equals(args[0].Text()) {
		return false
	}
	for ast.IsParenthesizedExpression(owner.Parent) {
		owner = owner.Parent
	}
	if !ast.IsBinaryExpression(owner.Parent) {
		return false
	}
	fallback := owner.Parent.AsBinaryExpression()
	if fallback.OperatorToken.Kind != ast.KindBarBarToken || fallback.Right != owner {
		return false
	}
	factory := bufferFactory(fallback.Left)
	return factory == "from" || (factory == "alloc" && len(args) == 1)
}

func deprecatedApisFindingAt(sourceFile *ast.SourceFile, file string, node *ast.Node, message string) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return rule.NewFinding(file, line+1, character+1, "deprecated-node-api", message)
}

func onlyTypeBindings(elements []*ast.Node) bool {
	if len(elements) == 0 {
		return false
	}
	for _, element := range elements {
		if !element.IsTypeOnly() {
			return false
		}
	}
	return true
}

// runtimeModuleName returns the module name, or ok=false for undefined.
func runtimeModuleName(node *ast.Node, unshadowedRequire bool) (string, bool) {
	if ast.IsImportDeclaration(node) {
		declaration := node.AsImportDeclaration()
		clause := declaration.ImportClause
		var named *ast.Node
		if clause != nil {
			named = clause.AsImportClause().NamedBindings
		}
		if (clause != nil && clause.IsTypeOnly()) ||
			((clause == nil || clause.Name() == nil) && named != nil && ast.IsNamedImports(named) && onlyTypeBindings(named.Elements())) {
			return "", false
		}
		if ast.IsStringLiteral(declaration.ModuleSpecifier) {
			return declaration.ModuleSpecifier.Text(), true
		}
	}
	if ast.IsExportDeclaration(node) {
		declaration := node.AsExportDeclaration()
		named := declaration.ExportClause
		if declaration.IsTypeOnly || (named != nil && ast.IsNamedExports(named) && onlyTypeBindings(named.Elements())) {
			return "", false
		}
		if declaration.ModuleSpecifier != nil && ast.IsStringLiteral(declaration.ModuleSpecifier) {
			return declaration.ModuleSpecifier.Text(), true
		}
	}
	if !ast.IsCallExpression(node) {
		return "", false
	}
	if node.Expression().Kind == ast.KindImportKeyword {
		module := firstArgumentAt(tsx.Arguments(node), 0)
		if module != nil && ast.IsStringLiteralLike(module) {
			return module.Text(), true
		}
	}
	if unshadowedRequire {
		return requiredModule(node)
	}
	return "", false
}

func CheckDeprecatedApis(sourceFile *ast.SourceFile, file string) []*rule.Finding {
	return CheckDeprecatedApisIn(maintanalysis.ReadSource(sourceFile), file, analysis.GeneratedSource(sourceFile, file))
}

// The nodes that name a module at runtime or make a buffer.
var deprecatedUseKinds = maintanalysis.KindsOf(ast.KindCallExpression, ast.KindNewExpression, ast.KindImportDeclaration, ast.KindExportDeclaration)

// CheckDeprecatedApisIn is CheckDeprecatedApis for a caller that already knows analysis.GeneratedSource of the file.
func CheckDeprecatedApisIn(reading *maintanalysis.SourceReading, file string, generated bool) []*rule.Finding {
	sourceFile := reading.Source
	if generated || sharedmisc.IsVendoredMinified(file) {
		return []*rule.Finding{}
	}
	if !reading.Mentions(watchedNameMarks) {
		return []*rule.Finding{}
	}
	bufferShadowed := reading.Mentions(maintanalysis.MarkBuffer) && BufferShadowed(sourceFile)
	bindings := collectFileBindings(reading)
	memberBindingList := withoutUnprovenBindings(bindings)
	unshadowedRequire := usesNodeRequire(bindings)
	context := callBindingContext{unshadowedRequire: unshadowedRequire, changedModules: changedBuiltinModules(bindings, unshadowedRequire)}
	findings := []*rule.Finding{}
	reading.EachNode(deprecatedUseKinds, func(node *ast.Node) {
		if !bufferShadowed && isBufferConstruction(node) && !isLegacyBufferFallback(node) && !inMissingFactoryBranch(node) {
			findings = append(findings, deprecatedApisFindingAt(sourceFile, file, node, bufferMessage))
		}
		if module, found := runtimeModuleName(node, unshadowedRequire); found && module != "" {
			if moduleMessage, deprecatedModule := deprecatedModules[canonicalModule(module)]; deprecatedModule {
				findings = append(findings, deprecatedApisFindingAt(sourceFile, file, node, moduleMessage))
			}
		}
		if !ast.IsCallExpression(node) {
			return
		}
		for _, entry := range memberBindingList {
			if callsMember(node, entry.deprecated, entry.bindings, context) && (entry.deprecated.when == nil || entry.deprecated.when(node)) {
				finding := deprecatedApisFindingAt(sourceFile, file, node, entry.deprecated.message)
				if entry.deprecated.member == "parse" && browserURLImport(sourceFile, node, bindings) {
					finding.Set("contextualReason", "This UI function reads window.location. A browser bundle may resolve the bare url import to a shim.").
						Set("message", "Check which module provides url.parse() in this browser bundle. The Node deprecation applies only to the built-in implementation.")
				}
				findings = append(findings, finding)
			}
		}
	})
	if len(findings) > 0 && phantomProgram.Test(sourceFile.Text()) {
		for _, finding := range findings {
			finding.Set("contextualReason", phantomReason)
		}
	}
	return findings
}
