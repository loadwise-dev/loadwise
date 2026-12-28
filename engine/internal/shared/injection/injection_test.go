package injection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// buildProgram makes an in-memory program of the files and tracks it as the engine does.
func buildProgram(t *testing.T, files map[string]string, roots []string) (*compiler.Program, *checker.Checker) {
	t.Helper()
	fileSystem := vfstest.FromMap(files, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, roots, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	untrack := (&rule.Program{TS: program, Checker: typeChecker}).Track()
	t.Cleanup(untrack)
	return program, typeChecker
}

// collect lists the nodes of the kind in source order.
func collect(file *ast.SourceFile, kind ast.Kind) []*ast.Node {
	var found []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == kind {
			found = append(found, node)
		}
	})
	return found
}

func pointer(text string) *string { return &text }

func TestSmallHelpers(t *testing.T) {
	trace := &model.Trace{Label: "req.query.sort"}
	if got := SourceSuffix(trace); got != " (`req.query.sort`)" {
		t.Errorf("SourceSuffix = %q", got)
	}
	if SourceSuffix(nil) != "" {
		t.Error("SourceSuffix(nil) must be empty")
	}
	if hopReason(&model.Trace{Hops: 1}) != "" || hopReason(&model.Trace{Hops: 2}) != secondHopReason || hopReason(nil) != "" {
		t.Error("hopReason threshold is two hops")
	}
	for module, want := range map[string]bool{"mysql": true, "mysql2": true, "mysql2/promise": true, "mysql22": false, "mysqlx": false, "": false} {
		if IsMysqlModule(module) != want {
			t.Errorf("IsMysqlModule(%q) = %v, want %v", module, !want, want)
		}
	}
	// `found.method && found.exported !== found.method ? found.method : found.exported`
	cases := []struct {
		found *model.LibraryCall
		want  string
	}{
		{nil, ""},
		{&model.LibraryCall{Exported: pointer("render")}, "render"},
		{&model.LibraryCall{Exported: pointer("default"), Method: pointer("render")}, "render"},
		{&model.LibraryCall{Exported: pointer("render"), Method: pointer("render")}, "render"},
		{&model.LibraryCall{Method: pointer("render")}, "render"},
		{&model.LibraryCall{Exported: pointer("render"), Method: pointer("")}, "render"},
		{&model.LibraryCall{}, ""},
	}
	for _, test := range cases {
		if got := CalledExport(test.found); got != test.want {
			t.Errorf("CalledExport(%+v) = %q, want %q", test.found, got, test.want)
		}
	}
	if !HasModule(SequelizeModules, "sequelize-typescript") || HasModule(SequelizeModules, "") || HasModule(SequelizeModules, "mysql") {
		t.Error("HasModule membership")
	}
}

func TestCreatedByAndLocalValues(t *testing.T) {
	const source = `
		declare function createPool(): object;
		declare const mysql: { createPool(): object };
		const pool = mysql.createPool();
		const alias = pool;
		const fallback = other || alias;
		let table = 'users';
		table += '_archive';
		const text = ` + "`select * from ${table}`" + `;
		check(alias, fallback, table, text, a.b);
	`
	program, typeChecker := buildProgram(t, map[string]string{"/repo/a.ts": source}, []string{"/repo/a.ts"})
	file := program.GetSourceFile("/repo/a.ts")
	calls := collect(file, ast.KindCallExpression)
	check := calls[len(calls)-1]
	arguments := tsx.Arguments(check)
	isCreatePool := func(created *ast.Node) bool {
		return ast.IsCallExpression(created) && MethodName(created) == "createPool"
	}
	if !CreatedBy(arguments[0], isCreatePool, typeChecker, 0) {
		t.Error("alias of a pool must be created by the factory")
	}
	if !CreatedBy(arguments[1], isCreatePool, typeChecker, 0) {
		t.Error("`other || alias` is created by the factory through the right operand")
	}
	if CreatedBy(arguments[2], isCreatePool, typeChecker, 0) || CreatedBy(nil, isCreatePool, typeChecker, 0) {
		t.Error("a string variable is not a factory value")
	}
	values, ok := LocalValues(arguments[2], typeChecker)
	if !ok || len(values) != 2 || values[0].Text() != "users" {
		t.Errorf("LocalValues of a let = %v %v, want initializer plus the += operand", values, ok)
	}
	if _, ok := LocalValues(arguments[3], typeChecker); !ok {
		t.Error("a const has local values")
	}
	if values, ok := LocalValues(arguments[3], typeChecker); !ok || len(values) != 1 {
		t.Errorf("a const holds only its initializer, got %d", len(values))
	}
	if _, ok := LocalValues(arguments[4].Expression(), typeChecker); ok {
		t.Error("an undeclared name has no local values")
	}
	if InitializerOf(arguments[0], typeChecker).Kind != ast.KindIdentifier {
		t.Error("InitializerOf(alias) is the aliased identifier")
	}
	if CalledExport(nil) != "" {
		t.Error("CalledExport(nil)")
	}
}

func TestPositionalArguments(t *testing.T) {
	program, _ := buildProgram(t, map[string]string{"/repo/a.ts": "f(...['a', b], ...c, ...[...['d']], e);"}, []string{"/repo/a.ts"})
	file := program.GetSourceFile("/repo/a.ts")
	call := collect(file, ast.KindCallExpression)[0]
	var texts []string
	for _, argument := range PositionalArguments(tsx.Arguments(call)) {
		texts = append(texts, tsx.Text(file, argument))
	}
	want := []string{"'a'", "b", "...c", "'d'", "e"}
	if len(texts) != len(want) {
		t.Fatalf("PositionalArguments = %v, want %v", texts, want)
	}
	for index := range want {
		if texts[index] != want[index] {
			t.Errorf("PositionalArguments[%d] = %q, want %q", index, texts[index], want[index])
		}
	}
	if MethodName(call) != "" {
		t.Error("a plain call has no method name")
	}
}

func TestUnresolvedPartsAndPlaceholders(t *testing.T) {
	const source = `
		const TABLES = ['a', 'b'];
		function run(ids: number[], name: string) {
			const fixed = 'select 1';
			let sql = 'select * from users where id in (';
			sql += ids.map(() => '?').join(', ');
			sql += ')';
			for (const table of TABLES) { query(` + "`select * from ${table}`" + `); }
			query(` + "`select ${name} from t`" + `);
			query(fixed + name);
			query(sql);
			query(ids.map((_, i) => '$' + (i + 1)).join(','));
		}
	`
	program, typeChecker := buildProgram(t, map[string]string{"/repo/a.ts": source}, []string{"/repo/a.ts"})
	file := program.GetSourceFile("/repo/a.ts")
	context := PlaceholderContext{Checker: typeChecker}
	var queries []*ast.Node
	for _, call := range collect(file, ast.KindCallExpression) {
		if call.Expression().Kind == ast.KindIdentifier && call.Expression().Text() == "query" {
			queries = append(queries, call)
		}
	}
	if len(queries) != 5 {
		t.Fatalf("expected five query calls, got %d", len(queries))
	}
	argumentOf := func(index int) *ast.Node { return tsx.Arguments(queries[index])[0] }
	// The loop element is a literal of a const array: nothing is left unresolved.
	if parts, ok := UnresolvedParts(argumentOf(0), queries[0], context, 0); !ok || len(parts) != 0 {
		t.Errorf("literal loop element: parts=%d ok=%v", len(parts), ok)
	}
	// A parameter is a runtime value.
	if parts, ok := UnresolvedParts(argumentOf(1), queries[1], context, 0); !ok || len(parts) != 1 || parts[0].Text() != "name" {
		t.Errorf("runtime parameter: parts=%d ok=%v", len(parts), ok)
	}
	if parts, ok := UnresolvedParts(argumentOf(2), queries[2], context, 0); !ok || len(parts) != 1 {
		t.Errorf("`fixed + name`: parts=%d ok=%v", len(parts), ok)
	}
	// `let` with `+=` of a placeholder list: every value is fixed.
	if parts, ok := UnresolvedParts(argumentOf(3), queries[3], context, 0); !ok || len(parts) != 0 {
		t.Errorf("accumulated text: parts=%d ok=%v", len(parts), ok)
	}
	if !IsPlaceholderList(argumentOf(4), queries[4], context) {
		t.Error("`ids.map((_, i) => '$' + (i + 1)).join(',')` is a placeholder list")
	}
	if parts, ok := UnresolvedParts(argumentOf(3), queries[3], context, MaxVariableDepth); ok || parts != nil {
		t.Error("an identifier at the depth limit is not assembled here")
	}
}

func TestMysqlEscape(t *testing.T) {
	const source = `
		import mysql from 'mysql';
		const pool = mysql.createPool({});
		pool.query('select ' + pool.escape(name) + ' from ' + pool.escapeId(table));
		pool.escape(obj);
	`
	program, typeChecker := buildProgram(t, map[string]string{"/repo/a.ts": source}, []string{"/repo/a.ts"})
	file := program.GetSourceFile("/repo/a.ts")
	mysqlModule := "mysql"
	libraryCall := func(call *ast.Node) *model.LibraryCall {
		if ast.IsCallExpression(call) && MethodName(call) == "createPool" {
			return &model.LibraryCall{Module: &mysqlModule}
		}
		return nil
	}
	context := PlaceholderContext{Checker: typeChecker, LibraryCall: libraryCall}
	var escapes []*ast.Node
	for _, call := range collect(file, ast.KindCallExpression) {
		if method := MethodName(call); method == "escape" || method == "escapeId" {
			escapes = append(escapes, call)
		}
	}
	if len(escapes) != 3 {
		t.Fatalf("expected three escape calls, got %d", len(escapes))
	}
	// Types are not loaded (NoLib), so `name` and `obj` are error types: `any`-like values are not scalar, while the
	// identifier helper accepts any name.
	if isMysqlEscape(escapes[0], context) {
		t.Error("escape(name) of an untyped value must not earn credit")
	}
	if !isMysqlEscape(escapes[1], context) {
		t.Error("escapeId(table) quotes an identifier")
	}
	if isMysqlEscape(escapes[1], PlaceholderContext{Checker: typeChecker}) {
		t.Error("without libraryCall nothing is a mysql escape")
	}
	if !IsMysqlFactory(collect(file, ast.KindCallExpression)[0], libraryCall) && IsMysqlFactory(collect(file, ast.KindCallExpression)[0], func(*ast.Node) *model.LibraryCall { return nil }) {
		t.Error("IsMysqlFactory follows libraryCall")
	}
}

func TestFrameworkMiddlewareFiles(t *testing.T) {
	project := []string{"/repo/src/app/page.ts", "/repo/web/routes/index.ts", "/repo/src/middleware.ts"}
	for fileName, want := range map[string]bool{
		"/repo/server/middleware/limit.ts": true,
		"/repo/start/kernel.ts":            true,
		"/repo/src/middleware.ts":          true,
		"/repo/src/proxy.mjs":              true,
		"/repo/lib/middleware.ts":          false,
		"/repo/web/hooks.server.ts":        true,
		"/repo/web/hooks.server/index.js":  true,
		"/repo/other/hooks.server.ts":      false,
		"/repo/src/middleware.d.ts":        false,
	} {
		if got := isFrameworkMiddleware(fileName, project); got != want {
			t.Errorf("isFrameworkMiddleware(%q) = %v, want %v", fileName, got, want)
		}
	}
}

func TestNuxtSecurityAndCallsLimiter(t *testing.T) {
	const enabled = "export default defineNuxtConfig({ modules: ['nuxt-security'] });"
	const turnedOff = "export default defineNuxtConfig({ modules: ['nuxt-security'], security: { rateLimiter: false } });"
	const elsewhere = "export default defineNuxtConfig({ plugins: ['nuxt-security'] });"
	const limiter = "import x from 'y'; // rateLimit\nconst unused = 1;\nfoo.limiter.consume(a);\n"
	const commentOnly = "// rateLimit(a)\nconst a = 1;"
	program, _ := buildProgram(t, map[string]string{
		"/repo/enabled.ts": enabled, "/repo/off.ts": turnedOff, "/repo/else.ts": elsewhere,
		"/repo/limiter.ts": limiter, "/repo/comment.ts": commentOnly,
	}, []string{"/repo/enabled.ts", "/repo/off.ts", "/repo/else.ts", "/repo/limiter.ts", "/repo/comment.ts"})
	for name, want := range map[string]bool{"enabled": true, "off": false, "else": false} {
		if got := nuxtSecurityLimits(program.GetSourceFile("/repo/" + name + ".ts")); got != want {
			t.Errorf("nuxtSecurityLimits(%s) = %v, want %v", name, got, want)
		}
	}
	if !callsLimiter(program.GetSourceFile("/repo/limiter.ts")) {
		t.Error("a call whose callee names a limiter counts")
	}
	if callsLimiter(program.GetSourceFile("/repo/comment.ts")) {
		t.Error("a comment does not count")
	}
}

func TestLimiterCoverage(t *testing.T) {
	const source = `
		import rateLimit from 'express-rate-limit';
		const app = express();
		const router = express.Router();
		const limiter = rateLimit({});
		router.get('/early', handler);
		app.use('/api', limiter);
		app.use('/api', router);
		if (flag) { router.use(limiter); }
		router.get('/late', handler);
		const other = express.Router();
		other.get('/x', handler);
		app.use(other);
		app.use(helmet());
	`
	program, typeChecker := buildProgram(t, map[string]string{"/repo/a.ts": source}, []string{"/repo/a.ts"})
	file := program.GetSourceFile("/repo/a.ts")
	uses := middlewareUsesOf(typeChecker, []*ast.SourceFile{file})
	summary := &ProgramSummary{middlewareUses: uses}
	var routerDeclaration, otherDeclaration *ast.Node
	var earlyRoute, lateRoute, otherRoute *ast.Node
	for _, call := range collect(file, ast.KindCallExpression) {
		if !ast.IsPropertyAccessExpression(call.Expression()) {
			continue
		}
		receiver := call.Expression().Expression()
		switch MethodName(call) {
		case "get":
			switch receiver.Text() {
			case "router":
				routerDeclaration = ReceiverDeclaration(receiver, typeChecker)
				if tsx.Arguments(call)[0].Text() == "/early" {
					earlyRoute = call
				} else {
					lateRoute = call
				}
			case "other":
				otherDeclaration = ReceiverDeclaration(receiver, typeChecker)
				otherRoute = call
			}
		}
	}
	if routerDeclaration == nil || otherDeclaration == nil {
		t.Fatal("declarations not found")
	}
	// `/early` is registered before the router's own limiter, but the app limits `/api` before mounting the router.
	if got := LimitedReceiver(summary, routerDeclaration, earlyRoute, "/early", 0); got != CoverageCovered {
		t.Errorf("early route: %q", got)
	}
	if got := LimitedReceiver(summary, routerDeclaration, lateRoute, "/late", 0); got != CoverageCovered {
		t.Errorf("late route: %q", got)
	}
	if got := LimitedReceiver(summary, otherDeclaration, otherRoute, "/x", 0); got != "" {
		t.Errorf("a router mounted at the root of an app whose limiter covers only /api is not covered, got %q", got)
	}
	if !ChainAppliesLimiter(summary, routerDeclaration, 0) || !ChainAppliesLimiter(summary, otherDeclaration, 0) {
		t.Error("both routers have a limiter in their chain")
	}
	if !AppliedInFile(summary, "/repo/a.ts") || AppliedInFile(summary, "/repo/b.ts") {
		t.Error("the router's whole-receiver limiter is applied from a.ts")
	}
	if IsLimiter(nil, CheckerHolder{Checker: typeChecker}, 0) {
		t.Error("nil is not a limiter")
	}
}

// JavaScript's `/i` does not fold U+017F to `s`; Go's `(?i)s` does.
func TestLimiterWordsMatchLikeJavaScript(t *testing.T) {
	for text, want := range map[string]bool{
		"Slow-Down": true, "SLOWDOWN": true, "RateLimit": true, "rate-limit": true, "Throttle": true, "LIMITER": true,
		"\u017flow-down": false, "slow\u2010down": false, "rate limit": false,
	} {
		if got := limiterWord.MatchString(text); got != want {
			t.Errorf("limiterWord(%q) = %v, want %v", text, got, want)
		}
		if got := limiterName.MatchString(text); got != want {
			t.Errorf("limiterName(%q) = %v, want %v", text, got, want)
		}
	}
}
