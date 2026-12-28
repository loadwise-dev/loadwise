package rootunused

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const typeProbeReason = "This function exercises the same API as compile-time type assertions. Running it is unnecessary for TypeScript to check the calls."

// In a standalone type fixture, accepted calls often live in separate functions
// from rejected calls. Match the callee, not merely the name of the fixture.
func typeProbeFunctions(source *ast.SourceFile) map[*ast.Node]bool {
	if len(source.CommentDirectives) == 0 || (source.ScriptKind != core.ScriptKindTS && source.ScriptKind != core.ScriptKindTSX) {
		return nil
	}
	expectedErrors := map[int]bool{}
	for _, directive := range source.CommentDirectives {
		if directive.Kind != ast.CommentDirectiveKindExpectError {
			return nil
		}
		expectedErrors[tsx.ECMALine(source, directive.Loc.End())+1] = true
	}
	emptyExport := false
	accepted := map[string]bool{}
	rejected := map[string]bool{}
	callers := map[string][]*ast.Node{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportDeclaration(statement) {
			export := statement.AsExportDeclaration()
			if export.ModuleSpecifier != nil || export.ExportClause == nil || !ast.IsNamedExports(export.ExportClause) || len(export.ExportClause.Elements()) != 0 {
				return nil
			}
			emptyExport = true
			continue
		}
		if !ast.IsFunctionDeclaration(statement) || statement.Name() == nil || !strings.HasPrefix(statement.Name().Text(), "test") ||
			len(statement.Parameters()) != 0 || !isPrivateFunction(statement, source) {
			return nil
		}
		for _, example := range tsx.Statements(statement.Body()) {
			if !ast.IsExpressionStatement(example) || !ast.IsCallExpression(example.Expression()) {
				continue
			}
			callee := example.Expression().Expression()
			if !ast.IsIdentifier(callee) && !ast.IsPropertyAccessExpression(callee) {
				continue
			}
			name := tsx.Text(source, callee)
			callers[name] = append(callers[name], statement)
			if expectedErrors[tsx.ECMALine(source, tsx.Start(source, example))] {
				rejected[name] = true
			} else {
				accepted[name] = true
			}
		}
	}
	if !emptyExport {
		return nil
	}
	probes := map[*ast.Node]bool{}
	for name := range rejected {
		if !accepted[name] {
			continue
		}
		for _, caller := range callers[name] {
			probes[caller] = true
		}
	}
	return probes
}
