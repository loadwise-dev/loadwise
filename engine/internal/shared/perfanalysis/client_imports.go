package perfanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// importedClientResult is the TS `ImportedClient` interface (renamed: ImportedClient is the function): a driver client
// the project builds from an import of a package that is not installed: the package and the type name its own
// declarations would give the client.
type importedClientResult struct {
	PackageName string
	TypeName    string
}

// driverExports: for each driver, the export names that build a client (by `new` or by a call) and the type names a
// declaration can annotate it with, each mapped to the client's type name. `*` is the whole module
// (`require('ioredis')`). A nil map is a missing field.
type driverExports struct {
	constructed map[string]string
	called      map[string]string
	declared    map[string]string
}

type driverExportsKind int

const (
	driverExportsConstructed driverExportsKind = iota
	driverExportsCalled
	driverExportsDeclared
)

func (exports driverExports) names(kind driverExportsKind) map[string]string {
	switch kind {
	case driverExportsConstructed:
		return exports.constructed
	case driverExportsCalled:
		return exports.called
	}
	return exports.declared
}

// Prisma's package is installed in a project whose client is not generated yet, so unlike the drivers it is
// recognised whether or not it is installed. Only `prismaClientReceiver` reads it.
const prismaPackage = "@prisma/client"

var nodeRedisExports = driverExports{
	called:   map[string]string{"createClient": "RedisClientType", "createCluster": "RedisClusterType"},
	declared: map[string]string{"RedisClientType": "RedisClientType", "RedisClusterType": "RedisClusterType"},
}

// driverExportsByModule is read-only; Object.hasOwn(driverExports, module) is a key lookup.
var driverExportsByModule = map[string]driverExports{
	"pg": {
		constructed: map[string]string{"Pool": "Pool", "Client": "Client"},
		declared:    map[string]string{"Pool": "Pool", "Client": "Client", "PoolClient": "PoolClient"},
	},
	"ioredis": {
		constructed: map[string]string{"*": "Redis", "default": "Redis", "Redis": "Redis", "Cluster": "Cluster"},
		declared:    map[string]string{"default": "Redis", "Redis": "Redis", "Cluster": "Cluster"},
	},
	"redis":         nodeRedisExports,
	"@redis/client": nodeRedisExports,
	"knex": {
		called:   map[string]string{"*": "Knex", "default": "Knex", "knex": "Knex"},
		declared: map[string]string{"Knex": "Knex"},
	},
	"kysely": {constructed: map[string]string{"Kysely": "Kysely"}, declared: map[string]string{"Kysely": "Kysely"}},
	prismaPackage: {
		constructed: map[string]string{"PrismaClient": "PrismaClient"},
		declared:    map[string]string{"PrismaClient": "PrismaClient"},
	},
}

// The members a Knex client starts a query with (calling the client itself, `knex('users')`, is the other way);
// Kysely reads start with `selectFrom`.
const calledRoot = "()"

var knexEntrySteps = map[string]bool{
	calledRoot: true, "select": true, "from": true, "table": true, "first": true, "where": true, "count": true,
	"distinct": true,
}
var kyselyEntrySteps = map[string]bool{"selectFrom": true}

var installedPackagesByChecker = rule.NewKey[map[string]bool]("perfanalysis.installedPackages")

// installedFrom: cached per checker, so per program run: an install between runs of a long-lived process (watch, LSP,
// MCP) is seen on the next run, as the per-run missing-packages set is.
func installedFrom(fileSystem vfs.FS, packageName string, at *ast.Node, typeChecker *checker.Checker) bool {
	installedPackages := installedPackagesByChecker.InChecker(typeChecker, func() map[string]bool { return map[string]bool{} })
	directory := dirname(system.NormalizeSlashes(ast.GetSourceFileOfNode(at).FileName()))
	key := directory + "\x00" + packageName
	installed, known := installedPackages[key]
	if !known {
		installed = isInstalled(fileSystem, packageName, directory)
		installedPackages[key] = installed
	}
	return installed
}

// calleeBinding is the export a callee such as `Pool`, `pg.Pool`, `Redis.Cluster` or `require('knex')` names.
func calleeBinding(callee *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	value := ast.SkipOuterExpressions(callee, ast.OEKAll)
	if ast.IsIdentifier(value) {
		return coresyntaxast.ResolveImportedBinding(value, typeChecker, &coresyntaxast.ImportBindingOptions{IncludeDefaultMembers: true})
	}
	if ast.IsPropertyAccessExpression(value) && ast.IsIdentifier(value.Expression()) {
		owner := coresyntaxast.ResolveImportedBinding(value.Expression(), typeChecker, nil)
		if owner != nil && owner.Exported != nil && (*owner.Exported == "*" || *owner.Exported == "default") {
			exported := value.Name().Text()
			return &model.ModuleBinding{Module: owner.Module, Exported: &exported}
		}
		return nil
	}
	return coresyntaxast.ResolveRequiredModule(value, typeChecker)
}

func clientOf(fileSystem vfs.FS, binding *model.ModuleBinding, kind driverExportsKind, at *ast.Node, typeChecker *checker.Checker) *importedClientResult {
	if binding == nil || binding.Exported == nil || *binding.Exported == "" {
		return nil
	}
	exports, known := driverExportsByModule[binding.Module]
	if !known {
		return nil
	}
	typeName, found := exports.names(kind)[*binding.Exported]
	if !found {
		return nil
	}
	if binding.Module != prismaPackage && installedFrom(fileSystem, binding.Module, at, typeChecker) {
		return nil
	}
	return &importedClientResult{PackageName: binding.Module, TypeName: typeName}
}

func isAnyAssertion(expression *ast.Node) bool {
	for current := expression; ; {
		// A JSDoc cast of a JavaScript file is a parenthesized expression to TypeScript.
		if !tsx.IsReparsedCast(current) {
			if !ast.IsAssertionExpression(current) && !ast.IsParenthesizedExpression(current) {
				return false
			}
			if ast.IsAssertionExpression(current) && current.Type().Kind == ast.KindAnyKeyword {
				return true
			}
		}
		current = current.Expression()
	}
}

func clientOfInitializer(fileSystem vfs.FS, initializer *ast.Node, typeChecker *checker.Checker, depth int) *importedClientResult {
	value := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	// `new PrismaClient() as any` (directly or through an alias) is the project widening a client whose declarations
	// may exist, so its untyped look is not evidence of a missing generated client.
	if value != initializer && isAnyAssertion(initializer) {
		if widened := clientOfInitializer(fileSystem, value, typeChecker, depth); widened != nil && widened.PackageName == prismaPackage {
			return nil
		}
	}
	if ast.IsNewExpression(value) {
		return clientOf(fileSystem, calleeBinding(value.Expression(), typeChecker), driverExportsConstructed, value, typeChecker)
	}
	if ast.IsCallExpression(value) {
		return clientOf(fileSystem, calleeBinding(value.Expression(), typeChecker), driverExportsCalled, value, typeChecker)
	}
	if depth < maxAliasHops && (ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value)) {
		return clientOfName(fileSystem, value, typeChecker, depth+1)
	}
	return nil
}

func clientOfDeclaration(fileSystem vfs.FS, declaration *ast.Node, typeChecker *checker.Checker, depth int) *importedClientResult {
	declaredType := DeclaredTypeOf(declaration)
	if declaredType != nil {
		if !ast.IsTypeReferenceNode(declaredType) || !ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) {
			return nil
		}
		return clientOf(fileSystem, coresyntaxast.ResolveImportedBinding(declaredType.AsTypeReferenceNode().TypeName, typeChecker, nil), driverExportsDeclared, declaredType, typeChecker)
	}
	if !ast.IsVariableDeclaration(declaration) && !ast.IsPropertyDeclaration(declaration) {
		return nil
	}
	if declaration.Initializer() == nil {
		return nil
	}
	return clientOfInitializer(fileSystem, tsx.Unreparse(declaration.Initializer()), typeChecker, depth)
}

// clientOfName is the client a name (`pool`, `this.redis`, an imported `db`) is declared or initialized as. An
// annotation naming an uninstalled type does not constrain assignments (the type is `any`), so a binding the file
// assigns to stays a client only while every assignment builds the same driver's client (`this.pool = new Pool()` in
// a constructor).
func clientOfName(fileSystem vfs.FS, name *ast.Node, typeChecker *checker.Checker, depth int) *importedClientResult {
	symbol := ResolvedSymbol(name, typeChecker)
	declaration := symbolDeclaration(symbol)
	if declaration == nil {
		return nil
	}
	client := clientOfDeclaration(fileSystem, declaration, typeChecker, depth)
	if client == nil {
		return nil
	}
	writes, hasWrites := writesOf(declaration, ast.GetSourceFileOfNode(name), typeChecker)
	if !hasWrites {
		return client
	}
	for _, value := range writes {
		if value == nil {
			return nil
		}
		kept := clientOfInitializer(fileSystem, value, typeChecker, depth)
		if kept == nil || kept.PackageName != client.PackageName {
			return nil
		}
	}
	return client
}

// writtenValues are the values its file assigns to each variable and property (`pool = ...`, `this.redis = ...`); a
// nil entry stands for a write whose value is unknown (`+=`, destructuring, `++`).
type writtenValues map[*ast.Node][]*ast.Node

// writtenValuesByChecker caches per checker and file, like the TypeScript's WeakMap pair.
var writtenValuesByChecker = rule.NewKey[map[*ast.SourceFile]writtenValues]("perfanalysis.writtenValues")

// assignedValue is the right side when `target` is the left side of a plain `=`.
func assignedValue(target *ast.Node) *ast.Node {
	parent := tsx.Parent(target)
	if parent == nil || !ast.IsBinaryExpression(parent) || parent.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	if parent.AsBinaryExpression().Left == target {
		return tsx.Unreparse(parent.AsBinaryExpression().Right)
	}
	return nil
}

func recordWrite(written writtenValues, declarations []*ast.Node, value *ast.Node) {
	for _, declaration := range declarations {
		written[declaration] = append(written[declaration], value)
	}
}

func collectWrittenValues(source *ast.SourceFile, typeChecker *checker.Checker) writtenValues {
	written := writtenValues{}
	pending := []*ast.Node{source.AsNode()}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if (ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node)) && ast.IsAssignmentTarget(node) {
			target := node
			if ast.IsPropertyAccessExpression(node) {
				target = node.Name()
			}
			var symbol *ast.Symbol
			if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				symbol = typeChecker.GetSymbolAtLocation(target)
			}
			var declarations []*ast.Node
			if symbol != nil {
				declarations = symbol.Declarations
			}
			recordWrite(written, declarations, assignedValue(node))
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return written
}

// isWrittenOnlyInDeclaringFile: whether a property can only be written from its own class, so the declaring file shows
// every write.
func isWrittenOnlyInDeclaringFile(declaration *ast.Node) bool {
	if !ast.IsPropertyDeclaration(declaration) {
		return true
	}
	if ast.IsPrivateIdentifier(declaration.Name()) {
		return true
	}
	return ast.GetCombinedModifierFlags(declaration)&(ast.ModifierFlagsReadonly|ast.ModifierFlagsPrivate) != 0
}

// writesOf are the writes to `declaration` in its own file and, for a property other files can assign, in the file
// using it. A third file's write stays unseen, so such a property is a client only as far as these two files show.
// The second result is false for the TypeScript's undefined.
func writesOf(declaration *ast.Node, usingSource *ast.SourceFile, typeChecker *checker.Checker) ([]*ast.Node, bool) {
	declaringSource := ast.GetSourceFileOfNode(declaration)
	declaringWrites, hasDeclaringWrites := writesInSource(declaration, declaringSource, typeChecker)
	if usingSource == declaringSource || isWrittenOnlyInDeclaringFile(declaration) {
		return declaringWrites, hasDeclaringWrites
	}
	usingWrites, hasUsingWrites := writesInSource(declaration, usingSource, typeChecker)
	if !hasUsingWrites {
		return declaringWrites, hasDeclaringWrites
	}
	if hasDeclaringWrites {
		return append(append([]*ast.Node{}, declaringWrites...), usingWrites...), true
	}
	return usingWrites, true
}

func writesInSource(declaration *ast.Node, source *ast.SourceFile, typeChecker *checker.Checker) ([]*ast.Node, bool) {
	writtenBySource := writtenValuesByChecker.InChecker(typeChecker, func() map[*ast.SourceFile]writtenValues {
		return map[*ast.SourceFile]writtenValues{}
	})
	written, known := writtenBySource[source]
	if !known {
		written = collectWrittenValues(source, typeChecker)
		writtenBySource[source] = written
	}
	values, ok := written[declaration]
	return values, ok
}

// ImportedClient is the driver client `node` names when the driver's package is not installed, so its type is
// unresolved; nil when undefined. Reduced precision: the client is recognised from its construction or annotation and
// a verified import, never from its name.
func ImportedClient(fileSystem vfs.FS, node *ast.Node, typeChecker *checker.Checker) *importedClientResult {
	return importedClientForType(fileSystem, node, typeChecker, nil)
}

func importedClientForType(fileSystem vfs.FS, node *ast.Node, typeChecker *checker.Checker, nodeType *checker.Type) *importedClientResult {
	if !ast.IsExpression(node) {
		return nil
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return nil
	}
	// A cast to any does not make the underlying client unresolved.
	if nodeType == nil || value != node {
		nodeType = typeChecker.GetTypeAtLocation(value)
	}
	if nodeType.Flags()&checker.TypeFlagsAny == 0 {
		return nil
	}
	client := clientOfName(fileSystem, value, typeChecker, 0)
	if client != nil && client.PackageName == prismaPackage {
		return nil
	}
	return client
}

// PrismaClientReceiver is true when `node` names a `PrismaClient` the source builds with `new PrismaClient()` or
// annotates from a verified `@prisma/client` import, directly or through a project module that re-exports it. Never
// recognised from the name alone.
func PrismaClientReceiver(fileSystem vfs.FS, node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsExpression(node) {
		return false
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return false
	}
	if isReplaceableProperty(value, typeChecker) {
		return false
	}
	client := clientOfName(fileSystem, value, typeChecker, 0)
	return client != nil && client.PackageName == prismaPackage
}

// isReplaceableProperty: a public, mutable, unannotated property: a file the analysis never reads could replace it
// with a lookalike object. `readonly`, `private`, `#private` and an explicit annotation (which a replacement must
// satisfy) make it safe to trust the initializer. Precision over recall.
func isReplaceableProperty(name *ast.Node, typeChecker *checker.Checker) bool {
	declaration := symbolDeclaration(ResolvedSymbol(name, typeChecker))
	if declaration == nil || !ast.IsPropertyDeclaration(declaration) {
		return false
	}
	return DeclaredTypeOf(declaration) == nil && !isWrittenOnlyInDeclaringFile(declaration)
}

// queryBuilderChainFamily is `knex('users').where(...).first` or `db.selectFrom('users')...executeTakeFirst`: the query
// builder family whose uninstalled client the chain starts from ("" for undefined).
func queryBuilderChainFamily(fileSystem vfs.FS, access *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	entryStep := access.Name().Text()
	for current := ast.SkipOuterExpressions(access.Expression(), ast.OEKAll); ; {
		client := ImportedClient(fileSystem, current, typeChecker)
		if client != nil && client.PackageName == "knex" {
			if knexEntrySteps[entryStep] {
				return model.ModelFamilyKnex
			}
			return ""
		}
		if client != nil && client.PackageName == "kysely" {
			if kyselyEntrySteps[entryStep] {
				return model.ModelFamilyKysely
			}
			return ""
		}
		if client != nil {
			return ""
		}
		if ast.IsCallExpression(current) {
			entryStep = calledRoot
		} else if ast.IsPropertyAccessExpression(current) {
			entryStep = current.Name().Text()
		} else {
			return ""
		}
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
}
