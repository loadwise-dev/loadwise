package queryloopsguard

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Run this unchanged against both implementations. Reuse the compiler, but
// reset both the shallow and generic rule summaries for each measured check.
func BenchmarkForwardedLeafReplay(b *testing.B) {
	const roots = 40
	var services, calls strings.Builder
	services.WriteString("import {load} from './barrel.js';\n")
	calls.WriteString("import * as store from './service.js';\n")
	offset := strings.Repeat("1 + ", 80) + "1"
	fmt.Fprintf(&services, "function forward(id:number) { return load(id + %s); }\n", offset)
	for i := range roots {
		fmt.Fprintf(&services, "export function read%d(id:number) { return forward(id + %s); }\n", i, offset)
		fmt.Fprintf(&calls, "store.read%d(1);\n", i)
	}
	leaf := "export function load(id:number) { return id + " + offset + "; }"
	type check func(*testing.B, []byte, bool) []byte
	fixture := func(helper, module string, queries int) check {
		project := testprogram.New(b, map[string]string{
			"node_modules/@prisma/client/index.d.ts": `export class PrismaClient {user:{findUnique(opts:object):Promise<object>}}`,
			"service.ts":                             services.String(), "caller.ts": calls.String(),
			"barrel.ts": "export {load} from './" + module + ".js';",
			"leaf.ts":   helper,
			"storage.ts": `import {PrismaClient} from '@prisma/client';
				const db = new PrismaClient();
				export async function load(id:number) {return db.user.findUnique({where:{id}});}`,
		})
		caller := project.File(b, "caller.ts")
		statements := tsx.Statements(caller.AsNode())[1:]
		if len(statements) != roots {
			b.Fatal("unexpected caller count")
		}
		return func(b *testing.B, previous []byte, enabled bool) []byte {
			program := &rule.Program{TS: project.Program, Checker: project.Checker, FS: project.FS, Options: project.Engine.Options, Scan: project.Engine.Scan}
			defer program.Track()()
			program.Scan.Functions = nil
			if enabled {
				program.Scan.Functions = functioncache.New(previous)
			}
			context := &model.PerformanceRuleContext{Context: rule.NewContext(program.Scan, program, caller, "performance")}
			for _, statement := range statements {
				call := statement.Expression()
				declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
				if declaration == nil || !ast.IsFunctionDeclaration(declaration) {
					b.Fatal("missing wrapper")
				}
				if got := reachedOperations(call, declaration, context); !got.deep || got.complete || len(got.operations) != queries {
					b.Fatalf("unexpected deep result %+v", got)
				}
			}
			if enabled {
				return program.Scan.Functions.Encode()
			}
			return nil
		}
	}
	original := fixture(leaf, "leaf", 0)
	seed := original(b, original(b, nil, true), true)
	if len(seed) == 0 {
		b.Fatal("missing replay seed")
	}
	read := "import {PrismaClient} from '@prisma/client'; const db = new PrismaClient();" +
		"\nexport async function load(id:number) {const key = id + " + offset + "; return db.user.findUnique({where:{id:key}});}"
	for _, sample := range []struct {
		name  string
		run   check
		prime bool
	}{
		{"unchanged", original, false},
		{"edited", fixture(strings.Replace(leaf, "id +", "id -", 1), "leaf", 0), false},
		{"redirected", fixture(leaf, "storage", 1), false},
		{"read", fixture(read, "leaf", 1), true},
		{"lazy", fixture(strings.Replace(read, "async ", "", 1), "leaf", 1), true},
		{"argument", fixture(strings.Replace(read, "id:key", "id:Math.abs(key)", 1), "leaf", 1), true},
	} {
		snapshot := seed
		if sample.prime {
			snapshot = sample.run(b, sample.run(b, nil, true), true)
		}
		for _, mode := range []string{"off", "cold", "replay"} {
			b.Run(sample.name+"/"+mode, func(b *testing.B) {
				var previous []byte
				if mode == "replay" {
					previous = snapshot
				}
				b.ReportAllocs()
				for b.Loop() {
					sample.run(b, previous, mode != "off")
				}
			})
		}
	}
}
