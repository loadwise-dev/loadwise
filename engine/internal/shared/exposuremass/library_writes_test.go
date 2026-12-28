package exposuremass

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const writesTestFile = "/repo/app.ts"

// writesOf lists, for every call of the source in preorder, the source text of the expressions LibraryWrites returns.
func writesOf(t *testing.T, source string) []string {
	t.Helper()
	fileSystem := vfstest.FromMap(map[string]string{writesTestFile: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue, ModuleResolution: core.ModuleResolutionKindBundler}, []string{writesTestFile},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	ruleContext := &rule.Context{Checker: typeChecker}
	context := &model.SecurityRuleContext{
		Context: ruleContext,
		LibraryCall: func(call *ast.Node) *model.LibraryCall {
			return securitybindings.LibraryCall(call, ruleContext)
		},
	}
	file := program.GetSourceFile(writesTestFile)
	var writes []string
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		for _, written := range LibraryWrites(node, context) {
			writes = append(writes, tsx.Text(file, written))
		}
	})
	return writes
}

func TestLibraryWrites(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		expected []string
	}{
		{
			"drizzle builder",
			`import { drizzle } from "drizzle-orm/node-postgres";
			declare const pool: any, body: any, t: any;
			const db = drizzle(pool);
			db.insert(t).values(body);
			db.update(t).set(body);
			db.select().from(t).values(other);`,
			[]string{"body", "body"},
		},
		{
			"drizzle stored builder",
			`import { drizzle } from "drizzle-orm/node-postgres";
			declare const pool: any, body: any, t: any;
			const db = drizzle(pool);
			const query = db.insert(t);
			query.values(body);`,
			[]string{"body"},
		},
		{
			"knex and objection",
			`import knex from "knex";
			import { Model } from "objection";
			declare const body: any;
			const db = knex({ client: "pg" });
			db("users").insert(body);
			class User extends Model {}
			User.query().patchAndFetchById(1, body);
			User.query().insertGraph(body);`,
			[]string{"body", "body", "body"},
		},
		{
			"mongodb",
			`import { MongoClient } from "mongodb";
			declare const body: any, filter: any, extra: any;
			const client = new MongoClient("url");
			const users = client.db().collection("users");
			users.insertOne(body);
			users.updateOne(filter, { $set: body, $inc: extra, other: 1, ...body });
			users.updateOne(filter, body);
			users.replaceOne(filter, body);
			users.find(body);`,
			[]string{"body", "body", "extra", "body", "body", "body"},
		},
		{
			"postgres tagged template",
			`import postgres from "postgres";
			declare const body: any;
			const sql = postgres();
			sql` + "`insert into users ${sql(body)}`" + `;
			sql` + "`update users u set ${sql(body, 'a')}`" + `;
			sql` + "`select ${sql(body)}`" + `;`,
			[]string{"body"},
		},
		{
			"unknown library",
			`declare const body: any, db: any;
			db.insert(body);
			db.values(body);`,
			nil,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := writesOf(t, testCase.source); !slices.Equal(got, testCase.expected) {
				t.Errorf("writes = %q, want %q", got, testCase.expected)
			}
		})
	}
}
