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
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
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

func TestDiscardedBodyJSONRejection(t *testing.T) {
	const source = `
declare const response: Response;
declare const request: Request;
declare const body: Body;
declare const other: { json(): Promise<string> };
const mock: { json: Body["json"] } = { json: async () => 1 };
namespace Local {
  export interface Response { json: Body["json"] }
}
declare const simulated: Local.Response;
declare const unknownClient: any;
const decode = async () => { const { url } = await response.json(); return url };
async function forward() { return response.json() }
async function readRequest() { return request.json() }
async function readBody() { await body.json() }
async function borrowed() { await mock.json() }
async function namesake() { return simulated.json() }
async function custom() { return other.json() }
async function unresolved() { await unknownClient.json() }
async function optional(value?: Response) { await value?.json() }
async function recovered() { try { return await response.json() } catch { return null } }
async function handled() { return response.json().catch(() => null) }
async function escapes() { try { return response.json() } catch { return null } }
async function nativeUnion(value: Request | Response) { try { return value.json() } catch { return null } }
async function mixedUnion(input: Request | Local.Response) { try { return input.json() } catch { return null } }
async function optionalUnion(input?: Request | Response) { try { return input?.json() } catch { return null } }
async function optionalCall(input: Request | Response) { try { return input.json?.() } catch { return null } }
async function awaitedUnion(input: Request | Response) { try { return await input.json() } catch { return null } }
async function masked(input: Request | Response) { try { await input.json() } finally { return null } }
async function maskedCatch() { try { await request.json() } catch { await response.json() } finally { return } }
declare const suppress: boolean;
async function conditional(input: Request | Response) { try { await input.json() } finally { if (suppress) return null } }
async function rejectingCleanup() { try { return null } finally { return response.json() } }
async function run() {
  decode();
  forward();
  readRequest();
  readBody();
  borrowed();
  namesake();
  custom();
  unresolved();
  optional();
  recovered();
  handled();
  masked(request);
  maskedCatch();
  conditional(response);
  rejectingCleanup();
  await decode();
  void decode();
  decode().catch(() => null);
}`
	for _, proofOnly := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{"use.ts": source}, func(options *core.CompilerOptions) {
			options.Lib = append(options.Lib, "lib.dom.d.ts")
		})
		file := project.File(t, "use.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly, promiseReturnRuleID: proofOnly}
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" {
				confirmed = append(confirmed, report.RuleID+" "+context.NodeText(report.Node))
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			} else if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		want := []string{
			promiseReturnRuleID + " return response.json()",
			promiseReturnRuleID + " return value.json()",
			floatingPromiseRule + " decode()",
			floatingPromiseRule + " forward()",
			floatingPromiseRule + " readRequest()",
			floatingPromiseRule + " readBody()",
			floatingPromiseRule + " conditional(response)",
			floatingPromiseRule + " rejectingCleanup()",
		}
		if !slices.Equal(confirmed, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, confirmed, want)
		}
		call := testprogram.Find(file, ast.IsCallExpression)
		if nativeBodyJSON(call, call.Expression(), rule.NewContext(project.Engine.Scan, nil, file, "rel")) {
			t.Error("standalone analysis cannot prove the native Body.json signature")
		}
	}
}

func TestDiscardedSequelizeSaveRejection(t *testing.T) {
	source := `
import { Model as RecordBase } from "sequelize";
import { Model } from "./other";
class Invoice extends RecordBase { async render() { return "invoice" } }
class CachedInvoice extends Invoice { async save() { return this } }
class Local extends Model {}
class Override extends RecordBase { async save() { return true } }
declare const invoice: Invoice, local: Local, custom: Override;
const persist = async function (row: Invoice, notify = false) {
  const saved = await row.save();
  if (notify) console.info(saved);
};
async function forwarded(row: Invoice) { return row.save() }
async function wrapped(row: Invoice) { return persist(row) }
async function guarded(row: Invoice) { try { await row.save() } catch {} }
async function handled(row: Invoice) { await row.save().catch(() => null) }
async function render(row: Invoice) { await row.render() }
async function unrelated(row: Local) { await row.save() }
async function overridden(row: Override) { await row.save() }
async function optional(row: Invoice) { await row?.save() }
export async function run() {
  persist(invoice);
  forwarded(invoice);
  persist(new CachedInvoice());
  wrapped(new CachedInvoice());
  persist(new CachedInvoice() as Invoice);
  guarded(invoice);
  handled(invoice);
  render(invoice);
  unrelated(local);
  overridden(custom);
  optional(invoice);
  await persist(invoice);
  persist(invoice).catch(() => null);
}`
	want := []string{"persist(invoice)", "forwarded(invoice)"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDiscardedKnexFirstRejection(t *testing.T) {
	const source = `
import type { Knex as Database, QueryBuilder } from "knex";
class Base { db: Database }
class Settings extends Base {
  async setOwner() {
    const { id } = await this.db.select("id").from("settings").first();
    return id;
  }
  async guarded() { try { await this.db.select("id").from("settings").first() } catch {} }
  async handled() { await this.db.select("id").from("settings").first().catch(() => null) }
  async inert() { this.db.select("id").from("settings").first() }
  async compiled() { return this.db.select("id").from("settings").first().toSQL() }
  async custom() { await this.db.select("id").custom().from("settings").first() }
}
declare const settings: Settings;
declare const database: Database;
declare const builder: QueryBuilder;
interface Knex { select(name: string): any }
declare const local: Knex;
async function returned() { return database.select("id").from("settings").first() }
async function otherType() { await builder.select("id").from("settings").first() }
async function lookalike() { await local.select("id").from("settings").first() }
async function run() {
  try { settings.setOwner() } catch {}
  returned();
  settings.guarded();
  settings.handled();
  settings.inert();
  settings.compiled();
  settings.custom();
  otherType();
  lookalike();
  await settings.setOwner();
  settings.setOwner().catch(() => null);
}`
	want := []string{"settings.setOwner()", "returned()"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDiscardedForEachReturnRejection(t *testing.T) {
	source := `
import { Service } from "./service";
declare const service: Service;
declare const borrowed: { forEach: Array<number>["forEach"] };
declare function opaque(): Promise<void>;
function run(items: readonly number[], unknownItems: any) {
  items.forEach(async item => service.enqueue());
  [1].forEach(async function(item) { return Promise.reject(item) });
  items.forEach(async item => service.guarded());
  items.forEach(async item => service.enqueue().catch(() => {}));
  items.forEach(async item => Promise.resolve(item));
  items.forEach(async item => opaque());
  items.forEach(async item => () => service.enqueue());
  items.forEach(async function*() { return service.enqueue() });
  items.forEach(async item => { return });
  borrowed.forEach(async item => Promise.reject(item));
  unknownItems.forEach(async () => service.enqueue());
}`
	want := []string{"async item => service.enqueue()", "async function(item) { return Promise.reject(item) }"}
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

func TestTimedRaceRejection(t *testing.T) {
	const timer = "new Promise(resolve => setTimeout(resolve, 5000))"
	const race = "Promise.race([fetch('/jobs'), " + timer + "])"
	const reversed = "Promise.race([" + timer + ", Promise.reject()])"
	const source = `
import { Service } from "./service";
declare const service: Service;
declare const pending: Promise<void>;
declare const jobs: Promise<void>[];
declare const delay: number;
const delayed = async () => { await pending; await service.enqueue() };
const wrapped = () => Promise.resolve();
const stable: { mutateAsync(): Promise<void> } = { mutateAsync: async () => {} };
const settled = async () => stable.mutateAsync();
setInterval(async () => { await ` + race + ` }, 1000);
setInterval(async () => ` + reversed + `, 1000);
setInterval(async () => { await ` + race + `.catch(() => {}) }, 1000);
setInterval(async () => { try { await ` + race + ` } catch {} }, 1000);
setInterval(async () => { await Promise.race([Promise.resolve(), fetch('/jobs')]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), 0]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), pending]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), wrapped()]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), new Promise(resolve => resolve(0))]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), new Promise(resolve => setTimeout(resolve, delay))]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs'), ` + timer + `, true]) }, 1000);
setInterval(async () => { await Promise.race(jobs) }, 1000);
setInterval(async () => { await Promise.race([delayed(), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.race([service.guarded(), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.race([stable.mutateAsync(), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.race([settled(), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.race([fetch('/jobs').catch(() => {}), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.allSettled([fetch('/jobs'), ` + timer + `]) }, 1000);
setInterval(async () => { await Promise.any([fetch('/jobs'), ` + timer + `]) }, 1000);
function local(fetch: (path: string) => Promise<void>) {
  setInterval(async () => { await ` + race + ` }, 1000);
}
function shadow(Promise: any) {
  setInterval(async () => { await ` + race + ` }, 1000);
}
function custom(setTimeout: any) {
  setInterval(async () => { await ` + race + ` }, 1000);
}
async function submit() {
  ` + race + `;
  ` + race + `.catch(() => {});
  Promise.race([stable.mutateAsync(), ` + timer + `]);
  Promise.race([settled(), ` + timer + `]);
  Promise.race([fetch('/jobs'), Promise.resolve()]);
  Promise.allSettled([fetch('/jobs'), ` + timer + `]);
}`
	want := []string{"async () => { await " + race + " }", "async () => " + reversed}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed callbacks %q, want %q", proofOnly, got, want)
		}
		discarded := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(discarded, []string{race}) {
			t.Errorf("proofOnly=%t confirmed calls %q, want only %q", proofOnly, discarded, race)
		}
	}
}

func TestReplacedPromiseRace(t *testing.T) {
	const source = `
setInterval(async () => {
  await Promise.race([Promise.reject(), new Promise(resolve => setTimeout(resolve, 5000))]);
}, 1000);`
	for _, method := range []string{"race", "reject"} {
		override := "Promise." + method + " = (() => Promise.resolve()) as any;"
		for _, proofOnly := range []bool{false, true} {
			got := confirmedCalls(t, override+source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
			if len(got) != 0 {
				t.Errorf("proofOnly=%t confirmed replaced %s %q", proofOnly, method, got)
			}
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
