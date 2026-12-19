// Port of lib/security/exposure/client-env-config.ts.
// client-env-secret-exposed in config objects the build ships to the browser whole: Nuxt's
// `runtimeConfig.public` in nuxt.config, every key of Nuxt's app.config, and the exported object of
// an Angular `src/environments/environment*.ts`. Only the key name is reported, never its value.
package depsexposure

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// keyPath is KeyPath of client-env-config.ts.
type keyPath struct {
	keys []string
	root *ast.Node
}

// shippedConfig is ShippedConfig of client-env-config.ts.
type shippedConfig struct {
	where string
	// Nuxt fills an empty runtime config value from `NUXT_PUBLIC_*` at runtime; the other files ship as written.
	emptyIsPlaceholder bool
}

const ruleId = "client-env-secret-exposed"

var nuxtConfigFile = jsre.MustCompile(`(?:^|\/)nuxt\.config\.[cm]?[jt]s$`, "")
var nuxtAppConfigFile = jsre.MustCompile(`(?:^|\/)app\.config\.[cm]?[jt]s$`, "")
var angularEnvironmentFile = jsre.MustCompile(`(?:^|\/)src\/environments\/environment(?:\.[\w-]+)?\.ts$`, "")
var configFileName = jsre.MustCompile(`(?:nuxt|app)\.config\.[cm]?[jt]s$|environment[\w.-]*\.ts$`, "")

var nuxtPublicConfig = &shippedConfig{
	where:              "Nuxt's `runtimeConfig.public`, which Nuxt serializes into every page it renders",
	emptyIsPlaceholder: true,
}
var nuxtAppConfig = &shippedConfig{
	where:              "Nuxt's app.config, which is bundled into the client",
	emptyIsPlaceholder: false,
}
var angularEnvironment = &shippedConfig{
	where:              "an Angular environment file, which the build bundles into the client",
	emptyIsPlaceholder: false,
}

// isValuelessKind is `valuelessKinds.has(kind)`.
func isValuelessKind(kind ast.Kind) bool {
	switch kind {
	case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword, ast.KindVoidExpression,
		ast.KindNumericLiteral, ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression,
		ast.KindArrowFunction, ast.KindFunctionExpression:
		return true
	}
	return false
}

// `-1` and `+1` are numbers too.
func isSignedNumber(value *ast.Node) bool {
	if !ast.IsPrefixUnaryExpression(value) {
		return false
	}
	unary := value.AsPrefixUnaryExpression()
	return (unary.Operator == ast.KindMinusToken || unary.Operator == ast.KindPlusToken) &&
		ast.IsNumericLiteral(sharedmisc.UnwrapExpression(unary.Operand))
}

// keyName is keyName; ok is false where the TS returns undefined.
func keyName(name *ast.Node) (text string, ok bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	return "", false
}

var acronymBoundary = jsre.MustCompile(`([A-Z])([A-Z][a-z])`, "g")
var lowerUpperBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")
var dashOrDot = jsre.MustCompile(`[-.]`, "g")

// `stripeSecretKey` and `stripe-secret-key` read as `STRIPE_SECRET_KEY`, `clientIDSecret` as `CLIENT_ID_SECRET`.
func envStyleName(key string) string {
	joinGroups := func(match *jsre.Match) string {
		first, _ := match.Group(1)
		second, _ := match.Group(2)
		return first + "_" + second
	}
	named := acronymBoundary.Replace(key, joinGroups)
	named = lowerUpperBoundary.Replace(named, joinGroups)
	named = dashOrDot.Replace(named, func(match *jsre.Match) string { return "_" })
	return jskit.ToUpperCase(named)
}

// The object a property sits in, through `as const` and `satisfies` wrappers.
func holderOf(object *ast.Node) *ast.Node {
	node := object
	for {
		parent := tsx.Parent(node)
		if parent == nil || !ast.IsOuterExpression(parent, ast.OEKAll) || tsx.Unreparse(parent.Expression()) != node {
			return parent
		}
		node = parent
	}
}

func keyPathOf(property *ast.Node) *keyPath {
	keys := []string{}
	current := property
	for {
		key, ok := keyName(current.Name())
		if !ok {
			return nil
		}
		keys = append([]string{key}, keys...)
		holder := holderOf(current.Parent)
		if !ast.IsPropertyAssignment(holder) {
			return &keyPath{keys: keys, root: current.Parent}
		}
		current = holder
	}
}

func isCallArgument(root *ast.Node, calleeName string) bool {
	holder := holderOf(root)
	if !ast.IsCallExpression(holder) {
		return false
	}
	callee := tsx.Unreparse(holder.Expression())
	return ast.IsIdentifier(callee) && callee.Text() == calleeName
}

func isDefaultExport(root *ast.Node) bool {
	return ast.IsExportAssignment(holderOf(root))
}

// `export { environment }` and `export { environment as env }` export a constant declared without `export`.
func isListedExport(sourceFile *ast.SourceFile, name string) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsExportDeclaration(statement) {
			return false
		}
		declaration := statement.AsExportDeclaration()
		if declaration.IsTypeOnly || declaration.ModuleSpecifier != nil || declaration.ExportClause == nil ||
			!ast.IsNamedExports(declaration.ExportClause) {
			return false
		}
		return slices.ContainsFunc(declaration.ExportClause.AsNamedExports().Elements.Nodes, func(element *ast.Node) bool {
			return !element.AsExportSpecifier().IsTypeOnly && element.PropertyNameOrName().Text() == name
		})
	})
}

func isExportedConstant(root *ast.Node) bool {
	declaration := holderOf(root)
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsSourceFile(statement.Parent) {
		return false
	}
	if hasModifierOfKind(statement, ast.KindExportKeyword) {
		return true
	}
	return ast.IsIdentifier(declaration.Name()) && isListedExport(statement.Parent.AsSourceFile(), declaration.Name().Text())
}

// `runtimeConfig.public.<key>`, at the top level or under an environment override such as `$production`.
func isPublicRuntimeKey(keys []string) bool {
	start := slices.Index(keys, "runtimeConfig")
	if start < 0 {
		return false
	}
	overrides := keys[:start]
	atTop := !slices.ContainsFunc(overrides, func(key string) bool { return !strings.HasPrefix(key, "$") }) ||
		(len(overrides) == 2 && overrides[0] == "$env")
	return atTop && len(keys) > start+1 && keys[start+1] == "public" && len(keys) > start+2
}

func shippedConfigOf(fileSystem vfs.FS, located *keyPath, fileName string) *shippedConfig {
	file := system.NormalizeSlashes(fileName)
	if nuxtConfigFile.Test(file) {
		isConfig := isCallArgument(located.root, "defineNuxtConfig") || isDefaultExport(located.root)
		if isConfig && isPublicRuntimeKey(located.keys) && secexposure.ProjectDeclares(fileSystem, fileName, "nuxt") {
			return nuxtPublicConfig
		}
		return nil
	}
	if nuxtAppConfigFile.Test(file) {
		isConfig := isCallArgument(located.root, "defineAppConfig") || isDefaultExport(located.root)
		if isConfig && secexposure.ProjectDeclares(fileSystem, fileName, "nuxt") {
			return nuxtAppConfig
		}
		return nil
	}
	if angularEnvironmentFile.Test(file) && isExportedConstant(located.root) {
		if secexposure.ProjectDeclares(fileSystem, fileName, "@angular/core") {
			return angularEnvironment
		}
		return nil
	}
	return nil
}

// A key that names a section, a flag or a number holds no secret.
func holdsValue(initializer *ast.Node, emptyIsPlaceholder bool, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(initializer)
	if isValuelessKind(value.Kind) || isSignedNumber(value) {
		return false
	}
	if coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return false
	}
	return emptyIsPlaceholder || !ast.IsStringLiteralLike(value) || jskit.Trim(value.Text()) != ""
}

// destructuredValue is the value an unrenamed const binding copies from an object literal, including its default.
// Both results nil is TS undefined; isNull true is TS null (the binding keeps no value).
func destructuredValue(binding *ast.Node, typeChecker *checker.Checker) (value *ast.Node, isNull bool) {
	pattern := binding.Parent
	element := binding.AsBindingElement()
	if !ast.IsObjectBindingPattern(pattern) || !ast.IsIdentifier(binding.Name()) ||
		element.PropertyName != nil || element.DotDotDotToken != nil {
		return nil, false
	}
	variable := pattern.Parent
	if !ast.IsVariableDeclaration(variable) || !coresyntaxast.IsConstDeclaration(variable) || variable.Initializer() == nil {
		return nil, false
	}
	source := sharedmisc.UnwrapExpression(variable.Initializer())
	if !ast.IsObjectLiteralExpression(source) {
		return nil, false
	}
	// Setting a literal's prototype can make an apparently absent own property available through inheritance.
	if slices.ContainsFunc(source.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		key, ok := keyName(property.Name())
		return ok && key == "__proto__"
	}) {
		return nil, false
	}
	property, unknown := coresyntaxast.EffectiveProperty(source, binding.Name().Text(),
		&coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil && !unknown {
		if element.Initializer != nil {
			return element.Initializer, false
		}
		return nil, true
	}
	if unknown {
		return nil, false
	}
	var initializer *ast.Node
	if ast.IsPropertyAssignment(property) {
		initializer = property.Initializer()
	} else if ast.IsShorthandPropertyAssignment(property) {
		initializer = property.Name()
	}
	if initializer == nil {
		return nil, false
	}
	propertyValue := sharedmisc.UnwrapExpression(initializer)
	usesDefault := ast.IsVoidExpression(propertyValue) || coresyntaxast.IsUnshadowedGlobal(propertyValue, "undefined", typeChecker)
	if usesDefault {
		if element.Initializer != nil {
			return element.Initializer, false
		}
		return propertyValue, false
	}
	return propertyValue, false
}

func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

func couldRunBeforeCapture(node *ast.Node, capture *ast.Node, typeChecker *checker.Checker) bool {
	file := ast.GetSourceFileOfNode(capture)
	if ast.GetSourceFileOfNode(node) != file || tsx.FindAncestor(capture, ast.IsFunctionLike) != nil {
		return true
	}
	position := startOf(capture)
	writer := tsx.FindAncestor(node, ast.IsFunctionLike)
	if writer == nil {
		return startOf(node) < position
	}
	if !ast.IsFunctionDeclaration(writer) || writer.Name() == nil ||
		ast.GetCombinedModifierFlags(writer)&(ast.ModifierFlagsExport|ast.ModifierFlagsDefault) != 0 ||
		isListedExport(file, writer.Name().Text()) {
		return true
	}
	// A private named function needs a pre-capture use or a referrer whose execution order is unknown.
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(writer.Name(), file.AsNode(), typeChecker), func(use *ast.Node) bool {
		if writer.Pos() <= use.Pos() && use.End() <= writer.End() {
			return false
		}
		return startOf(use) < position || tsx.FindAncestor(use, ast.IsFunctionLike) != nil
	})
}

func directAssignment(reference *ast.Node) *ast.Node {
	assignment := tsx.Parent(reference)
	if ast.IsBinaryExpression(assignment) &&
		tsx.Unreparse(assignment.AsBinaryExpression().Left) == reference &&
		assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return assignment
	}
	return nil
}

func lastModuleAssignment(references []*ast.Node, capture *ast.Node) *ast.Node {
	if tsx.FindAncestor(capture, ast.IsFunctionLike) != nil {
		return nil
	}
	var latest *ast.Node
	for _, reference := range references {
		assignment := directAssignment(reference)
		if assignment != nil &&
			ast.IsExpressionStatement(assignment.Parent) &&
			assignment.Parent.Parent == ast.GetSourceFileOfNode(capture).AsNode() &&
			assignment.End() <= startOf(capture) &&
			(latest == nil || assignment.End() > latest.End()) {
			latest = assignment
		}
	}
	return latest
}

// beforeLastAssignment: assignedAt is nil where the TS has undefined.
func beforeLastAssignment(node *ast.Node, assignedAt *int) bool {
	return assignedAt != nil && startOf(node) < *assignedAt && tsx.FindAncestor(node, ast.IsFunctionLike) == nil
}

func mayBeWrittenBeforeCapture(references []*ast.Node, capture *ast.Node, config *shippedConfig, typeChecker *checker.Checker, assignedAt *int) bool {
	return slices.ContainsFunc(references, func(reference *ast.Node) bool {
		if !ast.IsAssignmentTarget(reference) ||
			beforeLastAssignment(reference, assignedAt) ||
			!couldRunBeforeCapture(reference, capture, typeChecker) {
			return false
		}
		assignment := directAssignment(reference)
		return assignment == nil || holdsValue(assignment.AsBinaryExpression().Right, config.emptyIsPlaceholder, typeChecker)
	})
}

func isUnresolvedWithoutInitializer(declaration *ast.Node) bool {
	source := ast.GetSourceFileOfNode(declaration)
	if source.IsDeclarationFile || !ast.IsExternalModule(source) {
		return true
	}
	statement := declaration.Parent.Parent
	return ast.IsVariableStatement(statement) && hasModifierOfKind(statement, ast.KindDeclareKeyword)
}

// An import, parameter or other unresolved value still ships whatever it holds.
func shorthandHoldsValue(node *ast.Node, config *shippedConfig, typeChecker *checker.Checker) bool {
	var declarations []*ast.Node
	if symbol := typeChecker.GetShorthandAssignmentValueSymbol(node); symbol != nil {
		declarations = symbol.Declarations
	}
	if len(declarations) == 0 {
		return true
	}
	declaration := declarations[0]
	if ast.IsVariableDeclaration(declaration) {
		var writes []*ast.Node
		if ast.IsIdentifier(declaration.Name()) && !coresyntaxast.IsConstDeclaration(declaration) {
			writes = coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(node).AsNode(), typeChecker)
		}
		last := lastModuleAssignment(writes, node)
		var lastStart *int
		if last != nil {
			start := startOf(last)
			lastStart = &start
		}
		initializedWithValue := (last == nil && declaration.Initializer() == nil && isUnresolvedWithoutInitializer(declaration)) ||
			slices.ContainsFunc(declarations, func(candidate *ast.Node) bool {
				return ast.IsVariableDeclaration(candidate) &&
					candidate.Initializer() != nil &&
					!beforeLastAssignment(candidate, lastStart) &&
					couldRunBeforeCapture(candidate, node, typeChecker) &&
					holdsValue(candidate.Initializer(), config.emptyIsPlaceholder, typeChecker)
			})
		return initializedWithValue || mayBeWrittenBeforeCapture(writes, node, config, typeChecker, lastStart)
	}
	var initializer *ast.Node
	isNull := false
	if ast.IsBindingElement(declaration) {
		initializer, isNull = destructuredValue(declaration, typeChecker)
	}
	if isNull {
		return false
	}
	return initializer == nil || holdsValue(initializer, config.emptyIsPlaceholder, typeChecker)
}

// CheckConfigProperty is checkConfigProperty of client-env-config.ts (Namespace.checkConfigProperty). The node is a
// PropertyAssignment or ShorthandPropertyAssignment.
func CheckConfigProperty(node *ast.Node, context *rule.Context) {
	key, ok := keyName(node.Name())
	if !ok || !IsSecretEnvName(envStyleName(key)) {
		return
	}
	fileName := context.File.FileName()
	if !configFileName.Test(fileName) {
		return
	}
	located := keyPathOf(node)
	var config *shippedConfig
	if located != nil {
		config = shippedConfigOf(context.FS(), located, fileName)
	}
	if config == nil {
		return
	}
	var hasValue bool
	if ast.IsShorthandPropertyAssignment(node) {
		hasValue = shorthandHoldsValue(node, config, context.Checker)
	} else {
		hasValue = holdsValue(node.Initializer(), config.emptyIsPlaceholder, context.Checker)
	}
	if !hasValue {
		return
	}
	context.Report(
		node,
		ruleId,
		"`"+key+"` is a secret-named key in "+config.where+", so anyone can read its value in the browser. Keep the secret in server-only config, and rotate it if it has shipped.",
		"",
		nil,
	)
}
