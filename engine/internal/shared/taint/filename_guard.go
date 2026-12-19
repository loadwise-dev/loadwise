// Port of lib/security/taint/filename-guard.ts.
package taint

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Each accepted range stays within ASCII digits or one case of letters. A hyphen at the edge is
// literal.
var safeClass = jsre.MustCompile(`\[-?(?:[a-z]-[a-z]|[A-Z]-[A-Z]|\d-\d|\\[dw.-]|[A-Za-z0-9_.])+-?\]`, "g")
var extension = jsre.MustCompile(`\\\.(?:[A-Za-z0-9]+|\([A-Za-z0-9]+(?:\|[A-Za-z0-9]+)+\)|\[(?:[a-z]-[a-z]|[A-Z]-[A-Z]|\d-\d|[A-Za-z0-9])+\]\+)$`, "")

var anchoredFilenamePattern = jsre.MustCompile(`^\/\^(.+)\$\/i?$`, "")
var escapedClassOrQuantifier = jsre.MustCompile(`\\[dw.]|\{\d+(?:,\d*)?\}`, "g")
var filenameStem = jsre.MustCompile(`^[A-Za-z0-9_()+*?-]+$`, "")

func isFilenamePattern(expression *ast.Node) bool {
	if !ast.IsRegularExpressionLiteral(expression) {
		return false
	}
	anchored := anchoredFilenamePattern.Exec(expression.Text())
	if anchored == nil {
		return false
	}
	body := anchored.Groups[1]
	// A stem can contain only filename characters, captures and quantifiers. If the format has an
	// extension, it must require at least one ASCII alphanumeric character after the final dot.
	// Without a required extension, an allowed dot could form an entire special directory component.
	if strings.Contains(body, ".") && !extension.Test(body) {
		return false
	}
	replaceWithX := func(*jsre.Match) string { return "x" }
	stem := escapedClassOrQuantifier.Replace(safeClass.Replace(extension.Replace(body, func(*jsre.Match) string { return "" }), replaceWithX), replaceWithX)
	return filenameStem.Test(stem)
}

func constantOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return declaration
	}
	return nil
}

// hasExportModifier is `statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)`.
func hasExportModifier(statement *ast.Node) bool {
	modifiers := statement.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// OnlyRegexCalls reports whether every use of the const regex is `.exec(...)` or `.test(...)`.
func OnlyRegexCalls(declaration *ast.Node) bool {
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && hasExportModifier(statement) {
		return false
	}
	nameNode := declaration.Name()
	hasDeclaredName := ast.IsIdentifier(nameNode)
	declaredName := ""
	if hasDeclaredName {
		declaredName = nameNode.Text()
	}
	// A const regex is still an object. Decline aliases, exported names and mutations of its methods.
	var escapes func(node *ast.Node) bool
	escapes = func(node *ast.Node) bool {
		if node != nameNode && ast.IsIdentifier(node) && hasDeclaredName && node.Text() == declaredName {
			access := tsx.Parent(node)
			return !(ast.IsPropertyAccessExpression(access) &&
				tsx.Unreparse(access.Expression()) == node &&
				(access.Name().Text() == "exec" || access.Name().Text() == "test") &&
				ast.IsCallExpression(tsx.Parent(access)) &&
				tsx.Unreparse(tsx.Parent(access).Expression()) == access)
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	return !escapes(ast.GetSourceFileOfNode(declaration).AsNode())
}

type readPolicy struct {
	isRead func(reference *ast.Node, typeChecker *checker.Checker) bool
	// An exported list is read by its importers. A Map stays file-local.
	exportable bool
}

// readOnlyCollections is readOnlyCollections of the TS: checker -> policy -> declaration -> verdict.
var readOnlyCollections = rule.NewKey[map[readOnlyKey]bool]("taint.readOnlyCollections")

type readOnlyKey struct {
	policy      *readPolicy
	declaration *ast.Node
}

// commonJsFiles is commonJsFiles of the TS: source file -> whether it uses CommonJS. The verdict is a pure function of
// the file, so it is kept with the checker of the program that asked.
var commonJsFiles = rule.NewKey[map[*ast.Node]bool]("taint.commonJsFiles")

// Members of an array or Set that read it. Any other member, such as `push`, `valueOf` or
// `__proto__`, may change or replace it.
var listReadMembers = map[string]bool{
	"includes":       true,
	"has":            true,
	"indexOf":        true,
	"lastIndexOf":    true,
	"join":           true,
	"map":            true,
	"filter":         true,
	"some":           true,
	"every":          true,
	"find":           true,
	"findIndex":      true,
	"findLast":       true,
	"findLastIndex":  true,
	"forEach":        true,
	"slice":          true,
	"concat":         true,
	"flat":           true,
	"flatMap":        true,
	"reduce":         true,
	"reduceRight":    true,
	"entries":        true,
	"keys":           true,
	"values":         true,
	"at":             true,
	"toString":       true,
	"toLocaleString": true,
	"toSorted":       true,
	"toReversed":     true,
	"toSpliced":      true,
	"with":           true,
	"length":         true,
	"size":           true,
}

// `list.push.call(...)` runs a member with another receiver or arguments.
var rebindingMembers = map[string]bool{"call": true, "apply": true, "bind": true}
var portableFilenameKey = jsre.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$`, "")
var reservedWindowsName = jsre.MustCompile(`^(?:CON|PRN|AUX|NUL|COM[0-9]|LPT[0-9])(?:\.|$)`, "i")
var moduleOrCommonJsFileName = jsre.MustCompile(`\.[cm][jt]s$`, "i")

// isExportsReference is `module.exports` or `exports.name`.
func isExportsReference(node *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(node) {
		return false
	}
	owner := node.Expression()
	return ast.IsIdentifier(owner) &&
		(owner.Text() == "exports" || (owner.Text() == "module" && node.Name().Text() == "exports"))
}

func usesCommonJs(node *ast.Node) bool {
	return isExportsReference(node) || securitybindings.IsRequireCall(node) || tsx.ForEachChildUntil(node, usesCommonJs)
}

// hasOwnTopLevelScope: an ES module or a Node CommonJS file keeps its top-level names to itself. A classic browser
// script shares them with every other script on the page.
func hasOwnTopLevelScope(sourceFile *ast.Node, typeChecker *checker.Checker) bool {
	file := sourceFile.AsSourceFile()
	if ast.IsExternalModule(file) || moduleOrCommonJsFileName.Test(file.FileName()) {
		return true
	}
	known := commonJsFiles.InChecker(typeChecker, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	commonJs, cached := known[sourceFile]
	if !cached {
		commonJs = usesCommonJs(sourceFile)
		known[sourceFile] = commonJs
	}
	return commonJs
}

// onlyReads is a const whose every reference in its file or block passes `policy.isRead`. An alias or argument
// could add an entry, and so could an export unless the policy allows it.
func onlyReads(declaration *ast.Node, typeChecker *checker.Checker, policy *readPolicy) bool {
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	exported := hasExportModifier(statement)
	if exported && !policy.exportable {
		return false
	}
	scope := statement.Parent
	if !ast.IsBlock(scope) && !(ast.IsSourceFile(scope) && hasOwnTopLevelScope(scope, typeChecker)) {
		return false
	}
	name := declaration.Name()
	binding := typeChecker.GetSymbolAtLocation(name)
	if binding == nil {
		return false
	}
	cache := readOnlyCollections.InChecker(typeChecker, func() map[readOnlyKey]bool { return map[readOnlyKey]bool{} })
	cacheKey := readOnlyKey{policy: policy, declaration: declaration}
	if known, cached := cache[cacheKey]; cached {
		return known
	}

	var escapes func(node *ast.Node) bool
	escapes = func(node *ast.Node) bool {
		if node != name && ast.IsIdentifier(node) && node.Text() == name.Text() {
			parent := tsx.Parent(node)
			if ast.IsExportSpecifier(parent) {
				return !policy.exportable
			}
			var symbol *ast.Symbol
			if ast.IsShorthandPropertyAssignment(parent) {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				symbol = typeChecker.GetSymbolAtLocation(node)
			}
			if symbol == binding {
				return !policy.isRead(node, typeChecker)
			}
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	readOnly := !escapes(scope)
	cache[cacheKey] = readOnly
	return readOnly
}

func isMapRead(reference *ast.Node, _ *checker.Checker) bool {
	parent := tsx.Parent(reference)
	return ast.IsPropertyAccessExpression(parent) &&
		tsx.Unreparse(parent.Expression()) == reference &&
		(parent.Name().Text() == "has" || parent.Name().Text() == "get") &&
		ast.IsCallExpression(tsx.Parent(parent)) &&
		tsx.Unreparse(tsx.Parent(parent).Expression()) == parent
}

// isMemberRead: `list.length`, `list[0]` or `list.map(...)`: a listed read member or an element read by a
// numeric literal, not written, deleted or rebound with `call`, `apply` or `bind`.
func isMemberRead(access *ast.Node) bool {
	if ast.IsAssignmentTarget(access) {
		return false
	}
	use := tsx.Parent(access)
	for ast.IsParenthesizedExpression(use) || ast.IsNonNullExpression(use) {
		use = tsx.Parent(use)
	}
	if ast.IsDeleteExpression(use) {
		return false
	}
	if ast.IsPropertyAccessExpression(use) && tsx.Unreparse(use.Expression()) == access && rebindingMembers[use.Name().Text()] {
		return false
	}
	if ast.IsPropertyAccessExpression(access) {
		return listReadMembers[access.Name().Text()]
	}
	key := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
	// A computed key such as `list[method]` can name any member.
	return ast.IsNumericLiteral(key) || (ast.IsStringLiteralLike(key) && listReadMembers[key.Text()])
}

// isConversionArgument is `String(list)`, `JSON.stringify(list)` or `Array.from(list)` with the built-in globals.
func isConversionArgument(reference *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(reference)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != reference {
		return false
	}
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if coresyntaxast.IsUnshadowedGlobal(callee, "String", typeChecker) {
		return true
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	owner := skipOuterExpressions(callee.Expression())
	method := callee.Name().Text()
	return (method == "stringify" && coresyntaxast.IsUnshadowedGlobal(owner, "JSON", typeChecker)) ||
		(method == "from" && coresyntaxast.IsUnshadowedGlobal(owner, "Array", typeChecker))
}

// isCommonJsExportValue is `module.exports = list`, `exports.name = list` or `module.exports = { list }`.
func isCommonJsExportValue(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	property := ast.IsShorthandPropertyAssignment(parent) ||
		(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == reference)
	value := reference
	if property && ast.IsObjectLiteralExpression(tsx.Parent(parent)) {
		value = tsx.Parent(parent)
	}
	assignment := tsx.Parent(value)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	if tsx.Unreparse(assignment.AsBinaryExpression().Right) != value {
		return false
	}
	for target := tsx.Unreparse(assignment.AsBinaryExpression().Left); ast.IsPropertyAccessExpression(target); target = tsx.Unreparse(target.Expression()) {
		if isExportsReference(target) {
			return true
		}
	}
	return false
}

// isListRead is a use that reads the list's entries or exports it, without handing it to other code in this file.
func isListRead(reference *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(reference)
	if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) &&
		tsx.Unreparse(parent.Expression()) == reference {
		return isMemberRead(parent)
	}
	if ast.IsForOfStatement(parent) {
		return tsx.Unreparse(parent.Expression()) == reference
	}
	return isConversionArgument(reference, typeChecker) ||
		isCommonJsExportValue(reference) ||
		ast.IsSpreadElement(parent) ||
		ast.IsSpreadAssignment(parent) ||
		ast.IsTemplateSpan(parent) ||
		(ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken)
}

var mapPolicy = &readPolicy{isRead: isMapRead, exportable: false}
var listPolicy = &readPolicy{isRead: isListRead, exportable: true}

// UnmodifiedListInitializer is the array or `new Set(...)` that `list` names, declared `const` in this file or imported, when no
// use in its declaring file can add an entry. A mutation in an importing file is not checked. Nil is the TS undefined.
func UnmodifiedListInitializer(list *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(list)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = skipOuterExpressions(declaration.Initializer())
	}
	if initializer == nil || !(ast.IsArrayLiteralExpression(initializer) || ast.IsNewExpression(initializer)) {
		return nil
	}
	if onlyReads(declaration, typeChecker, listPolicy) {
		return initializer
	}
	return nil
}

func finiteFilenameMap(receiver *ast.Node, typeChecker *checker.Checker) bool {
	var declaration *ast.Node
	if ast.IsIdentifier(receiver) {
		declaration = constantOf(receiver, typeChecker)
	}
	mapExpression := receiver
	if declaration != nil && declaration.Initializer() != nil {
		mapExpression = declaration.Initializer()
	}
	mapExpression = skipOuterExpressions(mapExpression)
	if !ast.IsNewExpression(mapExpression) || len(tsx.Arguments(mapExpression)) != 1 {
		return false
	}
	constructor := skipOuterExpressions(mapExpression.Expression())
	if !ast.IsIdentifier(constructor) || constructor.Text() != "Map" {
		return false
	}
	constructorSymbol := typeChecker.GetSymbolAtLocation(constructor)
	if constructorSymbol == nil {
		return false
	}
	isDeclaredInDefaultLibrary := false
	for _, candidate := range constructorSymbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(candidate)) {
			isDeclaredInDefaultLibrary = true
			break
		}
	}
	if !isDeclaredInDefaultLibrary {
		return false
	}
	entries := skipOuterExpressions(tsx.Arguments(mapExpression)[0])
	if !ast.IsArrayLiteralExpression(entries) || len(entries.Elements()) == 0 {
		return false
	}
	for _, entry := range entries.Elements() {
		if !ast.IsArrayLiteralExpression(entry) || len(entry.Elements()) != 2 {
			return false
		}
		key, value := entry.Elements()[0], entry.Elements()[1]
		if !(ast.IsStringLiteralLike(key) &&
			portableFilenameKey.Test(key.Text()) &&
			!reservedWindowsName.Test(key.Text()) &&
			!ast.IsSpreadElement(value) &&
			!ast.IsOmittedExpression(value)) {
			return false
		}
	}
	return declaration == nil || onlyReads(declaration, typeChecker, mapPolicy)
}

func boolPointer(value bool) *bool {
	return &value
}

// FilenameValidation returns nil (the TS undefined) when a condition belongs to another guard family, such as an array allowlist.
func FilenameValidation(condition *ast.Node, isSubject model.SubjectTest, typeChecker *checker.Checker) *bool {
	var match *ast.Node
	if ast.IsIdentifier(condition) {
		match = constantOf(condition, typeChecker)
	}
	call := condition
	if match != nil && match.Initializer() != nil {
		call = skipOuterExpressions(match.Initializer())
	}
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	expression, name := callee.Expression(), callee.Name()
	arguments := tsx.Arguments(call)
	if name.Text() == "has" &&
		len(arguments) == 1 &&
		isSubject(tsx.Unreparse(arguments[0])) &&
		finiteFilenameMap(skipOuterExpressions(expression), typeChecker) {
		return boolPointer(true)
	}
	if name.Text() != "test" && name.Text() != "exec" {
		return nil
	}
	if len(arguments) != 1 || !isSubject(tsx.Unreparse(arguments[0])) {
		return boolPointer(false)
	}
	receiver := skipOuterExpressions(expression)
	if !ast.IsIdentifier(receiver) {
		return boolPointer(isFilenamePattern(receiver))
	}
	pattern := constantOf(receiver, typeChecker)
	return boolPointer(pattern != nil && pattern.Initializer() != nil &&
		isFilenamePattern(skipOuterExpressions(pattern.Initializer())) && OnlyRegexCalls(pattern))
}

// ExcludedFilenameParts: a portable component cannot introduce a directory, drive prefix, or dot-only parent.
// (A Go slice cannot be const; callers must not mutate it.)
var ExcludedFilenameParts = []string{"/", "\\", ":", ".", ".."}

// ExcludesFilenamePart ports excludesFilenamePart.
func ExcludesFilenamePart(condition *ast.Node, truth bool, part string, isSubject model.SubjectTest) bool {
	searches := func(expression *ast.Node, methodName string) bool {
		call := skipOuterExpressions(expression)
		if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
			return false
		}
		method := tsx.Unreparse(call.Expression())
		arguments := tsx.Arguments(call)
		return method.Name().Text() == methodName &&
			isSubject(method.Expression()) &&
			len(arguments) == 1 &&
			ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) &&
			(tsx.Unreparse(arguments[0]).Text() == part || (part == ".." && tsx.Unreparse(arguments[0]).Text() == "."))
	}
	if !truth && searches(condition, "includes") {
		return true
	}
	if ast.IsBinaryExpression(condition) && searches(condition.AsBinaryExpression().Left, "indexOf") {
		binary := condition.AsBinaryExpression()
		index := skipOuterExpressions(binary.Right)
		zero := false
		if ast.IsNumericLiteral(index) {
			number, ok := jskit.ToNumber(index.Text())
			zero = ok && number == 0
		}
		var operand *ast.Node
		if ast.IsPrefixUnaryExpression(index) && index.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
			operand = skipOuterExpressions(index.AsPrefixUnaryExpression().Operand)
		}
		minusOne := false
		if operand != nil && ast.IsNumericLiteral(operand) {
			number, ok := jskit.ToNumber(operand.Text())
			minusOne = ok && number == 1
		}
		operator := binary.OperatorToken.Kind
		if zero {
			if truth {
				return operator == ast.KindLessThanToken
			}
			return operator == ast.KindGreaterThanEqualsToken
		}
		if minusOne {
			if truth {
				return operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
			}
			return operator == ast.KindExclamationEqualsEqualsToken ||
				operator == ast.KindExclamationEqualsToken ||
				operator == ast.KindGreaterThanToken
		}
	}
	if part != "." && part != ".." {
		return false
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	expected := ast.KindEqualsEqualsEqualsToken
	if truth {
		expected = ast.KindExclamationEqualsEqualsToken
	}
	if binary.OperatorToken.Kind != expected {
		return false
	}
	for _, pair := range [][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
		key, literal := pair[0], pair[1]
		if isSubject(key) && ast.IsStringLiteralLike(literal) && literal.Text() == part {
			return true
		}
	}
	return false
}
