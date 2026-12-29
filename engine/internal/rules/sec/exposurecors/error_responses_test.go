package exposurecors

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func responseExpression(source string) *ast.Node {
	const fileName = "/responses.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, "("+source+");", core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression().Expression()
}

func TestResponseStatus(t *testing.T) {
	if !IsServerErrorOrUnset(nil) {
		t.Fatal("missing status should keep the database check")
	}
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"499.99", false}, {"5e2", true}, {"0x1f4", true}, {"600", true}, {"'500'", false},
		{"{status: 500 as const}", true}, {"{status: 403, status: 500}", false},
		{"{status}", false}, {"{headers}", true}, {"{...options}", false}, {"{[key]: 500}", false},
	} {
		if got := IsServerErrorOrUnset(responseExpression(test.source)); got != test.want {
			t.Errorf("IsServerErrorOrUnset(%s) = %v, want %v", test.source, got, test.want)
		}
	}
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"res.status(499).set('key', value)", false}, {"reply.code(500)", true}, {"res.status()", false},
		{"res.status(HttpStatus.BAD_GATEWAY)", true}, {"res.status(500).status(400)", false},
		{"res.code(computed)", false}, {"res.set('key', value)", true},
	} {
		if got := isServerErrorChain(responseExpression(test.source)); got != test.want {
			t.Errorf("isServerErrorChain(%s) = %v, want %v", test.source, got, test.want)
		}
	}
}

func TestResponseTraversalOrder(t *testing.T) {
	chain := chainNames(responseExpression("this.prisma.client().user.create"))
	if !slices.Equal(chain, []string{"prisma", "client", "user", "create"}) {
		t.Errorf("unexpected chain %v", chain)
	}
	body := responseExpression("[first.stack, () => hidden.stack, last.stack.stack]")
	reads := findStackReads(body, nil)
	if len(reads) != 2 || nodeText(reads[0]) != "first.stack" || nodeText(reads[1]) != "last.stack.stack" {
		t.Error("stack reads should skip functions and stop at the outer stack")
	}
	payload := responseExpression("{first, v: flag.message ? JSON.stringify(second.message) : hide(hidden.message), rest: [third]}")
	uses := findDatabaseErrorUses(payload, nil)
	var reports []string
	for _, use := range uses {
		reports = append(reports, nodeText(use.report))
	}
	if !slices.Equal(reports, []string{"first", "second.message", "third"}) {
		t.Errorf("unexpected database uses %v", reports)
	}
}

func TestResponseErrorNarrowing(t *testing.T) {
	for _, test := range []struct {
		condition       string
		handled, driver bool
	}{
		{"$err instanceof QueryFailedError", false, true},
		{"$err instanceof db.DatabaseError && ready", false, true},
		{"$err instanceof DatabaseError || ready", false, false},
		{"$err instanceof Error", false, false},
		{"$err instanceof ValidationError", true, false},
		{"$err.code === 'invalid'", true, false},
		{"$err.name !== 'invalid'", false, false},
		{"other$err.code === 'invalid'", false, false},
	} {
		use := responseExpression(test.condition + " ? $err.message : null").AsConditionalExpression().WhenTrue
		if got := isHandledBranch(use, "$err"); got != test.handled {
			t.Errorf("isHandledBranch(%s) = %v", test.condition, got)
		}
		if got := isNarrowedToDriverError(use, "$err"); got != test.driver {
			t.Errorf("isNarrowedToDriverError(%s) = %v", test.condition, got)
		}
	}
	name, negated, ok := instanceofErrorTest(responseExpression("!!!(err instanceof Error)"))
	if name != "err" || !negated || !ok {
		t.Errorf("negated Error guard = %q, %v, %v", name, negated, ok)
	}
}

func TestResponseFilterNames(t *testing.T) {
	const source = "class First { catch(err) { if (!(err instanceof InternalServerErrorException)) return } }\n" +
		"class Other { catch(err) { return err } }\n" +
		"class Last { catch(err) { return !(err instanceof InternalServerErrorException) } }"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/filter.ts", Path: "/filter.ts"}, source, core.ScriptKindTS)
	if got := filterClassNames(file); !slices.Equal(got, []string{"First", "Last"}) {
		t.Errorf("unexpected filter names %v", got)
	}
	if !registeredGlobally("app.useGlobalFilters(new\u00a0First())", "First") ||
		!registeredGlobally("{provide: APP_FILTER, useClass: Last}", "Last") ||
		registeredGlobally("app.useGlobalFilters(new FirstOther())", "First") ||
		!registeredGlobally("app.useGlobalFilters(new HttpFilter$())", "HttpFilter$") ||
		!registeredGlobally("{provide: APP_FILTER, useClass: $Filter}", "$Filter") ||
		registeredGlobally("app.useGlobalFilters(new HttpFilter$Extra())", "HttpFilter$") ||
		registeredGlobally("app.useGlobalFilters(new HttpFilter())", "HttpFilter$") ||
		registeredGlobally("app.useGlobalFilters(new First$())", "First") {
		t.Error("filter registration should respect JS whitespace and word boundaries")
	}
}
