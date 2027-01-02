package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPromiseRuntimeProofDemand(t *testing.T) {
	const source = `export async function run(tasks: Promise<void>[]) {
  Promise.allSettled(tasks);
  const pending = Promise.all(tasks);
  await Promise.all(tasks);
  Promise.all(tasks);
  return pending;
}`
	project := testprogram.New(t, map[string]string{"src/run.ts": source})
	program := project.Engine
	program.FS = &stringifyFS{FS: project.FS, program: program}
	program.Scan.FS = program.FS
	program.Scan.ProofOnlyRules = map[string]bool{"unbounded-promise-all": true}
	context := rule.NewContext(program.Scan, program, project.File(t, "src/run.ts"), "rel")
	checks := phase5FileChecks(context)
	var methods []string
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) {
			method := checks.runtimeMethod(node, context)
			methods = append(methods, method)
			if method == "" && checks.cliChecked {
				t.Fatal("classified the file before the detached Promise.all")
			}
		}
	}
	if !slices.Equal(methods, []string{"", "", "", "all"}) || !checks.cliChecked {
		t.Fatalf("detached Promise.all was skipped: %v", methods)
	}
}

func TestDetachedBatchAfterJoinedCalls(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/client/index.d.ts": `
export interface UserDelegate {
  findMany(): Promise<{id: number}[]>;
  update(args: unknown): Promise<void>;
}
export class PrismaClient { user: UserDelegate; }`,
		"src/jobs.ts": `
import { PrismaClient } from "@prisma/client";
const db = new PrismaClient();
const choices = [1,2,3,4,5,6,7,8,9];
declare function consume(value: unknown): void;
export async function run(tasks: Promise<void>[], ids: number[]) {
  await Promise.all(tasks);
  await Promise.allSettled(tasks);
  const rows = await db.user.findMany();
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
  for (const id of ids) consume(JSON.stringify(choices));
}`,
	})
	program := project.Engine
	program.FS = &stringifyFS{FS: project.FS, program: program}
	program.Scan.FS = program.FS
	file := project.File(t, "src/jobs.ts")
	const batch = "unbounded-promise-all"
	const stringify = "json-stringify-in-loop"
	for _, batchProof := range []bool{false, true} {
		for _, stringifyProof := range []bool{false, true} {
			program.Scan.ProofOnlyRules = map[string]bool{batch: batchProof, stringify: stringifyProof}
			context := rule.NewContext(program.Scan, program, file, "performance")
			var detached, stringified int
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == batch && report.ContextualReason == "" && report.Details != nil &&
					report.Details.String("confidenceReason") == evidence.DetachedDatabaseBatch {
					detached++
				}
				if report.RuleID == stringify {
					stringified++
				}
			}
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					CheckPhase5PerfNode(context, node)
				}
			}
			if detached != 1 || stringified != 1 {
				t.Fatalf("batchProof=%t stringifyProof=%t got %d detached batches, %d stringifications", batchProof, stringifyProof, detached, stringified)
			}
		}
	}
}

func TestPhase5RuntimeDemand(t *testing.T) {
	const source = `
declare const req: { body: { ids: number[] } };
declare function send(value: number): Promise<void>;
declare function consume(value: unknown): void;
const choices = [1,2,3,4,5,6,7,8,9];
const shadowChoices = [1,2,3,4,5,6,7,8,9];
export function outsideLoop(rows: number[]) {
  return JSON["stringify"](rows);
}
export async function shadowed(Promise: any, JSON: any, rows: number[]) {
  await Promise.all(req.body.ids.map(id => send(id)));
  for (const row of rows) consume(JSON.stringify(shadowChoices));
}
export async function run(rows: number[]) {
  await (Promise["a\u006cl"])(req.body.ids.map(id => send(id)));
  await Promise.allSettled(req.body.ids.map(id => send(id)));
  for (const row of rows) consume((JSON)["stringify"](choices));
}
export async function shadowedAfter(Promise: any, JSON: any, rows: number[]) {
  await Promise.all(req.body.ids.map(id => send(id)));
  for (const row of rows) consume(JSON.stringify(shadowChoices));
}`
	project := testprogram.New(t, map[string]string{"package.json": "{}", "scripts/tool.ts": source, "src/server.ts": source})
	program := project.Engine
	program.FS = &stringifyFS{FS: project.FS, program: program}
	program.Scan.FS = program.FS
	const batch = "unbounded-promise-all"
	const stringify = "json-stringify-in-loop"
	for _, name := range []string{"scripts/tool.ts", "src/server.ts"} {
		file := project.File(t, name)
		tool := name == "scripts/tool.ts"
		for _, proofOnly := range []bool{false, true} {
			for _, skip := range []string{"", batch, stringify, "both"} {
				program.Scan.SkipRules = map[string]bool{batch: skip == batch || skip == "both", stringify: skip == stringify || skip == "both"}
				program.Scan.ProofOnlyRules = map[string]bool{batch: proofOnly, stringify: proofOnly}
				context := rule.NewContext(program.Scan, program, file, "performance")
				checks := phase5Checks.InFile(context, func() *phase5ChecksForFile { return phase5FileChecks(context) })
				reported := map[string]int{}
				warmCandidates := map[string]bool{}
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					if report.RuleID == batch || report.RuleID == stringify {
						reported[report.RuleID]++
						if (report.ContextualReason == "CLI or build-tooling context.") != tool {
							t.Errorf("%s: %s reason %q", name, report.RuleID, report.ContextualReason)
						}
					}
				}
				for _, node := range tsx.Preorder(file) {
					if !ast.IsCallExpression(node) {
						continue
					}
					CheckPhase5PerfNode(context, node)
					owner := tsx.FindAncestor(node, ast.IsFunctionDeclaration)
					if owner.Name().Text() == "shadowedAfter" && checks.cliChecked {
						warmCandidates[checks.runtimeMethod(node, context)] = true
					}
					if (owner.Name().Text() == "shadowed" || owner.Name().Text() == "outsideLoop") && checks.cliChecked {
						t.Fatalf("%s classified the runtime", owner.Name().Text())
					}
				}
				wantBatch := !proofOnly && !program.Scan.SkipRules[batch]
				wantStringifyRuntime := !program.Scan.SkipRules[stringify]
				if checks.cliChecked != (wantBatch || wantStringifyRuntime) {
					t.Errorf("%s skip=%s runtime classification = %t", name, skip, checks.cliChecked)
				}
				// Warm dispatch passes shadowed candidates through to the rules for validation.
				if warmCandidates["all"] != wantBatch || warmCandidates["stringify"] != wantStringifyRuntime {
					t.Errorf("%s skip=%s warm candidates %v", name, skip, warmCandidates)
				}
				wantBatches := 0
				if wantBatch {
					wantBatches = 2
				}
				wantStringify := 0
				if (!proofOnly || !tool) && !program.Scan.SkipRules[stringify] {
					wantStringify = 1
				}
				if reported[batch] != wantBatches || reported[stringify] != wantStringify {
					t.Errorf("%s proofOnly=%v skip=%s got %v", name, proofOnly, skip, reported)
				}
			}
		}
	}
}
