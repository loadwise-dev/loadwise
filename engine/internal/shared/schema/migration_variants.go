package schema

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Only a data module exporting distinct sql_<dialect> alternatives is
// evidence of separate histories. Local variables may be executed together.
func migrationVariantExports(statement *ast.Node) map[string]string {
	if !ast.IsExpressionStatement(statement) || !ast.IsAssignmentExpression(statement.Expression(), true) {
		return nil
	}
	assignment := statement.Expression().AsBinaryExpression()
	if !ast.IsModuleExportsAccessExpression(assignment.Left) || !ast.IsObjectLiteralExpression(assignment.Right) {
		return nil
	}
	variants := make(map[string]string)
	for _, property := range assignment.Right.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name := property.Name().Text()
		suffix, found := strings.CutPrefix(name, "sql_")
		dialect := MigrationDialect(suffix)
		if !found || dialect == "" {
			return nil
		}
		variants[name] = dialect
	}
	return variants
}

func literalMigrationSQL(value *ast.Node) bool {
	if value == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(value) {
		return !slices.ContainsFunc(value.AsArrayLiteralExpression().Elements.Nodes, func(element *ast.Node) bool {
			return !ast.IsStringLiteralLike(element)
		})
	}
	return ast.IsStringLiteralLike(value)
}

func tagMigrationVariants(text, filename string, events []migrationEvent) {
	if len(events) == 0 || strings.HasSuffix(filename, ".sql") || !strings.Contains(text, "sql_") || !strings.Contains(text, "exports") {
		return
	}
	parserPath := tspath.GetNormalizedAbsolutePath(filename, "/")
	options := ast.SourceFileParseOptions{FileName: parserPath, Path: tspath.Path(parserPath)}
	file := parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(filename))
	statements := file.Statements.Nodes
	if len(file.Diagnostics()) != 0 || len(statements) < 2 {
		return
	}
	last := len(statements) - 1
	variants := migrationVariantExports(statements[last])
	if len(variants) < 2 {
		return
	}
	type variant struct {
		start, end int
		owner      string
	}
	var ranges []variant
	for _, statement := range statements[:last] {
		if !ast.IsVariableStatement(statement) {
			return
		}
		list := statement.AsVariableStatement().DeclarationList
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsVarConst(declaration) || !ast.IsIdentifier(declaration.Name()) {
				return
			}
			name := declaration.Name().Text()
			dialect := variants[name]
			value := declaration.Initializer()
			if dialect == "" || !literalMigrationSQL(value) {
				return
			}
			delete(variants, name)
			ranges = append(ranges, variant{value.Pos(), value.End(), path.Join(path.Dir(parserPath), dialect)})
		}
	}
	if len(variants) > 0 || !slices.ContainsFunc(ranges, func(item variant) bool { return item.owner != ranges[0].owner }) {
		return
	}
	// Both lists are in source order, with byte offsets in the comment-free text.
	for _, item := range ranges {
		for len(events) > 0 && events[0].at < item.end {
			if events[0].at >= item.start {
				events[0].historyOwner = &item.owner
			}
			events = events[1:]
		}
	}
}
