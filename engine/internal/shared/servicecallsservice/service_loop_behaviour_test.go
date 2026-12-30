package servicecallsservice

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type behaviourProgram struct {
	files   vfs.FS
	program *compiler.Program
	checker *checker.Checker
}

// newBehaviourProgram compiles the files (path to text) without a library, like the engine's own tests, and tracks it
// the way the engine does while it analyses a program.
func newBehaviourProgram(t *testing.T, sources map[string]string, roots ...string) *behaviourProgram {
	t.Helper()
	files := vfstest.FromMap(sources, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{
			FileNames: roots, CompilerOptions: &core.CompilerOptions{NoLib: core.TSTrue, AllowJs: core.TSTrue},
		}},
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	untrack := (&rule.Program{TS: program, Checker: typeChecker, FS: files}).Track()
	t.Cleanup(untrack)
	return &behaviourProgram{files: files, program: program, checker: typeChecker}
}

// calls lists the call expressions of a file, in source order, whose callee text ends with the suffix.
func (subject *behaviourProgram) calls(file string, calleeName string) []*ast.Node {
	var matches []*ast.Node
	for _, node := range tsx.Preorder(subject.program.GetSourceFile(file)) {
		if !ast.IsCallExpression(node) {
			continue
		}
		if method, known := coresyntaxast.StaticMemberName(node.Expression()); known && method == calleeName {
			matches = append(matches, node)
		}
	}
	return matches
}

func TestCallsInjectedInstance(t *testing.T) {
	subject := newBehaviourProgram(t, map[string]string{"/loops.ts": `
		interface Client { fetchAll(): void }
		class Sync {
			constructor(private readonly clients: Client[]) {}
			async each() { for (const client of this.clients) { await client.fetchAll(); } }
			async fallback() { for (const client of this.clients ?? []) { await client.fetchAll(); } }
			async local(items: Client[]) { for (const client of items) { await client.fetchAll(); } }
			async field() { for (const client of this["clients"]) { await client.fetchAll(); } }
			async method() { for (const client of this.clients) { await client["fetchAll"](); } }
			async dynamic(key: string) { for (const client of this[key]) { await client.fetchAll(); } }
			async localMethod(items: Client[]) { for (const client of items) { await client["fetchAll"](); } }
		}
	`}, "/loops.ts")
	want := []bool{true, true, false, true, true, false, false}
	calls := subject.calls("/loops.ts", "fetchAll")
	if len(calls) != len(want) {
		t.Fatalf("found %d calls, want %d", len(calls), len(want))
	}
	for index, call := range calls {
		owner := collections.FindRepeatOwner(call, subject.checker)
		if owner == nil {
			t.Fatalf("call %d has no repeat owner", index)
		}
		if got := CallsInjectedInstance(call, owner, subject.checker); got != want[index] {
			t.Errorf("call %d: CallsInjectedInstance = %v, want %v", index, got, want[index])
		}
	}
}

func TestProvenSourceMongoOperation(t *testing.T) {
	subject := newBehaviourProgram(t, map[string]string{"/mongo.ts": `
		import { MongoClient } from 'mongodb';
		declare function open(): any;
		function proven() {
			const client = new MongoClient('mongodb://localhost');
			const db = client.db('app');
			db.collection('users').findOne({});
			db.collection('users').find({}).toArray();
			db.collection('users').find({}).map(x => x);
			db.collection(name).findOne({});
		}
		function unknown(other: any) {
			other.collection('users').findOne({});
			open().collection('users').findOne({});
		}
	`}, "/mongo.ts")
	var results []bool
	for _, node := range tsx.Preorder(subject.program.GetSourceFile("/mongo.ts")) {
		if ast.IsPropertyAccessExpression(node) && ast.IsCallExpression(node.Parent) && node.Parent.Expression() == node {
			switch node.Name().Text() {
			case "findOne", "toArray", "map":
				results = append(results, ProvenSourceMongoOperation(node, subject.checker))
			}
		}
	}
	want := []bool{true, true, false, false, false, false}
	if len(results) != len(want) {
		t.Fatalf("results = %v, want %v", results, want)
	}
	for index := range want {
		if results[index] != want[index] {
			t.Errorf("operation %d = %v, want %v (all: %v)", index, results[index], want[index], results)
		}
	}
}

func TestMedusaListAnnotationAndTransaction(t *testing.T) {
	subject := newBehaviourProgram(t, map[string]string{"/medusa.ts": `
		import { InferEntityType, IMedusaInternalService } from '@medusajs/framework/types';
		import { InjectTransactionManager, ModulesSdkUtils } from '@medusajs/framework/utils';
		import { IMedusaInternalService as Other } from 'somewhere-else';
		declare const Product: any;
		const models = { Product };
		class ProductService extends ModulesSdkUtils.MedusaService(models) {
			protected readonly productService_: IMedusaInternalService<InferEntityType<typeof Product>>;
			constructor({ productService }: any) { super(); this.productService_ = productService; }
			@InjectTransactionManager() async transactional() { return await this.productService_.list({}); }
			async plain() { return await this.productService_.list({}); }
		}
		class Annotated {
			constructor(private readonly service: IMedusaInternalService<any>, private readonly foreign: Other<any>) {}
			async a() { return this.service.list({}); }
			async b() { return this.foreign.list({}); }
		}
	`}, "/medusa.ts")
	var transactional, annotated []bool
	for _, node := range tsx.Preorder(subject.program.GetSourceFile("/medusa.ts")) {
		if !ast.IsPropertyAccessExpression(node) || node.Name().Text() != "list" {
			continue
		}
		transactional = append(transactional, TransactionalMedusaList(node, subject.checker))
		annotated = append(annotated, HasMedusaListAnnotation(node, subject.checker))
	}
	wantTransactional := []bool{true, false, false, false}
	wantAnnotated := []bool{true, true, true, false}
	for index := range wantTransactional {
		if len(transactional) != len(wantTransactional) {
			t.Fatalf("found %d list accesses", len(transactional))
		}
		if transactional[index] != wantTransactional[index] {
			t.Errorf("list access %d: TransactionalMedusaList = %v, want %v", index, transactional[index], wantTransactional[index])
		}
		if annotated[index] != wantAnnotated[index] {
			t.Errorf("list access %d: HasMedusaListAnnotation = %v, want %v", index, annotated[index], wantAnnotated[index])
		}
	}
}

const bookshelfService = `
	class Svc {
		#orders; #lines;
		/**
		 * @param {object} deps.orders bookshelf model
		 * @param {object} deps.lines - bookshelf model
		 */
		constructor(deps) { this.#orders = deps.orders; this.#lines = deps.lines; }
		async load() {
			const rows = await this.#orders.findAll();
			for (const row of rows.models) {
				await this.#lines.findOne({ id: row.get('id') });
			}
		}
	}
`

func TestBookshelfReadLoop(t *testing.T) {
	for name, test := range map[string]struct {
		manifest string
		want     bool
	}{
		"declared":    {`{"dependencies":{"bookshelf":"^1.2.0"}}`, true},
		"blank":       {`{"dependencies":{"bookshelf":"  "}}`, false},
		"other":       {`{"dependencies":{"knex":"^1.0.0"}}`, false},
		"no manifest": {``, false},
	} {
		sources := map[string]string{"/app/src/svc.js": bookshelfService}
		if test.manifest != "" {
			sources["/app/package.json"] = test.manifest
		}
		subject := newBehaviourProgram(t, sources, "/app/src/svc.js")
		calls := subject.calls("/app/src/svc.js", "findOne")
		if len(calls) != 1 {
			t.Fatalf("%s: found %d findOne calls", name, len(calls))
		}
		owner := BookshelfReadLoop(subject.files, calls[0], subject.checker)
		if (owner != nil) != test.want {
			t.Errorf("%s: BookshelfReadLoop owner = %v, want a loop %v", name, owner != nil, test.want)
		}
		if owner != nil && !ast.IsForOfStatement(owner) {
			t.Errorf("%s: the loop is %v", name, owner.Kind)
		}
	}
}

func TestLegacyMongoServiceLoop(t *testing.T) {
	for name, test := range map[string]struct {
		driver string
		want   bool
	}{
		"legacy driver": {"^2.2.36", true},
		"modern driver": {"^3.1.0", false},
		"no driver":     {"", false},
	} {
		dependencies := `{}`
		if test.driver != "" {
			dependencies = `{"mongodb":"` + test.driver + `"}`
		}
		subject := newBehaviourProgram(t, map[string]string{
			"/app/package.json": `{"name":"app","private":true,"main":"index.js","dependencies":` + dependencies + `}`,
			"/app/index.js": `
				import { MongoClient } from 'mongodb';
				function Dao(db) {
					this.read = function () {
						return db.collection('items').findOne({ id: 1 });
					};
				}
				function main(db) {
					db.collection('rows').find({}).toArray(function (error, rows) {
						rows.forEach(function (row) {
							const dao = new Dao(db);
							dao.read(row);
						});
					});
				}
				MongoClient.connect('mongodb://localhost', function (error, db) {
					main(db);
				});
			`,
		}, "/app/index.js")
		calls := subject.calls("/app/index.js", "read")
		if len(calls) != 1 {
			t.Fatalf("%s: found %d read calls", name, len(calls))
		}
		loop := LegacyMongoServiceLoop(subject.files, calls[0], subject.program)
		if (loop != nil) != test.want {
			t.Errorf("%s: LegacyMongoServiceLoop = %v, want a loop %v", name, loop != nil, test.want)
			continue
		}
		if loop != nil && (!ast.IsFunctionExpression(loop.Owner) || !ast.IsFunctionExpression(loop.Declaration) ||
			!ast.IsPropertyAccessExpression(loop.Operation) || loop.Operation.Name().Text() != "findOne") {
			t.Errorf("%s: unexpected loop %+v", name, loop)
		}
	}
}

func TestProvenSourcePrismaRead(t *testing.T) {
	subject := newBehaviourProgram(t, map[string]string{
		"/app/package.json":                           `{"name":"app"}`,
		"/app/prisma/schema.prisma":                   "model User {\n  id Int @id\n}\n",
		"/app/node_modules/@prisma/client/index.d.ts": "export declare class PrismaClient {}\n",
		"/app/src/users.ts": `
			import { PrismaClient } from '@prisma/client';
			declare const prisma: PrismaClient;
			async function read() {
				await prisma.user.findMany();
				await prisma.ghost.findMany();
				await prisma.user.create({});
				prisma.user.findMany();
			}
		`,
	}, "/app/src/users.ts")
	var results []bool
	for _, node := range tsx.Preorder(subject.program.GetSourceFile("/app/src/users.ts")) {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			continue
		}
		results = append(results, ProvenSourcePrismaRead(subject.files, node, node.Expression(), subject.checker))
	}
	want := []bool{true, false, false, false}
	if len(results) != len(want) {
		t.Fatalf("results = %v", results)
	}
	for index := range want {
		if results[index] != want[index] {
			t.Errorf("read %d = %v, want %v (all: %v)", index, results[index], want[index], results)
		}
	}
}
