package queryloopsguard_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Function summary cases with their expected values.

var summaryPackages = map[string]string{
	"node_modules/@prisma/client/index.d.ts": `export class PrismaClient { user: { findUnique(args: object): Promise<object | null> } }`,
	"node_modules/typeorm/index.d.ts":        `export class Repository<T> { findOne(options: object): Promise<T | null>; create(entity: object): T }`,
	"node_modules/pg/index.d.ts":             `export class Pool { query(text: string, values?: unknown[]): Promise<{ rows: unknown[] }> }`,
	"node_modules/bcrypt/index.d.ts": `export function hashSync(data: string, rounds: number): string;
export function hash(data: string, rounds: number): Promise<string>;`,
	"node_modules/axios/index.d.ts": `export interface AxiosStatic { get(url: string, config?: object): Promise<unknown> }
declare const axios: AxiosStatic; export default axios;`,
	"node_modules/some-package/index.d.ts": "export function helper(value: string): string;",
	"node_modules/mongoose/index.d.ts":     "export function isValidObjectId(value: unknown): boolean;",
}

type summaryFixture struct {
	summaries model.FunctionSummaries
	named     func(name string) *model.FunctionSummary
}

func summaryProgram(t *testing.T, source string, layers map[string]string) summaryFixture {
	t.Helper()
	files := maps.Clone(summaryPackages)
	files["main.ts"] = source
	maps.Copy(files, layers)
	project := testprogram.New(t, files)
	summaries := queryloopsguard.FunctionSummaries(project.Program)
	sourceFile := project.File(t, "main.ts")
	return summaryFixture{summaries, func(name string) *model.FunctionSummary {
		t.Helper()
		declaration := testprogram.Find(sourceFile, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) && node.Body() != nil && node.Name() != nil && node.Name().Text() == name
		})
		if declaration == nil {
			t.Fatalf("no function %s", name)
		}
		summary := summaries.SummaryOf(declaration)
		if summary == nil {
			t.Fatalf("no summary of %s", name)
		}
		return summary
	}}
}

func queryTexts(summary *model.FunctionSummary) string {
	texts := []string{}
	for _, query := range summary.Queries {
		texts = append(texts, fmt.Sprintf("%s %s %s via %s", query.Fact.Kind, query.Fact.Family, query.Fact.Label, strings.Join(query.Via, ",")))
	}
	return strings.Join(texts, "; ")
}

func TestSummariesFollowInjectedServicesToQueries(t *testing.T) {
	fixture := summaryProgram(t, `import { UserService } from './service.js';
import { UserRepository } from './repository.js';
class UserController {
  constructor(private userService: UserService, private repo: UserRepository) {}
  show(id: string) { return this.userService.get(id); }
  search(email: string) { return this.userService.find(email); }
  legacy(id: string) { return this.userService.viaPg(id); }
  direct(id: string) { return this.repo.byId(id); }
  draft(id: string) { return this.userService.make(id); }
}`, map[string]string{
		"repository.ts": `import { PrismaClient } from '@prisma/client';
import { Repository } from 'typeorm';
import { Pool } from 'pg';
export class UserRepository {
  constructor(private prisma: PrismaClient, private users: Repository<{ id: string }>, private pool: Pool) {}
  byId(id: string) { return this.prisma.user.findUnique({ where: { id } }); }
  byEmail(email: string) { return this.users.findOne({ where: { email } }); }
  raw(id: string) { return this.pool.query('select 1 where id = $1', [id]); }
  build(id: string) { return this.users.create({ id }); }
}`,
		"service.ts": `import { UserRepository } from './repository.js';
export class UserService {
  constructor(private repo: UserRepository) {}
  get(id: string) { return this.repo.byId(id); }
  find(email: string) { return this.repo.byEmail(email); }
  viaPg(id: string) { return this.repo.raw(id); }
  make(id: string) { return this.repo.build(id); }
}`,
	})
	show := fixture.named("show")
	if got := queryTexts(show); got != "db prisma user.findUnique via UserService.get,UserRepository.byId" || !show.Complete {
		t.Errorf("show: %q complete %v", got, show.Complete)
	}
	for name, family := range map[string]string{"search": "typeorm", "legacy": "pg"} {
		if queries := fixture.named(name).Queries; len(queries) == 0 || queries[0].Fact.Family != family {
			t.Errorf("%s: %q", name, queryTexts(fixture.named(name)))
		}
	}
	if direct := fixture.named("direct").Queries; len(direct) != 1 || !slices.Equal(direct[0].Via, []string{"UserRepository.byId"}) {
		t.Errorf("direct: %q", queryTexts(fixture.named("direct")))
	}
	if got := queryTexts(fixture.named("draft")); got != "" {
		t.Errorf("draft: %q", got)
	}
}

func TestSummariesCountRedisAndHTTPAndSkipExternalCallees(t *testing.T) {
	fixture := summaryProgram(t, `import axios from 'axios';
import { helper } from 'some-package';
async function load(url: string) { return axios.get(url); }
async function ping() { return fetch('https://example.com/health'); }
function wrapped(url: string) { return load(url); }
function external(value: string) { return helper(value); }`, nil)
	if queries := fixture.named("wrapped").Queries; len(queries) != 1 || queries[0].Fact.Kind != "http" ||
		queries[0].Fact.Family != "axios" || !slices.Equal(queries[0].Via, []string{"load"}) {
		t.Errorf("wrapped: %q", queryTexts(fixture.named("wrapped")))
	}
	if queries := fixture.named("ping").Queries; len(queries) == 0 || queries[0].Fact.Family != "fetch" {
		t.Errorf("ping: %q", queryTexts(fixture.named("ping")))
	}
	external := fixture.named("external")
	if len(external.Queries)+len(external.Blocking)+len(external.Validates) != 0 {
		t.Errorf("external: %+v", external)
	}
}

func TestSummariesReportBlockingCallsThroughHelpers(t *testing.T) {
	fixture := summaryProgram(t, `import * as bcrypt from 'bcrypt';
import { readFileSync } from 'node:fs';
import * as crypto from 'node:crypto';
function hashPassword(password: string) { return bcrypt.hashSync(password, 10); }
function readConfig(file: string) { return readFileSync(file, 'utf8'); }
function derive(password: string) { return crypto.scryptSync(password, 'salt', 64); }
async function register(password: string, file: string) {
  hashPassword(password);
  readConfig(file);
  return derive(password);
}
async function asyncHash(password: string) { return bcrypt.hash(password, 10); }`, nil)
	got := []string{}
	for _, blocking := range fixture.named("register").Blocking {
		got = append(got, fmt.Sprintf("%s %s %s", blocking.Fact.Kind, blocking.Fact.Label, strings.Join(blocking.Via, ",")))
	}
	want := []string{"password-hash hashSync hashPassword", "fs fs.readFileSync readConfig", "crypto crypto.scryptSync derive"}
	if !slices.Equal(got, want) {
		t.Errorf("register: %q", got)
	}
	if blocking := fixture.named("asyncHash").Blocking; len(blocking) != 0 {
		t.Errorf("asyncHash: %+v", blocking)
	}
}

func TestSummariesLeaveOutStoredLifecycleHooks(t *testing.T) {
	fixture := summaryProgram(t, `import * as bcrypt from 'bcrypt';
declare const resource: any; declare const passwords: string[];
function register() { resource.beforeCreate(async (entity: any) => { entity.password = bcrypt.hashSync(entity.password, 10); }); }
function hashAll() { return passwords.map(async password => bcrypt.hashSync(password, 10)); }`, nil)
	if blocking := fixture.named("register").Blocking; len(blocking) != 0 {
		t.Errorf("register: %+v", blocking)
	}
	if blocking := fixture.named("hashAll").Blocking; len(blocking) != 1 {
		t.Errorf("hashAll: %+v", blocking)
	}
}

func TestLifecycleHooksOnlyDeferStoredWork(t *testing.T) {
	fixture := summaryProgram(t, `import * as bcrypt from 'bcrypt';
import { Pool } from 'pg';
declare const resource: any, pool: Pool;
function hashUser(password: string) { return bcrypt.hashSync(password, 10); }
function register() {
  resource.beforeCreate(async (password: string) => {
    await pool.query("SELECT 1");
    return hashUser(password);
  });
}
type Hook = () => Promise<string>;
class Registry {
  hooks: Hook[] = [];
  current?: Hook;
  beforeSave(hook: Hook) { this.hooks.push(hook); }
  beforeUpdate(hook: Hook) { this.hooks = [...this.hooks, hook]; return this; }
  afterUpdate(hook: Hook) { this.current = hook; return this.current(); }
}
function dispatch(registry: Registry) { return registry.afterUpdate(async () => hashUser("c")); }
function setup(registry: Registry) {
  registry.beforeSave(async () => hashUser("a"));
  registry.beforeUpdate(async () => bcrypt.hashSync("b", 10));
}
const eager = { afterSave(callback: Hook) { return callback(); } };
function run() { return eager.afterSave(async () => bcrypt.hashSync("secret", 10)); }`, nil)
	if registered := fixture.named("register"); len(registered.Blocking) != 0 || len(registered.Queries) != 0 {
		t.Errorf("register inherited callback work: %+v, %s", registered.Blocking, queryTexts(registered))
	}
	if blocking := fixture.named("run").Blocking; len(blocking) != 1 {
		t.Errorf("immediate callback: %+v", blocking)
	}
	if blocking := fixture.named("setup").Blocking; len(blocking) != 0 {
		t.Errorf("local registry inherited callback work: %+v", blocking)
	}
	if blocking := fixture.named("dispatch").Blocking; len(blocking) != 1 {
		t.Errorf("stored then called immediately: %+v", blocking)
	}
}

func TestLifecycleNameCannotProveAProjectMethodStoresItsCallback(t *testing.T) {
	fixture := summaryProgram(t, `import * as bcrypt from 'bcrypt';
function hashUser(password: string) { return bcrypt.hashSync(password, 10); }
type Hook = () => Promise<string>;
interface Driver { afterSave(callback: Hook): Promise<string> }
const eager: Driver = { afterSave(callback) { return callback(); } };
function run() { return eager.afterSave(async () => hashUser("a")); }
class Immediate {
  set current(callback: Hook) { callback(); }
  afterSave(callback: Hook) { this.current = callback; }
}
function runSetter(driver: Immediate) { driver.afterSave(async () => hashUser("b")); }`, nil)
	for _, name := range []string{"run", "runSetter"} {
		if blocking := fixture.named(name).Blocking; len(blocking) != 1 {
			t.Errorf("%s lost callback work: %+v", name, blocking)
		}
	}
}

func TestSummariesTerminateOnRecursionAndAreMemoised(t *testing.T) {
	fixture := summaryProgram(t, `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
function walk(depth: number): unknown { if (depth > 0) return walk(depth - 1); return prisma.user.findUnique({}); }
function ping(value: string): boolean { return pong(value); }
function pong(value: string): boolean { return ping(value); }`, nil)
	walk := fixture.named("walk")
	if len(walk.Queries) != 1 || len(fixture.named("ping").Queries) != 0 || len(fixture.named("pong").Queries) != 0 {
		t.Errorf("walk: %+v", walk)
	}
	if fixture.named("walk") != walk {
		t.Error("the summary is memoised")
	}
}
