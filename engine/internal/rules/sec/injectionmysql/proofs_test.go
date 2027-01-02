package injectionmysql

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const expressTypes = "export interface Request { body: any; query: any; params: any; url: string; path: string }\n" +
	"export interface Response { redirect(url: string): void; redirect(status: number, url: string): void }\n"

// checkSecurityProofs expects a confirmation with `reason` exactly on the lines marked `// proven`.
func checkSecurityProofs(t *testing.T, reason, source string, check func(*ast.Node, *model.SecurityRuleContext), extra map[string]string) {
	t.Helper()
	files := map[string]string{"app.ts": source, "node_modules/express/index.d.ts": expressTypes}
	for name, text := range extra {
		files[name] = text
	}
	// The second pass is a default scan, where the rules only look for proof.
	for _, proofOnly := range []map[string]bool{nil, {openRedirectRuleId: true, nosqlRuleId: true, redosRuleId: true}} {
		checkProofPass(t, reason, source, check, files, proofOnly)
	}
}

func checkProofPass(t *testing.T, reason, source string, check func(*ast.Node, *model.SecurityRuleContext), files map[string]string, proofOnly map[string]bool) {
	t.Helper()
	project := testprogram.New(t, files)
	project.Engine.Scan.ProofOnlyRules = proofOnly
	file := project.File(t, "app.ts")
	proven := map[int]bool{}
	context := securityContextOf(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file, Text: file.Text(),
		Reporter: func(context *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" && report.Details.String("confidenceReason") == reason {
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

const redirectSource = `import { Request, Response } from 'express';
declare function isSafe(url: string): boolean;
declare function resolve(url: string): string;
export function direct(req: Request, res: Response) { res.redirect(req.query.url) } // proven
export function alias(req: Request, res: Response) { const next = req.body.next; res.redirect(302, next || '/') } // proven
export function destructured({ query }: Request, res: Response) { const to = query.to as string; if (to) res.redirect(to) } // proven
export function parsed(req: Request, res: Response) { const state = JSON.parse(req.query.state); res.redirect(state.returnTo ?? '/') } // proven
export function substring(req: Request, res: Response) { const to = req.query.to; if (allowed(to)) res.redirect(to) } // proven
export function converted(req: Request, res: Response) { res.redirect(resolve(req.query.url)) }
export function reparsed(req: Request, res: Response) { const to = req.query.to; if (!isSafe(new URL(String(to)).host)) return; res.redirect(to) }
export function rewritten(req: Request, res: Response) { if (!isSafe(req.query.to)) return; req.query = req.body; res.redirect(req.query.to) }
export function checked(req: Request, res: Response) { const to = req.query.to; if (!isSafe(to)) return; res.redirect(to) }
export function compared(req: Request, res: Response) { if (req.query.to === '/home') res.redirect(req.query.to) }
export function listed(req: Request, res: Response) { const to = req.query.to; if (['/a'].includes(to)) res.redirect(to) }
export function tested(req: Request, res: Response) { const to = req.query.to; if (!to.startsWith('/')) return; res.redirect(to) }
export function replaced(req: Request, res: Response) { let to = req.query.to; to = resolve(to); res.redirect(to) }
export function prefixed(req: Request, res: Response) { res.redirect('/users/' + req.query.id) }
export function own(req: Request, res: Response) { res.redirect(req.url.replace('/a', '/b')) }
export function route(req: Request, res: Response) { res.redirect(req.params.to) }
function allowed(url: string) { return url.includes('example.com') }`

func TestUnrestrictedRedirectProof(t *testing.T) {
	checkSecurityProofs(t, evidence.UnrestrictedRedirect, redirectSource, CheckRedirectCall, nil)
}

const mongoSource = `import { Request, Response } from 'express';
import { Model } from 'mongoose';
declare const users: Model<any>;
export function login(req: Request) { users.findOne({ name: req.body.name }) } // proven
export function search(req: Request) { users.find({ $where: 'this.a > ' + req.query.limit }) } // proven
export function text(req: Request) { users.findOne({ name: String(req.body.name) }) }`

const mongooseTypes = "export declare class Model<T> { find(filter: any): any; findOne(filter: any): any; update(filter: any): any }\n"

func TestClientShapedQueryProof(t *testing.T) {
	mongoose := map[string]string{"node_modules/mongoose/index.d.ts": mongooseTypes}
	checkSecurityProofs(t, evidence.ClientShapedQuery, mongoSource, NosqlCheck, mongoose)
	unproven := strings.ReplaceAll(mongoSource, " // proven", "")
	mongoose["routes.ts"] = "import { body } from 'express-validator';\nexport const rules = [body('name').isString()];"
	checkSecurityProofs(t, evidence.ClientShapedQuery, unproven, NosqlCheck, mongoose)
	delete(mongoose, "routes.ts")
	checkSecurityProofs(t, evidence.ClientShapedQuery, "import { z } from 'zod';\n"+unproven, NosqlCheck, mongoose)
}

const redosSource = `import { Request } from 'express';
export function nested(req: Request) { /^([0-9]+)+#$/.test(req.body.code) } // proven
export function capped(req: Request) { const code = req.body.code; if (code.length > 20) return; /^([0-9]+)+#$/.test(code) }
export function truncated(req: Request) { /^([0-9]+)+#$/.test(req.body.code.slice(0, 20)) }
export function neverFails(req: Request) { /([0-9]+)+/.test(req.body.code) }
export function quadratic(req: Request) { /\/+$/.test(req.body.path) }`

func TestExponentialRegexProof(t *testing.T) {
	checkSecurityProofs(t, evidence.ExponentialRegex, redosSource, RedosCheckCall, nil)
}

// Code that keeps the target on known sites in a way the trace does not see.
func TestCheckedRedirectStaysUnproven(t *testing.T) {
	checkSecurityProofs(t, evidence.UnrestrictedRedirect, `import { Request, Response } from 'express';
declare const clients: { findOne(where: unknown): Promise<unknown> };
declare const schema: { parse(value: unknown): unknown };
declare const router: { get(...args: any[]): void };
declare const ALLOWED: string[];
declare function verify(value: string, signature: string): boolean;
export async function oauth(req: Request, res: Response) { const client = await clients.findOne({ redirectUri: req.query.redirect_uri }); if (!client) return; res.redirect(req.query.redirect_uri) }
export function prefix(req: Request, res: Response) { const to = req.query.to; if (to.indexOf('/app/') !== 0) return; res.redirect(to) }
export function absolute(req: Request, res: Response) { const to = req.query.to; if (to.includes('//') || to.includes(':')) return; res.redirect(to) }
export function helperPrefix(req: Request, res: Response) { const to = req.query.to; if (isLocal(to)) res.redirect(to) }
function isLocal(url: string) { return url.indexOf('/') === 0 && url.indexOf('//') === -1 }
export function whole(req: Request, res: Response) { schema.parse(req.query); res.redirect(req.query.to) }
export function signed(req: Request, res: Response) { if (!verify(req.query.state, req.query.sig)) return; const state = JSON.parse(req.query.state); res.redirect(state.to) }
export function some(req: Request, res: Response) { const to = req.query.to; if (!ALLOWED.some((url) => to === url)) return; res.redirect(to) }
export function later(req: Request, res: Response, run: (next: () => void) => void) { const to = req.query.to; if (!ALLOWED.includes(to)) return; run(() => res.redirect(to)) }
export function own(req: Request, res: Response) { res.redirect('/app' + req.query.to) }
router.get('/go', onlyKnown, (req: Request, res: Response) => { res.redirect(req.query.to) })
function onlyKnown(req: Request, res: Response, next: () => void) { if (ALLOWED.includes(req.query.to)) next() }`, CheckRedirectCall, nil)
}

func TestVariationsOfUnrestrictedRedirectAreProven(t *testing.T) {
	checkSecurityProofs(t, evidence.UnrestrictedRedirect, `import { Request, Response } from 'express';
export function logged(req: Request, res: Response) { console.log('to', req.query.to); res.redirect(req.query.to) } // proven
export function trimmed(req: Request, res: Response) { res.redirect(req.query.to.trim()) } // proven
export function contains(req: Request, res: Response) { const to = req.query.to; if (!to.includes('example.com')) return; res.redirect(to) } // proven
export function decoded(req: Request, res: Response) { res.redirect(decodeURIComponent(req.query.to)) } // proven
export function position(req: Request, res: Response) { const to = req.query.to; if (to.indexOf('example.com') === -1) return; res.redirect(to) } // proven
export function nested(req: Request, res: Response, save: (done: () => void) => void) { save(() => { res.redirect(req.body.returnTo) }) } // proven`, CheckRedirectCall, nil)
}

const expressManifest = `{ "dependencies": { "express": "^4.18.0", "mongoose": "8" } }`

// checkMongo runs a source against an Express 4 project with Mongoose.
func checkMongo(t *testing.T, source string, extra map[string]string) {
	t.Helper()
	files := map[string]string{"node_modules/mongoose/index.d.ts": mongooseTypes + "export declare const Types: { ObjectId: new (id: any) => object };\n", "package.json": expressManifest}
	for name, text := range extra {
		files[name] = text
	}
	checkSecurityProofs(t, evidence.ClientShapedQuery, source, NosqlCheck, files)
}

const mongoHeader = `import { Request, Response } from 'express';
import { Model, Types } from 'mongoose';
declare const users: Model<any>;
declare const schema: { validate(value: unknown): { error?: Error } };
declare const router: { post(...args: any[]): void };
declare function isEmail(value: unknown): boolean;
declare function log(req: Request, res: Response, next: () => void): void;
`

func TestConvertedMongoValueStaysUnproven(t *testing.T) {
	checkMongo(t, mongoHeader+`
export function texts(req: Request) { users.findOne({ a: String(req.body.a), b: `+"`${req.body.b}`"+`, c: req.body.c + '', d: req.body.d.toString(), e: req.body.e.trim() }) }
export function numbers(req: Request) { users.findOne({ a: Number(req.body.a), b: parseInt(req.query.b, 10), c: +req.query.c, d: !!req.body.d, e: new Date(req.body.e) }) }
export function arithmetic(req: Request) { users.find({ a: req.body.a * 2, b: new RegExp(req.body.b), c: req.body.c.toLowerCase() }) }
export function normalized(req: Request) { users.findOne({ name: normalize(req.body.name) }) }
function normalize(text: any) { return String(text).toLowerCase() }
export function whereCleaned(req: Request) { users.find({ $where: 'this.a == ' + clean(req.params.a) }) }
function clean(text: string) { return text.replace(/[^\w]/g, '') }
export function whereInline(req: Request) { const a = req.params.a.replace(/\W/g, ''); users.find({ $where: `+"`"+`this.a == ${a}`+"`"+` }) }
export function whereQuoted(req: Request) { users.find({ $where: "this.a == '" + req.params.a.replace(/'/g, "\\'") + "'" }) }
export function whereHelper(req: Request) { const a = strict(req.params.a); users.find({ $where: 'this.a == ' + a }) }
declare function strict(text: string): string;
export function bound(req: Request) { users.findOne({ a: { $eq: req.body.a }, b: { $in: [req.body.b] } }) }
export function objectId(req: Request) { users.findOne({ _id: new Types.ObjectId(req.body.id) }) }
export function route(req: Request) { users.findOne({ _id: req.params.id }) }
export function typed(req: Request) { if (typeof req.body.name !== 'string') return; users.findOne({ name: req.body.name }) }
export function checked(req: Request) { const { error } = schema.validate(req.body); if (error) return; users.findOne({ name: req.body.name }) }
export function helper(req: Request) { const { email } = req.body; if (!isEmail(email)) return; users.findOne({ email }) }
export function method(req: Request) { const { email } = req.body; if (!email.match(/@/)) return; users.findOne({ email }) }
export function listed(req: Request) { const { role } = req.body; if (!['a', 'b'].includes(role)) return; users.find({ role }) }
export function compared(req: Request) { const { role } = req.body; if (role !== 'a' && role !== 'b') return; users.find({ role }) }
export function whereNumber(req: Request) { users.find({ $where: 'this.a > ' + Number(req.query.limit) }) }
export function whereListed(req: Request) { const { by } = req.query; if (!['a', 'b'].includes(by)) return; users.find({ $where: 'this.' + by }) }
router.post('/a', schema.validate({ name: 'text' }), (req: Request) => { users.findOne({ name: req.body.name }) })`, nil)
}

func TestMongoValueThatCannotBeAnObjectStaysUnproven(t *testing.T) {
	source := mongoHeader + `
export function query(req: Request) { users.findOne({ name: req.query.name }) }`
	proven := source + " // proven"
	body := mongoHeader + `
export function login(req: Request) { users.findOne({ name: req.body.name }) }`
	checkMongo(t, proven, nil)
	checkMongo(t, source, map[string]string{"package.json": strings.Replace(expressManifest, "^4.18.0", "^5.1.0", 1)})
	checkMongo(t, source, map[string]string{"server.ts": "import express from 'express';\nexpress().set('query parser', 'simple');"})
	checkMongo(t, body, map[string]string{"server.ts": "import express from 'express';\nexpress().use(express.urlencoded({ extended: false }));"})
	checkMongo(t, body+" // proven", map[string]string{"server.ts": "import express from 'express';\nexpress().use(express.json());\nexpress().use(express.urlencoded({ extended: false }));"})
	checkMongo(t, body, map[string]string{"clean.ts": "import sanitize from 'mongo-sanitize';\nexport const clean = sanitize;"})
	checkMongo(t, body, map[string]string{"routes.ts": "import { login } from './app';\ndeclare const router: any, validate: any, loginSchema: any;\nrouter.post('/login', validate(loginSchema), login);"})
}

func TestVariationsOfClientShapedQueryAreProven(t *testing.T) {
	checkMongo(t, mongoHeader+`
export function destructured(req: Request) { const { email, password } = req.body; users.findOne({ email, password }) } // proven
export async function found(req: Request) { const { email } = req.body; if (await users.findOne({ email })) return; users.findOne({ email, a: 1 }) } // proven
export async function again(req: Request) { const id = req.body.id; await users.update({ _id: id }); users.findOne({ _id: id }) } // proven
export function login(req: Request) { new Store().validateLogin(req.body.name) }
class Store { validateLogin(name: any) { return users.findOne({ name }) } } // proven
export function presence(req: Request) { const { email } = req.body; if (!email) return; console.log(email); users.findOne({ email }) } // proven
export function whole(req: Request) { users.find(req.body) } // proven
export function spread(req: Request) { users.find({ ...req.body }) } // proven
export function either(req: Request) { users.findOne({ $or: [{ name: req.body.login }, { email: req.body.login }] }) } // proven
export function wherePart(req: Request) { const a = req.query.a ? cut(req.query.a) : strip(req.query.b); users.find({ $where: 'this.a == ' + a }) } // proven
function cut(text: string) { return text.replace(/\n/g, '').slice(0, 40) }
function strip(text: string) { return text.replace(/[^a-z]/g, '') }
export function where(req: Request) { users.find({ $where: 'this.name == "' + req.params.name + '"' }) } // proven
router.post('/a', log, (req: Request) => { users.findOne({ name: req.body.name }) }) // proven`, nil)
}

// The call that carries the value to the query is no check, even when its name says so and its type is unknown.
func TestQueryInsideAFunctionNamedValidateIsProven(t *testing.T) {
	checkMongo(t, `import { Model } from 'mongoose';
declare const users: Model<any>;
export function Store(this: any) {
  this.validateLogin = (name: any) => { users.findOne({ name }) } // proven
}`, map[string]string{"routes.js": "const { Store } = require('./app');\nfunction Handler() {\n  const store = new Store();\n  this.login = (req, res) => { const { name } = req.body; store.validateLogin(name); };\n}\nconst express = require('express');\nexpress().post('/login', new Handler().login);"})
}

func TestCheckedExponentialRegexStaysUnproven(t *testing.T) {
	checkSecurityProofs(t, evidence.ExponentialRegex, `import { Request } from 'express';
declare const schema: { parse(value: unknown): unknown };
declare const ALLOWED: string[];
export function number(req: Request) { /^([0-9]+)+#$/.test(String(Number(req.body.code))) }
export function alias(req: Request) { const { code } = req.body; if (req.body.code.length > 20) return; /^([0-9]+)+#$/.test(code) }
export function listed(req: Request) { const { code } = req.body; if (!ALLOWED.includes(code)) return; /^([0-9]+)+#$/.test(code) }
export function whole(req: Request) { schema.parse(req.body); /^([0-9]+)+#$/.test(req.body.code) }
export function separated(req: Request) { /^(?:[a-z]+-)*[a-z]+$/.test(req.body.code) }
export function exclusive(req: Request) { /^(?:a|b)+$/.test(req.body.code) }
export function bounded(req: Request) { /^(?:[0-9]{1,3}){1,2}#$/.test(req.body.code) }`, RedosCheckCall, nil)
}

func TestVariationsOfExponentialRegexAreProven(t *testing.T) {
	checkSecurityProofs(t, evidence.ExponentialRegex, `import { Request } from 'express';
const PATTERN = new RegExp('^(a|aa)+$', 'i');
export function match(req: Request) { req.body.code.match(/^(?:\w+\s?)*$/) } // proven
export function constant(req: Request) { const { code } = req.body; return PATTERN.exec(code) } // proven
export function query(req: Request) { /^(\d+)*x$/.test(req.query.code as string) } // proven`, RedosCheckCall, nil)
}

// Measured in Node 24 with a run of the repeated text and one character that cannot match: the first list takes
// exponential time, the second does not.
func TestExponentialCanFailAgreesWithNode(t *testing.T) {
	takesExponentialTime := func(source string) bool {
		return backtrackingKind(source, "") == backtrackingExponential && exponentialCanFail(createParser(source, "")(), false)
	}
	for _, source := range []string{
		`^([0-9]+)+#$`, `([0-9]+)+#`, `(a+)+$`, `(a+)*$`, `^(a|aa)+$`, `^(a|b|ab)*$`, `^(?:\w+\s?)*$`, `^(\d+,?)+$`, `^(\s*\w+\s*)+$`,
		`^(.*?,)+x$`, `^(?:(?:a+)b?)+c`, `^(a{1,2})+$`, `^(a*)*$`, `^((a+)|b)+$`, `^(?:x(a+)+y|z)`,
		`^(a+?)+$`, `^(?:a+\s*)+$`, `^(a+)+$|^.*$`, `^(a+)+(b|)$`,
	} {
		if !takesExponentialTime(source) {
			t.Errorf("%s: want exponential", source)
		}
	}
	for _, source := range []string{
		`(a+)+`, `(a+)+b?`, `^(\w+\.)+\w+$`, `^(?:[a-z]+-)*[a-z]+$`, `(a+)+(?!a)`, `(a+)+\b`, `(a+)+.`, `(a+)+[^]*`, `(a+)+[^]*$`,
		`^(a{2})+$`, `^(a+){1,2}$`, `^(a?)+$`, `(?:a+)+|b`, `^(?:a+\s+)+$`, `^(?=(a+))\1+$`, `^(a+)+()`, `^(a+)+(?:$|.)`,
	} {
		if takesExponentialTime(source) {
			t.Errorf("%s: want not exponential", source)
		}
	}
}
