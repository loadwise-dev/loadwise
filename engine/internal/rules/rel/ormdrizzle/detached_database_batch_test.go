package ormdrizzle

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDetachedDatabaseBatch(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/client/index.d.ts": `
export interface UserDelegate {
  findMany(args?: unknown): Promise<{id: number}[]>;
  update(args: unknown): Promise<void>;
}
export class PrismaClient {
  user: UserDelegate;
  $transaction(work: (client: PrismaClient) => Promise<void>): Promise<void>;
}
`,
		"jobs.ts": `
import { PrismaClient } from "@prisma/client";
const db = new PrismaClient();
async function allRows() {
  const rows = await db.user.findMany();
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function jsonFilter() {
  const rows = await db.user.findMany({ where: {settings: {path: ["enabled"], equals: true}}, select: {id: true} });
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function bounded() {
  const rows = await db.user.findMany({ take: 10 });
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function singleKey() {
  const rows = await db.user.findMany({ where: {id: 1} });
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function opaque(options: object) {
  const rows = await db.user.findMany({ ...options });
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function joined() {
  const rows = await db.user.findMany();
  await Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function guarded() {
  const rows = await db.user.findMany();
  if (rows.length > 3) return;
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: row.id}, data: {} }); }));
}
async function unrelated() {
  const rows = await db.user.findMany();
  Promise.all(rows.map(async row => { await db.user.update({ where: {id: 7}, data: {} }); }));
}
async function transaction() {
  await db.$transaction(async client => {
    const rows = await client.user.findMany();
    Promise.all(rows.map(async row => { await client.user.update({ where: {id: row.id}, data: {} }); }));
  });
}
async function local(client: { user: {findMany(): Promise<{id:number}[]>; update(args: unknown): Promise<void>} }) {
  const rows = await client.user.findMany();
  Promise.all(rows.map(async row => { await client.user.update({ where: {id: row.id}, data: {} }); }));
}
`,
	})
	file := project.File(t, "jobs.ts")
	for _, proofOnly := range []bool{false, true} {
		project.Engine.Scan.ProofOnlyRules = map[string]bool{"unbounded-promise-all": proofOnly}
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.ContextualReason == "" && report.Details != nil && report.Details.String("confidenceReason") == evidence.DetachedDatabaseBatch {
				got = append(got, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				CheckUnboundedPromiseAll(node, context, nil)
			}
		}
		if !slices.Equal(got, []string{"allRows", "jsonFilter"}) {
			t.Fatalf("proofOnly=%v detached batches = %q", proofOnly, got)
		}
	}
}
