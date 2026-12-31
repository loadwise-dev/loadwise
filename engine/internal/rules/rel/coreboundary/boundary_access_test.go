package coreboundary

import (
	"maps"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func boundaryContext(source string) *rule.Context {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/boundary.ts", Path: "/boundary.ts"}, source, core.ScriptKindTS)
	return rule.NewContext(&rule.Scan{}, nil, file, "reliability")
}

func boundaryExpression(source string) *ast.Node {
	return boundaryContext(source).File.Statements.Nodes[0].Expression()
}

func TestBoundaryManifestPathExpressions(t *testing.T) {
	const file = "check.js"
	const source = `import { readFileSync } from "node:fs";
		JSON.parse(readFileSync(path.join(root, values.config))).limits.files;
		JSON.parse(readFileSync(values["group"])).packages.length;
		JSON.parse(readFileSync(path.join(root, "package.json"))).dependencies.react;
		JSON.parse(readFileSync(new URL("./package.json", import.meta.url))).scripts.build;`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "reliability")
	findings := CheckBoundaryAccess(context, file)
	if len(findings) != 2 || findings[0].Line() != 2 || findings[1].Line() != 3 {
		t.Fatalf("expected boundary warnings only for dynamic paths on lines 2 and 3, got %v", findings)
	}
}

func TestBoundaryLookupPresence(t *testing.T) {
	const source = `type Row = {status: string; id: number};
const Status = { rejected: 'rejected' } as const;
declare const rows: Row[], map: Map<string, Row>, key: string, maybe: string | undefined;
function direct() { const row = rows.find(Boolean); if (row?.status === "rejected") return row.id; }
function constant() { const row = map.get(key); if (row?.status === Status.rejected) return row.id; }
function reversed() { const row = rows.find(Boolean); if ("ok" !== row?.["status"]) return; return row.id; }
function unknown() { const row = rows.find(Boolean); if (row?.status === maybe) return row.id; }
function inverse() { const row = rows.find(Boolean); if (row?.status !== "ok") return row.id; }
function absent() { const row = rows.find(Boolean); if (row?.status === undefined) return row.id; }
function bracket() { const row = map["get"](key); return row.id; }
function wrapped() { return (rows["find"])(Boolean).id; }
function checked() { if (map["has"](key)) return map["get"](key).id; }
function wrongKey() { if (map["has"]("other")) return map["get"](key).id; }
function branch() { const row = rows.find(Boolean); if (row?.id === 0) return row.status; }
function optional(settings?: typeof Status) { const row = rows.find(Boolean); if (row?.status === settings?.rejected) return row.id; }
function unrelated() { const row = rows.find(Boolean); if (rows[0]?.status === "ok") return row.id; }
function dynamic(method: "get") { return map[method](key).id; }
function custom(records: { get(key: string): Row }) { return records["get"](key).id; }`
	const file = "lookup.ts"
	project := testprogram.New(t, map[string]string{file: source}, func(options *core.CompilerOptions) {
		options.StrictNullChecks = core.TSFalse
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "reliability")
	got := map[int]int{}
	for _, finding := range CheckBoundaryAccess(context, file) {
		got[finding.Line()]++
	}
	if want := map[int]int{7: 1, 8: 1, 9: 1, 10: 1, 11: 1, 13: 1, 15: 1, 16: 1}; !maps.Equal(got, want) {
		t.Errorf("unguarded lookups by line = %v, want %v", got, want)
	}
}

func TestBoundaryFastifyBodySchema(t *testing.T) {
	const source = `import { z } from "zod";
import { body } from "./schema";
import type {FastifyInstance} from "fastify"; declare const server: FastifyInstance;
server.route({schema:{body:z.object({items:z.object({}).array().min(1)})}, handler:(req:any)=>req.body.items.map(String)});
server.route({schema:{body}, handler:(req:any)=>req.body.items.length});
server.route({schema:{body}, handler:(req:any)=>req.body.other.length});
server.route({schema:{body:z.object({items:z.array(z.string()).optional()})}, handler:(req:any)=>req.body.items.length});
server.route({schema:{body}, attachValidation:true, handler:(req:any)=>req.body.items.length});
server.route({schema:{body}, handler:(req:any)=>req.query.items.length});
server.route({schema:{body}, handler:(user:any, req:any)=>req.body.items.length});
server.route({schema:{body}, handler:(req:any)=>req.body.items.length, ...config});
server.route({schema:{body}, handler:(req:any)=>{ req.body={}; return req.body.items.length; }});
declare const fake: FastifyMock; fake.route({schema:{body}, handler:(req:any)=>req.body.items.length});
type Provider = FastifyInstance; function register(app: Provider) { app.route({schema:{body}, handler:(req:any)=>req.body.items.length}); }
import type { FastifyInstance as Other } from "not-fastify"; declare const other: Other; other.route({schema:{body}, handler:(req:any)=>req.body.items.length});`
	const file = "routes.ts"
	project := testprogram.New(t, map[string]string{file: source,
		"schema.ts": `import { z } from "zod"; export const body = z.object({items:z.array(z.string())}).refine(Boolean);`,
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "reliability")
	got := map[int]int{}
	for _, finding := range CheckBoundaryAccess(context, file) {
		got[finding.Line()]++
	}
	if want := map[int]int{6: 1, 7: 1, 8: 1, 9: 1, 10: 1, 11: 1, 12: 1, 13: 1, 15: 1}; !maps.Equal(got, want) {
		t.Errorf("unguarded body reads by line = %v, want %v", got, want)
	}
}

func TestDisplayText(t *testing.T) {
	exact := "x['" + strings.Repeat("😀", 27) + "a']"
	for source, want := range map[string]string{
		"req\n  .body\u00a0 ?.user  .name": "req.body?.user.name",
		"items[\t index +\n 1 ]":           "items[ index + 1 ]",
		exact:                              exact,
		exact + ".name":                    exact + "…",
	} {
		if got := displayText(boundaryExpression(source)); got != want {
			t.Errorf("displayText(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestBoundaryAliasesAndChains(t *testing.T) {
	context := boundaryContext(`
        const last = middle.user;
        const middle = first;
        const first = req.body;
        const cycle = other, other = cycle;
        const found = items.findLast(Boolean);
        let mutable = req.params;
        const guarded = first?.user;
        class Controller { handler(@Body() payload: any) {} }
    `)
	want := map[string]bool{"last": true, "middle": true, "first": true, "found": true, "payload": true}
	if names := aliasCandidateNames(context); !maps.Equal(names, want) {
		t.Fatalf("alias closure = %v, want %v", names, want)
	}
	for source, wantRisk := range map[string]bool{
		"first.user.name": true, "first.user.name.extra": false, "first?.user.name": false,
		"unrelated.user.name": false, "req.body.user.name.extra": true, "items.find(Boolean).id": true,
	} {
		if got := mayBeRisky(boundaryExpression(source), context); got != wantRisk {
			t.Errorf("mayBeRisky(%q) = %t", source, got)
		}
	}
	expression := boundaryExpression("req.body.data.user['email']")
	if got := displayText(chainRoot(expression)); got != "req.body" {
		t.Errorf("innermost root = %q", got)
	}
	if got := reportPosition(expression); got != len("req.body.data.user[") {
		t.Errorf("report position = %d", got)
	}
}

func TestBoundaryBodyAndLibrarySyntax(t *testing.T) {
	for source, declared := range map[string]bool{
		"await response.json<Shape>()":   true,
		"await response.json<unknown>()": false,
		"await response.json<any>()":     false,
		"await response.json()":          false,
	} {
		expression := boundaryExpression(source)
		if !isAwaitedJson(expression) || declaresBodyType(expression) != declared {
			t.Errorf("unexpected JSON body classification for %s", source)
		}
	}
	for filename, modern := range map[string]bool{
		`C:\ts\LIB.ESNEXT.FULL.D.TS`: true,
		"/ts/lib.es2021.full.d.ts":   false,
		"lib.es2022.full.d.ts":       true,
		"lib.es2022.error.d.ts":      false,
		"otherlib.es2025.full.d.ts":  false,
	} {
		if got := isModernDefaultLibrary(filename); got != modern {
			t.Errorf("isModernDefaultLibrary(%q) = %t", filename, got)
		}
	}
}

func TestAmbientAxiosDataRequiresDeclaredClient(t *testing.T) {
	const file = "client.ts"
	const source = `declare const axios: { get(url: string): Promise<{ data: any }> };
declare const other: typeof axios;
export async function remote() { const response = await axios.get("/x"); return response.data.page.total }
export async function local(axios: typeof other) { const response = await axios.get("/x"); return response.data.page.total }
export async function unrelated() { const response = await other.get("/x"); return response.data.page.total }`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	if findings := CheckBoundaryAccess(context, file); len(findings) != 1 || findings[0].Line() != 3 {
		t.Errorf("expected only the declared client's response to be flagged, got %v", findings)
	}
}

func TestTypeOnlyAxiosImportFollowsDeclaredClient(t *testing.T) {
	const file = "client.ts"
	const source = `import type { AxiosInstance } from 'axios';
declare const other: { get(url: string): Promise<{ data: any }> };
export class Pages {
	constructor(private readonly http: AxiosInstance) {}
	async total() { const response = await this.http.get("/pages"); return response.data.page.total }
	async unrelated() { const response = await other.get("/pages"); return response.data.page.total }
}`
	project := testprogram.New(t, map[string]string{
		file:                            source,
		"node_modules/axios/index.d.ts": "export interface AxiosInstance { get(url: string): Promise<{ data: any }> }",
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	if findings := CheckBoundaryAccess(context, file); len(findings) != 1 || findings[0].Line() != 5 {
		t.Errorf("expected only the axios client's response to be flagged, got %v", findings)
	}
}

func TestAxiosImportRequiresModuleSyntax(t *testing.T) {
	for source, want := range map[string]bool{
		"// import client from 'axios'":              false,
		"const name = 'axios'":                       false,
		"const hint = \"require('axios')\"":          false,
		"import type { AxiosResponse } from 'axios'": false,
		"client('axios')":                            false,
		"const http = require('axios')":              true,
		"import client = require('axios')":           true,
		"const http = await import('axios')":         true,
	} {
		if got := axiosClients(boundaryContext(source)).imported; got != want {
			t.Errorf("axiosClients(%q).imported = %v, want %v", source, got, want)
		}
	}
	if !axiosClients(boundaryContext("import type { AxiosInstance } from 'axios'")).typeOnly {
		t.Error("a type-only import should be remembered for declared clients")
	}
}

func TestBoundaryFilePatternsAndPosition(t *testing.T) {
	for filename, want := range map[string]bool{"a.config.mts": true, "a.config.jsx": true, "a.config.tsx.bak": false, "a.CONFIG.js": false} {
		if configFile.Test(filename) != want {
			t.Errorf("unexpected config file classification for %q", filename)
		}
	}
	if !axiosClients(boundaryContext("import axios from 'axios'")).imported || axiosClients(boundaryContext("import client from 'axios-extra'")).imported {
		t.Error("axios import cache must be per file and match a quoted module name")
	}
	expression := boundaryExpression("req.body['😀']\u2028  .email")
	line, column := tsx.ECMALineAndCharacter(ast.GetSourceFileOfNode(expression), reportPosition(expression))
	if line != 1 || column != 3 {
		t.Errorf("property position = (%d,%d)", line, column)
	}
}
