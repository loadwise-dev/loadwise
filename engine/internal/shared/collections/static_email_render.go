// Port of lib/performance/frontend/static-email-render.ts.
package collections

import (
	stdcontext "context"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const StaticEmailContext = "The observed email template registry passes this component to renderToStaticMarkup. Static HTML has no mounted subtree to remount. Check for interactive consumers outside this scan."

// Never mutated after initialisation.
var emailFileName = jsre.MustCompile(`Email\.[jt]sx$`, "i")
var nodeModulesFolder = jsre.MustCompile(`[/\\]node_modules[/\\]`, "i")
var loaderCall = jsre.MustCompile(`\bimport\s*[(/]|\brequire\b`, "")

func hasNodeModulesFolder(file string) bool {
	return strings.Contains(file, "_") && nodeModulesFolder.Test(file)
}

func emailSource(file string) bool {
	return emailFileName.Test(file) && !hasNodeModulesFolder(file)
}

func staticRenderer(name *ast.Node, typeChecker *checker.Checker) bool {
	access := sharedmisc.SingleUseConstValue(name, typeChecker, nil)
	if access == nil || access.Kind != ast.KindPropertyAccessExpression || access.Name().Text() != "default" {
		return false
	}
	awaited := sharedmisc.UnwrapExpression(access.Expression())
	if awaited.Kind != ast.KindAwaitExpression || awaited.Expression().Kind != ast.KindCallExpression {
		return false
	}
	call := awaited.Expression()
	arguments := tsx.Arguments(call)
	return call.Expression().Kind == ast.KindImportKeyword &&
		len(arguments) == 1 &&
		arguments[0].Kind == ast.KindStringLiteral &&
		arguments[0].Text() == "react-dom/server"
}

// A local export specifier can resolve to the exported alias instead of the original binding.
func reexported(name *ast.Node) bool {
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(name).AsNode()) {
		if statement.Kind != ast.KindExportDeclaration {
			continue
		}
		exportDeclaration := statement.AsExportDeclaration()
		if exportDeclaration.ModuleSpecifier != nil ||
			exportDeclaration.IsTypeOnly ||
			exportDeclaration.ExportClause == nil ||
			exportDeclaration.ExportClause.Kind != ast.KindNamedExports {
			continue
		}
		for _, specifier := range exportDeclaration.ExportClause.AsNamedExports().Elements.Nodes {
			exported := specifier.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = specifier.Name()
			}
			if !specifier.AsExportSpecifier().IsTypeOnly && exported.Text() == name.Text() {
				return true
			}
		}
	}
	return false
}

func runtimeReferences(name *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var references []*ast.Node
	for _, reference := range coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), typeChecker) {
		if !sharedmisc.IsTypeOnlyReference(reference) {
			references = append(references, reference)
		}
	}
	return references
}

func staticRegistryUse(statement *ast.Node, typeChecker *checker.Checker) bool {
	importClause := statement.AsImportDeclaration().ImportClause
	var binding *ast.Node
	if importClause != nil {
		binding = importClause.AsImportClause().NamedBindings
	}
	if binding == nil || binding.Kind != ast.KindNamespaceImport || importClause.Name() != nil || reexported(binding.Name()) {
		return false
	}
	uses := runtimeReferences(binding.Name(), typeChecker)
	if len(uses) != 1 {
		return false
	}
	read := tsx.Parent(uses[0])
	if read.Kind != ast.KindElementAccessExpression || tsx.Unreparse(read.Expression()) != uses[0] ||
		read.AsElementAccessExpression().ArgumentExpression.Kind != ast.KindIdentifier {
		return false
	}
	var key *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(read.AsElementAccessExpression().ArgumentExpression); symbol != nil {
		key = symbol.ValueDeclaration
	}
	if key == nil || key.Kind != ast.KindParameter {
		return false
	}
	keyTypeNode := tsx.DeclaredType(key)
	if keyTypeNode == nil || key.Initializer() != nil {
		return false
	}
	keyType := keyTypeNode
	if keyTypeNode.Kind == ast.KindTypeReference {
		keyType = nil
		if symbol := typeChecker.GetSymbolAtLocation(keyTypeNode.AsTypeReferenceNode().TypeName); symbol != nil && len(symbol.Declarations) > 0 {
			keyType = symbol.Declarations[0]
		}
	}
	constraint := keyType
	if keyType != nil && keyType.Kind == ast.KindTypeParameter {
		constraint = keyType.AsTypeParameterDeclaration().Constraint
	}
	if constraint == nil ||
		constraint.Kind != ast.KindTypeOperator ||
		constraint.AsTypeOperatorNode().Operator != ast.KindKeyOfKeyword ||
		constraint.AsTypeOperatorNode().Type.Kind != ast.KindTypeQuery ||
		typeChecker.GetSymbolAtLocation(constraint.AsTypeOperatorNode().Type.AsTypeQueryNode().ExprName) != typeChecker.GetSymbolAtLocation(binding.Name()) {
		return false
	}
	local := tsx.Parent(read)
	if local.Kind != ast.KindVariableDeclaration || local.Name().Kind != ast.KindIdentifier {
		return false
	}
	calls := runtimeReferences(local.Name(), typeChecker)
	if len(calls) != 1 || sharedmisc.SingleUseConstValue(calls[0], typeChecker, nil) != read {
		return false
	}
	render := tsx.Parent(calls[0])
	if render.Kind != ast.KindCallExpression || tsx.Unreparse(render.Expression()) != calls[0] {
		return false
	}
	output := tsx.Parent(render)
	if output.Kind != ast.KindCallExpression {
		return false
	}
	outputArguments := tsx.Arguments(output)
	if len(outputArguments) == 0 || tsx.Unreparse(outputArguments[0]) != render {
		return false
	}
	method := output.Expression()
	return method.Kind == ast.KindPropertyAccessExpression &&
		method.Name().Text() == "renderToStaticMarkup" &&
		method.Expression().Kind == ast.KindIdentifier &&
		staticRenderer(method.Expression(), typeChecker)
}

// consumers maps a source file to the single import or export declaration that loads it; a nil value is the TS null (a
// file with several consumers or a dynamic load).
type consumers map[*ast.SourceFile]*ast.Node

type consumerIndex struct {
	consumers consumers
	uncertain bool
}

// consumersByProgram is `consumersByProgram`; the index belongs to the goroutine that analyses the program.
var consumersByProgram = rule.NewKey[*consumerIndex]("collections.consumers-by-program")

// toolingSourceFiles is `program.getToolingSourceFiles?.() ?? ...` of the native adapter: the source inputs outside
// node_modules.
func toolingSourceFiles(program *compiler.Program) []*ast.SourceFile {
	var files []*ast.SourceFile
	for _, file := range program.GetSourceFiles() {
		if coresyntaxast.IsSourceInput(file.FileName()) && !hasNodeModulesFolder(file.FileName()) {
			files = append(files, file)
		}
	}
	return files
}

func isLoader(callee *ast.Node) bool {
	if callee.Kind == ast.KindImportKeyword {
		return true
	}
	reference := sharedmisc.UnwrapExpression(callee)
	if reference.Kind == ast.KindIdentifier {
		return reference.Text() == "require"
	}
	if reference.Kind != ast.KindPropertyAccessExpression && reference.Kind != ast.KindElementAccessExpression {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(reference)
	return ok && name == "require" &&
		reference.Expression().Kind == ast.KindIdentifier &&
		reference.Expression().Text() == "module"
}

// Each boundary in \brequire\b needs only one adjacent rune. Keep both for regexp2
// so fields named "required" do not trigger a full-file regexp.
func hasRequireKeyword(text string) bool {
	const keyword = "require"
	for offset := 0; ; {
		relative := strings.Index(text[offset:], keyword)
		if relative < 0 {
			return false
		}
		start := offset + relative
		offset = start + len(keyword)
		_, before := utf8.DecodeLastRuneInString(text[:start])
		_, after := utf8.DecodeRuneInString(text[offset:])
		if loaderCall.Test(text[start-before : offset+after]) {
			return true
		}
	}
}

// Most files have only static imports. A slash admits comments between import and the opening parenthesis.
func hasLoaderCall(text string) bool {
	if hasRequireKeyword(text) {
		return true
	}
	for remaining := text; ; {
		_, suffix, found := strings.Cut(remaining, "import")
		if !found {
			return false
		}
		remaining = jskit.TrimStart(suffix)
		if strings.HasPrefix(remaining, "(") || strings.HasPrefix(remaining, "/") {
			return loaderCall.Test(text)
		}
	}
}

func unknownConsumer(file *ast.SourceFile, known consumers, typeChecker *checker.Checker) bool {
	if !hasLoaderCall(file.Text()) {
		return false
	}
	uncertain := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression && isLoader(node.Expression()) {
			arguments := tsx.Arguments(node)
			if len(arguments) == 0 || !ast.IsStringLiteralLike(arguments[0]) {
				uncertain = true
				return
			}
			spec := arguments[0]
			var target *ast.Node
			if symbol := typeChecker.GetSymbolAtLocation(spec); symbol != nil && len(symbol.Declarations) > 0 {
				target = symbol.Declarations[0]
			}
			if target != nil && target.Kind == ast.KindSourceFile {
				known[target.AsSourceFile()] = nil
			}
			// require() may lack a symbol even when a local module exists.
			if strings.HasPrefix(spec.Text(), ".") && target == nil {
				uncertain = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(file.AsNode())
	return uncertain
}

func erased(statement *ast.Node, verbatim bool) bool {
	if statement.Kind == ast.KindImportDeclaration {
		clause := statement.AsImportDeclaration().ImportClause
		if clause != nil && clause.IsTypeOnly() {
			return true
		}
		var named *ast.Node
		if clause != nil {
			named = clause.AsImportClause().NamedBindings
		}
		return !verbatim &&
			(clause == nil || clause.Name() == nil) &&
			named != nil &&
			named.Kind == ast.KindNamedImports &&
			len(named.AsNamedImports().Elements.Nodes) > 0 &&
			allTypeOnly(named.AsNamedImports().Elements.Nodes)
	}
	named := statement.AsExportDeclaration().ExportClause
	return statement.AsExportDeclaration().IsTypeOnly ||
		(!verbatim &&
			named != nil &&
			named.Kind == ast.KindNamedExports &&
			len(named.AsNamedExports().Elements.Nodes) > 0 &&
			allTypeOnly(named.AsNamedExports().Elements.Nodes))
}

// allTypeOnly is `elements.every((e) => e.isTypeOnly)`.
func allTypeOnly(elements []*ast.Node) bool {
	for _, element := range elements {
		if !element.IsTypeOnly() {
			return false
		}
	}
	return true
}

// Build the reverse import index only for programs that include email templates.
// A second runtime consumer or a dynamic load can mount the template interactively.
func indexConsumers(program *rule.Program, typeChecker *checker.Checker) *consumerIndex {
	return consumersByProgram.InProgram(program, func() *consumerIndex {
		known := consumers{}
		verbatim := program.TS.Options().VerbatimModuleSyntax.IsTrue()
		files := toolingSourceFiles(program.TS)
		var imports []*ast.Node
		var specs []*ast.Node
		uncertain := false
		for _, file := range files {
			if file.IsDeclarationFile {
				continue
			}
			if unknownConsumer(file, known, typeChecker) {
				uncertain = true
			}
			for _, statement := range tsx.Statements(file.AsNode()) {
				if statement.Kind == ast.KindImportEqualsDeclaration && !statement.IsTypeOnly() {
					uncertain = true
					continue
				}
				if statement.Kind != ast.KindImportDeclaration && statement.Kind != ast.KindExportDeclaration {
					continue
				}
				if erased(statement, verbatim) {
					continue
				}
				moduleSpecifier := statement.ModuleSpecifier()
				if moduleSpecifier == nil {
					continue
				}
				imports = append(imports, statement)
				specs = append(specs, moduleSpecifier)
			}
		}
		for index, statement := range imports {
			var declarations []*ast.Node
			if symbol := typeChecker.GetSymbolAtLocation(specs[index]); symbol != nil {
				declarations = symbol.Declarations
			}
			if len(declarations) == 0 {
				continue
			}
			target := declarations[0]
			if target.Kind != ast.KindSourceFile || target.AsSourceFile().IsDeclarationFile {
				continue
			}
			_, alreadyConsumed := known[target.AsSourceFile()]
			mixed := alreadyConsumed || len(declarations) != 1 || sharedmisc.HasUseClientDirective(ast.GetSourceFileOfNode(statement))
			if mixed {
				known[target.AsSourceFile()] = nil
			} else {
				known[target.AsSourceFile()] = statement
			}
		}
		return &consumerIndex{consumers: known, uncertain: uncertain}
	})
}

// A workspace may load the same template through the same renderer in many projects.
// Compare the actual import sites without retaining compiler objects across programs. route is nil for undefined.
func RecordEmailUses(program *compiler.Program, record func(file string, route *string)) {
	var candidates []string
	for _, file := range program.GetSourceFiles() {
		if emailSource(file.FileName()) {
			candidates = append(candidates, file.FileName())
		}
	}
	if len(candidates) == 0 {
		return
	}
	engineProgram := rule.ProgramOf(program)
	typeChecker := engineProgram.Checker
	if typeChecker == nil {
		var release func()
		typeChecker, release = program.GetTypeChecker(stdcontext.Background())
		defer release()
	}
	index := indexConsumers(engineProgram, typeChecker)
	for _, filename := range candidates {
		source := program.GetSourceFile(filename)
		var barrel *ast.Node
		barrelKnown := false
		if source != nil {
			barrel, barrelKnown = index.consumers[source]
		}
		var registry *ast.Node
		if barrel != nil {
			registry = index.consumers[ast.GetSourceFileOfNode(barrel)]
		}
		if !barrelKnown && source != nil {
			continue
		}
		var route *string
		if barrel != nil && registry != nil {
			barrelFile := ast.GetSourceFileOfNode(barrel)
			registryFile := ast.GetSourceFileOfNode(registry)
			encoded := jskit.JSONStringify([]any{
				system.FileKey(barrelFile.FileName()),
				tsx.UTF16Offset(barrelFile.Text(), barrel.Pos()),
				system.FileKey(registryFile.FileName()),
				tsx.UTF16Offset(registryFile.Text(), registry.Pos()),
			})
			route = &encoded
		}
		record(filename, route)
	}
}

// StaticEmailReason takes a VariableDeclaration or FunctionDeclaration node; ok is false for undefined.
func StaticEmailReason(declaration *ast.Node, context *rule.Context) (reason string, ok bool) {
	typeChecker := context.Checker
	name := declaration.Name()
	if name == nil || name.Kind != ast.KindIdentifier || !strings.HasSuffix(name.Text(), "Email") {
		return "", false
	}
	file := ast.GetSourceFileOfNode(name)
	var statement *ast.Node
	if declaration.Kind == ast.KindFunctionDeclaration {
		statement = declaration
	} else if coresyntaxast.IsConstDeclaration(declaration) && declaration.Parent.Parent.Kind == ast.KindVariableStatement {
		statement = declaration.Parent.Parent
	}
	if !emailSource(file.FileName()) ||
		statement == nil ||
		statement.Parent != file.AsNode() ||
		!tsx.HasModifier(statement, ast.KindExportKeyword) ||
		sharedmisc.HasUseClientDirective(file) ||
		reexported(name) ||
		len(runtimeReferences(name, typeChecker)) > 0 {
		return "", false
	}
	index := indexConsumers(context.Program, typeChecker)
	if index.uncertain {
		return "", false
	}
	barrel := index.consumers[file]
	if barrel == nil ||
		barrel.Kind != ast.KindExportDeclaration ||
		barrel.AsExportDeclaration().ExportClause == nil ||
		barrel.AsExportDeclaration().ExportClause.Kind != ast.KindNamedExports {
		return "", false
	}
	exportsName := false
	for _, specifier := range barrel.AsExportDeclaration().ExportClause.AsNamedExports().Elements.Nodes {
		if !specifier.AsExportSpecifier().IsTypeOnly && specifier.AsExportSpecifier().PropertyName == nil && specifier.Name().Text() == name.Text() {
			exportsName = true
			break
		}
	}
	if !exportsName {
		return "", false
	}
	registry := index.consumers[ast.GetSourceFileOfNode(barrel)]
	if registry != nil && registry.Kind == ast.KindImportDeclaration && staticRegistryUse(registry, typeChecker) {
		return StaticEmailContext, true
	}
	return "", false
}
