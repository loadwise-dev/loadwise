package schemadrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// schemaCache is a per-checker declaration table: the schemaCache() of ts-helpers.ts, one per module that calls it.
// The table lives in the program of the checker, which one goroutine analyses.
type schemaCache = rule.Key[map[*ast.Node]*model.SchemaTable]

func newSchemaCache(name string) *schemaCache {
	return rule.NewKey[map[*ast.Node]*model.SchemaTable](name)
}

// tablesOf is `tableCache(checker)`.
func tablesOf(cache *schemaCache, typeChecker *checker.Checker) map[*ast.Node]*model.SchemaTable {
	return cache.InChecker(typeChecker, func() map[*ast.Node]*model.SchemaTable {
		return map[*ast.Node]*model.SchemaTable{}
	})
}

// declaredInPackage is declaredInPackage(node, checker, packages); the probes read through the program's file system,
// which records them for the job outcome cache.
func declaredInPackage(node *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	return perfanalysis.DeclaredInPackage(rule.ProgramOfChecker(typeChecker).FS, node, typeChecker, packages)
}

// nodeText is node.getText(sourceFile).
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// argumentAt is call.arguments[index]; nil past the end.
func argumentAt(arguments []*ast.Node, index int) *ast.Node {
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

// intPointer is a defined optional number.
func intPointer(value int) *int {
	return &value
}

// boolPointer is a defined optional boolean.
func boolPointer(value bool) *bool {
	return &value
}

// optionalText is an optional string as the "" of the schema package's init structs.
func optionalText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func stringPointer(value string) *string {
	return &value
}
