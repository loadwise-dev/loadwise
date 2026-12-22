package migrations

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of extract-code-discovery.ts: the framework of a migration module, its `up` functions and whether they run
// in a transaction by default.

var (
	typeormSignature   = jsre.MustCompile(`\bMigrationInterface\b|\bQueryRunner\b|\bqueryRunner\b`, "")
	sequelizeSignature = jsre.MustCompile(`\bqueryInterface\b|\bQueryInterface\b`, "")
	knexSignature      = jsre.MustCompile(`\bknex\b|\bKnex\b`, "")
	// `@mikro-orm/migrations`, or a framework re-export such as Medusa's `@medusajs/framework/mikro-orm/migrations`.
	mikroOrmImport   = jsre.MustCompile(`\bfrom\s+['"][^'"]*mikro-orm\/migrations['"]`, "")
	mikroOrmClass    = jsre.MustCompile(`\bextends\s+Migration\b`, "")
	typescriptModule = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
)

// parseMigrationModule is ts.createSourceFile(file, text, ScriptTarget.Latest, true, scriptKindFor(file)).
func parseMigrationModule(file string, text string) *ast.SourceFile {
	scriptKind := core.ScriptKindJS
	if typescriptModule.Test(file) {
		scriptKind = core.ScriptKindTS
	}
	return parseModule(file, text, scriptKind)
}

func parseModule(file string, text string, scriptKind core.ScriptKind) *ast.SourceFile {
	name := tspath.NormalizeSlashes(file)
	if !tspath.IsRootedDiskPath(name) {
		name = "/" + name
	}
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.ToPath(name, "/", false)}
	return parser.ParseSourceFile(options, text, scriptKind)
}

func detectFramework(text string) string {
	switch {
	case mikroOrmImport.Test(text) && mikroOrmClass.Test(text):
		return "mikro-orm"
	case typeormSignature.Test(text):
		return "typeorm"
	case sequelizeSignature.Test(text):
		return "sequelize"
	case knexSignature.Test(text):
		return "knex"
	}
	return "unknown"
}

// propertyName is the text of an identifier, string literal or private name; ok is false for any other name.
func propertyName(name *ast.Node) (string, bool) {
	if name == nil {
		return "", false
	}
	switch name.Kind {
	case ast.KindIdentifier, ast.KindStringLiteral, ast.KindPrivateIdentifier:
		return name.Text(), true
	}
	return "", false
}

func hasPropertyName(node *ast.Node, want string) bool {
	name, ok := propertyName(node.Name())
	return ok && name == want
}

func isFunctionLike(node *ast.Node) bool {
	if node == nil {
		return false
	}
	switch node.Kind {
	case ast.KindFunctionExpression, ast.KindArrowFunction, ast.KindMethodDeclaration, ast.KindFunctionDeclaration:
		return true
	}
	return false
}

func identifierText(node *ast.Node) (string, bool) {
	if node != nil && node.Kind == ast.KindIdentifier {
		return node.Text(), true
	}
	return "", false
}

func isNamedIdentifier(node *ast.Node, want string) bool {
	name, ok := identifierText(node)
	return ok && name == want
}

func isModuleExports(target *ast.Node) bool {
	return target.Kind == ast.KindPropertyAccessExpression && target.AsPropertyAccessExpression().Name().Text() == "exports" &&
		isNamedIdentifier(target.Expression(), "module")
}

func isExportsMember(expression *ast.Node, member string) bool {
	if expression.Kind != ast.KindPropertyAccessExpression || expression.AsPropertyAccessExpression().Name().Text() != member {
		return false
	}
	target := expression.Expression()
	if name, ok := identifierText(target); ok {
		return name == "exports"
	}
	return isModuleExports(target)
}

func hasExportModifier(node *ast.Node) bool {
	modifiers := node.Modifiers()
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

func isAssignment(node *ast.Node) bool {
	return node.Kind == ast.KindBinaryExpression && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

func forEachChild(node *ast.Node, visit func(*ast.Node)) {
	node.ForEachChild(func(child *ast.Node) bool {
		visit(child)
		return false
	})
}

type upFunction struct {
	fn    *ast.Node
	owner *ast.Node
}

// findUpFunctions finds `up` as a class method, an object-literal member, `exports.up = ...` or an exported
// function or const.
func findUpFunctions(sourceFile *ast.SourceFile) []upFunction {
	found := []upFunction{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		switch {
		case (node.Kind == ast.KindMethodDeclaration || node.Kind == ast.KindPropertyAssignment) && hasPropertyName(node, "up"):
			target := node
			if node.Kind == ast.KindPropertyAssignment {
				target = node.Initializer()
			}
			if isFunctionLike(target) {
				found = append(found, upFunction{fn: target, owner: node.Parent})
			}
		case node.Kind == ast.KindPropertyDeclaration && hasPropertyName(node, "up") && isFunctionLike(node.Initializer()):
			found = append(found, upFunction{fn: node.Initializer(), owner: node.Parent})
		case node.Kind == ast.KindShorthandPropertyAssignment && node.Name().Text() == "up":
			if declared := findDeclaration(node, "up"); declared != nil {
				found = append(found, upFunction{fn: declared, owner: node.Parent})
			}
		case node.Kind == ast.KindFunctionDeclaration && node.Name() != nil && node.Name().Text() == "up" && hasExportModifier(node):
			found = append(found, upFunction{fn: node, owner: sourceFile.AsNode()})
		case node.Kind == ast.KindVariableStatement && hasExportModifier(node):
			for _, declaration := range node.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if tsx.Text(sourceFile, declaration.Name()) == "up" && isFunctionLike(declaration.Initializer()) {
					found = append(found, upFunction{fn: declaration.Initializer(), owner: sourceFile.AsNode()})
				}
			}
		case isAssignment(node) && isExportsMember(node.AsBinaryExpression().Left, "up") && isFunctionLike(node.AsBinaryExpression().Right):
			found = append(found, upFunction{fn: node.AsBinaryExpression().Right, owner: sourceFile.AsNode()})
		}
		forEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return found
}

func isFalseLiteral(node *ast.Node) bool {
	current := tsx.Unreparse(node)
	for current != nil && (current.Kind == ast.KindAsExpression || current.Kind == ast.KindParenthesizedExpression) {
		current = tsx.Unreparse(current.Expression())
	}
	return current != nil && current.Kind == ast.KindFalseKeyword
}

func isTrueKeyword(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindTrueKeyword
}

func isFalseKeyword(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindFalseKeyword
}

// objectProperty is the property assignment named `name` of an object literal.
func objectProperty(objectLiteral *ast.Node, name string) *ast.Node {
	if objectLiteral == nil || objectLiteral.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	for _, property := range objectLiteral.Properties() {
		if property.Kind == ast.KindPropertyAssignment && hasPropertyName(property, name) {
			return property
		}
	}
	return nil
}

// propertyInitializer is objectProperty(objectLiteral, name)?.initializer.
func propertyInitializer(objectLiteral *ast.Node, name string) *ast.Node {
	if property := objectProperty(objectLiteral, name); property != nil {
		return property.Initializer()
	}
	return nil
}

func typeormClassDisablesTransaction(owner *ast.Node) bool {
	if owner == nil || !ast.IsClassLike(owner) {
		return false
	}
	for _, member := range owner.Members() {
		if member.Kind == ast.KindPropertyDeclaration && hasPropertyName(member, "transaction") && isFalseLiteral(member.Initializer()) {
			return true
		}
	}
	return false
}

func knexConfigExport(statement *ast.Node) *ast.Node {
	switch {
	case statement.Kind == ast.KindVariableStatement && hasExportModifier(statement):
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if isNamedIdentifier(declaration.Name(), "config") {
				return declaration.Initializer()
			}
		}
	case statement.Kind == ast.KindExportDeclaration:
		exported := statement.AsExportDeclaration()
		if exported.ModuleSpecifier != nil || exported.IsTypeOnly {
			return nil
		}
		if exported.ExportClause == nil || exported.ExportClause.Kind != ast.KindNamedExports {
			return nil
		}
		for _, entry := range exported.ExportClause.Elements() {
			specifier := entry.AsExportSpecifier()
			if specifier.IsTypeOnly || entry.Name().Text() != "config" {
				continue
			}
			local := entry.Name()
			if specifier.PropertyName != nil {
				local = specifier.PropertyName
			}
			return findDeclaration(entry, local.Text())
		}
	case statement.Kind == ast.KindExpressionStatement:
		return knexCommonJSConfig(statement.Expression())
	}
	return nil
}

func knexCommonJSConfig(assignment *ast.Node) *ast.Node {
	if !isAssignment(assignment) {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	if isExportsMember(binary.Left, "config") {
		return binary.Right
	}
	if !isModuleExports(binary.Left) {
		return nil
	}
	exported := unwrapExpression(binary.Right)
	if exported == nil || exported.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	for _, member := range exported.Properties() {
		if !hasPropertyName(member, "config") {
			continue
		}
		switch member.Kind {
		case ast.KindShorthandPropertyAssignment:
			return member.Name()
		case ast.KindPropertyAssignment:
			return member.Initializer()
		}
		return nil
	}
	return nil
}

func knexDisablesTransaction(sourceFile *ast.SourceFile) bool {
	for _, statement := range sourceFile.Statements.Nodes {
		value := unwrapExpression(knexConfigExport(statement))
		config := value
		if name, ok := identifierText(value); ok {
			config = unwrapExpression(findDeclaration(value, name))
		}
		if isFalseLiteral(propertyInitializer(config, "transaction")) {
			return true
		}
	}
	return false
}

// MikroORM runs each migration in a transaction unless the class overrides `isTransactional()` to return false.
func mikroOrmClassDisablesTransaction(owner *ast.Node) bool {
	if owner == nil || !ast.IsClassLike(owner) {
		return false
	}
	for _, member := range owner.Members() {
		if member.Kind != ast.KindMethodDeclaration || !hasPropertyName(member, "isTransactional") || member.Body() == nil {
			continue
		}
		for _, statement := range member.Body().Statements() {
			if statement.Kind == ast.KindReturnStatement && isFalseLiteral(statement.Expression()) {
				return true
			}
		}
	}
	return false
}

func defaultTransaction(framework string, owner *ast.Node, sourceFile *ast.SourceFile) bool {
	switch framework {
	case "mikro-orm":
		return !mikroOrmClassDisablesTransaction(owner)
	case "typeorm":
		return !typeormClassDisablesTransaction(owner)
	case "knex":
		return !knexDisablesTransaction(sourceFile)
	}
	return false
}

// findDeclaration finds a `const name = <initializer>` or function declaration visible from `node` by walking the
// enclosing scopes of the bound syntax tree. The result is nil where the TypeScript returns undefined.
func findDeclaration(node *ast.Node, name string) *ast.Node {
	binder.BindSourceFile(ast.GetSourceFileOfNode(node))
	for scope := node.Parent; scope != nil; scope = scope.Parent {
		local := scope.Locals()[name]
		if local == nil {
			continue
		}
		binding := local
		if local.ExportSymbol != nil {
			binding = local.ExportSymbol
		}
		if binding.Flags&(ast.SymbolFlagsValue|ast.SymbolFlagsAlias) == 0 {
			continue
		}
		declaration := binding.ValueDeclaration
		if declaration != nil && declaration.Kind == ast.KindFunctionDeclaration {
			return declaration
		}
		if declaration != nil && declaration.Kind == ast.KindVariableDeclaration && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
			return declaration.Initializer()
		}
		return nil
	}
	return nil
}

func unwrapExpression(node *ast.Node) *ast.Node {
	current := tsx.Unreparse(node)
	for current != nil {
		switch current.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression, ast.KindTypeAssertionExpression:
			current = tsx.Unreparse(current.Expression())
			continue
		}
		return current
	}
	return nil
}
