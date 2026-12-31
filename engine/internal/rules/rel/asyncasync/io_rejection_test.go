package asyncasync

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const ioServices = `
import { Queue } from "bull";
import Redis from "ioredis";
import { PrismaClient } from "@prisma/client";
export class Database extends PrismaClient {}
declare const elsewhere: { save(): Promise<void> };
export class Service {
  constructor(private readonly queue: Queue, private readonly database: Database) {}
  private client = new Redis();
  async enqueue() { await this.queue.add("job") }
  async store() { await this.database.user.create({}) }
  async cached() { return this.client.set("key", "value").then(() => true) }
  async batch(items: string[]) { await Promise.all(items.map(async (item) => { await this.enqueue() })) }
  async guarded() { try { await this.queue.add("job") } catch {} }
  async chained() { await this.queue.add("job").catch(() => {}) }
  async local() { await elsewhere.save() }
}
`

func confirmedCalls(t *testing.T, source, ruleID, reason string, check func(*ast.Node, *rule.Context), proofOnly bool) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"service.ts": ioServices, "use.ts": source})
	file := project.File(t, "use.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	context.Scan.ProofOnlyRules = map[string]bool{ruleID: proofOnly}
	var confirmed []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidence") == "confirmed" &&
			report.Details.String("confidenceReason") == reason {
			confirmed = append(confirmed, context.NodeText(report.Node))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			check(node, context)
		}
	}
	return confirmed
}

func TestDiscardedInputOutputRejection(t *testing.T) {
	source := `
import { Service } from "./service";
declare const service: Service;
declare const query: { mutateAsync(): Promise<void> };
async function run() {
  service.enqueue();
  service.store();
  service.cached();
  service.batch([]);
  query.mutateAsync();
  service.guarded();
  service.chained();
  service.local();
}`
	want := []string{"service.enqueue()", "service.store()", "service.cached()", "service.batch([])", "query.mutateAsync()"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDroppedCallbackRejection(t *testing.T) {
	source := `
import { Service } from "./service";
declare const service: Service;
declare const emitter: { on(event: string, listener: (...values: unknown[]) => void): void };
declare function tick(): Promise<void>;
function listen(handler: (value: unknown) => Promise<void>) {
  emitter.on("relay", async (value) => { await handler(value) });
}
setInterval(async () => { await service.enqueue() }, 1000);
setInterval(async () => { try { await service.enqueue() } catch {} }, 2000);
setInterval(async () => { await service.guarded() }, 3000);
setInterval(async () => { await tick() }, 4000);
declare const process: any;
process.on("beforeExit", async () => { await service.enqueue() });
class Bus {
  on(name: string, listener: () => Promise<void>) { emitter.on(name, () => { listener().catch(() => {}) }) }
  start() { this.on("saved", async () => { await service.enqueue() }) }
}
`
	want := []string{
		"async (value) => { await handler(value) }",
		"async () => { await service.enqueue() }",
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestThrowsTheCallCannotReach(t *testing.T) {
	source := `
import { Service } from "./service";
declare const service: Service;
declare const flag: boolean;
declare const text: string;
async function save(name: string, strict: boolean) { if (strict) throw new Error(); }
async function refresh(force?: boolean, strict?: boolean) { if (strict) throw new Error(); }
async function load(name: string, options: { strict?: boolean } = {}) { if (options.strict) throw new Error(); }
async function level(kind: string) { if (kind === "a") return; throw new Error(); }
async function guard(name: string) { if (typeof name !== "string") throw new TypeError(); }
async function dead(name: string) { if (name) return; else return; throw new Error(); }
async function optional(store?: boolean) { if (store) await service.enqueue(); }
async function early(skip: boolean) { if (skip) return; await service.enqueue(); }
async function exhausted(kind: string) { switch (kind) { case "a": return; default: return; } throw new Error(); }
async function closed(name: string) { { return; } throw new Error(); }
async function chosen(kind: string) { switch (kind) { case "a": return; } throw new Error(); }
declare const rows: { id: string } | undefined;
async function missing(row: { id: string } | undefined) { if (!row) return; throw new Error(); }
async function run() {
  exhausted(text);
  closed(text);
  chosen("a");
  missing(rows);
  chosen(text);
  save("x", false);
  refresh();
  load("x");
  level("a");
  guard("a");
  dead(text);
  optional();
  early(true);
  save(text, flag);
  level(text);
  optional(flag);
  early(flag);
}
async function caught() { try { return save("x", false) } catch { return undefined } }`
	want := []string{"missing(rows)", "chosen(text)", "save(text, flag)", "level(text)", "optional(flag)", "early(flag)"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestReturnedQueryHandledInItsOwnChain(t *testing.T) {
	source := `
import { PrismaClient } from "@prisma/client";
declare class Database extends PrismaClient { users: { findMany(): Promise<string[]> } }
declare const database: Database;
async function caught() { try { return database.users.findMany().catch(() => []) } catch { return undefined } }
async function sibling() { try { return database.users.findMany().then((rows) => rows, () => []) } catch { return undefined } }
async function mapped() { try { return database.users.findMany().catch(() => []).then((rows) => rows.map(String)) } catch { return undefined } }
async function plain() { try { return database.users.findMany() } catch { return undefined } }
async function chained() { try { return database.users.findMany().then((rows) => rows.length) } catch { return undefined } }
async function rethrown() { try { return database.users.findMany().catch((error) => { throw error }) } catch { return undefined } }`
	want := []string{
		"return database.users.findMany()",
		"return database.users.findMany().then((rows) => rows.length)",
		"return database.users.findMany().catch((error) => { throw error })",
	}
	checkReturn := func(node *ast.Node, context *rule.Context) {
		if statement := tsx.Parent(node); ast.IsReturnStatement(statement) {
			CheckPromiseReturnEscapesCatch(statement, context)
		}
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, promiseReturnRuleID, evidence.EscapedRejection, checkReturn, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

// Every layer calls the next one many times, so reading a helper once per caller takes minutes.
func TestSharedHelpersAreReadOnce(t *testing.T) {
	const callsPerLayer = 90
	const limit = 10 * time.Second
	var source strings.Builder
	source.WriteString("import { Service } from \"./service\";\ndeclare const service: Service;\nasync function layer4() {}\n")
	for layer := 3; layer >= 0; layer-- {
		fmt.Fprintf(&source, "async function layer%d() { %s }\n", layer, strings.Repeat(fmt.Sprintf("await layer%d(); ", layer+1), callsPerLayer))
	}
	source.WriteString("async function failing() { await layer2(); await service.enqueue(); }\n")
	source.WriteString("async function run() { layer0(); failing(); }")
	started := time.Now()
	got := confirmedCalls(t, source.String(), floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, true)
	if elapsed := time.Since(started); elapsed > limit {
		t.Errorf("reading shared helpers took %s", elapsed)
	}
	if want := []string{"failing()"}; !slices.Equal(got, want) {
		t.Errorf("confirmed %q, want %q", got, want)
	}
}

// Reached through first, leaf runs back into first and finds nothing; reached through second, the same call fails.
func TestRecursionDoesNotHideALaterRejection(t *testing.T) {
	source := `
import Redis from "ioredis";
declare const client: Redis;
declare const flag: boolean;
async function first(send?: boolean) { if (send) await client.set("key", "value"); await middle() }
async function second() { await middle() }
async function middle() { await leaf() }
async function leaf() { await first(flag) }
setInterval(async () => { await first(); await second() }, 1000);
setInterval(async () => { await first() }, 2000);`
	want := []string{"async () => { await first(); await second() }"}
	if got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, true); !slices.Equal(got, want) {
		t.Errorf("confirmed %q, want %q", got, want)
	}
}
