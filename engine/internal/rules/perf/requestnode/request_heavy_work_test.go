package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestProgramUsesCompression(t *testing.T) {
	for _, example := range []struct {
		path, text string
		want       bool
	}{
		{"/repo/server.ts", "import '@fastify/compress'", true},
		{"/repo/server.ts", "// \"hono/compress\"", false},
		{"/repo/server.ts", "/* require('compression') */", false},
		{"/repo/server.ts", "const message = 'compression'", false},
		{"/repo/server.ts", "import type { Options } from 'compression'", false},
		{"/repo/server.ts", "import { type Options } from 'compression'", false},
		{"/repo/server.ts", "type Flags = import('compression').Flags", false},
		{"/repo/server.ts", "import { type Options, create } from 'compression'", true},
		{"/repo/server.ts", "import {} from 'compression'", true},
		{"/repo/server.ts", "import compress = require('compression')", true},
		{"/repo/server.ts", "import type compress = require('compression')", false},
		{"/repo/server.ts", "await import(`hono/compress`)", true},
		{"/repo/server.ts", "require('shrink-ray-current')", true},
		{"/repo/数据.ts", "/* λ */ import 'koa-compress'", true},
		{"/repo/server.ts", "// \xff 'compression\"", false},
		{"/repo/server.ts", "require('Compression')", false},
		{"/repo/server.ts", "require('shrink-ray-current-extra')", false},
		{"/repo/server.ts", "require('c\u043empression')", false},
		{"/repo/server.ts", "import 'compression-extra'", false},
		{"/repo/server.ts", "require(`compression`)", true},
		{"/repo/server.ts", "(require)('compression' as const)", true},
		{"/repo/server.ts", "import(('compression'))", true},
		{"/repo/server.ts", "require.resolve('compression')", false},
		{"/repo/server.ts", "import('other', 'compression')", false},
		{"/repo/server.ts", "require(`compression-${version}`)", false},
		{"/repo/server.ts", "function launch(require: any) { require('compression') }", false},
		{"/repo/node_modules/lib/server.ts", "require('compression')", false},
		{"/repo/NODE_MODULES/lib/server.ts", "require('shrink-ray-current')", false},
		{"/repo/server.d.ts", "declare module 'koa-compress'", false},
	} {
		context := siblingTestContext(map[string]string{example.path: example.text})
		context.Program.TS = siblingProgramFor(context, SiblingConfigEntry{ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{example.path}})
		typeChecker, release := context.Program.TS.GetTypeChecker(t.Context())
		context.Checker = typeChecker
		got := programUsesCompression(context)
		release()
		if got != example.want {
			t.Errorf("%s %s: got %v", example.path, example.text, got)
		}
	}
}

func TestSharpBinding(t *testing.T) {
	for _, example := range []struct {
		text string
		want bool
	}{
		{"import sharp from 'sharp'; sharp()", true},
		{"import resize from 'sharp'; resize()", true},
		{"import {default as resize} from 'sharp'; resize()", true},
		{"import resize from 'sharp'; const image = resize; image()", true},
		{"const image = require('sharp'); image()", true},
		{"const sharp = (require('sharp') as any); sharp()", true},
		{"import {utility as sharp} from 'sharp'; sharp()", false},
		{"import resize from './sharp'; resize()", false},
		{"import resize from 'sharp/other'; resize()", false},
		{"function require(name: string) {}; const sharp = require('sharp'); sharp()", false},
		{"const sharp = require('other'); sharp()", false},
		{"function sharp(){}; sharp()", false},
	} {
		const fileName = "/repo/server.ts"
		context := siblingTestContext(map[string]string{fileName: example.text})
		program := siblingProgramFor(context, SiblingConfigEntry{ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{fileName}})
		typeChecker, release := program.GetTypeChecker(t.Context())
		statements := tsx.Statements(program.GetSourceFile(fileName).AsNode())
		callee := statements[len(statements)-1].Expression().Expression()
		if !ast.IsIdentifier(callee) || boundToSharpModule(callee, typeChecker) != example.want {
			t.Errorf("binding for %s", example.text)
		}
		release()
	}
}

func TestRequestRuleReports(t *testing.T) {
	const fileName = "/repo/server.ts"
	base := siblingTestContext(map[string]string{
		"/repo/package.json": "{}",
		fileName: `
 import express from "express"
 import sharp from "sharp"
 // import compression from "compression"
 const resize = sharp
 import * as fs from "node:fs"
 import { scryptSync as hash } from "crypto"
 import zlib from "zlib"
 import { spawnSync } from "child_process"
 const app = express()
 app.listen(3000)
 function handler(req,res) {
  fs["readFileSync"](req.path)
  hash()
  zlib.gzipSync()
  spawnSync()
  sharp(req.body)
  resize(req.body)
 }
 function shadow(req,res,resize) { resize(req.body) }
 async function background() {
  zlib.gzipSync()
  spawnSync()
  sharp()
 }
 `})
	program := siblingProgramFor(base, SiblingConfigEntry{ConfigPath: "/repo/tsconfig.json", Options: base.Program.Options, FileNames: []string{fileName}})
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	source := program.GetSourceFile(fileName)
	job := &rule.Program{Scan: base.Scan, TS: program, Checker: typeChecker, FS: base.FS(), Options: program.Options()}
	defer job.Track()()
	context := rule.NewContext(base.Scan, job, source, "performance")
	var reports []string
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		id, details := reported.RuleID, reported.Details
		reports = append(reports, id)
		if id == syncFsRule {
			if details == nil {
				t.Fatal("missing per-request confidence")
			}
			encoded, err := details.MarshalJSON()
			if err != nil || string(encoded) != `{"confidence":"confirmed","confidenceReason":"`+evidence.PerRequestFileContent+`"}` {
				t.Errorf("confidence: %s (%v)", encoded, err)
			}
		}
	}
	for _, node := range tsx.Preorder(source) {
		if ast.IsCallExpression(node) {
			CheckNodeBlockingCall(context, node, nil)
			Check(context, node)
		}
	}
	want := []string{compressionRule, syncFsRule, "node-sync-crypto-in-async", heavyMediaRule, heavyMediaRule, "node-sync-compression-in-async", "node-sync-process-in-async"}
	if !slices.Equal(reports, want) {
		t.Fatalf("rule order %v, want %v", reports, want)
	}
}
