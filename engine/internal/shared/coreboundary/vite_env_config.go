// What a vite.config tells vite-env-missing-prefix about `import.meta.env`: the `envPrefix` list and
// the names `define` publishes. The config is parsed with bundled TypeScript, which native scans lack
// a parser for.
package coreboundary

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

type ViteEnvConfig struct {
	Prefixes     []string
	DefinedNames *jskit.Set[string]
}

const defaultVitePrefix = "VITE_"

// typescript-go requires a rooted file name; the TS names the file vite.config.ts and never reads the name back.
const viteConfigFileName = "/vite.config.ts"

// definedEnvMember has no \d, \s or /i, and Go's \w is ASCII like JavaScript's, so regexp matches the same text.
var definedEnvMember = regexp.MustCompile(`^import\.meta\.env\.([\w$]+)$`)

// propertyName returns ok=false where the TS returns undefined.
func propertyName(property *ast.Node) (string, bool) {
	key := property.Name()
	if key != nil && (ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) {
		return key.Text(), true
	}
	if key != nil && ast.IsComputedPropertyName(key) {
		expression := skipOuterExpressions(key.Expression())
		if ast.IsStringLiteralLike(expression) {
			return expression.Text(), true
		}
	}
	return "", false
}

// The last declaration wins. A spread or computed key later in the object can hide it. The result is the property,
// or unknown=true where the TS returns 'unknown'; both zero where it returns undefined.
func effectiveSetting(source *ast.Node, name string) (property *ast.Node, unknown bool) {
	properties := source.AsObjectLiteralExpression().Properties.Nodes
	for index := len(properties) - 1; index >= 0; index-- {
		candidate := properties[index]
		if ast.IsSpreadAssignment(candidate) {
			return nil, true
		}
		key, hasKey := propertyName(candidate)
		if hasKey && key == name {
			return candidate, false
		}
		if !hasKey && candidate.Name() != nil && ast.IsComputedPropertyName(candidate.Name()) {
			return nil, true
		}
	}
	return nil, false
}

// The envPrefix the config sets. An accessor or computed value can publish a different prefix. ok is false where the
// TS returns undefined.
func configuredPrefixes(source *ast.Node) ([]string, bool) {
	setting, unknown := effectiveSetting(source, "envPrefix")
	if setting == nil && !unknown {
		return []string{defaultVitePrefix}, true
	}
	if unknown || !ast.IsPropertyAssignment(setting) {
		return nil, false
	}
	value := skipOuterExpressions(setting.Initializer())
	items := []*ast.Node{value}
	if ast.IsArrayLiteralExpression(value) {
		items = value.AsArrayLiteralExpression().Elements.Nodes
	}
	prefixes := []string{}
	for _, item := range items {
		if !ast.IsStringLiteralLike(item) {
			return nil, false
		}
		// Tauri documents `TAURI_ENV_*`; Vite matches the text as a plain prefix.
		prefixes = append(prefixes, strings.TrimSuffix(item.Text(), "*"))
	}
	return prefixes, true
}

func isUndefinedReplacement(sourceFile *ast.Node, expression *ast.Node) bool {
	value := skipOuterExpressions(expression)
	if ast.IsVoidExpression(value) {
		return true
	}
	// Vite interprets a string replacement as source code, not as a string value.
	if ast.IsStringLiteralLike(value) {
		return strings.TrimFunc(value.Text(), jskit.IsWhitespace) == "undefined"
	}
	if !ast.IsIdentifier(value) || value.Text() != "undefined" {
		return false
	}
	return !hasNameUse(sourceFile, "undefined", func(identifier *ast.Node) bool {
		return identifier == value ||
			(ast.IsPropertyAssignment(identifier.Parent) && identifier.Parent.Initializer() == identifier)
	})
}

// The exact import.meta.env.NAME keys published by define. Other shapes leave the names unknown (ok is false).
func definedEnvNames(sourceFile *ast.Node, source *ast.Node) (*jskit.Set[string], bool) {
	setting, unknown := effectiveSetting(source, "define")
	names := jskit.NewSet[string]()
	if setting == nil && !unknown {
		return names, true
	}
	if unknown || !ast.IsPropertyAssignment(setting) {
		return nil, false
	}
	value := skipOuterExpressions(setting.Initializer())
	if !ast.IsObjectLiteralExpression(value) {
		return nil, false
	}
	for _, entry := range value.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsShorthandPropertyAssignment(entry) {
			continue
		}
		if !ast.IsPropertyAssignment(entry) {
			return nil, false
		}
		key, hasKey := propertyName(entry)
		if !hasKey {
			return nil, false
		}
		if member := definedEnvMember.FindStringSubmatch(key); member != nil {
			if isUndefinedReplacement(sourceFile, entry.Initializer()) {
				names.Delete(member[1])
			} else {
				names.Add(member[1])
			}
		} else if key == "import.meta.env" {
			return nil, false
		}
	}
	return names, true
}

func isImportedDefineConfig(source *ast.Node, callee *ast.Node) bool {
	namespaceCall := ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "defineConfig"
	imported := callee
	if namespaceCall {
		imported = skipOuterExpressions(callee.Expression())
	}
	if !ast.IsIdentifier(imported) {
		return false
	}
	for _, statement := range source.AsSourceFile().Statements.Nodes {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if !ast.IsStringLiteral(declaration.ModuleSpecifier) {
			continue
		}
		clause := declaration.ImportClause
		var bindings *ast.Node
		if clause != nil {
			bindings = clause.AsImportClause().NamedBindings
		}
		if declaration.ModuleSpecifier.Text() != "vite" || (clause != nil && clause.IsTypeOnly()) || bindings == nil {
			continue
		}
		if namespaceCall {
			if ast.IsNamespaceImport(bindings) && bindings.Name().Text() == imported.Text() {
				return true
			}
			continue
		}
		if !ast.IsNamedImports(bindings) {
			continue
		}
		for _, binding := range bindings.AsNamedImports().Elements.Nodes {
			importedName := binding.AsImportSpecifier().PropertyName
			if importedName == nil {
				importedName = binding.Name()
			}
			if !binding.IsTypeOnly() && binding.Name().Text() == imported.Text() && importedName.Text() == "defineConfig" {
				return true
			}
		}
	}
	return false
}

func hasNameUse(node *ast.Node, name string, allowed func(identifier *ast.Node) bool) bool {
	if ast.IsIdentifier(node) && node.Text() == name && !allowed(node) {
		return true
	}
	return node.ForEachChild(func(child *ast.Node) bool {
		return hasNameUse(child, name, allowed)
	})
}

func topLevelConstDeclarations(source *ast.Node) []*ast.Node {
	declarations := []*ast.Node{}
	for _, statement := range source.AsSourceFile().Statements.Nodes {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		declarationList := statement.AsVariableStatement().DeclarationList
		if declarationList.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		declarations = append(declarations, declarationList.AsVariableDeclarationList().Declarations.Nodes...)
	}
	return declarations
}

func requiresVite(node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	call := node.AsCallExpression()
	if !ast.IsIdentifier(call.Expression) || call.Expression.Text() != "require" {
		return false
	}
	arguments := call.Arguments.Nodes
	return len(arguments) == 1 && ast.IsStringLiteral(arguments[0]) && arguments[0].Text() == "vite"
}

func isRequiredDefineConfig(source *ast.Node, callee *ast.Node) bool {
	// Other direct require calls are ordinary imports. A local or aliased require is ambiguous.
	if hasNameUse(source, "require", func(identifier *ast.Node) bool {
		return ast.IsCallExpression(identifier.Parent) && identifier.Parent.Expression() == identifier
	}) {
		return false
	}

	namespaceCall := ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "defineConfig"
	binding := callee
	if namespaceCall {
		binding = skipOuterExpressions(callee.Expression())
	}
	if namespaceCall && requiresVite(binding) {
		return true
	}
	if !ast.IsIdentifier(binding) {
		return false
	}
	for _, declaration := range topLevelConstDeclarations(source) {
		name := declaration.Name()
		initializer := declaration.Initializer()
		if initializer == nil {
			continue
		}
		value := skipOuterExpressions(initializer)
		if namespaceCall {
			if ast.IsIdentifier(name) &&
				name.Text() == binding.Text() &&
				!hasNameUse(source, binding.Text(), func(identifier *ast.Node) bool { return identifier == name || identifier == binding }) &&
				requiresVite(value) {
				return true
			}
			continue
		}
		if ast.IsObjectBindingPattern(name) && requiresVite(value) {
			if destructuresDefineConfig(name, binding.Text()) {
				return true
			}
			continue
		}
		if ast.IsIdentifier(name) &&
			name.Text() == binding.Text() &&
			ast.IsPropertyAccessExpression(value) &&
			value.Name().Text() == "defineConfig" &&
			requiresVite(skipOuterExpressions(value.Expression())) {
			return true
		}
	}
	return false
}

// destructuresDefineConfig reports whether the pattern binds its `defineConfig` property to the name local, with no
// default value.
func destructuresDefineConfig(pattern *ast.Node, local string) bool {
	for _, element := range pattern.AsBindingPattern().Elements.Nodes {
		bindingElement := element.AsBindingElement()
		key := bindingElement.PropertyName
		if key == nil {
			key = element.Name()
		}
		if bindingElement.Initializer == nil &&
			bindingElement.DotDotDotToken == nil &&
			ast.IsIdentifier(element.Name()) &&
			element.Name().Text() == local &&
			(ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) &&
			key.Text() == "defineConfig" {
			return true
		}
	}
	return false
}

// commonJsExport returns nil where the TS returns undefined.
func commonJsExport(source *ast.Node) *ast.Node {
	for _, statement := range source.AsSourceFile().Statements.Nodes {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		assignment := skipOuterExpressions(statement.Expression())
		if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			continue
		}
		target := skipOuterExpressions(assignment.AsBinaryExpression().Left)
		if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "exports" {
			continue
		}
		receiver := skipOuterExpressions(target.Expression())
		if !ast.IsIdentifier(receiver) || receiver.Text() != "module" {
			continue
		}
		// A local module binding, alias or later mutation makes this assignment ambiguous.
		if hasNameUse(source, "module", func(identifier *ast.Node) bool { return identifier == receiver }) ||
			hasNameUse(source, "exports", func(identifier *ast.Node) bool { return identifier == target.Name() }) {
			return nil
		}
		return assignment.AsBinaryExpression().Right
	}
	return nil
}

// localConfigInitializer returns nil where the TS returns undefined.
func localConfigInitializer(source *ast.Node, receiver *ast.Node) *ast.Node {
	var declaration *ast.Node
	for _, candidate := range topLevelConstDeclarations(source) {
		name := candidate.Name()
		if ast.IsIdentifier(name) && name.Text() == receiver.Text() {
			declaration = candidate
			break
		}
	}
	if declaration == nil || declaration.Initializer() == nil ||
		hasNameUse(source, receiver.Text(), func(identifier *ast.Node) bool {
			return identifier == declaration.Name() || identifier == receiver
		}) {
		return nil
	}
	return skipOuterExpressions(declaration.Initializer())
}

// exportedConfigScope returns nil where the TS returns undefined.
func exportedConfigScope(source *ast.Node) *ast.Node {
	var assignment *ast.Node
	for _, statement := range source.AsSourceFile().Statements.Nodes {
		if ast.IsExportAssignment(statement) {
			assignment = statement
			break
		}
	}
	var config *ast.Node
	if assignment != nil {
		config = assignment.Expression()
	} else {
		config = commonJsExport(source)
	}
	if config == nil {
		return nil
	}
	expression := skipOuterExpressions(config)
	exported := expression
	if ast.IsCallExpression(expression) &&
		len(expression.Arguments()) == 1 &&
		(isImportedDefineConfig(source, skipOuterExpressions(expression.Expression())) ||
			(assignment == nil && isRequiredDefineConfig(source, skipOuterExpressions(expression.Expression())))) {
		exported = skipOuterExpressions(expression.Arguments()[0])
	}
	if ast.IsObjectLiteralExpression(exported) {
		return exported
	}
	if ast.IsIdentifier(exported) {
		initializer := localConfigInitializer(source, exported)
		if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
			return initializer
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(exported) && !ast.IsElementAccessExpression(exported) {
		return nil
	}
	receiver := skipOuterExpressions(exported.Expression())
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	var key *ast.Node
	if ast.IsPropertyAccessExpression(exported) {
		key = exported.Name()
	} else {
		key = exported.AsElementAccessExpression().ArgumentExpression
	}
	if !ast.IsIdentifier(key) && !ast.IsStringLiteralLike(key) {
		return nil
	}
	if ast.IsElementAccessExpression(exported) && !ast.IsStringLiteralLike(key) {
		return nil
	}
	options := localConfigInitializer(source, receiver)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	entry, unknown := effectiveSetting(options, key.Text())
	if entry == nil || unknown || !ast.IsPropertyAssignment(entry) {
		return nil
	}
	value := skipOuterExpressions(entry.Initializer())
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

// ReadViteEnvConfig returns nil when there is nothing to read. It parses config as vite.config.ts.
func ReadViteEnvConfig(config string) *ViteEnvConfig {
	sourceFile := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: viteConfigFileName, Path: tspath.Path(viteConfigFileName)},
		config,
		core.ScriptKindTS,
	)
	source := sourceFile.AsNode()
	if len(sourceFile.Statements.Nodes) == 0 {
		return &ViteEnvConfig{Prefixes: []string{defaultVitePrefix}, DefinedNames: jskit.NewSet[string]()}
	}
	scope := exportedConfigScope(source)
	if scope == nil {
		return nil
	}
	prefixes, ok := configuredPrefixes(scope)
	if !ok {
		return nil
	}
	definedNames, ok := definedEnvNames(source, scope)
	if !ok {
		return nil
	}
	return &ViteEnvConfig{Prefixes: prefixes, DefinedNames: definedNames}
}
