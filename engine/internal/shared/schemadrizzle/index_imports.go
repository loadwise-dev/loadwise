package schemadrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// These keys travel with a finding through the worker cache, outside the report JSON.
const (
	IndexSourcePlan    = "drizzleIndexSource"
	IndexMigrationPlan = "drizzleIndexMigration"
	IndexFixPlan       = "drizzleIndexFix"
	ReviewIndex        = "review"
	PreserveConstraint = "constraint"
)

var drizzleCore = map[string]string{
	"postgres": "drizzle-orm/pg-core",
	"sqlite":   "drizzle-orm/sqlite-core",
	"mysql":    "drizzle-orm/mysql-core",
}

// An uninstalled package leaves the local import binding intact. Do not override a resolved
// declaration, a type-only import, or a function shadowing the import.
func unresolvedBuilder(identifier *ast.Node, dialect string, typeChecker *checker.Checker) string {
	if !ast.IsIdentifier(identifier) || len(perfanalysis.SymbolDeclarations(identifier, typeChecker)) != 0 {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return ""
	}
	imported := symbol.Declarations[0]
	if !ast.IsImportSpecifier(imported) || imported.IsTypeOnly() || imported.Parent.Parent.IsTypeOnly() {
		return ""
	}
	module := imported.Parent.Parent.Parent.ModuleSpecifier()
	if !ast.IsStringLiteral(module) || module.Text() != drizzleCore[dialect] {
		return ""
	}
	return imported.PropertyNameOrName().Text()
}

// IndexDeclarations retains the exact builder for each index, even for two entries on the same line.
type IndexDeclarations struct {
	Builders       map[*int]*ast.Node
	Unresolved     bool
	UncertainNames bool
	overridden     bool
}

// IndexTableFromCall can compare explicit declarations in the table without inferring types of queries.
func (declarations *IndexDeclarations) IndexTableFromCall(call *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	callee := call.Expression()
	if origin := tableDialect(call, typeChecker); origin != nil {
		table := buildTableDrizzle(call, origin.dialect, origin.schemaName, typeChecker, declarations)
		if declarations.overridden {
			return nil
		}
		return table
	}
	if !ast.IsIdentifier(callee) {
		return nil
	}
	dialect := tableConstructors[callee.Text()]
	if dialect == "" || callee.Text() == "singlestoreTable" || unresolvedBuilder(callee, dialect, typeChecker) != callee.Text() {
		return nil
	}
	declarations.Unresolved = true
	table := buildTableDrizzle(call, dialect, "", typeChecker, declarations)
	if table == nil || !*table.Complete {
		return nil
	}
	return table
}

// The query reader can use a key's columns even when these details are unknown.
// A recommendation to remove an index needs all of them.
func unmodelledIndexOptions(node *ast.Node) bool {
	if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
		switch node.Expression().Name().Text() {
		case "nullsFirst", "nullsLast", "nullsNotDistinct", "onOnly", "with":
			return true
		case "op":
			value, _ := perfanalysis.StringValue(argumentAt(tsx.Arguments(node), 0))
			if value == "" {
				return true
			}
		}
	}
	return tsx.ForEachChildUntil(node, unmodelledIndexOptions)
}
