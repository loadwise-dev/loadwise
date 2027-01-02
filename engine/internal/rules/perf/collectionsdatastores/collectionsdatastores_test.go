package collectionsdatastores

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseSource(source string) *ast.SourceFile {
	const fileName = "/datastores.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

// firstExpression is the expression of the first statement of the source, without its parentheses.
func firstExpression(source string) *ast.Node {
	return tsx.SkipParentheses(parseSource(source).Statements.Nodes[0].Expression())
}

func TestValidStatelessFlags(t *testing.T) {
	cases := map[string]bool{
		"":     true,
		"i":    true,
		"dims": true,
		"gi":   false,
		"ii":   false,
		"uv":   false,
		"v":    true,
		"y":    false,
	}
	for flags, want := range cases {
		if got := validStatelessFlags(flags); got != want {
			t.Errorf("validStatelessFlags(%q) = %v, want %v", flags, got, want)
		}
	}
}

func TestValidPattern(t *testing.T) {
	flags := "i"
	if !validPattern(`^a+\d{2}$`, nil) || !validPattern(`(?:ab|cd)\b`, &flags) {
		t.Error("a well-formed pattern is valid")
	}
	if validPattern(`(`, nil) || validPattern(`[a-`, nil) {
		t.Error("a malformed pattern is invalid")
	}
	if validPattern(strings.Repeat("a", 1025), nil) || !validPattern(strings.Repeat("a", 1024), nil) {
		t.Error("the length bound is 1024 UTF-16 units")
	}
	// 600 astral characters are 1200 UTF-16 units but 600 runes.
	if validPattern(strings.Repeat("\U0001F600", 600), nil) {
		t.Error("the length bound counts UTF-16 units")
	}
}

func TestSelectGrammar(t *testing.T) {
	counted := []string{
		"SELECT id FROM users",
		"select * from public.users where id = $1;",
		"SELECT a, b.c FROM t WHERE x >= $1 AND y = ANY($2)  ;  ",
		"select id from t where (a = $1 or b <> $2)",
	}
	for _, text := range counted {
		if !countRead.Test(text) || !firstRead.Test(text) {
			t.Errorf("%q should match the count and first grammar", text)
		}
	}
	rejected := []string{
		"select id from users limit 1",
		"select count(*) from users",
		"select id from users for update",
		"select id from a; select id from b",
		"select id from users where id = 1",
	}
	for _, text := range rejected {
		if countRead.Test(text) || firstRead.Test(text) {
			t.Errorf("%q should not match", text)
		}
	}
	if !firstRead.Test("select id from t order by name desc nulls last, id") || countRead.Test("select id from t order by id") {
		t.Error("order by belongs to the first grammar only")
	}
	match := firstRead.Exec("SELECT a, b.c FROM t")
	if projectionText, ok := match.Named("projection"); !ok || projectionText != "a, b.c" {
		t.Errorf("projection = %q, %v", projectionText, ok)
	}
}

func TestNonBatchableCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"  BEGIN":                true,
		"set search_path = x":    true,
		"settings_table":         false,
		"select 1":               false,
		"create table t (a int)": true,
		"endpoint":               false,
	} {
		if got := nonBatchableCommand.Test(text); got != want {
			t.Errorf("nonBatchableCommand(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestReadsProjectedField(t *testing.T) {
	if !readsProjectedField(nil, "*", "id") || !readsProjectedField(nil, "a, T.Id", "id") || readsProjectedField(nil, "a, b", "id") {
		t.Error("projection membership")
	}
	if readsProjectedField(nil, "*", "Id") || readsProjectedField(nil, "*", "") {
		t.Error("the field must be a lowercase column name")
	}
	allowed := firstExpression("({ text: 'x', values: [1], name: 'n' })")
	if !readsProjectedField(allowed, "*", "id") {
		t.Error("text, values and name keep rows as objects")
	}
	for _, source := range []string{"({ rowMode: 'array' })", "({ ...options })", "({ [key]: 1 })"} {
		if readsProjectedField(firstExpression(source), "*", "id") {
			t.Errorf("%s changes the row shape", source)
		}
	}
}

func TestLiteralQueryText(t *testing.T) {
	cases := []struct {
		source string
		text   string
		found  bool
	}{
		{"'select 1'", "select 1", true},
		{"`select 2`", "select 2", true},
		{"({ text: 'select 3', values: [] })", "select 3", true},
		{"({ values: [] })", "", false},
		{"({ text: 'a', submit() {} })", "", false},
		{"({ text: sql })", "", false},
		{"({ ['text']: 'a' })", "", false},
		{"({ text })", "", false},
		{"sql", "", false},
	}
	for _, testCase := range cases {
		text, found := literalQueryText(firstExpression(testCase.source))
		if text != testCase.text || found != testCase.found {
			t.Errorf("literalQueryText(%s) = %q, %v; want %q, %v", testCase.source, text, found, testCase.text, testCase.found)
		}
	}
}

func TestLeadingQueryText(t *testing.T) {
	cases := map[string]string{
		"'begin' + other":      "begin",
		"`set ${a} b` + x + y": "set ",
		"'x'":                  "x",
		"({ text: 'drop x' })": "drop x",
	}
	for source, want := range cases {
		text, found := leadingQueryText(firstExpression(source))
		if !found || text != want {
			t.Errorf("leadingQueryText(%s) = %q, %v; want %q", source, text, found, want)
		}
	}
	if _, found := leadingQueryText(firstExpression("name")); found {
		t.Error("an identifier has no leading text")
	}
	if !runsNonBatchableCommand(firstExpression("'COMMIT'")) || runsNonBatchableCommand(firstExpression("'select 1'")) {
		t.Error("runsNonBatchableCommand")
	}
}

func TestQueryMember(t *testing.T) {
	for source, want := range map[string]bool{
		"client.query(sql)":    true,
		"(client.query)(sql)":  true,
		"client['query'](sql)": true,
		"client[`query`](sql)": true,
		"client.execute(sql)":  false,
		"client[name](sql)":    false,
		"query(sql)":           false,
	} {
		if got := queryMember(firstExpression(source)) != nil; got != want {
			t.Errorf("queryMember(%s) = %v, want %v", source, got, want)
		}
	}
}

func TestComparisonDirection(t *testing.T) {
	cases := map[string]string{
		"(a, b) => a - b":                     "ascending",
		"(a, b) => b - a":                     "descending",
		"(function (x, y) { return y - x })":  "descending",
		"((a, b) => (a) - (b))":               "ascending",
		"(a, b) => a - a":                     "",
		"(a, b) => a + b":                     "",
		"(a) => a - a":                        "",
		"(a, b = 1) => a - b":                 "",
		"(...a) => a":                         "",
		"async (a, b) => a - b":               "",
		"(function* (a, b) { return a - b })": "",
		"(a, b) => { log(); return a - b }":   "",
		"(a, b) => { return }":                "",
		"(a, c) => a - b":                     "",
		"(a, b) => a.x - b.x":                 "",
	}
	for source, want := range cases {
		order := comparisonDirection(firstExpression(source))
		got := ""
		if order != nil && order.ascending {
			got = "ascending"
		} else if order != nil {
			got = "descending"
		}
		if got != want {
			t.Errorf("comparisonDirection(%s) = %q, want %q", source, got, want)
		}
	}
}

func TestNumericSortExtremeSliceCopy(t *testing.T) {
	const source = `
		declare const groups: number[][], scores: readonly number[], prices: number[];
		declare const custom: {slice(): number[]}, labels: string[];
		const minima = groups.map(values => values.slice().sort((left, right) => left - right)[0]);
		const maximum = scores.slice().sort((left, right) => right - left)[0];
		const partial = prices.slice(1).sort((left, right) => left - right)[0];
		const page = prices.slice(0, 10).sort((left, right) => left - right)[0];
		const inPlace = prices.sort((left, right) => left - right)[0];
		const local = custom.slice().sort((left, right) => left - right)[0];
		const sorted = prices.slice().sort((left, right) => left - right);
		const second = prices.slice().sort((left, right) => left - right)[1];
		const alphabetical = labels.slice().sort((left, right) => left.localeCompare(right))[0];
	`
	const fileName = "prices.ts"
	project := testprogram.New(t, map[string]string{fileName: source})
	file := project.File(t, fileName)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, report.Details.String("verifiedArraySource"))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckSortExtreme(node, context)
		}
	}
	if want := []string{"values", "scores"}; !slices.Equal(reported, want) {
		t.Errorf("slice copies reported = %v, want %v", reported, want)
	}
}

func TestUsedEndpoint(t *testing.T) {
	cases := []struct {
		source string
		found  bool
		last   bool
	}{
		{"const first = sorted(a)[0]", true, false},
		{"const first = sorted(a).at(0)", true, false},
		{"const last = sorted(a).at(-1)", true, true},
		{"const last = (sorted(a) as number[]).at(-1)", true, true},
		{"const second = sorted(a).at(-2)", false, false},
		{"const second = sorted(a)[1]", false, false},
		{"sorted(a)[0]", false, false},
		{"sorted(a).at(0)", false, false},
		{"const first = sorted(a)?.[0]", false, false},
		{"const first = sorted(a)?.at(0)", false, false},
		{"const first = sorted(a).length", false, false},
		{"const first = sorted(a).at()", false, false},
		{"use(sorted(a)[0])", true, false},
		{"x = sorted(a)[0]", true, false},
		{"(sorted(a)[0], 1)", false, false},
		{"x += sorted(a)[0]", false, false},
		{"const y = 1 + sorted(a)[0]", true, false},
	}
	for _, testCase := range cases {
		file := parseSource(testCase.source)
		var call *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if call == nil && ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "sorted" {
				call = node
			}
		})
		endpoint := usedEndpoint(call)
		if (endpoint != nil) != testCase.found || (endpoint != nil && endpoint.last != testCase.last) {
			t.Errorf("usedEndpoint(%s) = %+v, want found=%v last=%v", testCase.source, endpoint, testCase.found, testCase.last)
		}
	}
}

func TestNumberOf(t *testing.T) {
	if jskit.NumberOrNaN("0") != 0 || jskit.NumberOrNaN("1") != 1 || jskit.NumberOrNaN("1e0") != 1 || jskit.NumberOrNaN("0.5") == 0 {
		t.Error("numberOf parses numeric literal text")
	}
	if !math.IsNaN(jskit.NumberOrNaN("nope")) {
		t.Error("numberOf is NaN for text that is not a number")
	}
}

func TestExportedName(t *testing.T) {
	named, defaulted, wildcard := "Pool", "default", "*"
	other := "Other"
	driver := &driverSpec{members: []string{"Redis", "Cluster"}}
	if name, ok := exportedName(&named, &driverSpec{members: []string{"Pool"}}); !ok || name != "Pool" {
		t.Error("a named member is itself")
	}
	if _, ok := exportedName(&defaulted, driver); ok {
		t.Error("only a default-exporting driver is created through its default")
	}
	driver.defaultExport = true
	if name, ok := exportedName(&wildcard, driver); !ok || name != "Redis" {
		t.Errorf("a whole module is the first member, got %q", name)
	}
	if _, ok := exportedName(&other, driver); ok {
		t.Error("an unknown export is not a creator")
	}
	if _, ok := exportedName(nil, driver); ok {
		t.Error("no export is not a creator")
	}
}

func TestMayLoadDriver(t *testing.T) {
	for _, sample := range []struct {
		name, source string
		want         bool
	}{
		{"unrelated", `import { join } from 'node:path';`, false},
		{"unquoted and partial names", `const pg = require("pg-format"); const redisKey = "redis-cache";`, false},
		{"later exact match", `const pg = require("pg-format"); const pool = require('pg');`, true},
		{"multiple drivers", `import 'mysql2/promise'; import "@redis/client";`, true},
		{"double quotes", `import "drizzle-orm/node-postgres";`, true},
		{"template literal", "const pool = require(`pg`);", true},
		{"cooked driver", `import "p\x67";`, true},
		{"cooked near miss", `import "p\x67-format";`, false},
		{"generated client", `const db = new PrismaClient();`, true},
	} {
		context := rule.NewContext(nil, nil, parseSource(sample.source), "performance")
		if got := mayLoadDriver(context); got != sample.want {
			t.Errorf("%s: got %t, want %t", sample.name, got, sample.want)
		}
	}
}

func BenchmarkMayLoadDriver(b *testing.B) {
	const block = `
	for (const item of rows) {
		if (item.status === "pending" && item.category !== 'archived') {
			totals.set(item.id, (totals.get(item.id) ?? 0) + item.amount);
		}
	}
`
	const blocks = 512
	large := "export function summarize(rows: Row[]) { const totals = new Map<string, number>();" +
		strings.Repeat(block, blocks) + "return totals; }\n"
	const imports = `import "pg"; import 'mysql2'; import 'mongoose'; import "redis";
		import 'knex'; import "typeorm"; import 'postgres'; import "@redis/client";`
	for _, sample := range []struct {
		name, source string
		want         bool
	}{
		{"small-negative", block, false},
		{"large-negative", large, false},
		{"sparse", large + `export const load = () => import("mysql2/promise");`, true},
		{"dense", imports + block, true},
	} {
		b.Run(sample.name, func(b *testing.B) {
			file := parseSource(sample.source)
			b.ReportAllocs()
			for b.Loop() {
				// Only the first check per file searches its text.
				context := rule.NewContext(nil, nil, file, "performance")
				if got := mayLoadDriver(context); got != sample.want {
					b.Fatalf("got %t, want %t", got, sample.want)
				}
			}
		})
	}
}

func TestDriverTables(t *testing.T) {
	for _, method := range []string{"createClient", "createPool", "createConnection", "createPoolCluster", "postgres", "knex", "drizzle", "MikroORM", "init"} {
		if !creationMethods[method] {
			t.Errorf("creationMethods lacks %s", method)
		}
	}
	for _, method := range []string{"Pool", "PrismaClient", "Sequelize"} {
		if creationMethods[method] {
			t.Errorf("creationMethods has %s, which is created with new", method)
		}
	}
	if drivers["@redis/client"].declarations[0] != "@redis/client" || len(drivers["@redis/client"].declarations) != 1 || !drivers["@redis/client"].factory {
		t.Error("@redis/client narrows the declaring packages of the redis driver")
	}
	if drivers["@mikro-orm/mongodb"] != mikroOrmDriver || drivers["pg"] != pgDriver {
		t.Error("shared driver specs")
	}
	prismaRuntimes := []string{"postgres", "sqlite", "mysql", "mariadb"}
	for _, dialect := range prismaRuntimes {
		driver := drivers["@prisma/orm-"+dialect+"/runtime"]
		if driver == nil || !driver.factory || !driver.defaultExport || driver.members[0] != dialect {
			t.Errorf("missing Prisma runtime factory for %s", dialect)
		}
	}
	if len(drivers) != 24+len(prismaRuntimes)+len(mikroOrmPackages) {
		t.Errorf("driver count %d", len(drivers))
	}
}

func TestAwaitedCallAndInput(t *testing.T) {
	cases := map[string]bool{
		"await workbook.xlsx.load(file)":  true,
		"const result = await load(file)": true,
		"const a = await load(x), b = 1":  false,
		"load(file)":                      false,
		"await load?.(file)":              false,
		"await (load(file))":              false,
		"const a = load(file)":            false,
	}
	for source, want := range cases {
		if got := awaitedCall(parseSource(source).Statements.Nodes[0]) != nil; got != want {
			t.Errorf("awaitedCall(%s) = %v, want %v", source, got, want)
		}
	}
	for source, want := range map[string]string{"upload": "upload", "(upload)": "upload", "upload.buffer": "upload.buffer", "upload.data": "", "a.b.buffer": "", "upload!": "upload"} {
		input := inputOf(firstExpression(source))
		got := ""
		if input != nil {
			got = input.binding.Text()
			if input.buffer {
				got += ".buffer"
			}
		}
		if got != want {
			t.Errorf("inputOf(%s) = %q, want %q", source, got, want)
		}
	}
}

func TestAfterDeclarations(t *testing.T) {
	file := parseSource("function f() { const a = 1; let b; await x(); await y(); }")
	block := file.Statements.Nodes[0].Body()
	statements := tsx.Statements(block)
	if !afterDeclarations(statements[2]) || afterDeclarations(statements[3]) || !afterDeclarations(statements[0]) {
		t.Error("only declarations may stand before the decode")
	}
}

func TestSkipByteWrappers(t *testing.T) {
	cases := map[string]string{
		"Buffer.from(await read(a))": "Buffer.from(await read(a))",
		"new Uint8Array(read(a))":    "new Uint8Array(read(a))",
		"(read(a) as Buffer)":        "(read(a) as Buffer)",
		"JSON.parse(read(a))":        "read(a)",
		"write(b, read(a))":          "read(a)",
		"Buffer.from(b, read(a))":    "read(a)",
	}
	for source, want := range cases {
		file := parseSource(source)
		var read *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if read == nil && ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "read" {
				read = node
			}
		})
		if got := nodeText(skipByteWrappers(read)); got != want {
			t.Errorf("skipByteWrappers(%s) = %q, want %q", source, got, want)
		}
	}
}

func TestFsModules(t *testing.T) {
	for text, want := range map[string]bool{"fs": true, "node:fs": true, "fs/promises": true, "node:fs/promises": true, "fs-extra": false, "node:fs/": false, "": false} {
		if fsModules[text] != want {
			t.Errorf("fsModules[%q] = %v, want %v", text, fsModules[text], want)
		}
	}
}

func TestConditionalFileTransforms(t *testing.T) {
	const source = `
	async function serve(req, res) {
		const template = await readFile(req.path, 'utf-8');
		res.send(req.preview ? render(template) : template);
		const page = await readFile(req.path, 'UTF8');
		res.send(req.raw ? page : decorate(page, req.title));
		const raw = await readFile(req.path, 'utf8');
		res.send(raw);
		const stream = await readFile(req.path, 'utf8');
		req.raw ? stream : res.end(stream);
		const binary = await readFile(req.path);
		res.send(req.preview ? render(binary) : binary);
		const reused = await readFile(req.path, 'utf8');
		cache.set(req.path, reused);
		res.send(req.preview ? render(reused) : reused);
	}
	`
	project := testprogram.New(t, map[string]string{"serve.ts": source})
	scope := project.File(t, "serve.ts").Statements.Nodes[0].Body()
	var transformed []string
	tsx.ForEachDescendant(scope, func(node *ast.Node) {
		if ast.IsCallExpression(node) && nodeText(expressionOf(node)) == "readFile" &&
			conditionallyTransformsText(node, scope, project.Checker) {
			transformed = append(transformed, tsx.Parent(skipByteWrappers(node)).Name().Text())
		}
	})
	if strings.Join(transformed, ",") != "template,page" {
		t.Errorf("conditional transforms = %v", transformed)
	}
}

func TestParsingCallee(t *testing.T) {
	for text, want := range map[string]bool{"JSON.parse": true, "json.PARSE": true, "yaml.load": true, "toml.parse": true, "JSONxparse": false, "JSON.parse2": false} {
		if got := parsingCallee.Test(text); got != want {
			t.Errorf("parsingCallee(%q) = %v, want %v", text, got, want)
		}
	}
	if !requestedFileSuffix.Test(".yaml") || requestedFileSuffix.Test(".txt") || requestedFileSuffix.Test("name.endsWith('.yaml')") {
		t.Error("requestedFileSuffix")
	}
}
