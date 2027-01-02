package ormdrizzle

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestFilteredLocalPromiseBatch(t *testing.T) {
	const source = `
declare const req: { body: { ids: string[] } };
declare function send(id: string): Promise<void>;
declare function keep(id: string): boolean;
declare function append(rows: string[]): void;
async function filtered(fields?: string[]) {
  let rows = [{ field: "created" }, { field: "updated" }];
  if (fields) rows = rows.filter(row => fields.includes(row.field));
  if (rows.length > 0) {
    const jobs = rows.map(row => send(row.field));
    await Promise.all(jobs);
  }
}
async function replaced() {
  let rows = ["a"];
  rows = req.body.ids.filter(id => keep(id));
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
async function growing() {
  let rows = ["a"];
  rows = rows.filter(id => keep(id));
  rows.push(...req.body.ids);
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
async function spread() {
  let rows = [...req.body.ids];
  rows = rows.filter(id => keep(id));
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
async function escaped() {
  let rows = ["a"];
  append(rows = rows.filter(id => keep(id)));
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
async function callbackEscape() {
  let rows = ["a"];
  rows.filter((id, index, array) => { append(array); return keep(id) });
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
async function resized() {
  let rows = ["a"];
  rows.length = req.body.ids.length;
  const jobs = rows.map(id => send(id));
  await Promise.all(jobs);
}
`
	project := testprogram.New(t, map[string]string{"filtered.ts": source})
	file := project.File(t, "filtered.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckUnboundedPromiseAll(node, context, nil)
		}
	}
	want := []string{"replaced", "growing", "spread", "escaped", "callbackEscape", "resized"}
	if !slices.Equal(reported, want) {
		t.Fatalf("reports = %q, want %q", reported, want)
	}
}

func TestPromiseBatchBounds(t *testing.T) {
	project := testprogram.New(t, map[string]string{"jobs.ts": `
declare function send(value?: string): Promise<void>;
declare const req: { body: { ids: string[] } };
async function fixed() {
  const jobs = Array.from({length: 4}, () => send());
  await Promise.all(jobs);
}
async function shorthand(items: string[]) {
  const length = Math.max(Math.min(4, items.length), 1);
  const jobs = Array.from({length}, () => send());
  await Promise.all(jobs);
}
async function capped(items: string[]) {
  const limit = 4;
  const jobs = Array.from({length: Math.min(items.length, limit)}, () => send());
  await Promise.all(jobs);
}
async function workers(items: string[], concurrency: number) {
  const count = Math.max(1, Math.min(concurrency, items.length));
  let cursor = 0;
  const jobs = Array.from({length: count}, async () => {
    while (cursor < items.length) await send(items[cursor++]);
  });
  await Promise.all(jobs);
}
async function floor(items: string[]) {
  const jobs = Array.from({length: Math.max(4, items.length)}, () => send());
  await Promise.all(jobs);
}
async function noPool(items: string[], count: number) {
  const jobs = Array.from({length: Math.min(count, items.length)}, () => send());
  await Promise.all(jobs);
}
async function unchecked(items: string[]) {
  const jobs = Array.from({length: items.length}, () => send());
  await Promise.all(jobs);
}
async function shadow(Math: any, items: string[]) {
  const jobs = Array.from({length: Math.min(items.length, 4)}, () => send());
  await Promise.all(jobs);
}
async function custom(Array: any) {
  const jobs = Array.from({length: 4}, () => send());
  await Promise.all(jobs);
}
async function changed() {
  const jobs = Array.from({length: 4}, () => send());
  jobs.push(...req.body.ids.map(send));
  await Promise.all(jobs);
}
async function unrelatedSlice() {
  for (const prefix of ["a", "b"]) {
    await Promise.all(req.body.ids.map(id => send(prefix + id.slice(1))));
  }
}
async function unrelatedBatchLabel() {
  for (const prefix of ["a", "b"]) {
    const batchLabel = prefix.slice(0, 1);
    await Promise.all(req.body.ids.map(id => send(id + batchLabel)));
    const requests = req.body.ids.map(id => send(id));
    await Promise.all(requests);
  }
}
async function slicedBatch() {
  for (let index = 0; index < req.body.ids.length; index += 5) {
    const chunk = req.body.ids.slice(index, index + 5);
    await Promise.all(chunk.map(id => send(id)));
  }
}
declare const database: {
  findMany(): Promise<string[]>;
  findUnique(value: string): Promise<string>;
};
async function mapperQuery() {
  await Promise.all(req.body.ids.map(id => database['findUnique'](id)));
  await Promise.all(req.body.ids.map(id => (database.findUnique)(id)));
}
async function queriedInput() {
  await Promise.all((await database.findMany()).map(id => send(id)));
}
async function dynamicTask(method: string, api: any) {
  await Promise.all(req.body.ids.map(id => api[method](id)));
}
async function inlineSettled() {
  await Promise.allSettled(req.body.ids.map(id => send(id)));
}
async function aliasedSettled() {
  const pending = req.body.ids.map(id => send(id));
  await Promise.allSettled(pending);
}
async function boundedSettled() {
  const pending = req.body.ids.slice(0, 3).map(id => send(id));
  await Promise.allSettled(pending);
}
async function unknownSettled(ids: string[]) {
  const pending = ids.map(id => send(id));
  await Promise.allSettled(pending);
}
async function scalarSettled() {
  const pending = req.body.ids.map(id => id.toUpperCase());
  await Promise.allSettled(pending);
}
async function chunks() {
  for (let index = 0; index < req.body.ids.length; index += 4) {
    const batch = req.body.ids.slice(index, index + 4);
    await Promise.all(batch.map(send));
  }
}
async function spreadBatch() {
  await Promise.all([...req.body.ids.map(id => send(id))]);
}
async function spreadSettled() {
  await Promise.allSettled([...req.body.ids.map(id => send(id))]);
}
async function fixedSpread() {
  const pair = [send("a"), send("b")] as const;
  await Promise.all([...pair]);
  await Promise.all([...[send("a"), send("b")]]);
}
async function limitedSpread() {
  await Promise.all([...req.body.ids.slice(0, 4).map(id => send(id))]);
}
async function limitedAlias() {
  const cap = 3;
  const jobs = req.body.ids.slice(0, cap).map(id => send(id));
  await Promise.all(jobs);
}
async function limitedBracket() {
  const jobs = req.body.ids["slice"](1, 4)["map"](id => send(id));
  await Promise.all(jobs);
}
async function dynamicEnd(limit: number) {
  const jobs = req.body.ids.slice(0, limit).map(id => send(id));
  await Promise.all(jobs);
}
async function unboundedTail() {
  const jobs = req.body.ids.slice(4).map(id => send(id));
  await Promise.all(jobs);
}
async function lateSlice() {
  const jobs = req.body.ids.map(id => send(id)).slice(0, 4);
  await Promise.all(jobs);
}
async function mutableBatch() {
  const jobs = req.body.ids.slice(0, 4).map(id => send(id));
  jobs.push(...req.body.ids.map(send));
  await Promise.all(jobs);
}
async function customSlice(rows: { slice(from: number, to: number): string[] }) {
  const jobs = rows.slice(0, 4).map(id => send(id));
  await Promise.all(jobs);
}
`})
	file := project.File(t, "jobs.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
		if report.ContextualReason != "" {
			name += " (contextual)"
		}
		got = append(got, name)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckUnboundedPromiseAll(node, context, nil)
		}
	}
	want := []string{
		"workers (contextual)", "floor", "noPool", "unchecked", "shadow", "custom", "changed", "unrelatedSlice",
		"unrelatedBatchLabel", "unrelatedBatchLabel", "queriedInput", "dynamicTask",
		"inlineSettled", "aliasedSettled", "spreadBatch", "spreadSettled",
		"dynamicEnd", "unboundedTail", "lateSlice (contextual)", "mutableBatch", "customSlice",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reports = %q, want %q", got, want)
	}
}
