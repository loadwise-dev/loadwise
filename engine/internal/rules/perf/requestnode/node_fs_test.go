package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func blockingTestSource(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/server.ts", Path: "/server.ts"}, text, core.ScriptKindTS)
}

func TestBlockingBindingRejectsDynamicElementAccess(t *testing.T) {
	source := blockingTestSource("fs[method]('x')")
	if binding := BlockingBinding(source.Statements.Nodes[0].Expression(), nil); binding != nil {
		t.Fatalf("unexpected binding: %+v", binding)
	}
}

func TestBuiltinBindingImports(t *testing.T) {
	source := blockingTestSource("import {readFileSync as read, type statSync, default as fs} from 'node:fs'; import type {execSync} from 'child_process'; import {scryptSync} from 'node:node:crypto';")
	var bindings []BlockingBindingInfo
	for _, node := range tsx.Preorder(source) {
		if !ast.IsImportSpecifier(node) {
			continue
		}
		if binding := builtinBinding(&ast.Symbol{Declarations: []*ast.Node{node}}, nil); binding != nil {
			bindings = append(bindings, *binding)
		}
	}
	if !slices.Equal(bindings, []BlockingBindingInfo{{"fs", "readFileSync"}, {"fs", ""}}) {
		t.Fatalf("unexpected bindings: %+v", bindings)
	}
}

func TestStartupCalls(t *testing.T) {
	source := blockingTestSource("class Server { init(){this.boot();this.boot()} private boot(){this.read()} private read(){} private cycle(){this.cycle()} serve(){this.value ??= this.load();this.other ||= this.open()} private load(){} private open(){} private never(){} }")
	var startup []string
	for _, node := range tsx.Preorder(source) {
		if ast.IsMethodDeclaration(node) && runsOnceAtStartup(node, make(map[*ast.Node]bool)) {
			startup = append(startup, methodName(node))
		}
	}
	if !slices.Equal(startup, []string{"init", "boot", "read", "load", "open"}) {
		t.Fatalf("startup methods: %v", startup)
	}
}

func TestDirectCallsInOrder(t *testing.T) {
	source := blockingTestSource("outer(first(), () => skipped(), last()); NestFactory.createApplicationContext(AppModule)")
	var names []string
	forEachDirectCall(source.AsNode(), func(call *ast.Node) { names = append(names, tsx.Text(source, call.Expression())) })
	if !slices.Equal(names, []string{"outer", "first", "last", "NestFactory.createApplicationContext"}) {
		t.Fatalf("call order: %v", names)
	}
}

func TestAsyncOwnerBoundaries(t *testing.T) {
	source := blockingTestSource(`
 async function run(arg = read("parameter")) {
   (() => read("iife"))()
   ;(function *(){read("generator")})()
   defer(() => read("deferred"))
   class Local { field = read("instance"); static value = read("static") }
   read("direct")
 }`)
	var owned []string
	for _, node := range tsx.Preorder(source) {
		if !ast.IsCallExpression(node) || !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != "read" {
			continue
		}
		if asyncOwner(node) != nil {
			owned = append(owned, tsx.Arguments(node)[0].Text())
		}
	}
	if !slices.Equal(owned, []string{"parameter", "iife", "static", "direct"}) {
		t.Fatalf("async calls: %v", owned)
	}
}

func TestFastifyPluginSyncReadContext(t *testing.T) {
	const fileName = "/repo/server.ts"
	context := siblingTestContext(map[string]string{fileName: `
 export const registerUi = async (server: FastifyZodProvider) => {
   server.route({ method: "GET", url: "/", handler: async () => read("handler") });
   if (enabled) {
     read("setup");
     await server.register(staticFiles);
     for (const path of files) read("loop");
   }
 };
 export async function processRequest(server: FastifyInstance) { read("ordinary"); }
 export async function unrelated(server: FastifyInstance) {
   read("shadow");
   { const server = other; server.route({}); server.register(plugin); }
 }
 `})
	program := siblingProgramFor(context, SiblingConfigEntry{ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{fileName}})
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	context.Program.TS, context.Checker, context.File = program, typeChecker, program.GetSourceFile(fileName)
	context.Program.Checker = typeChecker
	defer context.Program.Track()()
	var contextual []string
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "read" &&
			blockingContext(node, context, "fs") != "" {
			contextual = append(contextual, tsx.Arguments(node)[0].Text())
		}
	}
	if !slices.Equal(contextual, []string{"setup"}) {
		t.Fatalf("contextual reads: %v", contextual)
	}
}

func TestFirstBlockingBinding(t *testing.T) {
	const fileName = "/repo/upload.ts"
	context := siblingTestContext(map[string]string{fileName: `
 import * as fs from 'node:fs';
 import { gzipSync as gzip } from 'zlib';
 import crypto = require("node:crypto");
 import { execSync } from 'child_process';
 function store(){ (()=>fs.statSync('skipped')); fs.gzipSync(); gzip(); crypto.pbkdf2Sync(); execSync(); }
 `})
	program := siblingProgramFor(context, SiblingConfigEntry{ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{fileName}})
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	statements := tsx.Statements(program.GetSourceFile(fileName).AsNode())
	body := statements[len(statements)-1].Body()
	if got := firstBlockingBinding(body, typeChecker); got == nil || *got != (BlockingBindingInfo{"zlib", "gzipSync"}) {
		t.Fatalf("first binding: %+v", got)
	}
	var bindings []BlockingBindingInfo
	forEachDirectCall(body, func(call *ast.Node) {
		if got := BlockingBinding(call, typeChecker); got != nil {
			bindings = append(bindings, *got)
		}
	})
	want := []BlockingBindingInfo{{"zlib", "gzipSync"}, {"crypto", "pbkdf2Sync"}, {"child_process", "execSync"}}
	if !slices.Equal(bindings, want) {
		t.Fatalf("direct bindings: %+v", bindings)
	}
}
