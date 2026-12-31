package requestwebhook

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const transactionPrismaStub = `export interface Delegate { create(input: { data: object }): Promise<any>; findUnique(input: object): Promise<any>; }
export interface Tx { order: Delegate; event: Delegate; }
export declare class PrismaClient { order: Delegate; event: Delegate; $transaction(run: (tx: Tx) => Promise<unknown>): Promise<unknown>; $transaction(steps: Promise<unknown>[]): Promise<unknown>; }
`

// An insert inside a database transaction callback runs once per delivery like any other, unless an
// earlier claim or a record keyed by the event identity stops the duplicate.
func TestWebhookInsertInsideATransaction(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"insert in callback", "await prisma.$transaction(async (tx) => { await tx.order.create({ data: { total: 1 } }); });", true},
		{"concise callback", "await prisma.$transaction((tx) => tx.order.create({ data: { total: 1 } }));", true},
		{"array form", "await prisma.$transaction([prisma.order.create({ data: { total: 1 } })]);", true},
		{"event recorded first under its id", "await prisma.$transaction(async (tx) => { await tx.event.create({ data: { id: req.body.id } }); await tx.order.create({ data: { total: 1 } }); });", false},
		{"event recorded after the order", "await prisma.$transaction(async (tx) => { await tx.order.create({ data: { total: 1 } }); await tx.event.create({ data: { eventId: req.body.id } }); });", false},
		{"generated id is not a claim", "await prisma.$transaction(async (tx) => { await tx.event.create({ data: { id: makeId() } }); });", true},
		{"array callback is not a transaction", "items.map(async () => prisma.order.create({ data: { total: 1 } }));", false},
		{"project helper is not a transaction", "await helper.transaction(async () => { await prisma.order.create({ data: { total: 1 } }); });", false},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{
			"node_modules/@prisma/client/index.d.ts":   transactionPrismaStub,
			"node_modules/@prisma/client/package.json": `{"name":"@prisma/client","types":"index.d.ts"}`,
			"main.ts": `import { PrismaClient } from "@prisma/client";
declare const prisma: PrismaClient;
declare const helper: { transaction(run: () => Promise<void>): Promise<void> };
declare const items: number[];
declare function makeId(): string;
export async function handler(req: { body: { id: string } }) {
	` + test.body + `
}
`})
		file := project.File(t, "main.ts")
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
		handler := findFirst(file, ast.IsFunctionDeclaration)
		if handler.Body() == nil {
			handler = nil
			for _, statement := range file.Statements.Nodes {
				if ast.IsFunctionDeclaration(statement) && statement.Body() != nil {
					handler = statement
				}
			}
		}
		if got := unguardedInsert(handler, context) != nil; got != test.want {
			t.Errorf("%s: reported = %v, want %v", test.name, got, test.want)
		}
	}
}
