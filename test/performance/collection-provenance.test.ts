import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import type { Expression, SourceFile } from 'typescript';
import { createRuleContext, withProgram } from './helpers.js';
import { collectionProvenance, repeatProvenance } from '../../lib/performance/analysis/collection-provenance.js';
import { createPackageTypeChecker } from '../../lib/performance/analysis/package-types.js';
import type { CollectionSize } from '../../lib/performance/analysis/collection-provenance.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const prismaClient = {
  'node_modules/@prisma/client/index.d.ts': `
    export interface UserDelegate { findMany(args?: { where?: object; take?: number }): Promise<{ id: string }[]> }
    export class PrismaClient { user: UserDelegate }`,
};

// The expression passed to the marker call `probe(...)` in the main file.
function probedExpression(sourceFile: SourceFile): Expression {
  let found: Expression | undefined;
  (function visit(node: ts.Node): void {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'probe')
      found = node.arguments[0];
    ts.forEachChild(node, visit);
  })(sourceFile);
  assert.ok(found, 'probe(...) marker missing');
  return found;
}

function sizeOf(source: string, files: Record<string, string> = {}): CollectionSize {
  return withProgram(`declare function probe(value: unknown): void;\n${source}`, files, (program, sourceFile) => {
    const context = createRuleContext(program, { isPackageType: createPackageTypeChecker(program.getTypeChecker()) });
    return collectionProvenance(probedExpression(sourceFile), context).size;
  });
}

test('ORM list results and their derived collections are large', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    const prisma = new PrismaClient();
    async function run() {
      const users = await prisma.user.findMany({ where: {} });
      const ids = users.map((user) => user.id);
      probe(ids);
    }`;
  assert.equal(sizeOf(source, prismaClient), 'large');
});

test('ORM results with a small literal take are bounded, a page size is unknown', () => {
  const capped = `import { PrismaClient } from '@prisma/client';
    const prisma = new PrismaClient();
    async function run() { probe(await prisma.user.findMany({ take: 5 })); }`;
  const paged = `import { PrismaClient } from '@prisma/client';
    const prisma = new PrismaClient();
    async function run(size: number) { probe(await prisma.user.findMany({ take: size })); }`;
  assert.equal(sizeOf(capped, prismaClient), 'bounded');
  assert.equal(sizeOf(paged, prismaClient), 'unknown');
});

test('request payloads, destructured fields and their enumerations are large', () => {
  assert.equal(sizeOf(`function handler(req: any) { probe(req.body.items); }`), 'large');
  assert.equal(sizeOf(`function handler(req: any) { const { items } = req.body; probe(items); }`), 'large');
  assert.equal(sizeOf(`function handler(req: any) { probe(Object.entries(req.query)); }`), 'large');
  assert.equal(sizeOf(`async function handler(request: Request) { probe(await request.json()); }`), 'large');
});

test('file listings and parsed file contents are large', () => {
  const files = { 'node_modules/@types/node/index.d.ts': '' };
  assert.equal(sizeOf(`import { readdirSync } from 'fs'; probe(readdirSync('dir').filter(Boolean));`, files), 'large');
  assert.equal(
    sizeOf(
      `import { readFileSync } from 'fs'; const rows = readFileSync('a.csv', 'utf8').split('\\n'); probe(rows);`,
      files,
    ),
    'large',
  );
});

test('HTTP responses count only through a list property', () => {
  assert.equal(sizeOf(`async function run() { const res = await fetch('/x'); probe(await res.json()); }`), 'unknown');
  assert.equal(
    sizeOf(`async function run() { const body = await (await fetch('/x')).json(); probe(body.items); }`),
    'large',
  );
});

test('literals, enums and small slices are bounded', () => {
  assert.equal(sizeOf(`const modes = ['a', 'b'] as const; probe(modes);`), 'bounded');
  assert.equal(sizeOf(`enum Color { Red, Blue } probe(Object.values(Color));`), 'bounded');
  assert.equal(sizeOf(`function run(list: number[]) { probe(list.slice(0, 10)); }`), 'bounded');
  assert.equal(sizeOf(`function run(list: number[]) { probe(list.slice(0, 1000)); }`), 'unknown');
});

test('slices with a negative or non-literal end keep the size of the list', () => {
  assert.equal(sizeOf(`function run(req: any) { probe(req.body.rows.slice(0, -1)); }`), 'large');
  assert.equal(sizeOf(`function run(list: number[], n: number) { probe(list.slice(0, n)); }`), 'unknown');
  assert.equal(sizeOf(`function run(list: number[]) { probe(list.slice(2)); }`), 'unknown');
  assert.equal(sizeOf(`function run(list: number[]) { probe(list.slice(-3)); }`), 'bounded');
});

test('an empty array handed to a project function or aliased is not bounded', () => {
  const filled = `function collect(into: number[], from: number[]) { into.push(...from); }
    function run(rows: number[]) { const ids: number[] = []; collect(ids, rows); probe(ids); }`;
  const aliased = `function run(rows: number[]) { const ids: number[] = []; const box = { ids }; probe(ids); }`;
  const logged = `function run() { const ids = [1, 2]; JSON.stringify(ids); probe(ids); }`;
  assert.notEqual(sizeOf(filled), 'bounded');
  assert.notEqual(sizeOf(aliased), 'bounded');
  assert.equal(sizeOf(logged), 'bounded');
});

test('an element of a literal has the provenance of the element, not of the literal', () => {
  assert.equal(sizeOf(`function run(req: any) { probe([req.body.rows][0]); }`), 'large');
  assert.equal(sizeOf(`function run(req: any) { const groups = [req.body.rows]; probe(groups[0]); }`), 'large');
  assert.equal(sizeOf(`function run(rows: number[]) { probe([rows][0]); }`), 'unknown');
  assert.equal(sizeOf(`probe([['a', 'b']][0]);`), 'bounded');
});

test('flattening and Array.from lengths are bounded only by small literals', () => {
  assert.equal(sizeOf(`function run(a: number[][], b: number[][]) { probe([a, b].flat()); }`), 'unknown');
  assert.equal(sizeOf(`function run(req: any) { probe(req.body.rows.flatMap((row: any) => row.items)); }`), 'large');
  assert.equal(sizeOf(`function run(n: number) { probe(Array.from({ length: n })); }`), 'unknown');
  assert.equal(sizeOf(`probe(Array.from({ length: 3 }));`), 'bounded');
  assert.equal(sizeOf(`function run(rows: number[]) { probe([1, 2, ...rows]); }`), 'unknown');
});

test('arrays filled by pushes take the size of the loop that fills them', () => {
  const pushed = `function handler(req: any) {
      const tasks: Promise<void>[] = [];
      for (const item of req.body.items) tasks.push(Promise.resolve());
      probe(tasks);
    }`;
  const fixed = `function run() { const tasks = []; tasks.push(1); tasks.push(2); probe(tasks); }`;
  assert.equal(sizeOf(pushed), 'large');
  assert.equal(sizeOf(fixed), 'bounded');
});

test('a push inside a named function or a non-iteration callback is not bounded', () => {
  const named = `function run(items: number[], work: (x: number) => Promise<void>) {
      const tasks: Promise<void>[] = [];
      const add = (x: number) => tasks.push(work(x));
      items.forEach(add);
      probe(tasks);
    }`;
  const handler = `declare const app: { get(path: string, handler: () => void): void };
    function run(req: any) {
      const tasks: Promise<void>[] = [];
      for (const item of [1, 2]) app.get('/', () => { tasks.push(Promise.resolve()); });
      probe(tasks);
    }`;
  assert.notEqual(sizeOf(named), 'bounded');
  assert.notEqual(sizeOf(handler), 'bounded');
});

test('a same-file helper is followed one hop into its returns', () => {
  const source = `function load(req: any) { return req.body.rows; }
    function run(req: any) { const rows = load(req); probe(rows); }`;
  assert.equal(sizeOf(source), 'large');
});

test('a parameter is large when any caller passes a large collection and bounded only when all pass bounded ones', () => {
  const agreeing = `function each(rows: string[]) { probe(rows); }
    function a(req: any) { each(req.body.rows); }
    function b(req: any) { each(req.query.rows); }`;
  const disagreeing = `function each(rows: string[]) { probe(rows); }
    function a(req: any) { each(req.body.rows); }
    function b(other: string[]) { each(other); }`;
  const escaping = `function each(rows: string[]) { probe(rows); }
    function a(req: any) { each(req.body.rows); }
    const alias = each;`;
  const mixed = `function each(rows: string[]) { probe(rows); }
    function a() { each(['x']); }
    function b(other: string[]) { each(other); }`;
  assert.equal(sizeOf(agreeing), 'large');
  assert.equal(sizeOf(disagreeing), 'large');
  assert.equal(sizeOf(mixed), 'unknown');
  assert.equal(sizeOf(escaping), 'unknown');
});

test('only a function private to the program is bounded by its callers', () => {
  const local = `function each(rows: string[]) { probe(rows); } each(['a']); each(['b', 'c']);`;
  const exportedLater = `${local} export { each };`;
  const commonJs = `${local} module.exports = { each };`;
  const method = `class Store { each(rows: string[]) { probe(rows); } } new Store().each(['a']);`;
  assert.equal(sizeOf(local), 'bounded');
  assert.equal(sizeOf(exportedLater), 'unknown');
  assert.equal(sizeOf(commonJs), 'unknown');
  assert.equal(sizeOf(method), 'unknown');
});

test('callers in other files of the program decide a parameter', () => {
  const source = `export function each(rows: string[]) { probe(rows); }`;
  const boundedCallers = { 'caller.ts': `import { each } from './main.js'; each(['a', 'b']); each([]);` };
  const largeCaller = {
    'caller.ts': `import { each } from './main.js'; export function run(req: any) { each(req.body.rows); }`,
  };
  const partlyUntraced = {
    'caller.ts': `import { each } from './main.js'; each(['a']); export function run(rows: string[]) { each(rows); }`,
  };
  // An exported function may have callers outside the program, so in-program literals do not bound it.
  assert.equal(sizeOf(source, boundedCallers), 'unknown');
  assert.equal(sizeOf(source, largeCaller), 'large');
  assert.equal(sizeOf(source, partlyUntraced), 'unknown');
});

test('test files do not decide the size a production parameter receives', () => {
  const source = `export function each(rows: string[]) { probe(rows); }`;
  const onlyTests = { 'caller.test.ts': `import { each } from './main.js'; each(['a']);` };
  const testsAndProduction = {
    'caller.test.ts': `import { each } from './main.js'; each(['a']);`,
    'caller.ts': `import { each } from './main.js'; export function run(req: any) { each(req.body.rows); }`,
  };
  assert.equal(sizeOf(source, onlyTests), 'unknown');
  assert.equal(sizeOf(source, testsAndProduction), 'large');
});

test('a default export is not traced through its callers, which may import it under any name', () => {
  const source = `export default function each(rows: string[]) { probe(rows); }`;
  const caller = { 'caller.ts': `import walk from './main.js'; walk(['a']);` };
  assert.equal(sizeOf(source, caller), 'unknown');
});

test('imported helpers and constants are classified at their declaration', () => {
  const helpers = {
    'helpers.ts': `export const PERIODS = ['day', 'week'];
      export function load(req: any) { return req.body.rows; }
      export function names() { return ['a', 'b']; }`,
  };
  assert.equal(sizeOf(`import { PERIODS } from './helpers.js'; probe(PERIODS.map((p) => p));`, helpers), 'bounded');
  assert.equal(sizeOf(`import { names } from './helpers.js'; probe(names());`, helpers), 'bounded');
  assert.equal(
    sizeOf(`import { load } from './helpers.js'; function run(req: any) { probe(load(req)); }`, helpers),
    'large',
  );
});

test('callback parameters and untraced values are unknown', () => {
  assert.equal(sizeOf(`declare const lists: number[][]; lists.forEach((list) => probe(list));`), 'unknown');
  assert.equal(sizeOf(`declare function load(): number[]; probe(load());`), 'unknown');
});

test('repeatProvenance reports the loops around a node', () => {
  const source = `function handler(req: any) {
      let all: number[] = [];
      for (const row of req.body.rows) { all = [...all, row]; }
    }`;
  const size = withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) => {
    let assignment: ts.Node | undefined;
    (function visit(node: ts.Node): void {
      if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) assignment = node;
      ts.forEachChild(node, visit);
    })(sourceFile);
    assert.ok(assignment);
    return repeatProvenance(assignment, createRuleContext(program)).size;
  });
  assert.equal(size, 'large');
});

const typeorm = {
  'node_modules/typeorm/index.d.ts': `
    export declare class SelectQueryBuilder<T> { take(count?: number): this; where(condition: object): this; getMany(): Promise<T[]> }
    export declare class Repository<T> {
      find(options?: { where?: object; take?: number }): Promise<T[]>;
      findBy(where: object): Promise<T[]>;
      createQueryBuilder(alias?: string): SelectQueryBuilder<T>;
    }`,
};

test('Prisma options resolve the effective take through aliases and spreads in property order', () => {
  const prismaProbe = (body: string) =>
    sizeOf(
      `import { PrismaClient } from '@prisma/client';
      const prisma = new PrismaClient();
      async function run(req: any) { ${body} }`,
      prismaClient,
    );
  assert.equal(prismaProbe('probe(await prisma.user.findMany({ take: 5, ...req.body }));'), 'unknown');
  assert.equal(prismaProbe('probe(await prisma.user.findMany({ ...req.body, take: 5 }));'), 'bounded');
  assert.equal(prismaProbe('const options = { take: 5 }; probe(await prisma.user.findMany(options));'), 'bounded');
  assert.equal(prismaProbe('const extra = { where: {} }; probe(await prisma.user.findMany({ ...extra }));'), 'large');
});

test('TypeORM limits count only before the list call and only on methods that take them', () => {
  const typeormProbe = (body: string) =>
    sizeOf(
      `import { Repository } from 'typeorm'; async function run(repo: Repository<{ id: string }>) { ${body} }`,
      typeorm,
    );
  assert.equal(typeormProbe('probe(await repo.createQueryBuilder().take(5).getMany());'), 'bounded');
  assert.equal(typeormProbe('probe(await repo.createQueryBuilder().getMany());'), 'large');
  assert.equal(typeormProbe('probe(await repo.findBy({ limit: 1 }));'), 'large');
  assert.equal(typeormProbe('probe(await repo.find({ take: 5 }));'), 'bounded');
});

test('counting loops are bounded only when the start, comparison and direction prove a small count', () => {
  assert.equal(
    sizeOf(`function handler(req: any) {
      const ids = [];
      for (let i = req.body.ids.length - 1; i >= 0; i--) ids.push(req.body.ids[i]);
      probe(ids);
    }`),
    'large',
  );
  assert.equal(
    sizeOf(`function run(n: number) { const ids = []; for (let i = n; i >= 0; i--) ids.push(i); probe(ids); }`),
    'unknown',
  );
  assert.equal(
    sizeOf(`function run() { const ids = []; for (let i = 10; i >= 0; i--) ids.push(i); probe(ids); }`),
    'bounded',
  );
  assert.equal(
    sizeOf(`function run() { const ids = []; for (let i = 0; i < 5; i++) ids.push(i); probe(ids); }`),
    'bounded',
  );
});

test('a parameter filled or replaced before use is not bounded by its callers alone', () => {
  const filled = `function load(ids: string[], payload: string[]) { ids.push(...payload); probe(ids); }
    function handler(req: any) { load([], req.body.ids); }`;
  assert.equal(sizeOf(filled), 'large');
  assert.equal(sizeOf(filled.replace('ids.push(...payload);', 'ids = payload;')), 'large');
  assert.equal(sizeOf(filled.replace('ids.push(...payload);', '')), 'bounded');
});

test('combined sizes add up across concatenation, nested loops and self-copying accumulators', () => {
  const sixty = Array.from({ length: 60 }, (_, index) => index).join(', ');
  assert.equal(sizeOf(`const first = [${sixty}]; const second = [${sixty}]; probe(first.concat(second));`), 'unknown');
  assert.equal(sizeOf(`const first = [${sixty}]; probe(first.concat([1]));`), 'bounded');
  assert.equal(
    sizeOf(`function run() {
      const out: number[] = [];
      for (const x of [${sixty}]) for (const y of [${sixty}]) out.push(x + y);
      probe(out);
    }`),
    'unknown',
  );
  const thirty = Array.from({ length: 30 }, (_, index) => index).join(', ');
  const doubling = `function run() { let acc: number[] = []; for (const row of [${thirty}]) acc = [...acc, ...acc, row]; probe(acc); }`;
  assert.equal(sizeOf(doubling), 'unknown');
  assert.equal(sizeOf(doubling.replace(`[${thirty}]`, '[1, 2]')), 'bounded');
});

test('a local object named like a request is not request input', () => {
  assert.equal(sizeOf(`const req = { body: [1, 2] }; probe(req.body);`), 'unknown');
  assert.equal(sizeOf(`function run(req: { body: string[] }) { probe(req.body); }`), 'large');
});

test('a project helper named like a file API is not a file listing', () => {
  assert.equal(sizeOf(`function readdir() { return [1, 2]; } probe(readdir());`), 'bounded');
  assert.equal(sizeOf(`declare function readdir(): string[]; probe(readdir());`), 'large');
});
