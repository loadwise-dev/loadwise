import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyChangesToText } from '../../lib/editor/apply-fix.js';
import { applyBulkFixes } from '../../lib/shared/fix.js';
import { introducedTypeErrors } from '../../lib/shared/fix/fix-typecheck.js';
import { coalesceImportChanges } from '../../lib/shared/fix/fix-imports.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

function fixture(context: test.TestContext, files: Record<string, string>) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-fix-v2-' });
}

test('reviewing two compression fixes adds promisify once and keeps the inline type import', (context) => {
  const root = fixture(context, {
    'package.json': '{"private":true}',
    'tsconfig.json':
      '{"compilerOptions":{"target":"ES2022","module":"ESNext","moduleResolution":"Bundler","strict":true,"verbatimModuleSyntax":true}}',
    'types.d.ts': `declare module 'util' {
  export interface InspectOptions { depth?: number }
  export function format(value: unknown): string;
  export function promisify(fn: unknown): (value: string) => Promise<string>;
}
declare module 'zlib' {
  const zlib: { gzipSync(input: string): string; gzip(input: string, done: () => void): void };
  export default zlib;
}`,
    'pack.ts': `import zlib from 'zlib';
import { type InspectOptions, format } from 'util';
export async function packOne(buffer: string, options: InspectOptions) {
  format(options);
  return zlib.gzipSync(buffer);
}
export async function packTwo(buffer: string) {
  return zlib.gzipSync(buffer);
}
`,
  });
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (args: string[]) =>
    JSON.parse(
      execFileSync(process.execPath, [cli, 'fix', '--only', 'perf', ...args, '--json'], {
        cwd: root,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }),
    );
  const readSource = () => fs.readFileSync(path.join(root, 'pack.ts'), 'utf8');
  const before = readSource();
  const preview = run([]);
  assert.deepEqual(preview.applied, []);
  assert.equal(preview.pendingReview.length, 2);
  const ids = preview.pendingReview.map(({ id, ruleId, fix }: Finding) => {
    assert.equal(ruleId, 'node-sync-compression-in-async');
    assert.equal(fix?.safety, 'unsafe');
    assert.ok(id);
    return id;
  });
  assert.equal(readSource(), before);
  assert.deepEqual(run(['--apply']).applied, []);
  assert.equal(readSource(), before);
  const selected = run(['--id', ids.join(',')]);
  assert.deepEqual(selected.applied.map(({ id }: Finding) => id).sort(), ids.sort());
  assert.deepEqual(selected.pendingReview, []);
  const updated = readSource();
  assert.match(updated, /^import \{ type InspectOptions, format, promisify \} from 'util';$/m);
  assert.equal(updated.match(/promisify\(zlib\.gzip\)/g)?.length, 2);
});

test('fix convergence: multi-pass loop converges overlapping-range fixes in one transaction', (context) => {
  const root = fixture(context, {
    'multi.ts': ['const a = 1;', 'const b = 2;', 'const c = 3;', ''].join('\n'),
  });
  const file = path.join(root, 'multi.ts');
  const findings: Finding[] = [
    {
      id: 'm1',
      ruleId: 'r1',
      checker: 'perf',
      file: 'multi.ts',
      line: 1,
      message: 'expand a',
      fix: {
        changes: [
          { file, line: 1, before: 'const a = 1;\nconst b = 2;', after: 'const a = 10;\nconst x = 99;\nconst b = 2;' },
        ],
      },
    },
    {
      id: 'm2',
      ruleId: 'r2',
      checker: 'perf',
      file: 'multi.ts',
      line: 2,
      message: 'update b',
      fix: { changes: [{ file, line: 2, before: 'const b = 2;', after: 'const b = 20;' }] },
    },
  ];
  const result = applyBulkFixes(findings, root, { verifyTypes: false });
  assert.equal(result.applied.length, 2);
  assert.equal(result.refused.length, 0);
  assert.equal(
    fs.readFileSync(file, 'utf8'),
    ['const a = 10;', 'const x = 99;', 'const b = 20;', 'const c = 3;', ''].join('\n'),
  );
});

test('fix-typecheck: refuses a mock fixer introducing TS2304 while applying valid sibling fixes', (context) => {
  const root = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true } }),
    'bad.ts': 'export const value: number = 1;\n',
    'good.ts': 'export const ok: number = 1;\n',
  });
  const badFile = path.join(root, 'bad.ts');
  const goodFile = path.join(root, 'good.ts');
  const findings: Finding[] = [
    {
      id: 'bad1',
      ruleId: 'r-bad',
      checker: 'perf',
      file: 'bad.ts',
      line: 1,
      message: 'bad',
      fix: {
        changes: [
          {
            file: badFile,
            line: 1,
            before: 'export const value: number = 1;',
            after: 'export const value: number = missingIdentifier;',
          },
        ],
      },
    },
    {
      id: 'good1',
      ruleId: 'r-good',
      checker: 'perf',
      file: 'good.ts',
      line: 1,
      message: 'good',
      fix: {
        changes: [
          { file: goodFile, line: 1, before: 'export const ok: number = 1;', after: 'export const ok: number = 2;' },
        ],
      },
    },
  ];
  const result = applyBulkFixes(findings, root, { verifyTypes: true });
  assert.equal(result.applied.length, 1);
  assert.equal(result.applied[0].id, 'good1');
  assert.equal(result.refused.length, 1);
  assert.equal(result.refused[0].finding.id, 'bad1');
  assert.match(result.refused[0].reason, /TS2304/);
  assert.equal(fs.readFileSync(badFile, 'utf8'), 'export const value: number = 1;\n');
  assert.equal(fs.readFileSync(goodFile, 'utf8'), 'export const ok: number = 2;\n');
});

test('fix-typecheck: resolves per-package tsconfig.json in monorepos without a root tsconfig', (context) => {
  const root = fixture(context, {
    'packages/api/tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true },
    }),
    'packages/api/src/handler.ts': 'export const count: number = 1;\n',
  });
  const file = path.join(root, 'packages/api/src/handler.ts');
  const result = applyBulkFixes(
    [
      {
        id: 'mono1',
        ruleId: 'r-bad',
        checker: 'perf',
        file: 'packages/api/src/handler.ts',
        line: 1,
        message: 'bad',
        fix: {
          changes: [
            { file, line: 1, before: 'export const count: number = 1;', after: 'export const count: number = nope;' },
          ],
        },
      },
    ],
    root,
    { verifyTypes: true },
  );
  assert.equal(result.applied.length, 0);
  assert.equal(result.refused.length, 1);
  assert.match(result.refused[0].reason, /TS2304/);
});

test('fix convergence: explains pass-limit stop only for findings still deferred at pass 4', (context) => {
  const initial = ['const v1 = 1;', 'const v2 = 2;', 'const v3 = 3;', 'const v4 = 4;', 'const v5 = 5;', ''].join('\n');
  const root = fixture(context, { 'a.ts': initial });
  const file = path.join(root, 'a.ts');
  const fiveFindings: Finding[] = [
    {
      id: 'p1',
      ruleId: 'r-overlap',
      checker: 'perf',
      file: 'a.ts',
      line: 1,
      message: 'overlap',
      fix: {
        changes: [
          {
            file,
            line: 1,
            before: 'const v1 = 1;\nconst v2 = 2;\nconst v3 = 3;\nconst v4 = 4;\nconst v5 = 5;',
            after: 'const v1 = 10;\nconst v2 = 2;\nconst v3 = 3;\nconst v4 = 4;\nconst v5 = 5;',
          },
        ],
      },
    },
    {
      id: 'p2',
      ruleId: 'r-overlap',
      checker: 'perf',
      file: 'a.ts',
      line: 2,
      message: 'overlap',
      fix: {
        changes: [
          {
            file,
            line: 2,
            before: 'const v2 = 2;\nconst v3 = 3;\nconst v4 = 4;\nconst v5 = 5;',
            after: 'const v2 = 20;\nconst v3 = 3;\nconst v4 = 4;\nconst v5 = 5;',
          },
        ],
      },
    },
    {
      id: 'p3',
      ruleId: 'r-overlap',
      checker: 'perf',
      file: 'a.ts',
      line: 3,
      message: 'overlap',
      fix: {
        changes: [
          {
            file,
            line: 3,
            before: 'const v3 = 3;\nconst v4 = 4;\nconst v5 = 5;',
            after: 'const v3 = 30;\nconst v4 = 4;\nconst v5 = 5;',
          },
        ],
      },
    },
    {
      id: 'p4',
      ruleId: 'r-overlap',
      checker: 'perf',
      file: 'a.ts',
      line: 4,
      message: 'overlap',
      fix: {
        changes: [{ file, line: 4, before: 'const v4 = 4;\nconst v5 = 5;', after: 'const v4 = 40;\nconst v5 = 5;' }],
      },
    },
    {
      id: 'p5',
      ruleId: 'r-overlap',
      checker: 'perf',
      file: 'a.ts',
      line: 5,
      message: 'overlap',
      fix: { changes: [{ file, line: 5, before: 'const v5 = 5;', after: 'const v5 = 50;' }] },
    },
  ];

  // 5 chained overlaps exceed the 4-pass budget: 4 apply, 5th stops with pass-limit explanation.
  const five = applyBulkFixes(fiveFindings, root, { verifyTypes: false });
  assert.equal(five.applied.length, 4);
  assert.equal(five.refused.length, 1);
  assert.match(five.refused[0].reason, /4-pass fix convergence limit/);

  // 2 chained overlaps finish in 2 passes: no pass-limit explanation.
  const root2 = fixture(context, { 'b.ts': 'const v1 = 1;\nconst v2 = 2;\n' });
  const file2 = path.join(root2, 'b.ts');
  const two = applyBulkFixes(
    [
      {
        id: 'q1',
        ruleId: 'r-overlap',
        checker: 'perf',
        file: 'b.ts',
        line: 1,
        message: 'overlap',
        fix: {
          changes: [
            { file: file2, line: 1, before: 'const v1 = 1;\nconst v2 = 2;', after: 'const v1 = 10;\nconst v2 = 2;' },
          ],
        },
      },
      {
        id: 'q2',
        ruleId: 'r-overlap',
        checker: 'perf',
        file: 'b.ts',
        line: 2,
        message: 'overlap',
        fix: { changes: [{ file: file2, line: 2, before: 'const v2 = 2;', after: 'const v2 = 20;' }] },
      },
    ],
    root2,
    { verifyTypes: false },
  );
  assert.equal(two.applied.length, 2);
  assert.equal(two.refused.length, 0);
});

test('fix-typecheck: stops at nested git repo root and keeps workspace-root tsconfig for member packages', (context) => {
  const outer = fixture(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true },
      files: ['outer.d.ts'],
    }),
    'outer.d.ts': 'declare const unrelatedOuterOnly: number;\n',
    'child/package.json': '{}',
    'child/example.ts': 'export const result: number = 1;\n',
  });
  const childDir = path.join(outer, 'child');
  execFileSync('git', ['init', '-q'], { cwd: childDir });
  const childFile = path.join(childDir, 'example.ts');
  const before = 'export const result: number = 1;\n';
  const afterOuterRef = 'export const result: number = unrelatedOuterOnly;\n';
  // Configless child repo must not inherit the unrelated parent tsconfig.
  assert.equal(
    introducedTypeErrors(childDir, new Map([[childFile, before]]), new Map([[childFile, afterOuterRef]])).size,
    0,
  );
  const afterUndeclared = 'export const result: number = undeclaredInChildOnly;\n';
  assert.equal(
    introducedTypeErrors(childDir, new Map([[childFile, before]]), new Map([[childFile, afterUndeclared]])).size,
    0,
  );
  // Scanning from the outer directory must not fall back to the outer tsconfig for a file in a nested repo.
  assert.equal(
    introducedTypeErrors(outer, new Map([[childFile, before]]), new Map([[childFile, afterUndeclared]])).size,
    0,
  );
  // Once the child repo has its own tsconfig, referencing the outer ambient fails.
  fs.writeFileSync(
    path.join(childDir, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true } }),
  );
  const childRefusals = introducedTypeErrors(
    childDir,
    new Map([[childFile, before]]),
    new Map([[childFile, afterOuterRef]]),
  );
  assert.match(childRefusals.get(childFile) ?? '', /TS2304/);

  // A member package inside a workspace repo still resolves the shared workspace-root tsconfig.
  const workspace = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true } }),
    'packages/app/package.json': '{}',
    'packages/app/example.ts': before,
  });
  execFileSync('git', ['init', '-q'], { cwd: workspace });
  const memberFile = path.join(workspace, 'packages/app/example.ts');
  const memberRefusals = introducedTypeErrors(
    path.join(workspace, 'packages/app'),
    new Map([[memberFile, before]]),
    new Map([[memberFile, afterOuterRef]]),
  );
  assert.match(memberRefusals.get(memberFile) ?? '', /TS2304/);
});

test('combining import edits leaves independently edited intervening imports outside the hunk', () => {
  const file = 'sample.ts';
  const [first, middle, last] = ["import { a } from 'a';", "import { old } from 'b';", "import { c } from 'c';"];
  const source = [first, middle, last].join('\n');
  const changes = coalesceImportChanges(
    [
      { file, line: 1, before: first, after: "import { a, more } from 'a';\nimport { added } from 'c';" },
      { file, line: 2, before: middle, after: "import { next } from 'b';" },
    ],
    () => source,
  );
  assert.deepEqual(applyChangesToText(source, changes), {
    text: ["import { a, more } from 'a';", "import { next } from 'b';", "import { c, added } from 'c';"].join('\n'),
  });
});
