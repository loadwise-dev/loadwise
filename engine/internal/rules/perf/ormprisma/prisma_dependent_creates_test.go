package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDependentInputCreates(t *testing.T) {
	const client = `
 export interface OrderDelegate { create(data: object): Promise<{ id: number }> }
 export interface ItemDelegate { createMany(data: object): Promise<{ count: number }> }
 export class PrismaClient { order: OrderDelegate; item: ItemDelegate }
 `
	const source = `
 import { initTRPC } from '@trpc/server';
 import { z } from 'zod';
 import { prisma, other } from './client';
 const t = initTRPC.create();
 const schema = z.object({ orders: z.array(z.object({ label:z.string(), items:z.array(z.object({ name:z.string() })).optional() })) });
 export const route = t.procedure.input(schema).mutation(async ({ input }) => {
   try {
     const { orders } = input;
     await Promise.all(orders.map(async (order) => {
       const result = await prisma.order.create({ data:{ label:order.label } });
       const items = order.items ?? [];
       const batch = await prisma.item.createMany({ data:items.map(item => ({ orderId:result.id, name:item.name })) });
       return { ...result, batch };
     }));
   } catch (error) { throw error; }
 });`
	const typed = "async ({ input }: {input:{ orders:{label:string, items:{name:string}[]}[] }})"
	const field = "const { orders } = input;"
	const formatted = "label:order.label, normal:order.label.toLowerCase()"
	const inlineItem = "z.object({ label:z.string(), items:z.array(z.object({ name:z.string() })).optional() })"
	const itemArray = "z.array(z.object({ name:z.string() }))"
	const selectID = "select:{id:true}, data:{ label:order.label }"
	for _, sample := range []struct {
		name, before, after string
		want                bool
	}{
		{"uncapped", "", "", true},
		{"required never", "label:z.string()", "label:z.never()", false},
		{"unused required never", "label:z.string()", "label:z.string(), disabled:z.never()", false},
		{"optional never", "label:z.string()", "label:z.string(), disabled:z.never().optional()", true},
		{"adjacent empty array", "orders: z.array", "other:z.array(z.object({ disabled:z.never() })), orders: z.array", true},
		{"selected parent", "data:{ label:order.label }", selectID, true},
		{"return select", "data:{ label:order.label }", selectID, false},
		{"return select false", "data:{ label:order.label }", "select:{id:false}, data:{ label:order.label }", false},
		{"unknown selection", "data:{ label:order.label }", "select:{id:true, ...custom()}, data:{ label:order.label }", false},
		{"scalar child", "order.items ?? []", "order.label ?? []", false},
		{"absent child", "order.items ?? []", "order.unknown ?? []", false},
		{"nullable child elements", itemArray, "z.array(z.null())", false},
		{"optional without fallback", "order.items ?? []", "order.items", false},
		{"fluent child", itemArray, "z.object({ name:z.string() }).array()", true},
		{"imported intersection", itemArray, "variant.and(z.object({ name:z.string() })).array()", true},
		{"custom intersection", itemArray, "other.and(z.object({ name:z.string() })).array()", false},
		{"null item", inlineItem, "z.null()", false},
		{"nullable item", inlineItem, inlineItem + ".nullable()", false},
		{"missing field", "label:z.string()", "other:z.string()", false},
		{"return valid", "", "", false},
		{"return null", inlineItem, "z.null()", false},
		{"return malformed", "label:order.label", "label:order.label, normal:order.items.toLowerCase()", false},
		{"return throwing", "label:order.label", "label:order.label, extra:(()=>{throw 1})()", false},
		{"several formats", "label:order.label", formatted + ", upper:order.label.toUpperCase()", true},
		{"typed input", "async ({ input })", typed, true},
		{"renamed field", field, "const { orders: rows } = input;", true},
		{"prototype setter", field, "const { __proto__: orders } = input;", false},
		{"wrapped input", field, "const { orders } = (input as any);", false},
		{"wrapped alias", field, "const request = (input); const { orders } = request;", false},
		{"nested callback", "await Promise", "await Promise.resolve().then(async () => { await Promise", false},
		{"typed formatting", "async ({ input })", typed, true},
		{"typed optional field", "async ({ input })", strings.Replace(typed, "label:string", "label?:string", 1), false},
		{"typed number field", "async ({ input })", strings.Replace(typed, "label:string", "label:number", 1), false},
		{"format array", "label:order.label", "label:order.label, normal:order.items.toLowerCase()", false},
		{"format fallback", "label:order.label", "label:order.label, normal:(order.items ?? []).toLowerCase()", false},
		{"schema optional", "label:z.string()", "label:z.string().optional()", false},
		{"schema number", "label:z.string()", "label:z.number()", false},
		{"schema conflicts with annotation", "label:z.string()", "label:z.number()", false},
		{"schema mutable item", inlineItem, "item", false},
		{"schema mutable root", "export const route", "const rowShape = schema.shape.orders.element.shape; Object.assign(rowShape, {label:z.number()}); export const route", false},
		{"schema later spread", "label:z.string()", "label:z.string(), ...{label:z.number()}", false},
		{"schema imported input", "const schema = z.object({ orders: z.array(" + inlineItem + ") });", "import {schema} from './request';", true},
		{"schema mixed", "label:z.string()", "label:z.union([z.string(), z.number()])", false},
		{"schema transform", "label:z.string()", "label:z.string().transform(() => 0)", false},
		{"schema imported factory", "label:z.string()", "label:formattedLabel", true},
		{"schema shadow", "label:z.string()", "label:shadowLabel", false},
		{"schema recursive", "label:z.string()", "label:recursiveLabel()", false},
		{"formatted scalar", "label:order.label", "label:order.label, normal:order.label.toLowerCase(), display:order.label || '', path:`order-${order.label}`", true},
		{"origin guard", field, "if(input.orders.length > 1) return; " + field, false},
		{"typed origin guard", field, "if(input.orders.length > 1) return; " + field, false},
		{"origin alias guard", field, "const alias = input.orders; if(alias.length > 1) return; " + field, false},
		{"derived guard", field, "const size = input.orders.length; if(size > 1) return; " + field, false},
		{"origin mutation", field, "input.orders.length = 1; " + field, false},
		{"escape", field, "trimRows(input); " + field, false},
		{"second field", field, "const {orders, orders: copy} = input; if(copy.length > 1) return;", false},
		{"second input", "async ({ input }) => {", "async ({ input, input: alias }) => { if(alias.orders.length > 1) return;", false},
		{"field mutation", field, field + " orders.splice(1);", false},
		{"prior field call", field, field + " trimRows(orders);", false},
		{"maximum", "optional() }))", "optional() })).max(5)", false},
		{"length check", "await Promise", "if(orders.length > 4) return; await Promise", false},
		{"guarded", "await Promise", "if (orders.length < 3) await Promise", false},
		{"detached", "await Promise", "void Promise", false},
		{"custom promise", "const t =", "declare const Promise: PromiseConstructor; const t =", false},
		{"race", "Promise.all", "Promise.race", false},
		{"different client", "prisma.item", "other.item", false},
		{"constant parent", "label:order.label", "label:'constant'", false},
		{"parent prototype setter", "label:order.label", "__proto__:order.label", false},
		{"conditional child", "const batch", "if (!items.length) return; const batch", false},
		{"unawaited child", "await prisma.item", "prisma.item", false},
		{"independent child", "orderId:result.id", "orderId:1", false},
		{"child prototype setter", "orderId:result.id", "__proto__:result.id", false},
		{"quoted prototype setter", "orderId:result.id", "'__proto__':result.id", false},
		{"computed own property", "orderId:result.id", "['__proto__']:result.id", true},
		{"computed duplicate", "orderId:result.id", "orderId:result.id, ['orderId']:1", false},
		{"dynamic override", "orderId:result.id", "orderId:result.id, [item.name]:1", false},
		{"overridden key", "name:item.name", "name:item.name, ...item", false},
		{"unrelated input", "order.items ?? []", "input.otherItems", false},
		{"async child mapper", "items.map(item", "items.map(async item", false},
		{"nonempty fallback", "order.items ?? []", "order.items ?? [{name:'manual'}]", false},
		{"await in parent", "label:order.label", "label:order.label, metadata: await enrich(order)", false},
		{"arbitrary parent call", "label:order.label", "label:order.label, metadata: validate(order)", false},
		{"throwing parent", "label:order.label", "label:order.label, metadata: (()=>{ throw 1 })()", false},
		{"writing parent", "label:order.label", "label:order.label, metadata: (order.label = '')", false},
		{"shadowed result", "items.map(item => ({ orderId:result.id, name:item.name", "items.map(result => ({ orderId:result.id, name:result.name", false},
		{"transaction", "await Promise", "await prisma.$transaction(async () => { await Promise", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			main := strings.Replace(source, sample.before, sample.after, 1)
			if sample.name == "imported intersection" {
				main = "import {variant} from './labels';\n" + main
			}
			if strings.HasPrefix(sample.name, "return ") {
				head, tail, _ := strings.Cut(main, "const items =")
				_, closing, _ := strings.Cut(tail, "return { ...result, batch };")
				main = strings.Replace(head, "const result = await", "return await", 1) + closing
			}
			if strings.HasPrefix(sample.name, "schema ") || strings.HasPrefix(sample.name, "typed ") && sample.name != "typed input" && sample.name != "typed origin guard" {
				main = strings.Replace(main, "label:order.label", formatted, 1)
			}
			if strings.HasPrefix(sample.name, "schema ") {
				main = "import {formattedLabel, shadowLabel, recursiveLabel} from './labels';\n" + main
			}
			if sample.name == "typed origin guard" || sample.name == "schema conflicts with annotation" {
				main = strings.Replace(main, "async ({ input })", typed, 1)
			}
			if sample.name == "schema mutable item" {
				main = strings.Replace(main, "const schema =", "const item = "+inlineItem+"; const shape = item.shape; Object.assign(shape, {label:z.number()}); const schema =", 1)
			}
			if sample.name == "renamed field" {
				main = strings.Replace(main, "orders.map", "rows.map", 1)
			}
			if sample.name == "prototype setter" {
				main = strings.Replace(main, "orders: z.array", "__proto__: z.array", 1)
			}
			if sample.name == "transaction" || sample.name == "nested callback" {
				main = strings.Replace(main, "} catch", "}); } catch", 1)
			}
			if sample.before != "" && main == source {
				t.Fatal("fixture did not change")
			}
			project := testprogram.New(t, map[string]string{
				"package.json": "{}",
				"labels.ts": `import {z} from 'zod';
					import {text} from './text';
					export const variant = z.discriminatedUnion('type', [z.object({type:z.literal('one')}), z.object({type:z.literal('two')})]);
					export const formattedLabel = z.union([z.literal(''), text('bad').trim().toLowerCase().max(80)]);
					const shadow = (z: any) => z.string();
					export const shadowLabel = shadow({string:()=>z.number()});
					export const recursiveLabel = () => recursiveLabel();`,
				"text.ts": `import {z} from 'zod';
					export const text = (options: string) => {
						const message = options;
						return z.string().regex(/x/, {message});
					};`,
				"main.ts":                                main,
				"request.ts":                             "import {z} from 'zod'; export const schema = z.object({orders:z.array(" + inlineItem + ")}); export type Request = z.infer<typeof schema>;",
				"client.ts":                              `import {PrismaClient} from '@prisma/client'; export const prisma = new PrismaClient(); export const other = new PrismaClient();`,
				"node_modules/@prisma/client/index.d.ts": client,
			})
			project.Engine.FS = &prisma8FS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			file := project.File(t, "main.ts")
			for _, proofOnly := range []bool{false, true} {
				scan := project.Engine.Scan
				scan.ProofOnlyRules = map[string]bool{}
				if proofOnly {
					for id := range evidence.ShownWhenConfirmed {
						scan.ProofOnlyRules[id] = true
					}
				}
				context := rule.NewContext(scan, project.Engine, file, "perf")
				confirmed, generic := 0, 0
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					if report.RuleID != "prisma-query-in-loop" || report.Details == nil {
						return
					}
					reason := report.Details.String("confidenceReason")
					if evidence.Matches(report.RuleID, reason) {
						if reason != evidence.PrismaDependentCreates || report.Node.Text() != "create" || report.Details.String("confidence") != "confirmed" {
							t.Fatalf("unexpected proof %q", reason)
						}
						if ruledata.SourceExample(report.RuleID, "typescript", report.Message) != nil {
							t.Fatal("dependent writes must not suggest a findMany rewrite")
						}
						confirmed++
					} else if report.Details.String("confidence") == "confirmed" {
						if !strings.Contains(reason, "unbounded array from the tRPC request input") {
							t.Fatalf("unexpected generic confirmation %q", reason)
						}
						generic++
					}
				}
				tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
					if ast.IsCallExpression(node) {
						CheckPrismaCall(node, context)
					}
				})
				if (confirmed == 1) != sample.want || confirmed > 1 {
					t.Errorf("proofOnly=%v confirmed=%d want proof=%v", proofOnly, confirmed, sample.want)
				}
				switch sample.name {
				case "maximum", "length check", "guarded", "origin guard", "typed origin guard",
					"required never", "unused required never",
					"return select false", "unknown selection",
					"null item", "nullable item", "missing field", "return null", "return malformed", "return throwing",
					"origin alias guard", "derived guard", "origin mutation", "escape", "second field",
					"second input", "field mutation", "prior field call", "unrelated input", "transaction",
					"wrapped input", "wrapped alias", "nested callback", "prototype setter", "parent prototype setter",
					"schema number", "schema conflicts with annotation", "schema mutable item", "schema mutable root",
					"schema later spread", "format array", "format fallback", "throwing parent", "arbitrary parent call", "await in parent":
					if generic != 0 {
						t.Errorf("proofOnly=%v retained generic confirmation on uncertain input", proofOnly)
					}
				case "independent child", "scalar child", "return valid", "return select":
					if (!strings.HasPrefix(sample.name, "return ") || !proofOnly) && generic != 1 {
						t.Errorf("proofOnly=%v lost the raw uncapped-input confirmation", proofOnly)
					}
				}
			}
		})
	}
}
