package securitybindings

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const checkerTestFile = "/repo/app.ts"

func describeLibraryCall(call *model.LibraryCall) string {
	if call == nil {
		return "<nil>"
	}
	text := func(value *string) string {
		if value == nil {
			return "-"
		}
		return *value
	}
	return text(call.Module) + "|" + text(call.Exported) + "|" + text(call.Method) + "|" + string(call.Tier)
}

// libraryCallsOf lists the library call of every call and new expression of the source, in source order.
func libraryCallsOf(t *testing.T, files map[string]string) []string {
	t.Helper()
	fileSystem := vfstest.FromMap(files, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue, ModuleResolution: core.ModuleResolutionKindBundler}, []string{checkerTestFile},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	context := &rule.Context{Checker: typeChecker}
	var described []string
	tsx.ForEachDescendant(program.GetSourceFile(checkerTestFile).AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
			described = append(described, describeLibraryCall(LibraryCall(node, context)))
		}
	})
	return described
}

func TestLibraryCallTiers(t *testing.T) {
	described := libraryCallsOf(t, map[string]string{
		checkerTestFile: `/// <reference path="ambient.d.ts" />
			import { exec } from "node:child_process";
			import * as fs from "fs";
			import Default from "lib";
			import { make, plain } from "lib";
			import { Pool } from "pg";
			const cp = require("child_process");
			const { spawn } = require("child_process");
			class Service { constructor(private readonly pool: Pool) {} run() { this.pool.query("x"); } }
			exec("ls");
			fs.readFile("a");
			Default.go();
			cp.exec("ls");
			spawn("ls");
			require("fs").readFileSync("a");
			const client = make();
			client.run("x");
			make().run("y");
			local.helper();
			knex("users").whereRaw("a");
			unknownThing.whereRaw("a");
			unknownThing.query("a");
			const alias = plain;
			alias("x");
			declare const ambient: import("ambient").Thing;
			ambient.poke();
			new Pool();
		`,
		"/repo/ambient.d.ts": `declare module "ambient" { export class Thing { poke(): void; } }`,
		"/repo/node_modules/lib/index.d.ts": `
			export declare class Client { run(value: string): void; }
			export declare function make(): Client;
			export declare function plain(value: string): void;
			declare const Default: { go(): void };
			export default Default;
		`,
		"/repo/node_modules/@types/pg/index.d.ts": `export declare class Pool { query(text: string): void; }`,
	})
	want := []string{
		"<nil>",                        // require("child_process"): no types for require
		"<nil>",                        // require("child_process")
		"pg|Pool|query|import",         // this.pool.query: the annotated parameter property
		"child_process|exec|-|import",  // exec("ls"), node: stripped
		"fs|readFile|-|import",         // namespace binding: the method is the export
		"lib|default|go|import",        // Default.go()
		"child_process|exec|-|import",  // cp.exec("ls"): whole required module
		"child_process|spawn|-|import", // spawn("ls"): destructured require
		"fs|readFileSync|-|import",     // require("fs").readFileSync
		"<nil>",                        // require("fs")
		"lib|make|-|import",            // make()
		"lib|Client|run|type",          // client.run: the declaring class
		"lib|make|run|import",          // make().run: the chain root is the imported function
		"lib|make|-|import",            // make()
		"<nil>",                        // local.helper()
		"-|-|whereRaw|name",            // knex("users").whereRaw: unique method name
		"<nil>",                        // knex("users")
		"-|-|whereRaw|name",            // unknownThing.whereRaw
		"<nil>",                        // unknownThing.query: a generic method name
		"lib|plain|-|type",             // alias("x"): the callee's signature declaration
		"ambient|Thing|poke|type",      // ambient.poke(): a `declare module` around the class
		"pg|Pool|-|import",             // new Pool()
	}
	for index, line := range want {
		if index >= len(described) || described[index] != line {
			t.Errorf("call %d: got %v, want %q", index, described[min(index, len(described)-1):], line)
			break
		}
	}
	if len(described) != len(want) {
		t.Errorf("got %d calls, want %d: %v", len(described), len(want), described)
	}
}
