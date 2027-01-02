// Recognises which library a call goes to. The import tier reads only project-local syntax (import
// and require bindings, type annotations), so it works when node_modules is missing; the type tier
// needs installed packages. The import tier is tried first: with types installed a call is
// recognised whenever it is without them, so a rule never reports more findings with fewer types.
package securitybindings

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Method names that belong to one library in practice, so the bare name identifies it. Never add
// generic names such as query, get, raw, exec, find, save, sign or verify.
func isUniqueMethodName(name string) bool {
	switch name {
	case "$queryRawUnsafe",
		"$executeRawUnsafe",
		"whereRaw",
		"havingRaw",
		"orderByRaw",
		"groupByRaw",
		"joinRaw",
		"fromRaw",
		"createQueryBuilder",
		"timingSafeEqual":
		return true
	}
	return false
}

// The TypeScript memoises moduleName in a 2048-entry table; the result depends only on the specifier, so the
// function is evaluated each time here.

// ModuleName: `node:fs` and `fs` are the same module; `@types/express` declares `express`.
func ModuleName(specifier string) string {
	normalized := strings.TrimPrefix(specifier, "node:")
	const typesPrefix = "@types/"
	if !strings.HasPrefix(normalized, typesPrefix) {
		return normalized
	}
	// /^@types\/(?:([^_/]+)__)?([^/]+)/: an optional `scope__` run, then the package name up to the next slash.
	rest := normalized[len(typesPrefix):]
	if rest == "" || rest[0] == '/' {
		return normalized
	}
	scopeEnd := strings.IndexAny(rest, "_/")
	if scopeEnd > 0 && strings.HasPrefix(rest[scopeEnd:], "__") {
		name := rest[scopeEnd+2:]
		if name != "" && name[0] != '/' {
			return "@" + rest[:scopeEnd] + "/" + name
		}
	}
	return rest
}

// StripExpression looks through the wrappers that do not change an expression's value.
func StripExpression(node *ast.Node) *ast.Node {
	current := node
	for current != nil &&
		(ast.IsParenthesizedExpression(current) ||
			ast.IsNonNullExpression(current) ||
			ast.IsAsExpression(current) ||
			ast.IsSatisfiesExpression(current) ||
			ast.IsTypeAssertion(current) ||
			ast.IsAwaitExpression(current)) {
		current = current.Expression()
	}
	return current
}

// IsRequireCall is the `node is RequireCall` guard: `require('x')` with one string-literal-like argument.
func IsRequireCall(node *ast.Node) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	arguments := tsx.Arguments(node)
	return ast.IsIdentifier(callee) &&
		callee.Text() == "require" &&
		len(arguments) == 1 &&
		ast.IsStringLiteralLike(arguments[0])
}

// requireSpecifier is `call.arguments[0].text` of a RequireCall.
func requireSpecifier(call *ast.Node) string {
	return tsx.Arguments(call)[0].Text()
}

func stringPointer(text string) *string {
	return &text
}

func importBinding(declaration *ast.Node) *model.ModuleBinding {
	statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
	if statement == nil || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
		return nil
	}
	var exported string
	if ast.IsImportSpecifier(declaration) {
		propertyName := declaration.PropertyName()
		if propertyName == nil {
			propertyName = declaration.Name()
		}
		exported = propertyName.Text()
	} else if ast.IsImportClause(declaration) {
		exported = "default"
	} else {
		exported = "*"
	}
	return &model.ModuleBinding{Module: ModuleName(statement.ModuleSpecifier().Text()), Exported: &exported}
}

func importEqualsBinding(declaration *ast.Node) *model.ModuleBinding {
	reference := declaration.AsImportEqualsDeclaration().ModuleReference
	if !ast.IsExternalModuleReference(reference) || !ast.IsStringLiteral(reference.Expression()) {
		return nil
	}
	return &model.ModuleBinding{Module: ModuleName(reference.Expression().Text()), Exported: stringPointer("*")}
}

func requiredModuleBinding(declaration *ast.Node, requiredInitializer *ast.Node) *model.ModuleBinding {
	if requiredInitializer == nil {
		requiredInitializer = StripExpression(declaration.Initializer())
	}
	if !IsRequireCall(requiredInitializer) {
		return nil
	}
	if !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	return &model.ModuleBinding{Module: ModuleName(requireSpecifier(requiredInitializer)), Exported: stringPointer("*")}
}

func destructuredRequireBinding(declaration *ast.Node) *model.ModuleBinding {
	variable := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableDeclaration(variable) {
		return nil
	}
	initializer := StripExpression(variable.Initializer())
	if !IsRequireCall(initializer) {
		return nil
	}
	property := declaration.PropertyName()
	if property == nil {
		property = declaration.Name()
	}
	if !ast.IsIdentifier(property) {
		return nil
	}
	return &model.ModuleBinding{Module: ModuleName(requireSpecifier(initializer)), Exported: stringPointer(property.Text())}
}

// The module export an import or require binding stands for: { module, exported }, where exported
// is a named export, 'default', or '*' for a namespace or a whole required module.
func bindingOf(declaration *ast.Node) *model.ModuleBinding {
	if declaration == nil {
		return nil
	}
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		return importBinding(declaration)
	}
	if ast.IsImportEqualsDeclaration(declaration) {
		return importEqualsBinding(declaration)
	}
	if ast.IsVariableDeclaration(declaration) {
		initializer := StripExpression(declaration.Initializer())
		if IsRequireCall(initializer) {
			return requiredModuleBinding(declaration, initializer)
		}
	}
	if ast.IsBindingElement(declaration) && ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return destructuredRequireBinding(declaration)
	}
	return nil
}

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// declarationOf is the first declaration of the symbol an identifier names. The TypeScript caches it per checker and
// node; the checker caches symbol resolution itself, so the result is read again here.
func declarationOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(identifier); parent != nil && ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	return firstDeclaration(symbol)
}

// ImportedFrom: `exec` in `import { exec } from 'child_process'` -> { module: 'child_process', exported: 'exec'
// }.
func ImportedFrom(identifier *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if identifier == nil || !ast.IsIdentifier(identifier) {
		return nil
	}
	return bindingOf(declarationOf(identifier, typeChecker))
}

func typeNameOf(typeNode *ast.Node) *ast.Node {
	if typeNode == nil {
		return nil
	}
	if ast.IsTypeReferenceNode(typeNode) {
		return typeNode.AsTypeReferenceNode().TypeName
	}
	if ast.IsUnionTypeNode(typeNode) {
		var named []*ast.Node
		for _, member := range typeNode.AsUnionTypeNode().Types.Nodes {
			if ast.IsTypeReferenceNode(member) {
				named = append(named, member)
			}
		}
		if len(named) == 1 {
			return named[0].AsTypeReferenceNode().TypeName
		}
		return nil
	}
	return nil
}

func importedTypeName(typeName *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if typeName != nil && ast.IsQualifiedName(typeName) {
		qualified := typeName.AsQualifiedName()
		namespace := ImportedFrom(qualified.Left, typeChecker)
		if namespace != nil && namespace.Exported != nil && *namespace.Exported == "*" {
			return &model.ModuleBinding{Module: namespace.Module, Exported: stringPointer(qualified.Right.Text())}
		}
		return nil
	}
	if typeName != nil && ast.IsIdentifier(typeName) {
		return ImportedFrom(typeName, typeChecker)
	}
	return nil
}

// DeclaredTypeImport: the receiver's declaration carries a type imported from a module: `private readonly dataSource:
// DataSource` or `model: Model<User>`. This is how NestJS-injected instances are recognised without
// installed packages.
func DeclaredTypeImport(expression *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	node := StripExpression(expression)
	var name *ast.Node
	if node == nil {
		return nil
	}
	if ast.IsIdentifier(node) {
		name = node
	} else if ast.IsPropertyAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword {
		name = node.Name()
	}
	if name == nil {
		return nil
	}
	var declaration *ast.Node
	if ast.IsIdentifier(node) {
		declaration = declarationOf(node, typeChecker)
	} else {
		declaration = firstDeclaration(typeChecker.GetSymbolAtLocation(name))
	}
	if declaration == nil ||
		!(ast.IsParameterDeclaration(declaration) ||
			ast.IsPropertyDeclaration(declaration) ||
			ast.IsVariableDeclaration(declaration) ||
			ast.IsPropertySignatureDeclaration(declaration)) {
		return nil
	}
	return importedTypeName(typeNameOf(tsx.DeclaredType(declaration)), typeChecker)
}

// DeclaredPropertyTypeImport: a directly annotated member can identify an injected client before its package types are
// installed.
func DeclaredPropertyTypeImport(expression *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	receiver := StripExpression(expression)
	if receiver == nil || !ast.IsPropertyAccessExpression(receiver) || ast.IsOptionalChain(receiver) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver.Name())
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	property := symbol.Declarations[0]
	if !ast.IsPropertySignatureDeclaration(property) || property.QuestionToken() != nil {
		return nil
	}
	propertyType := tsx.DeclaredType(property)
	if propertyType == nil || !ast.IsTypeReferenceNode(propertyType) {
		return nil
	}
	return importedTypeName(propertyType.AsTypeReferenceNode().TypeName, typeChecker)
}

// programOf is the program a context analyses. The TypeScript keys the caches and the default-library test by the type
// checker, so a context that carries only the checker (as taint code builds one) still reaches its program through it.
func programOf(context *rule.Context) (program *rule.Program) {
	if context.Program != nil {
		return context.Program
	}
	if context.Checker == nil {
		return nil
	}
	// A checker the engine is not analysing (no program to ask) has no default library to recognise.
	defer func() {
		if recover() != nil {
			program = nil
		}
	}()
	return rule.ProgramOfChecker(context.Checker)
}

// The module a declaration file belongs to: the `declare module 'x'` around it, or its package
// under node_modules.
var declaringModuleCache = rule.NewKey[map[*ast.Node]*string]("securitybindings.declaringModule")

func computeDeclaringModule(declaration *ast.Node, program *rule.Program) *string {
	sourceFile := ast.GetSourceFileOfNode(declaration)
	if program != nil && reportcontextunit.IsDefaultLibrary(&rule.Context{Program: program}, sourceFile) {
		return nil
	}
	ambient := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsModuleDeclaration(node) && ast.IsStringLiteral(node.Name())
	})
	if ambient != nil {
		return stringPointer(ModuleName(ambient.Name().Text()))
	}
	filename := system.NormalizeSlashes(sourceFile.FileName())
	const marker = "/node_modules/"
	start := strings.LastIndex(filename, marker)
	if start < 0 {
		return nil
	}
	parts := strings.Split(filename[start+len(marker):], "/")
	packageName := parts[0]
	if strings.HasPrefix(parts[0], "@") {
		// parts[1] is undefined for a bare scope, which JavaScript concatenates as "undefined".
		second := "undefined"
		if len(parts) > 1 {
			second = parts[1]
		}
		packageName = parts[0] + "/" + second
	}
	return stringPointer(ModuleName(packageName))
}

// DeclaringModule is the module a declaration belongs to; nil when it has none. The TypeScript takes the checker, which
// here is reached through the context (its program names the default library files and holds the cache).
func DeclaringModule(declaration *ast.Node, context *rule.Context) *string {
	program := programOf(context)
	if program == nil {
		return computeDeclaringModule(declaration, nil)
	}
	byNode := declaringModuleCache.InProgram(program, func() map[*ast.Node]*string { return map[*ast.Node]*string{} })
	if cached, ok := byNode[declaration]; ok {
		return cached
	}
	result := computeDeclaringModule(declaration, program)
	byNode[declaration] = result
	return result
}

func typeTier(call *ast.Node, receiver *ast.Node, method *string, context *rule.Context) *model.LibraryCall {
	if receiver != nil {
		receiverType := context.Checker.GetTypeAtLocation(receiver)
		symbol := receiverType.Symbol()
		if symbol == nil {
			symbol = receiverType.Alias().Symbol()
		}
		declaration := firstDeclaration(symbol)
		var module *string
		if declaration != nil {
			module = DeclaringModule(declaration, context)
		}
		if module != nil && *module != "" && symbol != nil {
			return &model.LibraryCall{Module: module, Exported: stringPointer(symbol.Name), Method: method, Tier: model.LibraryCallTierType}
		}
	}
	signature := signatureModule(call, receiver, context)
	if signature == nil {
		return nil
	}
	return &model.LibraryCall{Module: stringPointer(signature.Module), Exported: signature.Exported, Method: method, Tier: model.LibraryCallTierType}
}

func declarationModule(declaration *ast.Node, receiver *ast.Node, context *rule.Context) *model.ModuleBinding {
	var module *string
	if declaration != nil {
		module = DeclaringModule(declaration, context)
	}
	if module == nil || *module == "" {
		return nil
	}
	named := declaration
	if receiver != nil {
		named = tsx.Parent(declaration)
	}
	return &model.ModuleBinding{Module: *module, Exported: DeclaredNameOf(named)}
}

// sameExport is `a?.module === b?.module && a?.exported === b?.exported` of the `agrees` check.
func sameExport(first *model.ModuleBinding, other *model.ModuleBinding) bool {
	if first == nil || other == nil {
		return first == nil && other == nil
	}
	if first.Module != other.Module {
		return false
	}
	if first.Exported == nil || other.Exported == nil {
		return first.Exported == nil && other.Exported == nil
	}
	return *first.Exported == *other.Exported
}

// Overload resolution checks every argument and dominates a scan's checker time, so it runs only
// when the callee's call signatures disagree on the answer. A callee typed any resolves to a
// signature without a declaration.
func signatureModule(call *ast.Node, receiver *ast.Node, context *rule.Context) *model.ModuleBinding {
	callee := tsx.Unreparse(call.Expression())
	if (ast.IsIdentifier(callee) || ast.IsPropertyAccessExpression(callee)) && !ast.IsOptionalChain(call) {
		calleeType := context.Checker.GetTypeAtLocation(callee)
		if calleeType.Flags()&checker.TypeFlagsAny != 0 {
			return nil
		}
		var candidates []*model.ModuleBinding
		if !calleeType.IsUnion() {
			kind := checker.SignatureKindCall
			if ast.IsNewExpression(call) {
				kind = checker.SignatureKindConstruct
			}
			for _, signature := range context.Checker.GetSignaturesOfType(calleeType, kind) {
				candidates = append(candidates, declarationModule(signature.Declaration(), receiver, context))
			}
		}
		if len(candidates) > 0 && allSameExport(candidates) {
			return candidates[0]
		}
	}
	var declaration *ast.Node
	if resolved := context.Checker.GetResolvedSignature(call); resolved != nil {
		declaration = resolved.Declaration()
	}
	return declarationModule(declaration, receiver, context)
}

// allSameExport reports whether every candidate names the export the first one names.
func allSameExport(candidates []*model.ModuleBinding) bool {
	for _, candidate := range candidates {
		if !sameExport(candidates[0], candidate) {
			return false
		}
	}
	return true
}

// The identifier a call chain starts from: `knex` in `knex('users').whereRaw(...)`.
func chainRoot(expression *ast.Node) *ast.Node {
	node := StripExpression(expression)
	for node != nil &&
		(ast.IsPropertyAccessExpression(node) || ast.IsCallExpression(node) || ast.IsElementAccessExpression(node)) {
		if ast.IsPropertyAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword {
			return node
		}
		node = StripExpression(node.Expression())
	}
	return node
}

// LibraryCall is { module, exported, method, tier } for a call, or nil. `method` is the called property
// name, nil when the export itself is called; for a namespace or whole-module binding,
// `fs.readFile()` gives exported 'readFile'. `call` is a CallExpression or NewExpression.
func LibraryCall(call *ast.Node, context *rule.Context) *model.LibraryCall {
	typeChecker := context.Checker
	callee := StripExpression(call.Expression())
	var access *ast.Node
	if ast.IsPropertyAccessExpression(callee) {
		access = callee
	}
	var method *string
	if access != nil {
		method = stringPointer(access.Name().Text())
	}
	if access == nil && ast.IsIdentifier(callee) {
		binding := ImportedFrom(callee, typeChecker)
		if binding != nil {
			return &model.LibraryCall{Module: stringPointer(binding.Module), Exported: binding.Exported, Method: nil, Tier: model.LibraryCallTierImport}
		}
	}
	var receiver *ast.Node
	if access != nil {
		receiver = StripExpression(access.Expression())
	}
	if receiver != nil {
		var direct *model.ModuleBinding
		if ast.IsIdentifier(receiver) {
			direct = ImportedFrom(receiver, typeChecker)
		}
		if direct != nil && direct.Exported != nil && *direct.Exported == "*" {
			return &model.LibraryCall{Module: stringPointer(direct.Module), Exported: method, Method: nil, Tier: model.LibraryCallTierImport}
		}
		if direct != nil {
			return &model.LibraryCall{Module: stringPointer(direct.Module), Exported: direct.Exported, Method: method, Tier: model.LibraryCallTierImport}
		}
		if IsRequireCall(receiver) {
			return &model.LibraryCall{Module: stringPointer(ModuleName(requireSpecifier(receiver))), Exported: method, Method: nil, Tier: model.LibraryCallTierImport}
		}
		annotated := DeclaredTypeImport(receiver, typeChecker)
		if annotated != nil {
			return &model.LibraryCall{Module: stringPointer(annotated.Module), Exported: annotated.Exported, Method: method, Tier: model.LibraryCallTierImport}
		}
		root := chainRoot(receiver)
		var rootBinding *model.ModuleBinding
		if root != nil && root != receiver {
			if ast.IsIdentifier(root) {
				rootBinding = ImportedFrom(root, typeChecker)
			} else {
				rootBinding = DeclaredTypeImport(root, typeChecker)
			}
		}
		if rootBinding != nil {
			return &model.LibraryCall{Module: stringPointer(rootBinding.Module), Exported: rootBinding.Exported, Method: method, Tier: model.LibraryCallTierImport}
		}
	}
	typed := typeTier(call, receiver, method, context)
	if typed != nil {
		return typed
	}
	if method != nil && *method != "" && isUniqueMethodName(*method) {
		return &model.LibraryCall{Module: nil, Exported: nil, Method: method, Tier: model.LibraryCallTierName}
	}
	return nil
}
