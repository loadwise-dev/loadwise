package queryloopsrequest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func transactionStatement(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/write.ts", Path: "/write.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0]
}

func TestWriteMethodsExcludeObjectPrototype(t *testing.T) {
	for _, library := range []string{"Knex", "Objection", "Drizzle", "Kysely", "Sequelize", "Mongoose", "MongoDB"} {
		for _, method := range []string{"hasOwnProperty", "valueOf", "constructor", "isPrototypeOf"} {
			if _, known := writeMethod(library, method); known {
				t.Errorf("%s.%s is not a database write", library, method)
			}
		}
	}
	if index, known := writeMethod("MongoDB", "insertOne"); !known || index != 1 {
		t.Error("lost insertOne options")
	}
}

func TestDependenciesInPropertyOrder(t *testing.T) {
	row := transactionStatement("({ owner_id: (owner).id, ignored: item.id, maybeId: other?.id, 'userId': user.id, name });").Expression().Expression()
	references := dependencies(row)
	if len(references) != 2 || references[0].reference.Text() != "owner" || references[1].reference.Text() != "user" || references[0].relation != nil {
		t.Fatalf("unexpected references %v", references)
	}
	for _, text := range []string{"({ ownerId: user.id, 'ownerId': other.id });", "({ ownerId: user.id, ...rest });", "({ ownerId: user.id, [key]: value });"} {
		if len(dependencies(transactionStatement(text).Expression().Expression())) != 0 {
			t.Errorf("expected no dependencies for %s", text)
		}
	}
}

func TestConnectDependencyPreservesEmptyRelation(t *testing.T) {
	row := transactionStatement("({ '': { connect: { slug: owner.slug } } });").Expression().Expression()
	references := dependencies(row)
	if len(references) != 1 || references[0].relation == nil || *references[0].relation != "" || references[0].reference.Text() != "owner" {
		t.Fatalf("expected one connect with empty relation, got %v", references)
	}
}

func TestModelInputsLastMatchingAliasWins(t *testing.T) {
	first := transactionStatement("type UserCreateInput={old: string}; type UserCreateInput={fresh: string}; type OtherCreateInput = Unknown;")
	container := tsx.Parent(first)
	inputs := modelInputs(container, &rule.Program{})
	if len(inputs) != 1 || inputs["UserCreateInput"] != tsx.Statements(container)[1].Type() {
		t.Fatalf("wrong generated input index %v", inputs)
	}
}

func TestUnmanagedTransactionCoverage(t *testing.T) {
	call := transactionStatement("/* before */ db.write()").Expression()
	start := tsx.Start(ast.GetSourceFileOfNode(call), call)
	span := &evidencefrontendseo.TransactionSpan{Start: start, End: call.End()}
	transaction := enclosingTransaction{Opener: call, Span: span}
	if !stillCovers(call, transaction) {
		t.Fatal("an exact match should be covered")
	}
	span.Committed = []evidencefrontendseo.TransactionRange{{From: start, To: call.End()}}
	if stillCovers(call, transaction) {
		t.Fatal("a committed range should be excluded")
	}
	span.Committed[0].To--
	if !stillCovers(call, transaction) {
		t.Fatal("a partial overlap should remain covered")
	}
}

func TestBindingOptionsLastWriteWins(t *testing.T) {
	for source, want := range map[string]bool{
		"db.create(row, {session: tx, session: null})":     false,
		"db.create(row, {transaction: null, session: tx})": true,
		"db.create(row, {[key]: void 0})":                  false,
		"db.create(row, {...opaque})":                      true,
		"db.create(row)":                                   false,
	} {
		if got := hasOptionsBinding(transactionStatement(source).Expression(), 1, nil); got != want {
			t.Errorf("%s got binding %t, want %t", source, got, want)
		}
	}
}

func TestAcceptsUniqueSelector(t *testing.T) {
	for selector, want := range map[string]bool{"Prisma.UserWhereUniqueInput | UserWhereUniqueInput[]": true, "UserWhereUniqueInput | Other": false, "WhereUniqueInputExtra": false, "Array<UserWhereUniqueInput>": false} {
		if acceptsUniqueSelector(transactionStatement("type Input = "+selector).Type()) != want {
			t.Errorf("wrong selector result for %s", selector)
		}
	}
}

func TestTemplateSQL(t *testing.T) {
	for source, want := range map[string]string{"sql`delete from users`": "delete from users", "sql`update t set x=${x}, y=${y}`": "update t set x=$1, y=$1"} {
		if got := templateSql(transactionStatement(source).Expression()); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestTransactionChainOrder(t *testing.T) {
	call := transactionStatement("db('users').update(row).session(tx).session(null)").Expression()
	calls := chainCalls(call)
	if len(calls) != 4 || rootExpression(call).Text() != "db" {
		t.Fatalf("unexpected chain %v", calls)
	}
	for index, want := range []string{"null", "tx", "row", "'users'"} {
		argument := tsx.Arguments(calls[index])[0]
		if got := tsx.Text(ast.GetSourceFileOfNode(argument), argument); got != want {
			t.Errorf("step %d = %q, want %q", index, got, want)
		}
	}
}
