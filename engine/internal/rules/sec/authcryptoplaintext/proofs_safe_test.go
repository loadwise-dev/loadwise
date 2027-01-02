package authcryptoplaintext

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// proofCase is one program: main.ts is checked, `more` holds its other files.
type proofCase struct {
	name      string
	source    string
	more      map[string]string
	confirmed bool
}

func runProofCases(t *testing.T, header string, check model.SecurityCheck, cases []proofCase) {
	t.Helper()
	for _, testCase := range cases {
		files := map[string]string{"main.ts": header + testCase.source}
		for name, text := range testCase.more {
			files[name] = text
		}
		confirmed := strings.Join(confirmations(t, files, check), "") != ""
		if confirmed != testCase.confirmed {
			t.Errorf("%s: confirmed %v, want %v", testCase.name, confirmed, testCase.confirmed)
		}
	}
}

func TestRateLimitProofReadsEveryBoundOnAttempts(t *testing.T) {
	const header = "import bcrypt from 'bcrypt'; declare const app: any; declare const router: any; declare const users: any; declare const redis: any;\n"
	login := func(middleware string) string {
		return "app.post('/login', " + middleware + "async (req: any) => bcrypt.compare(req.body.password, users.hash));"
	}
	body := func(before string) string {
		return "app.post('/login', async (req: any) => { const user = await users.find(req.body.email); " + before + " return bcrypt.compare(req.body.password, user.hash) });"
	}
	runProofCases(t, header, checkRoute, []proofCase{
		{name: "plain login", source: login(""), confirmed: true},
		{name: "body parsing middleware", source: "declare const validate: any;" + login("validate('login'), "), confirmed: true},
		{name: "named handler", source: "async function login(req: any) { return bcrypt.compare(req.body.password, users.hash) } app.post('/login', login);", confirmed: true},
		{name: "blocked paths", source: body("if (user.isBlockedPath) return false;"), confirmed: true},
		{name: "logged attempt", source: body("console.log('Failed login attempt');"), confirmed: true},
		{name: "one-time code", source: "import { authenticator } from 'otplib'; app.post('/2fa/verify', (req: any) => authenticator.check(req.body.code, users.secret));", confirmed: true},

		{name: "CAPTCHA in the handler", source: "declare const verifyRecaptcha: any;" + body("await verifyRecaptcha(req.body.captcha);")},
		{name: "Turnstile middleware", source: "declare const turnstile: any;" + login("turnstile, ")},
		{name: "lockedUntil column", source: body("if (user.lockedUntil > Date.now()) return false;")},
		{name: "failedLoginCount column", source: body("if (user.failedLoginCount > 5) return false;")},
		{name: "attempts column", source: body("if (user.attempts > 5) return false;")},
		{name: "counter in redis", source: body("if (await redis.incr('login:' + req.ip) > 10) return false;")},
		{name: "middleware that counts in redis", source: "async function guard(req: any, res: any, next: any) { if (await redis.incr(req.ip) > 10) return res.sendStatus(429); next() }" + login("guard, ")},
		{name: "express-brute", source: "declare const bruteforce: any;" + login("bruteforce.prevent, ")},
		{name: "home-grown middleware in another file", source: "import { protect } from './protect'; app.use(protect);" + login(""),
			more: map[string]string{"protect.ts": "declare const redis: any; export async function protect(req: any, res: any, next: any) { if (await redis.incr(req.ip) > 100) return res.status(429).end(); next() }"}},
		{name: "app built in another file with its own limiter", source: "export function routes(router: any) { router.post('/login', async (req: any) => bcrypt.compare(req.body.password, users.hash)); }",
			more: map[string]string{"app.ts": "import express from 'express'; import { routes } from './main'; import { blockFloods } from './floods'; const app = express(); app.use(blockFloods); routes(app);",
				"floods.ts": "const hits = new Map<string, number>(); const maxRequests = 50; export function blockFloods(req: any, res: any, next: any) { const count = (hits.get(req.ip) ?? 0) + 1; hits.set(req.ip, count); if (count > maxRequests) return res.status(429).end(); next() }"}},
		{name: "internal route", source: "app.post('/internal/login', async (req: any) => bcrypt.compare(req.body.password, users.hash));"},
		{name: "new password differs from the old one", source: "app.post('/reset-password', async (req: any) => { const user = await users.byToken(req.body.token); if (await bcrypt.compare(req.body.password, user.hash)) throw new Error('reused') });"},
		{name: "two-factor setup", source: "import { authenticator } from 'otplib'; app.post('/2fa/enable', (req: any) => authenticator.check(req.body.code, users.secret));"},
		{name: "nginx limit in the repository", source: login(""), more: map[string]string{"deploy/nginx.conf": "location /login { limit_req zone=login burst=5; }"}},
	})
}

func TestNestRateLimitProofReadsGuards(t *testing.T) {
	controller := func(decorators string) string {
		return "import { Controller, Post, UseGuards, Body } from '@nestjs/common'; import bcrypt from 'bcrypt'; import { FloodGuard } from './flood.guard'; declare const users: any;\n@Controller('auth') class AuthController { " + decorators + " @Post('login') login(@Body() dto: any) { return bcrypt.compare(dto.password, users.hash) } }"
	}
	guard := "import { Injectable } from '@nestjs/common'; declare const redis: any; @Injectable() export class FloodGuard { async canActivate(context: any) { return (await redis.incr(context.ip)) < 10 } }"
	runProofCases(t, "", checkDecoratedRoute, []proofCase{
		{name: "no guard", source: controller(""), more: map[string]string{"flood.guard.ts": guard}, confirmed: true},
		{name: "guard on the method", source: controller("@UseGuards(FloodGuard)"), more: map[string]string{"flood.guard.ts": guard}},
		{name: "guard for the whole application", source: controller(""), more: map[string]string{"flood.guard.ts": guard,
			"app.module.ts": "import { Module } from '@nestjs/common'; import { APP_GUARD } from '@nestjs/core'; import { FloodGuard } from './flood.guard'; @Module({ providers: [{ provide: APP_GUARD, useClass: FloodGuard }] }) export class AppModule {}"}},
		{name: "useGlobalGuards", source: controller(""), more: map[string]string{"flood.guard.ts": guard,
			"main2.ts": "import { FloodGuard } from './flood.guard'; declare const app: any; app.useGlobalGuards(new FloodGuard());"}},
		{name: "module middleware", source: controller(""), more: map[string]string{"flood.guard.ts": guard,
			"app.module.ts":       "import { LoginMiddleware } from './login.middleware'; export class AppModule { configure(consumer: any) { consumer.apply(LoginMiddleware).forRoutes('auth') } }",
			"login.middleware.ts": "declare const redis: any; export class LoginMiddleware { async use(req: any, res: any, next: any) { if (await redis.incr(req.ip) > 10) return res.status(429).end(); next() } }"}},
	})
}

func TestRandomProofNeedsAGeneratedCredential(t *testing.T) {
	runProofCases(t, "", CheckMathRandom, []proofCase{
		{name: "one-time code", source: "export const otp = Math.floor(100000 + Math.random() * 900000).toString();", confirmed: true},
		{name: "pin function", source: "export function generateRegistrationPin() { return String(Math.floor(1000 + Math.random() * 9000)) }", confirmed: true},
		{name: "reset pin", source: "export const resetPin = () => Math.floor(Math.random() * 10000);", confirmed: true},
		{name: "temporary password", source: "export function createUser(email: string) { const password = Math.random().toString(36).slice(-8); return { email, password } }", confirmed: true},
		{name: "characters", source: "export function generatePassword() { const chars = 'abc'; let password = ''; for (let i = 0; i < 8; i++) { const index = Math.floor(Math.random() * chars.length); password += chars[index] } return password }", confirmed: true},
		{name: "code verifier", source: "export let codeVerifier = ''; codeVerifier += 'abc'.charAt(Math.floor(Math.random() * 3));", confirmed: true},
		{name: "coupon code", source: "export let couponCode = ''; couponCode += 'abc'.charAt(Math.floor(Math.random() * 3));", confirmed: true},
		{name: "invite code", source: "export const inviteCode = Math.random().toString(36).slice(2);", confirmed: true},
		{name: "code after an id", source: "export const row = { id: crypto.randomUUID(), otp: Math.floor(Math.random() * 1e6) };", confirmed: true},
		{name: "next to a digest", source: "import crypto from 'node:crypto'; export function f(known: boolean) { if (known) { const hash = crypto.createHash('sha256'); const otp = Math.floor(Math.random() * 1e6); return { hash, otp } } }", confirmed: true},

		{name: "map pin", source: "export const pin = Math.random() * 100;"},
		{name: "rounded map pin", source: "export const mapPin = Math.floor(Math.random() * 100);"},
		{name: "pin position", source: "export const pinPosition = Math.floor(Math.random() * 100);"},
		{name: "picked password", source: "const samples = ['one', 'two']; export const password = samples[Math.floor(Math.random() * samples.length)];"},
		{name: "picked coupon", source: "declare const coupons: string[]; export const coupon = coupons[Math.floor(Math.random() * coupons.length)];"},
		{name: "coupon discount", source: "export const couponDiscount = Math.floor(Math.random() * 50);"},
		{name: "coupon", source: "export const coupon = Math.floor(Math.random() * 50);"},
		{name: "password length", source: "export const passwordLength = 8 + Math.floor(Math.random() * 8);"},
		{name: "password field key", source: "export const passwordFieldKey = 'password-' + Math.random();"},
		{name: "password strength", source: "export const passwordStrength = Math.random() * 4;"},
		{name: "otp input name", source: "export const otpInputName = `otp-${Math.random()}`;"},
		{name: "token verifier", source: "export const verifier = Math.random().toString();"},
		{name: "test password", source: "export const testPassword = Math.random().toString(36);"},
		{name: "placeholder", source: "export const placeholderPassword = Math.random().toString(36);"},
		{name: "mock user", source: "export function createMockUser() { const password = Math.random().toString(36); return { password } }"},
		{name: "seed", source: "export async function seedUsers() { const password = Math.random().toString(36); return password }"},
		{name: "demo account object", source: "export const demoUser = { password: Math.random().toString(36) };"},
		{name: "fallback", source: "export const accessToken = crypto.randomUUID?.() ?? Math.random().toString(36);"},
		{name: "fallback in a branch", source: "export const password = typeof crypto !== 'undefined' ? crypto.randomUUID() : Math.random().toString(36);"},
		{name: "fallback after a return", source: "export function generatePassword() { if (globalThis.crypto) return crypto.randomUUID(); return Math.random().toString(36) }"},
		{name: "fallback in a catch", source: "export function generatePassword() { try { return crypto.randomUUID() } catch { return Math.random().toString(36) } }"},
	})
}

func TestPlaintextPasswordProofSeesHashingOnTheWay(t *testing.T) {
	const header = "import express from 'express'; import bcrypt from 'bcrypt'; const app = express(); declare const db: any; declare const sql: any;\n"
	handler := func(body string) string {
		return "app.post('/u', async (req: any, res: any) => { " + body + " });"
	}
	insert := func(value string) string {
		return "await db.collection('users').insertOne({ password: " + value + " });"
	}
	const prismaHeader = "import { PrismaClient } from '@prisma/client'; const prisma = new PrismaClient();"
	prismaWrite := prismaHeader + handler("await prisma.user.create({ data: { password: req.body.password } })")
	repository := func(before string, value string) string {
		return "declare const database: any; declare function omit(entity: any, key: string): any; declare function prepare(entity: any): any;\nclass Repository { async create(entity: { password: string }) { " + before + " return database.insertInto('users').values(" + value + ").execute() } }\nconst repository = new Repository();" +
			handler("await repository.create({ password: req.body.password })")
	}
	runProofCases(t, header, CheckPlaintextPassword, []proofCase{
		{name: "driver", source: handler(insert("req.body.password")), confirmed: true},
		{name: "destructured", source: handler("const { password } = req.body; " + insert("password")), confirmed: true},
		{name: "older driver method", source: handler("await db.collection('users').insert({ password: req.body.password })"), confirmed: true},
		{name: "bound parameter", source: handler("const { password } = req.body; await db.query('INSERT INTO users (email, password) VALUES ($1, $2)', [req.body.email, password])"), confirmed: true},
		{name: "raw update", source: handler("const { password } = req.body; await db.query('UPDATE users SET password = $1, support = true WHERE id = $2', [password, req.body.id])"), confirmed: true},
		{name: "prisma", source: prismaWrite, confirmed: true},
		{name: "document built before the write", source: handler("const { password } = req.body; const user = { name: req.body.name, password }; db.collection('users').insert(user, (error: any) => res.end());"), confirmed: true},
		{name: "data access object", source: "function UserDAO(this: any, database: any) { const usersCol = database.collection('users'); this.addUser = (name: string, password: string, callback: any) => { const user = { name, password }; this.next('userId', (error: any, id: any) => { usersCol.insert(user, (failed: any) => callback(failed)) }) } } const dao = new (UserDAO as any)(db);" + handler("const { password } = req.body; dao.addUser(req.body.name, password, () => res.end())"), confirmed: true},
		{name: "repository", source: repository("", "entity"), confirmed: true},
		{name: "repository that drops a key", source: repository("", "omit(entity, 'ids')"), confirmed: true},

		{name: "hashed in place", source: handler("req.body.password = await bcrypt.hash(req.body.password, 10); " + insert("req.body.password"))},
		{name: "reassigned variable", source: handler("let password = req.body.password; password = await bcrypt.hash(password, 10); " + insert("password"))},
		{name: "reassigned by a helper", source: "declare function protect(value: string): Promise<string>;" + handler("let { password } = req.body; password = await protect(password); "+insert("password"))},
		{name: "opaque helper", source: "declare function protect(value: string): Promise<string>;" + handler(insert("await protect(req.body.password)"))},
		{name: "helper that hashes", source: "async function secure(value: string) { return bcrypt.hash(value, 10) }" + handler("const password = await secure(req.body.password); "+insert("password"))},
		{name: "body object mutated", source: handler("const body = req.body; body.password = await bcrypt.hash(body.password, 10); await db.collection('users').insertOne({ password: body.password });")},
		{name: "hashing middleware", source: "async function hashPassword(req: any, res: any, next: any) { req.body.password = await bcrypt.hash(req.body.password, 10); next() }" +
			"app.post('/u', hashPassword, async (req: any, res: any) => { " + insert("req.body.password") + " });"},
		{name: "schema that hashes", source: "import { z } from 'zod'; const schema = z.object({ password: z.string().transform((value: string) => bcrypt.hashSync(value, 10)) });" +
			handler("const { password } = schema.parse(req.body); "+insert("password"))},
		{name: "boolean", source: handler(insert("!!req.body.password"))},
		{name: "boolean call", source: handler(insert("Boolean(req.body.password)"))},
		{name: "length", source: handler(insert("req.body.password.length"))},
		{name: "pgcrypto", source: handler("await db.query(`INSERT INTO users (email, password) VALUES ($1, crypt($2, gen_salt('bf')))`, [req.body.email, req.body.password])")},
		{name: "database hash function", source: handler("await db.query('INSERT INTO users (email, password) VALUES (?, SHA2(?, 256))', [req.body.email, req.body.password])")},
		{name: "database hash in a builder", source: handler("await db.insertInto('users').values({ password: sql`crypt(${req.body.password}, gen_salt('bf'))` }).execute()")},
		{name: "DTO that hashes", source: "declare const Transform: any; class CreateUser { @Transform(({ value }: any) => bcrypt.hashSync(value, 10)) password!: string } app.post('/u', async (req: any, res: any) => { const dto: CreateUser = req.body; " + insert("dto.password") + " });"},
		{name: "password in WHERE", source: handler("const { password } = req.body; await db.query('UPDATE sessions SET seen = now() WHERE password = $1', [password])")},
		{name: "hosted backend", source: handler("await db.collection('users').create({ email: req.body.email, password: req.body.password, passwordConfirm: req.body.password })")},
		{name: "mail server settings", source: handler("await db.insertInto('settings').values({ host: req.body.host, port: req.body.port, password: req.body.password }).execute()")},
		{name: "repository that hashes first", source: repository("entity.password = await bcrypt.hash(entity.password, 10);", "entity")},
		{name: "repository with an unknown helper", source: repository("", "prepare(entity)")},
		{name: "repository with a hashing helper", source: "async function withHash(entity: any) { return { ...entity, password: await bcrypt.hash(entity.password, 10) } }" + repository("", "await withHash(entity)")},
		{name: "prisma extension in another file", source: prismaWrite, more: map[string]string{
			"client.ts":  "import { PrismaClient } from '@prisma/client'; import { hashing } from './hashing'; export const prisma = new PrismaClient().$extends(hashing);",
			"hashing.ts": "import { Prisma } from '@prisma/client'; export const hashing = Prisma.defineExtension({ query: { user: { create({ args, query }: any) { args.data.password = 'hash'; return query(args) } } } });"}},
		{name: "prisma middleware in another file", source: prismaWrite, more: map[string]string{
			"client.ts": "import { PrismaClient } from '@prisma/client'; import { beforeWrite } from './write'; export const prisma = new PrismaClient(); prisma.$use(beforeWrite);",
			"write.ts":  "export async function beforeWrite(params: any, next: any) { params.args.data.password = 'hash'; return next(params) }"}},
	})
}

func checkDecoratedRoute(call *ast.Node, context *model.SecurityRuleContext) {
	if ast.IsDecorator(tsx.Parent(call)) {
		checkNestRoute(call, context)
	}
}
