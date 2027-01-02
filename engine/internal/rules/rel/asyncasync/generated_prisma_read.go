package asyncasync

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Generated delegate types can be absent from a source checkout. Require the
// injected client's base class and its own package's schema to agree. A local
// delegate implementation must go through the regular helper analysis.
func generatedPrismaRead(access *ast.Node, context *rule.Context) bool {
	delegate := expressionOf(access)
	if !ast.IsPropertyAccessExpression(delegate) || context.Checker.GetSymbolAtLocation(delegate.Name()) != nil {
		return false
	}
	client := expressionOf(delegate)
	if !ast.IsPropertyAccessExpression(client) || expressionOf(client).Kind != ast.KindThisKeyword {
		return false
	}
	property := astkit.ValueDeclaration(client.Name(), context.Checker)
	if property == nil || !ast.IsParameterDeclaration(property) || property.Initializer() != nil ||
		!ast.HasSyntacticModifier(property, ast.ModifierFlagsReadonly) {
		return false
	}
	symbol := context.Checker.GetTypeAtLocation(client).Symbol()
	if symbol == nil || len(symbol.Declarations) != 1 || !ast.IsClassDeclaration(symbol.Declarations[0]) {
		return false
	}
	service := symbol.Declarations[0]
	return extendsGeneratedClient(service, context) &&
		ormprisma.PackageSchemaDelegates(context.FS(), ast.GetSourceFileOfNode(service).FileName()).Has(delegate.Name().Text())
}

func extendsGeneratedClient(service *ast.Node, context *rule.Context) bool {
	clauses := service.AsClassDeclaration().HeritageClauses
	if clauses == nil || len(clauses.Nodes) == 0 {
		return false
	}
	base := clauses.Nodes[0].AsHeritageClause()
	if base.Token != ast.KindExtendsKeyword || len(base.Types.Nodes) != 1 {
		return false
	}
	binding := securitybindings.ImportedFrom(base.Types.Nodes[0].Expression(), context.Checker)
	// The generator fixes the entry point. Its output directory comes from the schema.
	if binding == nil || binding.Exported == nil || *binding.Exported != "PrismaClient" ||
		!strings.HasSuffix(binding.Module, "/client") {
		return false
	}
	file := ast.GetSourceFileOfNode(service).FileName()
	client := generatedImportPath(file, binding.Module, context)
	return client != "" && ormprisma.MatchesGeneratedClient(context.FS(), file, client)
}

func generatedImportPath(file, module string, context *rule.Context) string {
	if tspath.PathIsRelative(module) {
		return tspath.ResolvePath(tspath.GetDirectoryPath(file), module)
	}
	// The engine translates baseUrl into a catch-all path. Leave competing
	// aliases and ambiguous search paths unresolved.
	if context.Program == nil || context.Program.TS == nil {
		return ""
	}
	paths := context.Program.TS.Options().Paths
	if paths == nil || paths.Size() != 1 {
		return ""
	}
	for pattern, targets := range paths.Entries() {
		if pattern == "*" && len(targets) == 1 && strings.HasSuffix(targets[0], "/*") {
			return tspath.ResolvePath(strings.TrimSuffix(targets[0], "*"), module)
		}
	}
	return ""
}
