// Port of lib/reliability/parse-failure-paths.ts.
// Resolve filesystem imports, reads, path identities and callers for the parse-failure rule.
package coreboundary

import (
	"regexp"
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type ModuleExport struct {
	Module string
	Name   string
}

type NamedFunctionResult struct {
	Name        *ast.Node
	Declaration *ast.Node
}

// MemberOfResult is the object memberOf returns.
type MemberOfResult struct {
	Container *ast.Node
	Name      string
	Member    *ast.Node
}

const MaxDepth = 4
const MaxCallerDepth = 2

var fsModules = map[string]bool{"fs": true, "fs-extra": true, "graceful-fs": true}

// The parser exports by module; only looked up by module name, never iterated.
var parsers = map[string][]string{
	"yaml":        {"parse"},
	"js-yaml":     {"load", "safeLoad"},
	"json5":       {"parse"},
	"toml":        {"parse"},
	"@iarna/toml": {"parse"},
	"smol-toml":   {"parse"},
}

// fsExtraRead is `/^read(?:Json|JSON)(?:Sync)?$/`; Go's regexp is exact here, the pattern has no class, assertion or dot.
var fsExtraRead = regexp.MustCompile(`^read(?:Json|JSON)(?:Sync)?$`)

// parameterWritesByChecker is the WeakMap of assignedParameters, keyed by the checker and the file; the parameters
// are a pure function of both. It lives with the checker's program, so the checker is not kept after it.
var parameterWritesByChecker = rule.NewKey[map[*ast.SourceFile]map[*ast.Node]bool]("coreboundary.parameterWrites")

// Outermost ports outermost.
func Outermost(node *ast.Node) *ast.Node {
	inner := sharedmisc.UnwrapExpression(node)
	current := node
	for tsx.Parent(current) != nil && sharedmisc.UnwrapExpression(tsx.Parent(current)) == inner {
		current = tsx.Parent(current)
	}
	return current
}

func idOf(node *ast.Node, scan *model.Scan) int {
	id, known := scan.Ids.Get(node)
	if !known {
		id = scan.Ids.Len()
		scan.Ids.Set(node, id)
	}
	return id
}

// IsFunctionNode ports isFunctionNode.
func IsFunctionNode(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindFunctionDeclaration, ast.KindFunctionExpression, ast.KindArrowFunction, ast.KindMethodDeclaration,
		ast.KindGetAccessor, ast.KindSetAccessor, ast.KindConstructor:
		return node.Body() != nil
	}
	return false
}

func isImmediatelyInvoked(fn *ast.Node) bool {
	if !ast.IsFunctionExpression(fn) && !ast.IsArrowFunction(fn) {
		return false
	}
	outer := Outermost(fn)
	return ast.IsCallExpression(tsx.Parent(outer)) && expressionOf(tsx.Parent(outer)) == outer
}

// The function whose body runs `node` when it runs; nil at module level.
// ExecutedOwner ports executedOwner; nil when undefined.
func ExecutedOwner(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if IsFunctionNode(current) && !isImmediatelyInvoked(current) {
			return current
		}
	}
	return nil
}

// EnclosingFunctions ports enclosingFunctions.
func EnclosingFunctions(node *ast.Node) []*ast.Node {
	found := []*ast.Node{}
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if IsFunctionNode(current) {
			found = append(found, current)
		}
	}
	return found
}

func aliasesDefaultFsPromises(identifier *ast.Node, typeChecker *checker.Checker) bool {
	alias := firstDeclaration(typeChecker.GetSymbolAtLocation(identifier))
	if alias == nil || !ast.IsVariableDeclaration(alias) || !coresyntaxast.IsConstDeclaration(alias) || alias.Initializer() == nil {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(alias.Initializer())
	if !coreresource.IsAccess(initializer) {
		return false
	}
	if name, ok := coresyntaxast.StaticMemberName(initializer); !ok || name != "promises" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(expressionOf(initializer))
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(receiver))
	if declaration == nil ||
		!ast.IsImportClause(declaration) ||
		declaration.IsTypeOnly() ||
		!ast.IsImportDeclaration(tsx.Parent(declaration)) {
		return false
	}
	specifier := tsx.Parent(declaration).AsImportDeclaration().ModuleSpecifier
	return ast.IsStringLiteralLike(specifier) && (specifier.Text() == "node:fs" || specifier.Text() == "fs")
}

// `fs`, `fs/promises`, `fs.promises` and other whole modules, as an import, a require or a `const` alias of one.
// ok is false where the TS returns undefined.
func moduleOf(expression *ast.Node, typeChecker *checker.Checker) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		binding := coresyntaxast.ResolveImportedBinding(value, typeChecker, nil)
		if binding == nil {
			if aliasesDefaultFsPromises(value, typeChecker) {
				return "fs/promises", true
			}
			return "", false
		}
		if binding.Exported != nil && *binding.Exported == "promises" && fsModules[binding.Module] {
			return "fs/promises", true
		}
		if binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default") {
			return binding.Module, true
		}
		return "", false
	}
	if ast.IsCallExpression(value) {
		arguments := tsx.Arguments(value)
		if len(arguments) != 1 || !ast.IsStringLiteralLike(arguments[0]) {
			return "", false
		}
		if coresyntaxast.IsUnshadowedGlobal(expressionOf(value), "require", typeChecker) {
			return securitybindings.ModuleName(arguments[0].Text()), true
		}
		return "", false
	}
	if coreresource.IsAccess(value) {
		if name, ok := coresyntaxast.StaticMemberName(value); ok && name == "promises" {
			module, _ := moduleOf(expressionOf(value), typeChecker)
			if fsModules[module] {
				return "fs/promises", true
			}
		}
	}
	return "", false
}

// The module export an expression names: `readFileSync` imported from fs, `fs.writeFile`, `yaml.load`.
// ExportOf ports exportOf; nil when undefined.
func ExportOf(expression *ast.Node, typeChecker *checker.Checker) *ModuleExport {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		binding := coresyntaxast.ResolveImportedBinding(value, typeChecker, nil)
		if binding == nil || binding.Exported == nil {
			return nil
		}
		return &ModuleExport{Module: binding.Module, Name: *binding.Exported}
	}
	if !coreresource.IsAccess(value) {
		return nil
	}
	module, hasModule := moduleOf(expressionOf(value), typeChecker)
	name, hasName := coresyntaxast.StaticMemberName(value)
	if !hasModule || !hasName {
		return nil
	}
	return &ModuleExport{Module: module, Name: name}
}

// IsFsModule ports isFsModule.
func IsFsModule(module string) bool {
	return module == "fs/promises" || fsModules[module]
}

// ChangesWorkingDirectory ports changesWorkingDirectory.
func ChangesWorkingDirectory(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(node))
	if coreresource.IsAccess(callee) {
		if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "chdir" {
			return false
		}
		if coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(expressionOf(callee)), "process", typeChecker) {
			return true
		}
	}
	target := ExportOf(callee, typeChecker)
	return target != nil && target.Module == "process" && target.Name == "chdir"
}

// ReadKind ports readKind: "text", "json", or "" for undefined.
func ReadKind(call *ast.Node, typeChecker *checker.Checker) string {
	target := ExportOf(expressionOf(call), typeChecker)
	if target == nil || !IsFsModule(target.Module) {
		return ""
	}
	if target.Module == "fs/promises" {
		if target.Name == "readFile" {
			return "text"
		}
		return ""
	}
	if target.Name == "readFileSync" {
		return "text"
	}
	if target.Module != "fs-extra" {
		return ""
	}
	if target.Name == "readFile" {
		return "text"
	}
	if fsExtraRead.MatchString(target.Name) {
		return "json"
	}
	return ""
}

// IsParser ports isParser.
func IsParser(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if coreresource.IsAccess(value) {
		name, ok := coresyntaxast.StaticMemberName(value)
		if ok && name == "parse" && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(expressionOf(value)), "JSON", typeChecker) {
			return true
		}
	}
	target := ExportOf(value, typeChecker)
	return target != nil && slices.Contains(parsers[target.Module], target.Name)
}

// firstArgument is `call.arguments.at(0)`; nil when undefined.
func firstArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

// textReadPath returns nil where the TS returns undefined.
func textReadPath(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	read := value
	if ast.IsAwaitExpression(value) {
		read = sharedmisc.UnwrapExpression(expressionOf(value))
	}
	if !ast.IsCallExpression(read) {
		return nil
	}
	if ReadKind(read, typeChecker) == "text" {
		return firstArgument(read)
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(read))
	if !coreresource.IsAccess(callee) || len(tsx.Arguments(read)) != 0 {
		return nil
	}
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "toString" {
		return nil
	}
	buffer := sharedmisc.UnwrapExpression(expressionOf(callee))
	if ast.IsCallExpression(buffer) && ReadKind(buffer, typeChecker) == "text" {
		return firstArgument(buffer)
	}
	return nil
}

// The path a parse call reads: `JSON.parse(fs.readFileSync(path, 'utf8'))`, the same through a variable holding the
// text, or fs-extra's `readJsonSync(path)`.
// ParsedReadPath ports parsedReadPath; nil when undefined.
func ParsedReadPath(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ReadKind(call, typeChecker) == "json" {
		return firstArgument(call)
	}
	text := firstArgument(call)
	if text == nil || !IsParser(expressionOf(call), typeChecker) {
		return nil
	}
	if direct := textReadPath(text, typeChecker); direct != nil {
		return direct
	}
	value := sharedmisc.UnwrapExpression(text)
	if !ast.IsIdentifier(value) {
		return nil
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(value))
	if declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.IsConstDeclaration(declaration) &&
		declaration.Initializer() != nil &&
		ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(call) &&
		declaration.End() <= tsx.Start(ast.GetSourceFileOfNode(call), call) &&
		ExecutedOwner(declaration) == ExecutedOwner(call) {
		return textReadPath(declaration.Initializer(), typeChecker)
	}
	return nil
}

// `scope` must be the same on every call for one declaration: the result is cached.
// ReferencesOf ports referencesOf. scope is the TS default parameter: pass scan.SourceFile.AsNode() when omitted.
func ReferencesOf(declaration *ast.Node, name *ast.Node, scan *model.Scan, scope *ast.Node) []*ast.Node {
	if cached, known := scan.References.Get(declaration); known {
		return cached
	}
	if scope == nil {
		scope = scan.SourceFile.AsNode()
	}
	found := []*ast.Node{}
	relmisc.WalkNodes(scope, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node == name || node.Text() != name.Text() {
			return false
		}
		var symbol *ast.Symbol
		if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
			symbol = scan.Checker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = scan.Checker.GetSymbolAtLocation(node)
		}
		if symbol != nil && slices.Contains(symbol.Declarations, declaration) {
			found = append(found, node)
		}
		return false
	}, nil)
	scan.References.Set(declaration, found)
	return found
}

// A function declaration, or a function held by a `const`.
// NamedFunction ports namedFunction; nil when undefined.
func NamedFunction(fn *ast.Node) *NamedFunctionResult {
	if ast.IsFunctionDeclaration(fn) {
		if fn.Name() == nil {
			return nil
		}
		return &NamedFunctionResult{Name: fn.Name(), Declaration: fn}
	}
	if !ast.IsArrowFunction(fn) && !ast.IsFunctionExpression(fn) {
		return nil
	}
	outer := Outermost(fn)
	holder := tsx.Parent(outer)
	if ast.IsVariableDeclaration(holder) &&
		tsx.Unreparse(holder.Initializer()) == outer &&
		ast.IsIdentifier(holder.Name()) &&
		coresyntaxast.IsConstDeclaration(holder) {
		return &NamedFunctionResult{Name: holder.Name(), Declaration: holder}
	}
	return nil
}

// A method, or a function held by a class property, with the class or object literal it belongs to.
// MemberOf ports memberOf of parse-failure-paths.ts; nil when undefined.
func MemberOf(fn *ast.Node) *MemberOfResult {
	member := fn
	if ast.IsArrowFunction(fn) || ast.IsFunctionExpression(fn) {
		holder := tsx.Parent(Outermost(fn))
		if !ast.IsPropertyDeclaration(holder) {
			return nil
		}
		member = holder
	} else if !ast.IsMethodDeclaration(fn) {
		return nil
	}
	if !ast.IsMethodDeclaration(member) && !ast.IsPropertyDeclaration(member) {
		return nil
	}
	name, ok := coresyntaxast.StaticPropertyName(member.Name(), nil)
	if !ok {
		return nil
	}
	return &MemberOfResult{Container: tsx.Parent(member), Name: name, Member: member}
}

func isThisCall(node *ast.Node, member *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(node))
	if !coreresource.IsAccess(callee) || sharedmisc.UnwrapExpression(expressionOf(callee)).Kind != ast.KindThisKeyword {
		return false
	}
	location := callee
	if ast.IsPropertyAccessExpression(callee) {
		location = callee.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(location)
	return symbol != nil && slices.Contains(symbol.Declarations, member)
}

// CallSites ports callSites.
func CallSites(fn *ast.Node, scan *model.Scan) []*ast.Node {
	if cached, known := scan.CallSites.Get(fn); known {
		return cached
	}
	calls := []*ast.Node{}
	named := NamedFunction(fn)
	var member *MemberOfResult
	if named == nil {
		member = MemberOf(fn)
	}
	if named != nil {
		for _, reference := range ReferencesOf(named.Declaration, named.Name, scan, scan.SourceFile.AsNode()) {
			outer := Outermost(reference)
			if ast.IsCallExpression(tsx.Parent(outer)) && expressionOf(tsx.Parent(outer)) == outer {
				calls = append(calls, tsx.Parent(outer))
			}
		}
	} else if member != nil {
		relmisc.WalkNodes(member.Container, func(node *ast.Node) bool {
			if isThisCall(node, member.Member, scan.Checker) {
				calls = append(calls, node)
			}
			return false
		}, nil)
	}
	scan.CallSites.Set(fn, calls)
	return calls
}

func hasExportModifier(node *ast.Node) bool {
	if !ast.IsFunctionDeclaration(node) && !ast.IsVariableStatement(node) && !ast.IsClassDeclaration(node) {
		return false
	}
	if node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

func isCommonJsExports(target *ast.Node, typeChecker *checker.Checker) bool {
	root := sharedmisc.UnwrapExpression(target)
	for coreresource.IsAccess(root) {
		if name, ok := coresyntaxast.StaticMemberName(root); ok && name == "exports" &&
			coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(expressionOf(root)), "module", typeChecker) {
			return true
		}
		root = sharedmisc.UnwrapExpression(expressionOf(root))
	}
	return coresyntaxast.IsUnshadowedGlobal(root, "exports", typeChecker)
}

// `export { name }`, `export default name`, `module.exports = { name }` or `exports.name = name`.
func isExportReference(reference *ast.Node, typeChecker *checker.Checker) bool {
	node := reference
	for {
		parent := tsx.Parent(node)
		if ast.IsShorthandPropertyAssignment(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == node) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsParenthesizedExpression(parent) {
			node = parent
			continue
		}
		break
	}
	parent := tsx.Parent(node)
	if ast.IsExportAssignment(parent) {
		return true
	}
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return tsx.Unreparse(binary.Right) == node &&
		binary.OperatorToken.Kind == ast.KindEqualsToken &&
		isCommonJsExports(binary.Left, typeChecker)
}

// name may be nil.
func isExportedName(declaration *ast.Node, name *ast.Node, scan *model.Scan) bool {
	statement := declaration
	if ast.IsVariableDeclaration(declaration) {
		statement = tsx.Parent(tsx.Parent(declaration))
	}
	if hasExportModifier(statement) {
		return true
	}
	if name == nil || tsx.Parent(statement) != scan.SourceFile.AsNode() {
		return false
	}
	for _, candidate := range tsx.Statements(scan.SourceFile.AsNode()) {
		if !ast.IsExportDeclaration(candidate) {
			continue
		}
		exportDeclaration := candidate.AsExportDeclaration()
		if exportDeclaration.ModuleSpecifier != nil || exportDeclaration.ExportClause == nil || !ast.IsNamedExports(exportDeclaration.ExportClause) {
			continue
		}
		for _, element := range exportDeclaration.ExportClause.AsNamedExports().Elements.Nodes {
			exportedName := element.AsExportSpecifier().PropertyName
			if exportedName == nil {
				exportedName = element.Name()
			}
			if exportedName.Text() == name.Text() {
				return true
			}
		}
	}
	for _, reference := range ReferencesOf(declaration, name, scan, scan.SourceFile.AsNode()) {
		if isExportReference(reference, scan.Checker) {
			return true
		}
	}
	return false
}

// Exported from the module, or a public method of an exported class: callers elsewhere can read and write in turn.
// IsPublic ports isPublic.
func IsPublic(fn *ast.Node, scan *model.Scan) bool {
	if member := MemberOf(fn); member != nil {
		container, declaration := member.Container, member.Member
		if !ast.IsClassLike(container) || !(ast.IsMethodDeclaration(declaration) || ast.IsPropertyDeclaration(declaration)) {
			return false
		}
		if ast.IsPrivateIdentifier(declaration.Name()) {
			return false
		}
		if declaration.Modifiers() != nil {
			for _, modifier := range declaration.Modifiers().Nodes {
				if modifier.Kind == ast.KindPrivateKeyword || modifier.Kind == ast.KindProtectedKeyword {
					return false
				}
			}
		}
		return isExportedName(container, container.Name(), scan)
	}
	named := NamedFunction(fn)
	return named != nil && isExportedName(named.Declaration, named.Name, scan)
}

// A named function nothing refers to never runs, so a write in it does not count.
func isLiveFunction(fn *ast.Node, scan *model.Scan) bool {
	if isImmediatelyInvoked(fn) {
		return true
	}
	named := NamedFunction(fn)
	if named == nil {
		return true
	}
	if IsPublic(fn, scan) {
		return true
	}
	for _, reference := range ReferencesOf(named.Declaration, named.Name, scan, scan.SourceFile.AsNode()) {
		if !coreresource.Within(reference, fn) {
			return true
		}
	}
	return false
}

// IsLive ports isLive.
func IsLive(node *ast.Node, scan *model.Scan) bool {
	for _, fn := range EnclosingFunctions(node) {
		if !isLiveFunction(fn, scan) {
			return false
		}
	}
	return true
}

// thisClass returns nil where the TS returns undefined.
func thisClass(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsArrowFunction(current) {
			continue
		}
		if ast.IsClassLike(current) {
			return current
		}
		if ast.IsFunctionDeclaration(current) || ast.IsFunctionExpression(current) {
			return nil
		}
		if IsFunctionNode(current) {
			if ast.IsClassLike(tsx.Parent(current)) {
				return tsx.Parent(current)
			}
			return nil
		}
	}
	return nil
}

func assignedParameters(sourceFile *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node]bool {
	byFile := parameterWritesByChecker.InChecker(typeChecker, func() map[*ast.SourceFile]map[*ast.Node]bool {
		return map[*ast.SourceFile]map[*ast.Node]bool{}
	})
	if written, ok := byFile[sourceFile]; ok {
		return written
	}
	// Several stream pairs can use different parameters from the same file. Index only assignment
	// targets once, using binding identity to distinguish shadowed and destructured parameters.
	written := map[*ast.Node]bool{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || !ast.IsAssignmentTarget(node) {
			return false
		}
		symbol := sharedmisc.SymbolOf(node, typeChecker)
		if symbol == nil {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if ast.IsParameterDeclaration(declaration) && declaration.Name() != node {
				written[declaration] = true
			}
		}
		return false
	}, nil)
	byFile[sourceFile] = written
	return written
}

// StableParameter ports stableParameter.
func StableParameter(parameter *ast.Node, scan *model.Scan) bool {
	return ast.IsIdentifier(parameter.Name()) &&
		parameter.AsParameterDeclaration().DotDotDotToken == nil &&
		!assignedParameters(ast.GetSourceFileOfNode(parameter), scan.Checker)[parameter]
}

// hasReadonlyModifier is `node.modifiers?.some(modifier => modifier.kind === ReadonlyKeyword)`.
func hasReadonlyModifier(node *ast.Node) bool {
	if node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == ast.KindReadonlyKeyword {
			return true
		}
	}
	return false
}

// Keys naming the file a path expression stands for: a stable binding, a static string or a readonly property.
// Map a reader parameter only when there is one call site, so ordering and path evidence refer to the same call.
// PathKeys ports pathKeys; expression may be nil; depth is the TS default parameter (0 for a first call).
func PathKeys(expression *ast.Node, scan *model.Scan, mapParameters bool, depth int) []string {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil || depth > MaxDepth {
		return []string{}
	}
	if ast.IsStringLiteralLike(value) {
		return []string{"s:" + value.Text()}
	}
	if value.Kind == ast.KindThisKeyword {
		if owner := thisClass(value); owner != nil {
			return []string{"t:" + strconv.Itoa(idOf(owner, scan))}
		}
		return []string{}
	}
	if coreresource.IsAccess(value) {
		if _, ok := coresyntaxast.StaticMemberName(value); !ok {
			return []string{}
		}
		location := value
		if ast.IsPropertyAccessExpression(value) {
			location = value.Name()
		}
		property := firstDeclaration(scan.Checker.GetSymbolAtLocation(location))
		if property == nil ||
			(!ast.IsPropertyDeclaration(property) && !ast.IsParameterDeclaration(property)) ||
			!hasReadonlyModifier(property) {
			return []string{}
		}
		keys := []string{}
		for _, key := range PathKeys(expressionOf(value), scan, mapParameters, depth) {
			keys = append(keys, key+"."+strconv.Itoa(idOf(property, scan)))
		}
		return keys
	}
	if !ast.IsIdentifier(value) {
		return []string{}
	}
	declaration := firstDeclaration(scan.Checker.GetSymbolAtLocation(value))
	isConstVariable := declaration != nil && ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration)
	if declaration == nil || (!isConstVariable && !(ast.IsParameterDeclaration(declaration) && StableParameter(declaration, scan))) {
		return []string{}
	}
	keys := []string{"b:" + strconv.Itoa(idOf(declaration, scan))}
	if isConstVariable {
		keys = append(keys, PathKeys(declaration.Initializer(), scan, mapParameters, depth+1)...)
	}
	if mapParameters &&
		depth < MaxCallerDepth &&
		ast.IsParameterDeclaration(declaration) &&
		ast.IsIdentifier(declaration.Name()) &&
		declaration.AsParameterDeclaration().DotDotDotToken == nil &&
		IsFunctionNode(tsx.Parent(declaration)) {
		function := tsx.Parent(declaration)
		index := slices.Index(tsx.Parameters(function), declaration)
		calls := CallSites(function, scan)
		if len(calls) == 1 {
			arguments := tsx.Arguments(calls[0])
			spreads := slices.ContainsFunc(arguments[:min(index+1, len(arguments))], ast.IsSpreadElement)
			if !spreads {
				var argument *ast.Node
				if index >= 0 && index < len(arguments) {
					argument = arguments[index]
				}
				keys = append(keys, PathKeys(argument, scan, true, depth+1)...)
			}
		}
	}
	return keys
}
