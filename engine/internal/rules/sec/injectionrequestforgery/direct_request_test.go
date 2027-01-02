package injectionrequestforgery

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const sqlSource = `import { Request } from 'express';
declare const db: { $queryRawUnsafe(text: string, ...values: unknown[]): Promise<unknown> };
declare function clean(value: string): string;
declare const builder: { where(value: string): { toQuery(): string } };
export function email(req: Request) { db.$queryRawUnsafe(` + "`SELECT * FROM u WHERE e = '${req.body.email || ''}'`" + `) } // proven
export function route(req: Request) { db.$queryRawUnsafe('SELECT * FROM u WHERE id = ' + req.params.id) } // proven
export function cut(req: Request) {
  let term = req.query.q ?? ''
  term = term.length <= 200 ? term : term.substring(0, 200)
  db.$queryRawUnsafe(` + "`SELECT * FROM p WHERE n LIKE '%${term}%'`" + `) // proven
}
export function escaped(req: Request) { db.$queryRawUnsafe(` + "`SELECT ${clean(req.query.q)}`" + `) }
export function listed(req: Request) { const by = req.query.by; if (!['a'].includes(by)) return; db.$queryRawUnsafe(` + "`SELECT ${by}`" + `) }
export function built(req: Request) { db.$queryRawUnsafe(builder.where(req.query.q).toQuery()) }
export function numeric(req: Request) { const page: number = req.query.page; db.$queryRawUnsafe(` + "`SELECT ${page}`" + `) }
export function bound(req: Request) { db.$queryRawUnsafe('SELECT $1', req.query.q) }`

// checkSQLProof expects a confirmation exactly on the lines marked `// proven`.
func checkSQLProof(t *testing.T, source string, extra map[string]string) {
	t.Helper()
	files := map[string]string{
		"app.ts":                          source,
		"node_modules/express/index.d.ts": "export interface Request { body: any; query: any; params: any }\nexport interface Router { get(...args: any[]): void; post(...args: any[]): void; param(...args: any[]): void }\nexport declare function Router(): Router\n",
	}
	for name, text := range extra {
		files[name] = text
	}
	// The second pass is a default scan, where the rules only look for proof.
	for _, proofOnly := range []map[string]bool{nil, proofOnlySQL} {
		checkSQLProofPass(t, source, files, proofOnly)
	}
}

var proofOnlySQL = map[string]bool{}

func init() {
	for _, ruleID := range sqlTextRules {
		proofOnlySQL[ruleID] = true
	}
}

func checkSQLProofPass(t *testing.T, source string, files map[string]string, proofOnly map[string]bool) {
	t.Helper()
	project := testprogram.New(t, files)
	project.Engine.Scan.ProofOnlyRules = proofOnly
	file := project.File(t, "app.ts")
	proven := map[int]bool{}
	context := securityContextOf(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file, Text: file.Text(),
		Reporter: func(context *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.RequestTextInSQL {
				proven[strings.Count(source[:report.Node.End()], "\n")+1] = true
			}
		},
	})
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			check(node, context)
		}
	})
	for index, line := range strings.Split(source, "\n") {
		if proven[index+1] != strings.HasSuffix(line, "// proven") {
			t.Errorf("line %d %q: proven = %t", index+1, line, proven[index+1])
		}
	}
}

func TestRequestTextInSQLProof(t *testing.T) {
	checkSQLProof(t, sqlSource, nil)
}

const sqlHeader = `import { Request, Router } from 'express';
declare const db: { $queryRawUnsafe(text: string, ...values: unknown[]): any };
declare const rules: { validate(value: unknown): { error?: Error }; parse(value: unknown): any };
declare const COLUMNS: Record<string, string>;
declare const ALLOWED: string[];
declare const router: Router;
declare function valid(value: unknown): boolean;
declare function load(where: unknown): any;
`

// Code that limits the value in a way the trace does not see.
func TestCheckedRequestTextInSQLStaysUnproven(t *testing.T) {
	checkSQLProof(t, sqlHeader+strings.ReplaceAll(`
export function whole(req: Request) { const { error } = rules.validate(req.query); if (error) throw error; db.$queryRawUnsafe(~SELECT ${req.query.by}~) }
export function request(req: Request) { if (!validRequest(req)) return; db.$queryRawUnsafe(~SELECT ${req.query.by}~) }
function validRequest(req: Request) { return ALLOWED.includes(req.query.by) }
export function some(req: Request) { const by = req.query.by; if (!ALLOWED.some((name) => name === by)) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function closure(req: Request) { const by = req.query.by; const ok = () => by === 'name' || by === 'id'; if (!ok()) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function outer(req: Request, done: (next: () => void) => void) { const by = req.query.by; if (!valid(by)) return; done(() => { db.$queryRawUnsafe(~SELECT ${by}~) }) }
export function outerField(req: Request, done: (next: () => void) => void) { if (req.query.by !== 'id') return; done(() => { db.$queryRawUnsafe(~SELECT ${req.query.by}~) }) }
export function mapped(req: Request) { const by = req.query.by; if (!COLUMNS[by]) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function member(req: Request) { const by = req.query.by; if (!(by in COLUMNS)) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function constant(req: Request) { db.$queryRawUnsafe(~SELECT ${COLUMNS[req.query.by]}~) }
export function fallback(req: Request) { if (!valid(req.query.by || 'id')) return; db.$queryRawUnsafe(~SELECT ${req.query.by || 'id'}~) }
export function inText(req: Request) { if (!valid(~${req.query.by}~)) return; db.$queryRawUnsafe(~SELECT ${req.query.by}~) }
export function keyed(req: Request) { const by = req.query.by; if (!load(~sort:${by}~)) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function keyedFirst(req: Request) { const by = req.query.by; const known = load('sort:' + by); if (!known) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function checkedText(req: Request) { const by = req.query.by; assertSafe('ORDER BY ' + by); db.$queryRawUnsafe(~SELECT ${by}~) }
declare function assertSafe(text: string): void;
export async function lookedUp(req: Request) { const row = await load({ where: { id: req.params.id } }); if (!row) return; db.$queryRawUnsafe(~SELECT ${req.params.id}~) }
export function plus(req: Request) { let { page } = req.query; page = +page || 1; db.$queryRawUnsafe(~SELECT ${page}~) }
export function plusField(req: Request) { req.query.page = +req.query.page || 1; db.$queryRawUnsafe(~SELECT ${req.query.page}~) }
export function patterned(req: Request) { const at = req.query.at; switch (at) { case 'a': break; default: return } db.$queryRawUnsafe(~SELECT ${at}~) }
export function destructuredWrite(req: Request) { let by = req.query.by; ({ by } = rules.parse(req)); db.$queryRawUnsafe(~SELECT ${by}~) }
export function startsAfterTrim(req: Request) { const by = req.query.by; if (!by.trim().startsWith('n_')) return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function first(req: Request) { const by = req.query.by; if (by[0] !== 'n') return; db.$queryRawUnsafe(~SELECT ${by}~) }
export function looped(req: Request) { const by = req.query.by; let ok = false; ALLOWED.forEach((name) => { if (name === by) ok = true }); if (ok) db.$queryRawUnsafe(~SELECT ${by}~) }
export function asserted(req: Request) { const by = req.query.by; assertColumn(by); db.$queryRawUnsafe(~SELECT ${by}~) }
function assertColumn(name: string) { ALLOWED.forEach((column) => { if (column !== name) throw new Error(name) }) }
export function classChecked(req: Request) { rules.validate(plainToInstance(req.body)); db.$queryRawUnsafe(~SELECT ${req.body.by}~) }
declare function plainToInstance(value: unknown): unknown;
export function numbers(req: Request) { db.$queryRawUnsafe(~SELECT ${Number(req.query.a)} ${parseInt(req.query.b, 10)} ${+req.query.c} ${req.query.d | 0}~) }
export function typed(req: { query: { by: 'a' | 'b'; path: ~/${string}~; id: number & { brand: 1 } } }) { db.$queryRawUnsafe(~SELECT ${req.query.by} ${req.query.path} ${req.query.id}~) }
router.get('/a/:id(\d+)', (req: Request) => { db.$queryRawUnsafe(~SELECT ${req.params.id}~) })
router.get('/b', rules.validate({ by: 'id' }), (req: Request) => { db.$queryRawUnsafe(~SELECT ${req.query.by}~) })
router.get('/c', limitBy, (req: Request) => { db.$queryRawUnsafe(~SELECT ${req.query.by}~) })
function limitBy(req: Request, res: unknown, next: () => void) { if (ALLOWED.includes(req.query.by)) next() }
router.get('/d', { schema: { querystring: { by: { enum: ['a'] } } } }, (req: Request) => { db.$queryRawUnsafe(~SELECT ${req.query.by}~) })
router.get('/e', limitBy, named)
function named(req: Request) { db.$queryRawUnsafe(~SELECT ${req.query.by}~) }
`, "~", "`"), nil)
}

// A route in another file, or a check that covers every route, can limit the value too.
func TestRequestTextCheckedInAnotherFileStaysUnproven(t *testing.T) {
	handler := sqlHeader + "export const list = (req: Request) => { db.$queryRawUnsafe(`SELECT ${req.query.by}`) }"
	checkSQLProof(t, handler+" // proven", map[string]string{"routes.ts": "import { Router } from 'express';\nimport { list } from './app';\nRouter().get('/', list);"})
	for name, routes := range map[string]string{
		"validator in front": "import { Router } from 'express';\nimport { list } from './app';\nimport { validate, shape } from './validate';\nRouter().get('/', validate(shape), list);",
		"namespace":          "import { Router } from 'express';\nimport * as app from './app';\nRouter().get('/', validate('by'), app.list);\ndeclare function validate(name: string): any;",
		"global parse":       "import { schema } from './schema';\nexport const mw = (req: any, res: any, next: any) => { schema.parse(req.query); next() }",
		"global rewrite":     "export const mw = (req: any, res: any, next: any) => { for (const key in req.query) req.query[key] = clean(req.query[key]); next() }\ndeclare function clean(value: string): string;",
		"express-validator":  "import { query } from 'express-validator';\nexport const rules = [query('by').isIn(['a'])];",
		"fastify schema":     "import fastify from 'fastify';\nexport const options = { schema: { querystring: { by: { enum: ['a'] } } } };",
	} {
		t.Run(name, func(t *testing.T) { checkSQLProof(t, handler, map[string]string{"routes.ts": routes}) })
	}
}

// Small variations of a plain concatenation.
func TestVariationsOfRequestTextInSQLAreProven(t *testing.T) {
	checkSQLProof(t, sqlHeader+strings.ReplaceAll(`
export function trimmed(req: Request) { db.$queryRawUnsafe(~SELECT '${req.query.q.trim()}'~) } // proven
export function text(req: Request) { db.$queryRawUnsafe(~SELECT '${String(req.query.q)}'~) } // proven
export function element(req: Request) { db.$queryRawUnsafe("SELECT '" + req.body['name'] + "'") } // proven
export function destructured(req: Request) { const { id } = req.params; db.$queryRawUnsafe(~SELECT ${id}~) } // proven
export function renamed({ body: { name: value } }: Request) { db.$queryRawUnsafe(~SELECT '${value}'~) } // proven
export function logged(req: Request) { console.log(req.query.q); db.$queryRawUnsafe(~SELECT '${req.query.q}'~) } // proven
export function decoded(req: Request) { db.$queryRawUnsafe(~SELECT '${decodeURIComponent(req.query.q)}'~) } // proven
export function firstOfMany(req: Request) { const q = Array.isArray(req.query.q) ? req.query.q[0] : req.query.q; db.$queryRawUnsafe(~SELECT '${q}'~) } // proven
export function helperLogs(req: Request) { const q = req.query.q; record(q); db.$queryRawUnsafe(~SELECT '${q}'~) } // proven
function record(text: string) { console.log(text) }
export function presence(req: Request) { if (!req.query.q || req.query.q === '') return; db.$queryRawUnsafe(~SELECT '${req.query.q}'~) } // proven
export async function later(req: Request) { const rows = await db.$queryRawUnsafe(~SELECT ${req.params.id}~); load({ id: req.params.id, rows }) } // proven
export function appended(req: Request) { let sql = 'SELECT 1'; if (req.query.q) sql += ~ AND n = '${req.query.q}'~; db.$queryRawUnsafe(sql) } // proven
export async function second(req: Request) { const id = req.params.id; await load('UPDATE t SET seen = 1 WHERE id = ' + id); db.$queryRawUnsafe(~SELECT ${id}~) } // proven
export async function secondTemplate(req: Request) { await load(~lower(${req.query.by})~); db.$queryRawUnsafe(~SELECT ${req.query.by}~) } // proven
router.get('/a/:id', log, (req: Request) => { db.$queryRawUnsafe(~SELECT ${req.params.id}~) }) // proven
function log(req: Request, res: unknown, next: () => void) { next() }`, "~", "`"), nil)
}

const librariesSource = `import { Request } from 'express';
import { sql } from 'kysely';
import knex from 'knex';
import { createQueryBuilder } from 'typeorm';
import { Controller, Param, ParseIntPipe, Query, UsePipes } from '@nestjs/common';
declare const db: { $queryRawUnsafe(text: string): any };
declare const Shape: new (...args: any[]) => any;
export function names(req: Request) { return [sql.ref('u.' + req.query.by), sql.lit('x' + req.query.by)] }
export function raw(req: Request) { return sql.raw("SELECT '" + req.query.by + "'") } // proven
export function fragment(req: Request) { return knex({}).raw("n = '" + req.query.by + "'") } // proven
export function relation(req: Request) { return createQueryBuilder('u').leftJoin('u.' + req.query.by, 'r', 'r.a = 1') }
export function joined(req: Request) { return createQueryBuilder('u').leftJoin('u.role', 'r', "r.a = '" + req.query.by + "'") } // proven
export function ordered(req: Request) { return createQueryBuilder('u').orderBy('u.' + req.query.by) } // proven
export function bound(req: Request) { return knex({}).raw('n = ?', [req.query.by]) }
class Plain {
  one(@Param('id', ParseIntPipe) id: string) { return db.$queryRawUnsafe('SELECT ' + id) }
  two(@Param('id') id: string) { return db.$queryRawUnsafe('SELECT ' + id) } // proven
  @UsePipes(new Shape()) three(@Query('by') by: string) { return db.$queryRawUnsafe('SELECT ' + by) }
}
@UsePipes(Shape)
class Checked { one(@Query('by') by: string) { return db.$queryRawUnsafe('SELECT ' + by) } }`

func TestRequestTextInSQLOfOtherLibraries(t *testing.T) {
	checkSQLProof(t, librariesSource, map[string]string{
		"node_modules/kysely/index.d.ts":         "export declare const sql: { ref(name: string): any; lit(value: any): any; raw(text: string): any };\n",
		"node_modules/knex/index.d.ts":           "export declare interface Knex { raw(text: string, bindings?: any): any }\nexport default function knex(config: any): Knex;\n",
		"node_modules/typeorm/index.d.ts":        "export declare class SelectQueryBuilder { leftJoin(name: string, alias: string, on?: string): this; orderBy(name: string): this }\nexport declare function createQueryBuilder(name: string): SelectQueryBuilder;\n",
		"node_modules/@nestjs/common/index.d.ts": "export declare const Controller: any, ParseIntPipe: any;\nexport declare function Param(...args: any[]): any;\nexport declare function Query(...args: any[]): any;\nexport declare function UsePipes(...args: any[]): any;\n",
	})
}

// Middleware that is no project function: a package loaded with `require`, a call's result, a variable without a value.
func TestRoutesWithPackageMiddlewareAreRead(t *testing.T) {
	checkSQLProof(t, sqlHeader+"export const list = (req: Request) => { db.$queryRawUnsafe(`SELECT ${req.query.by}`) } // proven", map[string]string{
		"server.js": "const helmet = require('helmet');\nconst csrf = require('csurf');\nconst { list } = require('./app');\nlet later;\nclass Plain {}\n" +
			"module.exports = (app, ...rest) => { app.use(helmet.noCache()); app.use(csrf()); app.use(csrf); app.use(later); app.use(Plain); app.use('/', later, csrf, Plain, ...rest, list); app.get('/', csrf(), later, list) };",
	})
}
