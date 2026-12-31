package rootunused

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const compileCheckReason = "This function only holds checks that the compiler makes, so it is written to be type checked and never called."

// keptUncalled is how a comment says that a function is there for the compiler. That it is never called says less: the
// comment above a leftover says so too.
var (
	keptUncalled  = regexp.MustCompile(`(?i)\b(?:compile[- ]time|type[- ]level)\s+(?:only|checks?|guarantees?|assertions?|tests?)\b|\bonly\s+type[- ]checked\b`)
	assertingType = regexp.MustCompile(`(?i)assert|expect|equal|exact`)
)

// holdsOnlyCompileChecks is whether nothing is lost by never calling a function: its body only checks types, or the
// comment above it says that it is for the compiler and its body only makes calls, some of them expected errors.
func holdsOnlyCompileChecks(source *ast.SourceFile, declaration *ast.Node) bool {
	if source.ScriptKind != core.ScriptKindTS && source.ScriptKind != core.ScriptKindTSX {
		return false
	}
	statements := tsx.Statements(declaration.Body())
	if len(statements) == 0 {
		return false
	}
	if !slices.ContainsFunc(statements, func(statement *ast.Node) bool { return !declaresOnlyType(statement) }) {
		return slices.ContainsFunc(statements, appliesAssertion)
	}
	return keptUncalled.MatchString(commentAbove(source, declaration)) && expectsErrorsFromCalls(source, declaration, statements)
}

func declaresOnlyType(statement *ast.Node) bool {
	return ast.IsTypeAliasDeclaration(statement) || ast.IsInterfaceDeclaration(statement)
}

// appliesAssertion is `type Checked = Assert<Exact<Left, Right>>`. Another type, such as `Partial<Row>`, checks nothing.
func appliesAssertion(statement *ast.Node) bool {
	if !ast.IsTypeAliasDeclaration(statement) || !ast.IsTypeReferenceNode(statement.Type()) {
		return false
	}
	applied := statement.Type().AsTypeReferenceNode()
	return len(statement.Type().TypeArguments()) > 0 && ast.IsIdentifier(applied.TypeName) && assertingType.MatchString(applied.TypeName.Text())
}

func commentAbove(source *ast.SourceFile, declaration *ast.Node) string {
	return strings.TrimSpace(source.Text()[declaration.Pos():tsx.Start(source, declaration)])
}

func expectsErrorsFromCalls(source *ast.SourceFile, declaration *ast.Node, statements []*ast.Node) bool {
	expected := slices.ContainsFunc(source.CommentDirectives, func(directive ast.CommentDirective) bool {
		return directive.Kind == ast.CommentDirectiveKindExpectError &&
			directive.Loc.Pos() > declaration.Body().Pos() && directive.Loc.End() < declaration.End()
	})
	return expected && !slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		return !declaresOnlyType(statement) && !(ast.IsExpressionStatement(statement) && ast.IsCallExpression(statement.Expression()))
	})
}
