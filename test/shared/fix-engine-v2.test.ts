import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyChangesToText } from '../../lib/editor/apply-fix.js';
import { applyBulkFixes } from '../../lib/shared/fix.js';
import { introducedTypeErrors } from '../../lib/shared/fix/fix-typecheck.js';
import { coalesceImportChanges } from '../../lib/shared/fix/fix-imports.js';
import { importTextEdits, type ImportEdit } from '../../lib/shared/fix/import-text-edits.js';
import { applyEdits } from '../../lib/shared/fix/fix-hunks.js';
import { validFix } from '../../lib/shared/fix/site-fix-syntax.js';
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

function applyImportEdits(text: string, edits: ImportEdit[]): string {
  return applyEdits(text, importTextEdits(text, edits, 'file.ts'));
}

test('import insertions preserve CRLF across headers and between imports', () => {
  const edits = [
    { moduleSpecifier: 'one', defaultName: 'one' },
    { moduleSpecifier: 'two', defaultName: 'two' },
  ];
  const body = 'run();\r\n';
  for (const header of ['', '#!/usr/bin/env node\r\n', "'use strict';\r\n", "import other from 'other';\r\n"]) {
    assert.equal(
      applyImportEdits(header + body, edits),
      header + "import one from 'one';\r\nimport two from 'two';\r\n" + body,
    );
  }
});

test('insertions at a replacement boundary work in either order, but interior insertions conflict', () => {
  const entry = { text: 'old()', filename: 'app.ts', absolute: 'app.ts', lineStarts: [0] };
  const replacement = { start: 0, end: 3, text: 'run' };
  const insertion = { start: 0, end: 0, text: 'await ' };
  const inside = { ...insertion, start: 1, end: 1 };
  for (const edits of [
    [replacement, insertion],
    [insertion, replacement],
  ]) {
    assert.equal(validFix(entry, edits), true);
    assert.equal(applyEdits(entry.text, edits), 'await run()');
  }
  assert.equal(validFix(entry, [replacement, inside]), false);
  assert.equal(validFix(entry, [inside, replacement]), false);
});

test('fix-imports: coalesces same-module imports in 1 pass without line-1 collisions', (context) => {
  const root = fixture(context, {
    'app.ts': "import { a } from 'node:fs';\nexport const x = a;\n",
  });
  const file = path.join(root, 'app.ts');
  const findings: Finding[] = [
    {
      id: 'f1',
      ruleId: 'r1',
      checker: 'perf',
      file: 'app.ts',
      line: 1,
      message: 'add b',
      fix: {
        changes: [
          {
            file,
            line: 1,
            before: "import { a } from 'node:fs';",
            after: "import { a, b } from 'node:fs';",
          },
        ],
      },
    },
    {
      id: 'f2',
      ruleId: 'r2',
      checker: 'perf',
      file: 'app.ts',
      line: 1,
      message: 'add c',
      fix: {
        changes: [
          {
            file,
            line: 1,
            before: "import { a } from 'node:fs';",
            after: "import { a, c } from 'node:fs';",
          },
        ],
      },
    },
  ];
  const result = applyBulkFixes(findings, root, { verifyTypes: false });
  assert.equal(result.applied.length, 2);
  assert.equal(result.refused.length, 0);
  const updated = fs.readFileSync(file, 'utf8');
  assert.match(updated, /import \{ a, b, c \} from 'node:fs';/);

  const direct = applyImportEdits("import { x } from 'mod';\n", [
    { moduleSpecifier: 'mod', named: ['y', 'x'] },
    { moduleSpecifier: 'other', defaultName: 'other' },
  ]);
  assert.match(direct, /import \{ x, y \} from 'mod';/);
  assert.match(direct, /import other from 'other';/);

  // Named imports must not merge into an existing namespace import (`import * as ns, { foo }` is illegal syntax).
  const namespaceMerge = applyImportEdits("import * as ns from 'mod';\n", [{ moduleSpecifier: 'mod', named: ['foo'] }]);
  assert.doesNotMatch(namespaceMerge, /\* as ns,\s*\{/);
  assert.match(namespaceMerge, /import \* as ns from 'mod';/);
  assert.match(namespaceMerge, /import \{ foo \} from 'mod';/);
});

test('import coalescing preserves inline types and leaves incompatible declarations separate', () => {
  const source = "import { type Shape as Local, draw } from 'm';\n";
  assert.equal(
    applyImportEdits(source, [{ moduleSpecifier: 'm', named: ['paint'] }]),
    "import { type Shape as Local, draw, paint } from 'm';\n",
  );
  const attributed = `import config from './data.json' with { type: 'json' };`;
  assert.throws(
    () => applyImportEdits(attributed, [{ moduleSpecifier: './data.json', defaultName: 'other' }]),
    /import attributes/,
  );
  assert.equal(
    applyImportEdits("import one from 'm';", [{ moduleSpecifier: 'm', defaultName: 'two' }]),
    "import one from 'm';\nimport two from 'm';",
  );
  assert.equal(
    applyImportEdits('', [
      { moduleSpecifier: 'm', namespaceName: 'first' },
      { moduleSpecifier: 'm', namespaceName: 'second' },
    ]),
    "import * as first from 'm';\nimport * as second from 'm';\n",
  );
});

test('fix --apply keeps an existing inline type import when two compression fixes need promisify', (context) => {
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
      execFileSync(process.execPath, [cli, 'fix', ...args, '--json'], {
        cwd: root,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }),
    );
  const readSource = () => fs.readFileSync(path.join(root, 'pack.ts'), 'utf8');
  const before = readSource();
  assert.equal(run([]).applied.length, 2);
  assert.equal(readSource(), before);
  assert.equal(run(['--apply']).applied.length, 2);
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

test('fix-imports: preserves shebang and directive prologues and merges single-change matching imports', (context) => {
  const shebangResult = applyImportEdits("#!/usr/bin/env node\nconsole.log('hi');\n", [
    { moduleSpecifier: 'node:fs', named: ['readFileSync'] },
  ]);
  assert.equal(shebangResult, "#!/usr/bin/env node\nimport { readFileSync } from 'node:fs';\nconsole.log('hi');\n");

  const directiveResult = applyImportEdits("'use server';\nexport async function run() {}\n", [
    { moduleSpecifier: 'node:path', defaultName: 'path' },
  ]);
  assert.equal(directiveResult, "'use server';\nimport path from 'node:path';\nexport async function run() {}\n");

  const root = fixture(context, {
    'single.ts': "import { a } from 'node:fs';\nexport const v = a;\n",
  });
  const file = path.join(root, 'single.ts');
  const result = applyBulkFixes(
    [
      {
        id: 's1',
        ruleId: 'r1',
        checker: 'perf',
        file: 'single.ts',
        line: 1,
        message: 'add b',
        fix: { changes: [{ file, line: 1, before: '', after: "import { b } from 'node:fs';" }] },
      },
    ],
    root,
    { verifyTypes: false },
  );
  assert.equal(result.applied.length, 1);
  assert.equal(fs.readFileSync(file, 'utf8'), "import { a, b } from 'node:fs';\nexport const v = a;\n");

  const multiRoot = fixture(context, {
    'coalesce.ts': "'use strict';\nimport { x } from 'node:path';\nimport { a } from 'node:fs';\nexport const v = a;\n",
  });
  const multiFile = path.join(multiRoot, 'coalesce.ts');
  const coalesced = applyBulkFixes(
    [
      {
        id: 'c1',
        ruleId: 'r1',
        checker: 'perf',
        file: 'coalesce.ts',
        line: 1,
        message: 'add b',
        fix: { changes: [{ file: multiFile, line: 1, before: '', after: "import { b } from 'node:fs';" }] },
      },
      {
        id: 'c2',
        ruleId: 'r2',
        checker: 'perf',
        file: 'coalesce.ts',
        line: 2,
        message: 'rename x',
        fix: {
          changes: [
            {
              file: multiFile,
              line: 2,
              before: "import { x } from 'node:path';",
              after: "import { join } from 'node:path';",
            },
          ],
        },
      },
    ],
    multiRoot,
    { verifyTypes: false },
  );
  assert.equal(coalesced.applied.length, 2);
  assert.equal(coalesced.refused.length, 0);
  assert.equal(
    fs.readFileSync(multiFile, 'utf8'),
    "'use strict';\nimport { join } from 'node:path';\nimport { a, b } from 'node:fs';\nexport const v = a;\n",
  );

  // The first import moves to line 3 during merging and conflicts with the replacement there.
  const conflicting: Finding[] = [
    {
      id: 'cf1',
      ruleId: 'r1',
      checker: 'perf',
      file: 'coalesce.ts',
      line: 1,
      message: 'add c',
      fix: { changes: [{ file: multiFile, line: 1, before: '', after: "import { c } from 'node:fs';" }] },
    },
    {
      id: 'cf2',
      ruleId: 'r2',
      checker: 'perf',
      file: 'coalesce.ts',
      line: 3,
      message: 'replace fs',
      fix: {
        changes: [
          {
            file: multiFile,
            line: 3,
            before: "import { a, b } from 'node:fs';",
            after: "import { d } from 'node:fs';",
          },
        ],
      },
    },
    {
      id: 'cf3',
      ruleId: 'r3',
      checker: 'perf',
      file: 'coalesce.ts',
      line: 4,
      message: 'change value',
      fix: { changes: [{ file: multiFile, line: 4, before: 'export const v = a;', after: 'export const v = b;' }] },
    },
  ];
  const beforeConflict = fs.readFileSync(multiFile, 'utf8');
  assert.throws(
    () => applyBulkFixes(conflicting, multiRoot, { verifyTypes: false, requireAll: true }),
    /overlapping changes/,
  );
  assert.equal(fs.readFileSync(multiFile, 'utf8'), beforeConflict);
  const resolved = applyBulkFixes(conflicting, multiRoot, { verifyTypes: false });
  assert.deepEqual(
    resolved.applied.map(({ id }) => id),
    ['cf1', 'cf3'],
  );
  assert.deepEqual(
    resolved.refused.map(({ finding }) => finding.id),
    ['cf2'],
  );
  assert.equal(
    fs.readFileSync(multiFile, 'utf8'),
    "'use strict';\nimport { join } from 'node:path';\nimport { a, b, c } from 'node:fs';\nexport const v = b;\n",
  );

  // Appending an import after a directive without a trailing newline or before an edited statement succeeds.
  const noNewlineRoot = fixture(context, {
    'no-newline.ts': "'use strict';",
    'with-stmt.ts': "'use strict';\nconst value = 1;\n",
  });
  const noNewlineFile = path.join(noNewlineRoot, 'no-newline.ts');
  const noNewlineRes = applyBulkFixes(
    [
      {
        id: 'nn1',
        ruleId: 'r1',
        checker: 'perf',
        file: 'no-newline.ts',
        line: 1,
        message: 'add a',
        fix: { changes: [{ file: noNewlineFile, line: 1, before: '', after: "import { a } from 'node:fs';" }] },
      },
    ],
    noNewlineRoot,
    { verifyTypes: false },
  );
  assert.equal(noNewlineRes.applied.length, 1);
  assert.equal(fs.readFileSync(noNewlineFile, 'utf8'), "'use strict';\nimport { a } from 'node:fs';");

  const stmtFile = path.join(noNewlineRoot, 'with-stmt.ts');
  const stmtRes = applyBulkFixes(
    [
      {
        id: 'st1',
        ruleId: 'r1',
        checker: 'perf',
        file: 'with-stmt.ts',
        line: 1,
        message: 'add a',
        fix: { changes: [{ file: stmtFile, line: 1, before: '', after: "import { a } from 'node:fs';" }] },
      },
      {
        id: 'st2',
        ruleId: 'r2',
        checker: 'perf',
        file: 'with-stmt.ts',
        line: 2,
        message: 'update value',
        fix: { changes: [{ file: stmtFile, line: 2, before: 'const value = 1;', after: 'const value = 2;' }] },
      },
    ],
    noNewlineRoot,
    { verifyTypes: false },
  );
  assert.equal(stmtRes.applied.length, 2);
  assert.equal(fs.readFileSync(stmtFile, 'utf8'), "'use strict';\nimport { a } from 'node:fs';\nconst value = 2;\n");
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

test('a new import goes after the comment that shares a line with the last import or directive', () => {
  const edit = [{ moduleSpecifier: 'other', defaultName: 'other' }];
  assert.equal(
    applyImportEdits("import a from 'a'; // eslint-disable-line\r\nrun(a);\r\n", edit),
    "import a from 'a'; // eslint-disable-line\r\nimport other from 'other';\r\nrun(a);\r\n",
  );
  assert.equal(
    applyImportEdits("'use client'; /* keep */\nrun();\n", edit),
    "'use client'; /* keep */\nimport other from 'other';\nrun();\n",
  );
});
