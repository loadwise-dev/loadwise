package ormorm

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseStatement(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/loops.ts", Path: "/loops.ts"}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0]
}

func TestQueryTextAndLimits(t *testing.T) {
	for _, test := range []struct {
		source   string
		capped   bool
		mutation bool
	}{
		{"db.query('\uFEFF DeLeTe from t LIMIT 2')", true, true},
		{"db.query('UPDATEd unlimited')", false, false},
		{"db.query('with x as (select 1)')", false, true},
		{"db.query(('INSERT into x'))", false, false},
		{"db.query(`select ${columns} from t LiMit ${n}`)", true, false},
		{"db.query(`delete from ${table}`)", false, false},
		{"db.delete(t).where(filter)", false, true},
		{"db.del().query('select 1')", false, false},
		{"db.createMany({ ...opts, take })", true, true},
		{"db.find({ ['limit']: 1 })", false, false},
		{"db.find({ 'first': 0 })", true, false},
	} {
		call := parseStatement(test.source).Expression()
		if got := isCappedQuery(call); got != test.capped {
			t.Errorf("isCappedQuery(%s) = %v", test.source, got)
		}
		if got := isMutation(call); got != test.mutation {
			t.Errorf("isMutation(%s) = %v", test.source, got)
		}
	}
	// Template spans are joined with spaces, with no separator after the head.
	if text, ok := sqlText(parseStatement("`head${a}middle${b}end`").Expression()); !ok || text != "headmiddle end" {
		t.Fatalf("sqlText = %q, %v", text, ok)
	}
}

func TestScheduledMethods(t *testing.T) {
	class := parseStatement(`@queue.Processor('jobs')
		class Tasks {
			@other @jobs.DailyCron() scheduled() { this.helper(); }
			helper() { this.indirect(); }
			indirect() {}
			process() {}
			@PreProcess() unrelated() {}
			@Process() worker() {}
			@Interval() repeat() { other.unrelated(); }
			@MyTimeout later() {}
		}`)
	methods := class.Members()
	if got := decoratorNames(methods[0]); !slices.Equal(got, []string{"other", "DailyCron"}) {
		t.Fatalf("decoratorNames = %v", got)
	}
	for i, want := range []bool{true, true, false, true, false, true, true, true} {
		if got := runsOnSchedule(methods[i]); got != want {
			t.Errorf("runsOnSchedule(%s) = %v", methods[i].Name().Text(), got)
		}
	}
}

func TestCountersAndIdentifiers(t *testing.T) {
	owner := parseStatement(`for (let i = 0, j = 3; i < rows.length; i++) {
		const row = rows[i], {id} = row;
		function nested() { const ignored = rows[j]; }
		read(id, row.id, "missing");
	}`)
	if names := loopCounters(owner).Values(); !slices.Equal(names, []string{"i", "j", "row", "id"}) {
		t.Errorf("loopCounters = %v", names)
	}
	if names := conditionNamesOf(owner).Values(); !slices.Equal(names, []string{"i", "rows", "length"}) {
		t.Errorf("conditionNamesOf = %v", names)
	}
	counts := identifierCounts(owner)
	if counts["id"] != 3 || counts["i"] != 1 || counts["ignored"] != 1 || counts["missing"] != 0 {
		t.Errorf("identifierCounts = %v", counts)
	}
	if !Mentions(owner, map[string]bool{"ignored": true}) || Mentions(owner, map[string]bool{"missing": true}) {
		t.Error("mentions should visit nested identifiers and ignore string literals")
	}
}

func TestSequentialByDesign(t *testing.T) {
	for _, test := range []struct {
		loop       string
		sequential bool
	}{
		{"while (state.next) { state.next = await repo.read(state['next'].id); }", true},
		{"while (state.next) { state.next = await repo.read(state.other); }", false},
		{"while (state.next) { const row = await repo.read(); ({ key: state.next } = row); }", true},
		{"while (queue.length) { const row = await repo.read(); queue.push(row.id); }", true},
		{"while (true) { const row = await repo.read(); if (!row) break; }", false},
		{"while (true) { const row = await repo.read(); if (!row) break; work(row); }", true},
		{"for (;;) { const row = await repo.deleteMany(); if (!row) break; }", true},
		{"for (let i = 0; i < 5; i++) { const id = ids[i]; const row = await repo.read(id); if (!row) break; work(row); }", false},
		{"while (true) { try { await repo.read(); } catch { continue; } }", true},
		{"while (true) { try { await repo.read(); } catch { for (;;) continue; } }", false},
		{"while (pending) { try { await repo.read(); } catch { continue; } }", false},
	} {
		owner := tsx.Statements(parseStatement("async function run() {" + test.loop + "}").Body())[0]
		var call *ast.Node
		tsx.ForEachDescendant(owner, func(node *ast.Node) {
			if ast.IsAwaitExpression(node) {
				call = node.Expression()
			}
		})
		if call == nil {
			t.Fatalf("missing awaited call in %s", test.loop)
		}
		if got := IsSequentialByDesign(call, owner); got != test.sequential {
			t.Errorf("IsSequentialByDesign(%s) = %v", test.loop, got)
		}
	}
}

func TestPositionRewrites(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"for (const [i, row] of rows.entries()) db.update(row.id, {position: i + 1})", true},
		{"for (const [, row] of rows.entries()) db.update(row.id, {position: row.position + 1})", true},
		{"for (const row of rows) db.update(row.id, {position: row.rank})", false},
		{"for (const row of rows) db.update(row.id, {['rank']: row.rank})", false},
		{"for (let i = 0; i < rows.length; i++) db.update({position: i}, {})", false},
	} {
		owner := parseStatement(test.source)
		if got := rewritesPositions(owner.Statement().Expression(), owner); got != test.want {
			t.Errorf("rewritesPositions(%s) = %v", test.source, got)
		}
	}
}

func TestCollectionsAndRelations(t *testing.T) {
	if !SortedBeforeLoop(parseStatement("for (const x of [...xs].toSorted()) {}"), nil) ||
		SortedBeforeLoop(parseStatement("for (let i = 0; i < xs.reverse().length; i++) {}"), nil) {
		t.Error("expected only toSorted to establish a fixed order")
	}
	callback := tsx.Arguments(parseStatement("([1,2] as const).map(x => f(x))").Expression())[0]
	if !IteratesArrayLiteral(callback) || !IteratesArrayLiteral(parseStatement("for (const x of ([1] as const)) {}")) ||
		IteratesArrayLiteral(parseStatement("for (const x of xs) {}")) {
		t.Error("expected only literal receivers and literal for-of collections")
	}
	for _, source := range []string{"['items']", "({ items: false })", "({ ...opts, 'items': true })"} {
		if !loadsRelation(parseStatement(source).Expression(), "items") {
			t.Errorf("expected relation in %s", source)
		}
	}
	if loadsRelation(parseStatement("({ ['items']: true })").Expression(), "items") {
		t.Error("computed keys must not count")
	}
}

func typedNodes(t *testing.T, source string) ([]*ast.Node, *checker.Checker) {
	const filename = "/loops.ts"
	files := vfstest.FromMap(map[string]string{filename: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{
			FileNames: []string{filename}, CompilerOptions: &core.CompilerOptions{NoLib: core.TSTrue},
		}},
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	// FindRepeatOwner keeps its per-checker state on the tracked engine program.
	job := &rule.Program{TS: program, Checker: typeChecker, Options: program.Options()}
	t.Cleanup(job.Track())
	return tsx.Preorder(program.GetSourceFile(filename)), typeChecker
}

func TestReviewReasonOrder(t *testing.T) {
	nodes, typeChecker := typedNodes(t, `
		class Worker {
			@Cron() async execute() {
				const rows = await db.findMany({take: 5});
				for (const row of rows) {
					try { db.update(row.id, {position: row.position + 1}) } catch { continue; }
					try { db.read(row.id) } catch { continue; }
					db.read(row.id);
				}
				const order = await db.findUnique({include: {items: true}});
				for (const item of order.items) db.read(item.id);
				for (const item of db.findMany({})) db.read(item.id);
			}
		}
	`)
	var reasons []string
	for _, node := range nodes {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			continue
		}
		method := node.Expression().Name().Text()
		if method != "update" && method != "read" {
			continue
		}
		owner := tsx.FindAncestor(node, ast.IsForOfStatement)
		reason := LoopReviewReason(node, owner, typeChecker, "orm-query-in-loop")
		if reason == nil {
			reasons = append(reasons, "")
		} else {
			reasons = append(reasons, *reason)
		}
	}
	want := []string{
		"Each row is written to a position",
		"The loop can handle a failure for one item",
		"Runs in a scheduled job or queue worker",
		"The loop walks `order.items`",
		"",
	}
	if !slices.EqualFunc(reasons, want, func(reason, prefix string) bool {
		return (reason == "") == (prefix == "") && strings.HasPrefix(reason, prefix)
	}) {
		t.Errorf("review reasons in call order = %q", reasons)
	}
}

func TestTypedLoopHelpers(t *testing.T) {
	const source = `
		interface AbortSignal { aborted: boolean }
		interface EntityManager { id: number }
		declare const db: any, signal: AbortSignal, manager: EntityManager;
		async function run() {
			const order = await db.findOneByOrFail({ relations: ['items'] });
			for (const item of order /* keep */ .items) {
				if (signal.aborted) break;
				query(manager);
				query(item);
			}
			db.$transaction(async (client: any) => query(client));
			let next = true;
			while (next) { next = await more(); }
		}
		declare function more(): boolean;
	`
	nodes, typeChecker := typedNodes(t, source)
	var clients []bool
	var foundLease, advances bool
	var children string
	for _, node := range nodes {
		switch node.Kind {
		case ast.KindForOfStatement:
			foundLease = StopsOnLostLease(node, typeChecker)
			children, _ = childrenOfOneRecord(node, typeChecker)
		case ast.KindCallExpression:
			if ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "query" {
				clients = append(clients, PassesTransactionClient(node, typeChecker))
			}
			if ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "more" {
				advances = AdvancesLoopCondition(node, tsx.FindAncestor(node, ast.IsWhileStatement), typeChecker)
			}
		}
	}
	if !foundLease || !advances || children != "order /* keep */ .items" || !slices.Equal(clients, []bool{true, false, true}) {
		t.Errorf("lease = %v, advances = %v, children = %q, transaction clients = %v", foundLease, advances, children, clients)
	}
}
