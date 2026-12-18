import { test } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { scanWithFixes, withSecurity } from '../performance/site-fix-helpers.js';

const ruleId = 'database-error-in-response';
const declarations = [
  'declare const prisma: any; declare const res: any; declare const app: any; declare const ping: () => Promise<void>;',
  'declare class ValidationError extends Error {} declare class PrismaClientKnownRequestError extends Error { code: string; }',
  'declare const logger: any;',
  '',
].join('\n');

function inCatch(tryBody: string, catchBody: string) {
  return `${declarations}async function handler() { try { ${tryBody} } catch (err) { ${catchBody} } }`;
}

test('err.message or the whole err from a database try is reported', () => {
  const catches = [
    'res.status(500).json({ error: err.message });',
    'res.json({ error: err.message });',
    'res.status(500).send(err.message);',
    'res.status(500).json(err);',
    'res.status(500).json({ err });',
    'res.status(500).json({ error: `Failed: ${err.message}` });',
    'res.status(500).json({ error: err.message.slice(0, 100) });',
  ];
  for (const body of catches)
    assert.equal(defaultFindingsOf(ruleId, inCatch('await prisma.user.create({});', body)).length, 1, body);
});

test('database error bodies reach Fetch, Nest exceptions and Koa', () => {
  const preamble =
    "import { HttpException, InternalServerErrorException, BadRequestException } from '@nestjs/common';\n";
  for (const [body, count] of [
    ['return new Response(err.message, { status: 500 });', 1],
    ['return new Response(err.message, { status: 400 });', 0],
    ['throw new HttpException(err.message, 500);', 1],
    ['throw new HttpException(err.message, 404);', 0],
    ['throw new InternalServerErrorException(err.message);', 1],
    ['throw new BadRequestException(err.message);', 0],
    ['ctx.body = err;', 1],
    ['ctx.body = "generic";', 0],
  ] as const) {
    const source = preamble + inCatch('await prisma.user.create({});', body);
    assert.equal(defaultFindingsOf(ruleId, source).length, count, body);
  }
});

test('other database call shapes in the try block are recognised', () => {
  const calls = [
    'await this.prisma.user.findMany();',
    'await userRepository.save({});',
    'await Promise.all([db.query("select 1")]);',
    'await User.findOne({});',
  ];
  for (const call of calls) {
    const source = `${declarations}declare const db: any; declare const userRepository: any; declare const User: any;
      class Service { prisma: any; async run() { try { ${call} } catch (err) { res.status(500).json({ message: err.message }); } } }`;
    assert.equal(defaultFindingsOf(ruleId, source).length, 1, call);
  }
});

test('a command constructed for execute is not a database write', () => {
  const preamble = "import { InternalServerErrorException } from '@nestjs/common';\n";
  const error = 'throw new InternalServerErrorException(err instanceof Error ? err.message : "Unknown error");';
  const count = (body: string) => defaultFindingsOf(ruleId, preamble + inCatch(body, error)).length;
  assert.equal(count('await workflow.execute(BuildStepCommand.create({}));'), 0);
  assert.equal(count('await workflow.execute(BuildStepCommand.create(await prisma.user.create({})));'), 1);
  assert.equal(count('await workflow.execute(User.create({}));'), 1);
  assert.equal(count('await BuildStepCommand.create({});'), 1);
});

test('database error narrowing follows the taken branch and logical negation', () => {
  const database = 'await prisma.user.create({});';
  const send = 'res.status(500).json({ error: err.message })';
  const driver = 'err instanceof PrismaClientKnownRequestError';
  const validation = 'err instanceof ValidationError';
  for (const body of [
    `if (${validation}) {} else ${send};`,
    `if (!(${validation})) ${send};`,
    `${validation} ? null : ${send};`,
    `if (err.code === "P2002") {} else ${send};`,
  ])
    assert.equal(defaultFindingsOf(ruleId, inCatch(database, body)).length, 1, body);
  assert.equal(defaultFindingsOf(ruleId, inCatch(database, `if (!(${validation})) {} else ${send};`)).length, 0);
  assert.equal(defaultFindingsOf(ruleId, inCatch('await ping();', `if (${driver}) {} else ${send};`)).length, 0);
  assert.equal(defaultFindingsOf(ruleId, inCatch('await ping();', `!(${driver}) ? null : ${send};`)).length, 1);
});

test('a driver error type or instanceof test is enough without a database call in the try', () => {
  const typed = `${declarations}function fail(err: PrismaClientKnownRequestError) { res.status(500).json({ error: err.message }); }`;
  assert.equal(defaultFindingsOf(ruleId, typed).length, 1);
  const narrowed = inCatch(
    'await ping();',
    'if (err instanceof PrismaClientKnownRequestError) res.status(500).json({ error: err.message });',
  );
  assert.equal(defaultFindingsOf(ruleId, narrowed).length, 1);
});

const middleware = `
export function handle(err: Error, req: unknown, res: any, next: unknown) {
  res.status(500).json({ error: err.message });
}`;

test('generic Express error middleware without a database dependency is quiet', (context) => {
  const { findings } = scanWithFixes(
    context,
    {
      'package.json': '{"dependencies":{"express":"^5.0.0"}}',
      'main.ts': middleware,
    },
    { analyzers: withSecurity },
  );
  assert.equal(findings.filter((finding) => finding.ruleId === ruleId).length, 0);
});

test('generic Express error middleware is contextual with package or workspace database dependencies', (context) => {
  const { findings } = scanWithFixes(
    context,
    {
      'package.json': '{"workspaces":["packages/*"],"dependencies":{"pg":"^8.0.0"}}',
      'packages/api/package.json': '{"dependencies":{"express":"^5.0.0"}}',
      'packages/api/main.ts': middleware,
      'package-handler/main.ts': middleware,
      'package-handler/package.json': '{"optionalDependencies":{"kysely":"^0.28.0"}}',
      'tools/isolated/main.ts': middleware,
      'tools/isolated/package.json': '{"dependencies":{"express":"^5.0.0"}}',
    },
    { analyzers: withSecurity },
  );
  const database = findings.filter((finding) => finding.ruleId === ruleId);
  assert.equal(database.length, 2);
  assert.ok(database.every((finding) => finding.contextualReason));
});

test('recursive workspace patterns include or exclude their own directory', (context) => {
  const { root, findings } = scanWithFixes(
    context,
    {
      'package.json': '{"workspaces":["packages/**","!packages/internal/**"],"dependencies":{"pg":"^8.0.0"}}',
      'packages/package.json': '{}',
      'packages/main.ts': middleware,
      'packages/public/package.json': '{}',
      'packages/public/main.ts': middleware,
      'packages/internal/package.json': '{}',
      'packages/internal/main.ts': middleware,
      'packages/internal/nested/package.json': '{}',
      'packages/internal/nested/main.ts': middleware,
    },
    { analyzers: withSecurity },
  );
  const reportedFiles = findings
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) =>
      path
        .relative(root, finding.file ?? '')
        .split(path.sep)
        .join('/'),
    )
    .sort();
  assert.deepEqual(reportedFiles, ['packages/main.ts', 'packages/public/main.ts']);
});

test('generic messages, mapped errors, 4xx and non-database tries are clean', () => {
  const database = 'await prisma.user.create({});';
  const clean = [
    inCatch(database, 'logger.error(err); res.status(500).json({ error: "Internal error" });'),
    inCatch(
      database,
      'res.status(500).json({ error: err instanceof ValidationError ? err.message : "Internal error" });',
    ),
    inCatch(database, 'if (err instanceof ValidationError) { res.status(500).json({ error: err.message }); }'),
    inCatch(database, 'res.status(400).json({ error: err.message });'),
    inCatch(database, 'res.status(409).json({ error: err.message });'),
    inCatch(database, 'if (err.code === "P2002") { res.json({ error: err.message }); }'),
    inCatch(database, 'res.status(500).json({ code: err.code });'),
    inCatch(database, 'res.status(500).json({ error: sanitize(err.message) });'),
    inCatch('await ping();', 'res.status(500).json({ error: err.message });'),
    inCatch(database, 'logger.error(err.message);'),
    inCatch(database, 'if (process.env.NODE_ENV !== "production") res.status(500).json({ error: err.message });'),
  ];
  for (const source of clean) assert.equal(findingsOf(ruleId, source).length, 0, source);
});

test('a global filter that excludes InternalServerErrorException makes the finding contextual', () => {
  const preamble =
    "import { InternalServerErrorException, BadRequestException, HttpException } from '@nestjs/common';\n";
  const filter = `export class AllExceptionsFilter {
    catch(exception: unknown) {
      if (exception instanceof HttpException && !(exception instanceof InternalServerErrorException)) return 1;
      return 2;
    }
  }`;
  const registration = 'declare const app: any;\napp.useGlobalFilters(new AllExceptionsFilter());';
  const unregistered = 'declare const app: any;\napp.listen(3000);';
  const run = (extra: string) =>
    findingsOf(
      ruleId,
      preamble +
        extra +
        '\n' +
        inCatch('await prisma.user.create({});', 'throw new InternalServerErrorException(err.message);'),
      { 'filter.ts': filter },
    );
  const withClass = (setup: string) => run(`${filter}\n${setup}`);
  assert.deepEqual(
    withClass(registration).map((finding) => !!finding.contextualReason),
    [true],
  );
  assert.deepEqual(
    withClass(unregistered).map((finding) => !!finding.contextualReason),
    [false],
  );
  const mappedOnly = filter.replace('!(exception instanceof InternalServerErrorException)', 'true');
  assert.deepEqual(
    findingsOf(
      ruleId,
      preamble +
        `${mappedOnly}\n${registration}\n` +
        inCatch('await prisma.user.create({});', 'throw new InternalServerErrorException(err.message);'),
    ).map((finding) => !!finding.contextualReason),
    [false],
  );
});
