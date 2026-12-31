import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { applyBulkFixes } from '../../../lib/shared/fix.js';
import { checkStagedTypes, startTypeCheckRun } from '../../../lib/shared/fix/fix-typecheck.js';
import type { Finding, FixChange } from '../../../lib/shared/types.js';
import { withReviewFirstOptIn } from '../show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

test('type-check trials of one run do not hide an earlier-file error', (context) => {
  const reader = 'export const value = 1;\n';
  const route = "import { value } from './reader.js';\nexport const result: number = value;\n";
  const root = tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "types": [], "noLib": true } }',
    'reader.ts': reader,
    'route.ts': route,
  });
  const readerPath = path.join(root, 'reader.ts');
  const history = {
    virtualFiles: new Map([[path.join(root, 'route.ts'), route]]),
    watchedFiles: new Map([[readerPath, reader]]),
    run: startTypeCheckRun(),
  };
  const trialCount = 8;
  for (let index = 0; index < trialCount; index++) {
    const value = index === trialCount - 1 ? "'mistake'" : String(index + 2);
    const error = checkStagedTypes(
      root,
      {
        updates: [{ file: readerPath, before: reader, after: `export const value = ${value};\n` }],
        refusals: new Map(),
      },
      history,
    );
    if (index === trialCount - 1) assert.match(error ?? '', /earlier staged edit \(TS2322:/);
    else assert.equal(error, undefined);
  }
});

function tempProject(context: { after(cleanup: () => void): void }, files: Readonly<Record<string, string>>): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const root = fs.mkdtempSync(path.join(base, 'loadwise-convergence-test-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  // Fixtures opt in to the rules hidden by default, so these tests still see their findings.
  for (const [name, content] of Object.entries(
    withReviewFirstOptIn({ 'package.json': '{ "private": true }\n', ...files }),
  )) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), content);
  }
  return root;
}

// A project-local `prettier` that loads the one Loadwise is developed with.
function linkLoadwisePrettier(root: string): void {
  const prettier = path.join(root, 'node_modules', 'prettier');
  const loadwisePrettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
  fs.mkdirSync(prettier, { recursive: true });
  fs.writeFileSync(path.join(prettier, 'package.json'), '{"name":"prettier","main":"index.js"}');
  fs.writeFileSync(path.join(prettier, 'index.js'), `module.exports = require(${JSON.stringify(loadwisePrettier)});`);
}

function unusedImportFix(file: string): Finding {
  return {
    id: 'u1',
    ruleId: 'unused-import',
    checker: 'maint',
    file: 'a.ts',
    line: 1,
    message: 'join is unused',
    fix: {
      changes: [
        {
          file,
          line: 1,
          before: "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';",
          after: "import { readFileSync } from 'node:fs';",
        },
      ],
    },
  };
}

for (const newline of ['\n', '\r\n']) {
  const label = newline === '\n' ? 'LF' : 'CRLF';
  test(`a line-1 fix applies to a ${label} file with a byte order mark and keeps both`, (context) => {
    const lines = [
      "import { join } from 'node:path';",
      "import { readFileSync } from 'node:fs';",
      'export const x = 1;',
      '',
    ];
    const root = tempProject(context, { 'a.ts': '\uFEFF' + lines.join(newline) });
    const file = path.join(root, 'a.ts');
    const result = applyBulkFixes([unusedImportFix(file)], root, { verifyTypes: false });
    assert.deepEqual(
      result.applied.map((finding) => finding.id),
      ['u1'],
    );
    assert.deepEqual(result.refused, []);
    assert.equal(fs.readFileSync(file, 'utf8'), '\uFEFF' + lines.slice(1).join(newline));
  });
}

test('project formatting runs only when applying the generated edits', (context) => {
  const original = 'export const state = "old";';
  const generated = 'export const state = "new";';
  const outer = tempProject(context, {
    'source/state.ts': original + '\n',
    'source/.prettierrc': '{"singleQuote":true}',
  });
  const root = path.join(outer, 'linked-project');
  fs.symlinkSync(path.join(outer, 'source'), root, 'junction');
  linkLoadwisePrettier(root);
  const file = path.join(root, 'state.ts');
  const finding = convergenceFinding('state', [{ file, line: 1, before: original, after: generated }]);
  const spawn = context.mock.method(childProcess, 'spawnSync');
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  const formatCalls = () =>
    spawn.mock.calls.filter(
      ({ arguments: [command, args] }) =>
        command === process.execPath && Array.isArray(args) && args.some((arg) => arg.endsWith('fix-presentation.js')),
    ).length;

  const preview = applyBulkFixes([finding], root, { dryRun: true, format: true, verifyTypes: false });
  assert.equal(formatCalls(), 0);
  assert.equal(preview.updates[0].after, generated + '\n');
  assert.equal(fs.readFileSync(file, 'utf8'), original + '\n');

  applyBulkFixes([finding], root, { format: true, verifyTypes: false });
  assert.equal(formatCalls(), 1);
  assert.equal(fs.readFileSync(file, 'utf8'), "export const state = 'new';\n");
});

test('checker hunks with a byte order mark keep it in the preview and the written file', (context) => {
  const original = "\uFEFFimport { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\n";
  const expected = "\uFEFFimport { readFileSync } from 'node:fs';\n";
  const root = tempProject(context, { 'a.ts': original });
  const file = path.join(root, 'a.ts');
  const finding = unusedImportFix(file);
  assert.ok(finding.fix);
  const [change] = finding.fix.changes;
  change.before = '\uFEFF' + change.before;
  change.after = '\uFEFF' + change.after;

  const preview = applyBulkFixes([finding], root, { verifyTypes: false, dryRun: true });
  assert.equal(preview.updates.length, 1);
  assert.equal(preview.updates[0].before, original);
  assert.equal(preview.updates[0].after, expected);
  assert.equal(fs.readFileSync(file, 'utf8'), original);

  const written = applyBulkFixes([finding], root, { verifyTypes: false });
  assert.equal(written.changedFiles, 1);
  assert.equal(fs.readFileSync(file, 'utf8'), expected);
});

for (const originalMark of ['', '\uFEFF']) {
  const label = originalMark ? 'marked' : 'unmarked';
  test(`a header fix with a mark only in its replacement preserves the BOM state of the ${label} file`, (context) => {
    const original = originalMark + "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\n";
    const expected = originalMark + "import { readFileSync } from 'node:fs';\n";
    const root = tempProject(context, { 'a.ts': original });
    const file = path.join(root, 'a.ts');
    const finding = unusedImportFix(file);
    assert.ok(finding.fix);
    const [change] = finding.fix.changes;
    change.after = '\uFEFF' + change.after;

    const preview = applyBulkFixes([finding], root, { verifyTypes: false, dryRun: true });
    assert.equal(preview.updates[0].after, expected);
    assert.deepEqual(fs.readFileSync(file), Buffer.from(original));

    const written = applyBulkFixes([finding], root, { verifyTypes: false });
    assert.deepEqual(written.refused, []);
    assert.deepEqual(fs.readFileSync(file), Buffer.from(expected));
  });
}

test('a marked first-line wrapper and deferred edit only write one BOM', (context) => {
  const body = 'export function run() {\n  return 1;\n}';
  const original = '\uFEFF' + body + '\n';
  const root = tempProject(context, { 'route.ts': original });
  const file = path.join(root, 'route.ts');
  const wrapper = convergenceFinding('wrapper', [
    {
      file,
      line: 1,
      before: body,
      after: '\uFEFFexport function run() {\n  try {\n    return 1;\n  } finally {}\n}',
    },
  ]);
  const inner = convergenceFinding('inner', [{ file, line: 2, before: '  return 1;', after: '  return 2;' }]);
  const result = applyBulkFixes([inner, wrapper], root, { verifyTypes: false });
  assert.deepEqual(result.refused, []);
  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['wrapper', 'inner'],
  );
  assert.deepEqual(
    fs.readFileSync(file),
    Buffer.from('\uFEFFexport function run() {\n  try {\n    return 2;\n  } finally {}\n}\n'),
  );
});

function handlerFindings(file: string): { wrapper: Finding; inner: Finding } {
  return {
    wrapper: {
      id: 'wrap',
      ruleId: 'async-route-unhandled-rejection',
      checker: 'rel',
      file: 'route.ts',
      line: 2,
      message: 'wrap in try',
      fix: {
        changes: [
          {
            file,
            line: 2,
            before: "app.get('/x', async (req, res) => {\n  await read(req.params.name);\n  res.send('ok');",
            after: [
              "app.get('/x', async (req, res, next) => {",
              '  try {',
              '    await read(req.params.name);',
              "    res.send('ok');",
              '  } catch (error) {',
              '    next(error);',
              '  }',
            ].join('\n'),
          },
        ],
      },
    },
    inner: {
      id: 'inner',
      ruleId: 'path-traversal',
      checker: 'sec',
      file: 'route.ts',
      line: 3,
      message: 'contain the path',
      fix: {
        changes: [
          {
            file,
            line: 3,
            before: '  await read(req.params.name);',
            after: '  // contained\n  await read(basename(req.params.name));',
          },
        ],
      },
    },
  };
}

const handler = [
  'declare const app: any, read: any, basename: any;',
  "app.get('/x', async (req, res) => {",
  '  await read(req.params.name);',
  "  res.send('ok');",
  '});',
  '',
].join('\n');

for (const scenario of [
  { order: 'wrapper first', newline: '\n' },
  { order: 'inner first', newline: '\n' },
  { order: 'inner first with CRLF', newline: '\r\n' },
]) {
  const { order, newline } = scenario;
  test(`an edit inside a wrapping edit applies after it in the next pass (${order})`, (context) => {
    const root = tempProject(context, { 'route.ts': handler.replaceAll('\n', newline) });
    const file = path.join(root, 'route.ts');
    const { wrapper, inner } = handlerFindings(file);
    for (const finding of [wrapper, inner]) {
      assert.ok(finding.fix);
      for (const change of finding.fix.changes) {
        change.before = change.before.replaceAll('\n', newline);
        change.after = change.after.replaceAll('\n', newline);
      }
    }
    const findings = order === 'wrapper first' ? [wrapper, inner] : [inner, wrapper];
    const result = applyBulkFixes(findings, root, { verifyTypes: false });
    assert.deepEqual(result.applied.map((finding) => finding.id).sort(), ['inner', 'wrap']);
    assert.deepEqual(result.refused, []);
    assert.equal(
      fs.readFileSync(file, 'utf8'),
      [
        'declare const app: any, read: any, basename: any;',
        "app.get('/x', async (req, res, next) => {",
        '  try {',
        '    // contained',
        '    await read(basename(req.params.name));',
        "    res.send('ok');",
        '  } catch (error) {',
        '    next(error);',
        '  }',
        '});',
        '',
      ].join(newline),
    );
  });
}

test('a deferred edit still applies when Prettier wraps a different line in the earlier hunk', (context) => {
  const root = tempProject(context, {
    'route.ts': handler,
    '.prettierrc': '{"singleQuote":true,"printWidth":70}',
  });
  linkLoadwisePrettier(root);

  const file = path.join(root, 'route.ts');
  const { wrapper, inner } = handlerFindings(file);
  assert.ok(wrapper.fix);
  const [wrapperChange] = wrapper.fix.changes;
  wrapperChange.after = wrapperChange.after.replace(
    "    res.send('ok');",
    "    res.send('a long first argument for the response', 'a long second argument for the response');",
  );

  const result = applyBulkFixes([wrapper, inner], root, { verifyTypes: false, format: true });
  const written = fs.readFileSync(file, 'utf8');
  assert.match(written, /res\.send\(\r?\n/);
  assert.deepEqual(result.refused, []);
  assert.deepEqual(
    result.applied.map((finding) => finding.id),
    ['wrap', 'inner'],
  );
  assert.match(written, /^ {4}await read\(basename\(req\.params\.name\)\);$/m);
});

test('a deferred fix stays in its rewritten handler when another handler has the same line', (context) => {
  const otherHandler = handler.slice(handler.indexOf('app.get')).replace("'/x'", "'/other'");
  const root = tempProject(context, { 'route.ts': handler + otherHandler });
  const file = path.join(root, 'route.ts');
  const { wrapper, inner } = handlerFindings(file);
  const result = applyBulkFixes([wrapper, inner], root, { verifyTypes: false });
  assert.deepEqual(result.refused, []);
  const updated = fs.readFileSync(file, 'utf8');
  assert.match(updated, /^ {4}await read\(basename\(req\.params\.name\)\);$/m);
  assert.ok(updated.endsWith(otherHandler));
});

function convergenceFinding(id: string, changes: FixChange[]): Finding {
  return {
    id,
    ruleId: id,
    checker: 'rel',
    file: changes[0].file,
    line: changes[0].line,
    message: id,
    fix: { changes },
  };
}

const typedProjectConfig = JSON.stringify({
  compilerOptions: { types: [], target: 'es2022', module: 'nodenext', strict: true },
});

for (const resultType of ['number', 'string']) {
  test(`a deferred ${resultType} assignment is checked against an earlier sibling edit`, (context) => {
    const route = [
      "import { read } from './reader.js';",
      "const existing: number = 'baseline';",
      'export function handler() {',
      '  read();',
      '}',
      '',
    ].join('\n');
    const reader = 'export declare function read(): number;';
    const updatedReader = 'export declare function read(): string;';
    const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route, 'reader.ts': reader });
    const wrapper = convergenceFinding('wrapper', [
      {
        file: 'route.ts',
        line: 4,
        before: '  read();',
        after: '  try {\n    read();\n  } finally {}',
      },
      { file: 'reader.ts', line: 1, before: reader, after: updatedReader },
    ]);
    const deferred = convergenceFinding('deferred', [
      {
        file: 'route.ts',
        line: 4,
        before: '  read();',
        after: `  const result: ${resultType} = read();\n  return result;`,
      },
    ]);

    const result = applyBulkFixes([wrapper, deferred], root, { dryRun: true });

    assert.equal(result.updates.find(({ file }) => path.basename(file) === 'reader.ts')?.after, updatedReader);
    const updatedRoute = result.updates.find(({ file }) => path.basename(file) === 'route.ts')?.after ?? '';
    assert.match(updatedRoute, /const existing: number = 'baseline';/);
    if (resultType === 'number') {
      assert.deepEqual(
        result.applied.map(({ id }) => id),
        ['wrapper'],
      );
      assert.deepEqual(
        result.refused.map(({ finding }) => finding.id),
        ['deferred'],
      );
      assert.match(result.refused[0].reason, /route\.ts: the fix would introduce a type error \(TS2322:/);
      assert.doesNotMatch(updatedRoute, /const result/);
    } else {
      assert.deepEqual(
        result.applied.map(({ id }) => id),
        ['wrapper', 'deferred'],
      );
      assert.deepEqual(result.refused, []);
      assert.match(updatedRoute, /const result: string = read\(\)/);
    }
    assert.equal(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), route);
    assert.equal(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8'), reader);
  });
}

test('a deferred edit that would break an earlier staged file is refused before writing', (context) => {
  const route = "import { read } from './reader.js';\nexport const result = read();\n";
  const reader = 'export function read() {\n  return 1;\n}\n';
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route, 'reader.ts': reader });
  const wrapper = convergenceFinding('wrapper', [
    {
      file: 'reader.ts',
      line: 2,
      before: '  return 1;',
      after: '  try {\n    return 1;\n  } finally {}',
    },
    {
      file: 'route.ts',
      line: 2,
      before: 'export const result = read();',
      after: 'export const result: number = read();',
    },
  ]);
  const deferred = convergenceFinding('deferred', [
    { file: 'reader.ts', line: 2, before: '  return 1;', after: "  return 'changed';" },
  ]);

  const result = applyBulkFixes([wrapper, deferred], root);

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['wrapper'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['deferred'],
  );
  assert.match(
    result.refused[0].reason,
    /route\.ts: these fixes would introduce a type error in an earlier staged edit \(TS2322:/,
  );
  assert.match(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), /export const result: number = read\(\)/);
  assert.match(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8'), /try \{\n    return 1;/);
});

for (const { safeFirst, localError } of [
  { safeFirst: true, localError: false },
  { safeFirst: false, localError: false },
  { safeFirst: true, localError: true },
]) {
  test(`an earlier-file type error preserves independent deferred fixes (safe first: ${safeFirst}, local error: ${localError})`, (context) => {
    const route = "import { read } from './reader.js';\nexport const result = read();\n";
    const reader = "export function read() {\n  const label = 'old';\n  return 1;\n}\n";
    const helper = "export function helper() {\n  return 'old';\n}\n";
    const root = tempProject(context, {
      'tsconfig.json': typedProjectConfig,
      'route.ts': route,
      'reader.ts': reader,
      'helper.ts': helper,
    });
    const wrapper = convergenceFinding('wrapper', [
      {
        file: 'reader.ts',
        line: 2,
        before: "  const label = 'old';\n  return 1;",
        after: "  try {\n    const label = 'old';\n    return 1;\n  } finally {}",
      },
      { file: 'helper.ts', line: 2, before: "  return 'old';", after: "  try {\n    return 'old';\n  } finally {}" },
      {
        file: 'route.ts',
        line: 2,
        before: 'export const result = read();',
        after: 'export const result: number = read();',
      },
    ]);
    const broken = convergenceFinding('broken', [
      {
        file: 'reader.ts',
        line: 3,
        before: '  return 1;',
        after: localError ? "  const local: number = 'wrong';\n  return 'changed';" : "  return 'changed';",
      },
    ]);
    const sameFile = convergenceFinding('same-file', [
      { file: 'reader.ts', line: 2, before: "  const label = 'old';", after: "  const label = 'new';" },
    ]);
    const independent = convergenceFinding('other-file', [
      { file: 'helper.ts', line: 2, before: "  return 'old';", after: "  return 'new';" },
    ]);

    const pending = safeFirst ? [sameFile, independent, broken] : [broken, sameFile, independent];
    const result = applyBulkFixes([wrapper, ...pending], root);
    assert.deepEqual(
      result.refused.map(({ finding }) => finding.id),
      ['broken'],
    );
    assert.match(result.refused[0].reason, /earlier staged edit \(TS2322:/);
    assert.deepEqual(
      result.applied.map(({ id }) => id),
      ['wrapper', 'same-file', 'other-file'],
    );
    const updatedReader = fs.readFileSync(path.join(root, 'reader.ts'), 'utf8');
    assert.match(updatedReader, /const label = 'new';/);
    assert.match(updatedReader, /return 1;/);
    assert.match(fs.readFileSync(path.join(root, 'helper.ts'), 'utf8'), /return 'new';/);
  });
}

test('an error in a file shared with an earlier pass refuses only the fix that causes it', (context) => {
  const route =
    "import { read } from './reader.js';\nexport const result = read();\nexport function label() {\n  return 'old';\n}\n";
  const reader = 'export function read() {\n  return 1;\n}\n';
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route, 'reader.ts': reader });
  const wrapper = convergenceFinding('wrapper', [
    { file: 'reader.ts', line: 2, before: '  return 1;', after: '  try {\n    return 1;\n  } finally {}' },
    { file: 'route.ts', line: 4, before: "  return 'old';", after: "  try {\n    return 'old';\n  } finally {}" },
    {
      file: 'route.ts',
      line: 2,
      before: 'export const result = read();',
      after: 'export const result: number = read();',
    },
  ]);
  const innocent = convergenceFinding('innocent', [
    { file: 'route.ts', line: 4, before: "  return 'old';", after: "  return 'new';" },
  ]);
  const broken = convergenceFinding('broken', [
    { file: 'reader.ts', line: 2, before: '  return 1;', after: "  return 'changed';" },
  ]);

  const result = applyBulkFixes([wrapper, innocent, broken], root);

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['wrapper', 'innocent'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['broken'],
  );
  assert.match(
    result.refused[0].reason,
    /route\.ts: these fixes would introduce a type error in an earlier staged edit/,
  );
  assert.match(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), /return 'new';/);
});

test('deferred fixes are type-checked together after an earlier-file error', (context) => {
  const original = "import { first, second } from './reader.js';\nexport const result = 1;\n";
  const reader =
    'export function first() {\n  return 1 as const;\n}\nexport function second() {\n  return 1 as const;\n}\n';
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': original, 'reader.ts': reader });
  const wrapper = convergenceFinding('wrapper', [
    {
      file: 'reader.ts',
      line: 2,
      before: '  return 1 as const;',
      after: '  try {\n    return 1 as const;\n  } finally {}',
    },
    {
      file: 'reader.ts',
      line: 5,
      before: '  return 1 as const;',
      after: '  try {\n    return 1 as const;\n  } finally {}',
    },
    {
      file: 'route.ts',
      line: 2,
      before: 'export const result = 1;',
      after:
        'type Result = ReturnType<typeof first> extends 2 ? ReturnType<typeof second> extends 2 ? string : number : number;\nexport const result: Result = 1;',
    },
  ]);
  const first = convergenceFinding('first', [
    { file: 'reader.ts', line: 2, before: '  return 1 as const;', after: '  return 2 as const;' },
  ]);
  const second = convergenceFinding('second', [
    { file: 'reader.ts', line: 5, before: '  return 1 as const;', after: '  return 2 as const;' },
  ]);

  const result = applyBulkFixes([wrapper, first, second], root);
  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['wrapper', 'first'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['second'],
  );
  assert.match(result.refused[0].reason, /earlier staged edit \(TS2322:/);
  assert.equal(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8').match(/return 2 as const;/g)?.length, 1);
});

test('a deferred edit cannot bring back a type error that an earlier pass removed', (context) => {
  const route = "export const old: number = 'bad';\nexport function label() {\n  return 'old';\n}\n";
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route });
  const wrapper = convergenceFinding('wrapper', [
    { file: 'route.ts', line: 1, before: "export const old: number = 'bad';", after: 'export const old: number = 1;' },
    { file: 'route.ts', line: 3, before: "  return 'old';", after: "  try {\n    return 'old';\n  } finally {}" },
  ]);
  const deferred = convergenceFinding('deferred', [
    // Not carrying the original line keeps scan order, so this edit waits for the second pass.
    { file: 'route.ts', line: 3, before: "  return 'old';", after: "  const fresh: number = 'new';\n  return 'new';" },
  ]);

  const result = applyBulkFixes([wrapper, deferred], root);

  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['deferred'],
  );
  assert.match(result.refused[0].reason, /TS2322:/);
  assert.doesNotMatch(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), /fresh/);
});

test('an overlapping edit that no longer matches is not applied while other fixes still are', (context) => {
  const root = tempProject(context, {
    'route.ts': handler,
    'a.ts': "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\n",
  });
  const file = path.join(root, 'route.ts');
  const { wrapper } = handlerFindings(file);
  const rewrite: Finding = {
    id: 'rewrite',
    ruleId: 'r-rewrite',
    checker: 'perf',
    file: 'route.ts',
    line: 3,
    message: 'rewrite the read',
    fix: {
      changes: [{ file, line: 3, before: '  await read(req.params.name);', after: '  void read(req.params.name);' }],
    },
  };
  const tight: Finding = {
    id: 'tight',
    ruleId: 'r-tight',
    checker: 'perf',
    file: 'route.ts',
    line: 3,
    message: 'partially overlaps the wrapper',
    fix: {
      changes: [
        {
          file,
          line: 3,
          before: "  await read(req.params.name);\n  res.send('ok');\n});",
          after: "  await read(req.params.name);\n  res.send('done');\n});",
        },
      ],
    },
  };
  const result = applyBulkFixes([wrapper, tight, rewrite, unusedImportFix(path.join(root, 'a.ts'))], root, {
    verifyTypes: false,
  });
  assert.deepEqual(result.applied.map((finding) => finding.id).sort(), ['rewrite', 'u1', 'wrap']);
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['tight'],
  );
  assert.match(result.refused[0].reason, /^#wrap changes .*route\.ts:3 in this run; run the fix again after it$/);
  const updated = fs.readFileSync(file, 'utf8');
  assert.match(updated, /^ {4}void read\(req\.params\.name\);$/m);
  assert.doesNotMatch(updated, /done/);
  assert.equal(fs.readFileSync(path.join(root, 'a.ts'), 'utf8'), "import { readFileSync } from 'node:fs';\n");
});

test('fix --all applies a path-traversal fix inside an async Express handler it also wraps', (context) => {
  const root = tempProject(context, {
    'package.json': JSON.stringify({ name: 'probe', private: true, type: 'module', dependencies: { express: '4' } }),
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'es2022', module: 'nodenext', moduleResolution: 'nodenext', noEmit: true },
      include: ['src'],
    }),
    'node_modules/express/package.json': JSON.stringify({ name: 'express', version: '0.0.0', types: 'index.d.ts' }),
    // Express contextually types the callback, including the next parameter added by the fix.
    'node_modules/express/index.d.ts': [
      'interface Request { params: { name: string } }',
      'interface Response { send(text: string): void }',
      'type Handler = (req: Request, res: Response, next: (error: unknown) => void) => void;',
      'declare function express(): { get(path: string, handler: Handler): void };',
      'export = express;',
    ].join('\n'),
    'src/promises.ts': [
      "import { readFile } from 'node:fs/promises';",
      "import path from 'node:path';",
      "import express from 'express';",
      'const app = express();',
      "app.get('/x', async (req, res) => {",
      "  await readFile(path.resolve('/data', req.params.name));",
      "  res.send('ok');",
      '});',
      '',
    ].join('\n'),
    'src/other.ts':
      "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\nexport const x = readFileSync;\n",
  });
  const fix = (): ReturnType<typeof spawnSync> =>
    spawnSync(process.execPath, [bin, 'fix', '--all', '--json', '--no-format'], {
      cwd: root,
      encoding: 'utf8',
      timeout: 120_000,
      env: { ...process.env, NO_COLOR: '1' },
    });
  const first = fix();
  assert.equal(first.status, 0, String(first.stderr));
  const report = JSON.parse(String(first.stdout));
  const applied = new Set(report.applied.map((finding: Finding) => finding.ruleId));
  for (const ruleId of ['async-route-unhandled-rejection', 'path-traversal', 'unused-import'])
    assert.ok(applied.has(ruleId), ruleId);
  assert.deepEqual(report.notApplied, []);
  const handlerText = fs.readFileSync(path.join(root, 'src/promises.ts'), 'utf8');
  assert.match(handlerText, /^ {2}try \{$/m);
  assert.ok(
    handlerText.includes(
      "    await readFile(path.resolve('/data', path.basename(req.params.name).replace(/^\\.{0,2}$/, () => { throw new Error('Invalid path segment'); })));",
    ),
  );
  assert.doesNotMatch(fs.readFileSync(path.join(root, 'src/other.ts'), 'utf8'), /join/);

  const second = fix();
  assert.equal(second.status, 0, String(second.stderr));
  const rerun = JSON.parse(String(second.stdout));
  assert.equal(rerun.changedFiles, 0);
  assert.equal(fs.readFileSync(path.join(root, 'src/promises.ts'), 'utf8'), handlerText);
});

test('syntax-refused deferred fixes do not use up the passes a valid fix needs', (context) => {
  const original = 'export const value = 1;\n';
  const root = tempProject(context, { 'route.ts': original });
  const rewrite = (id: string, after: string) =>
    convergenceFinding(id, [{ file: 'route.ts', line: 1, before: 'export const value = 1;', after }]);
  const invalid = ['first', 'second', 'third', 'fourth'].map((id) => rewrite(id, `export const ${id} = (;`));
  const valid = rewrite('valid', 'export const value = 2;');

  assert.throws(
    () => applyBulkFixes([...invalid, valid], root, { verifyTypes: false, requireAll: true }),
    /Selected fixes could not all be applied/,
  );
  assert.equal(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), original);
  const result = applyBulkFixes([...invalid, valid], root, { verifyTypes: false });

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['valid'],
  );
  assert.equal(result.refused.length, invalid.length);
  for (const { reason } of result.refused) assert.match(reason, /would introduce a syntax error/);
  assert.equal(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), 'export const value = 2;\n');
});

test('a fix that breaks the syntax of a file refuses only itself, not the other fixes in that file', (context) => {
  const original = 'export const first = 1;\nexport const second = 2;\nexport const third = 3;\n';
  const root = tempProject(context, { 'values.ts': original });
  const changeLine = (line: number, before: string, after: string): FixChange => ({
    file: 'values.ts',
    line,
    before,
    after,
  });
  const findings = [
    convergenceFinding('1', [changeLine(1, 'export const first = 1;', 'export const first = 10;')]),
    convergenceFinding('2', [changeLine(2, 'export const second = 2;', 'export const second = (2;')]),
    convergenceFinding('3', [changeLine(3, 'export const third = 3;', 'export const third = 30;')]),
  ];
  const result = applyBulkFixes(findings, root, { verifyTypes: false });
  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['1', '3'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['2'],
  );
  assert.match(result.refused[0].reason, /syntax error/);
  assert.equal(
    fs.readFileSync(path.join(root, 'values.ts'), 'utf8'),
    'export const first = 10;\nexport const second = 2;\nexport const third = 30;\n',
  );
});

test('binding refusals keep independent fixes and reject a touched multi-file finding as a whole', (context) => {
  const conflicted = 'export function example() {\n  first();\n  second();\n  third();\n}\n';
  const original = 'export const value = 1;\n';
  const root = tempProject(context, { 'conflicted.ts': conflicted, 'paired.ts': original, 'independent.ts': original });
  const changeValue = (file: string) => ({
    file,
    line: 1,
    before: 'export const value = 1;',
    after: 'export const value = 2;',
  });
  const findings = [
    convergenceFinding('paired', [
      { file: 'conflicted.ts', line: 2, before: '  first();', after: '  function lookup() {}\n  first();' },
      changeValue('paired.ts'),
    ]),
    convergenceFinding('other-conflict', [
      { file: 'conflicted.ts', line: 3, before: '  second();', after: '  function lookup() {}\n  second();' },
    ]),
    convergenceFinding('same-file', [{ file: 'conflicted.ts', line: 4, before: '  third();', after: '  fourth();' }]),
    convergenceFinding('independent', [changeValue('independent.ts')]),
  ];
  const read = (file: string) => fs.readFileSync(path.join(root, file), 'utf8');
  const preview = applyBulkFixes(findings, root, { dryRun: true, verifyTypes: false });
  assert.deepEqual(
    preview.updates.map(({ file }) => path.basename(file)),
    ['independent.ts'],
  );
  assert.deepEqual(
    preview.refused.map(({ finding }) => finding.id),
    ['paired', 'other-conflict', 'same-file'],
  );
  assert.ok(preview.refused.every(({ reason }) => /duplicate implementation/.test(reason)));
  assert.equal(read('independent.ts'), original);
  assert.throws(
    () => applyBulkFixes(findings, root, { requireAll: true, verifyTypes: false }),
    /Selected fixes could not all be applied/,
  );
  assert.equal(read('independent.ts'), original);
  assert.equal(read('conflicted.ts'), conflicted);
  assert.equal(read('paired.ts'), original);
  const applied = applyBulkFixes(findings, root, { verifyTypes: false });
  assert.deepEqual(
    applied.applied.map(({ id }) => id),
    ['independent'],
  );
  assert.equal(read('independent.ts'), 'export const value = 2;\n');
  assert.equal(read('conflicted.ts'), conflicted);
  assert.equal(read('paired.ts'), original);
});

test('a type error seen in the rejected batch is still checked while that batch is split', (context) => {
  const route = "import { readC } from './reader.js';\nexport const result = readC();\n";
  const reader = 'export function readA() {\n  return 1;\n}\nexport function readC() {\n  return 1;\n}\n';
  const helper = "export function helper() {\n  return 'old';\n}\n";
  const consumer =
    "import { readA } from './reader.js';\nexport const fromA: number = readA();\nexport const label = 'old';\n";
  const root = tempProject(context, {
    'tsconfig.json': typedProjectConfig,
    'route.ts': route,
    'reader.ts': reader,
    'helper.ts': helper,
    'consumer.ts': consumer,
  });
  const wrap = (file: string, line: number, statement: string) => ({
    file,
    line,
    before: statement,
    after: `  try {
  ${statement}
  } finally {}`,
  });
  const wrapper = convergenceFinding('wrapper', [
    wrap('reader.ts', 2, '  return 1;'),
    wrap('reader.ts', 5, '  return 1;'),
    wrap('helper.ts', 2, "  return 'old';"),
    {
      file: 'route.ts',
      line: 2,
      before: 'export const result = readC();',
      after: 'export const result: number = readC();',
    },
  ]);
  const breaksConsumer = convergenceFinding('breaks-consumer', [
    { file: 'reader.ts', line: 2, before: '  return 1;', after: "  return 'changed';" },
  ]);
  const independent = convergenceFinding('independent', [
    { file: 'helper.ts', line: 2, before: "  return 'old';", after: "  return 'new';" },
    { file: 'consumer.ts', line: 3, before: "export const label = 'old';", after: "export const label = 'new';" },
  ]);
  const breaksRoute = convergenceFinding('breaks-route', [
    { file: 'reader.ts', line: 5, before: '  return 1;', after: "  return 'changed';" },
  ]);

  const result = applyBulkFixes([wrapper, breaksConsumer, independent, breaksRoute], root);

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['wrapper', 'independent'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['breaks-consumer', 'breaks-route'],
  );
  assert.match(result.refused[0].reason, /consumer[.]ts: the fix would introduce a type error [(]TS2322:/);
  assert.doesNotMatch(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8'), /changed/);
});

const labelImport = "import { label } from './names.js';";
const threeFunctions =
  "export function first() {\n  return 'a';\n}\nexport function second() {\n  return 'b';\n}\nexport function third() {\n  return 'c';\n}\n";

// Fix changes that add an import carry the import already on the first line.
function addImport(statement: string): FixChange {
  return { file: 'values.ts', line: 1, before: labelImport, after: `${labelImport}\n${statement}` };
}

test('a type-refused fix leaves the other fixes and their imports in its file applied', (context) => {
  const original = `${labelImport}\n${threeFunctions}`;
  const root = tempProject(context, {
    'tsconfig.json': typedProjectConfig,
    'names.ts': "export const label = 'label';\nexport const one = 'one';\nexport const two = 'two';\n",
    'values.ts': original,
  });
  const findings = [
    convergenceFinding('first', [
      { file: 'values.ts', line: 3, before: "  return 'a';", after: '  return one;' },
      addImport("import { one } from './names.js';"),
    ]),
    convergenceFinding('missing-module', [
      { file: 'values.ts', line: 6, before: "  return 'b';", after: '  return absent;' },
      addImport("import { absent } from 'absent-package';"),
    ]),
    convergenceFinding('third', [
      { file: 'values.ts', line: 9, before: "  return 'c';", after: '  return one + two;' },
      addImport("import { one, two } from './names.js';"),
    ]),
  ];
  const text = () => fs.readFileSync(path.join(root, 'values.ts'), 'utf8');

  assert.throws(() => applyBulkFixes(findings, root, { requireAll: true }), /#missing-module: .*absent-package/);
  assert.equal(text(), original);
  const result = applyBulkFixes(findings, root);

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['first', 'third'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['missing-module'],
  );
  assert.match(result.refused[0].reason, /values\.ts: the fix would introduce a type error \(TS2307: .*absent-package/);
  assert.match(text(), /import \{ label, one, two \} from '.\/names.js';/);
  assert.equal(text().match(/import /g)?.length, 1);
  assert.match(text(), /return one;[^]*return 'b';[^]*return one \+ two;/);
});

test('each type-refused fix in a file is reported with its own error', (context) => {
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'values.ts': threeFunctions });
  const changeReturn = (id: string, line: number, before: string, after: string) =>
    convergenceFinding(id, [{ file: 'values.ts', line, before: `  return ${before};`, after: `  return ${after};` }]);
  const result = applyBulkFixes(
    [
      changeReturn('unknown-alpha', 2, "'a'", 'alpha'),
      changeReturn('valid', 5, "'b'", "'changed'"),
      changeReturn('unknown-gamma', 8, "'c'", 'gamma'),
    ],
    root,
  );

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['valid'],
  );
  const reasons = new Map(result.refused.map(({ finding, reason }) => [finding.id, reason]));
  assert.deepEqual([...reasons.keys()].sort(), ['unknown-alpha', 'unknown-gamma']);
  assert.match(reasons.get('unknown-alpha') ?? '', /Cannot find name 'alpha'/);
  assert.match(reasons.get('unknown-gamma') ?? '', /Cannot find name 'gamma'/);
});

test('a type error caused from another file refuses the fix that causes it', (context) => {
  const route =
    "import { read } from './reader.js';\nexport const result: number = read();\nexport const label = 'old';\n";
  const reader = 'export function read() {\n  return 1;\n}\n';
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route, 'reader.ts': reader });
  const result = applyBulkFixes(
    [
      convergenceFinding('label', [
        { file: 'route.ts', line: 3, before: "export const label = 'old';", after: "export const label = 'new';" },
      ]),
      convergenceFinding('breaks-route', [
        { file: 'reader.ts', line: 2, before: '  return 1;', after: "  return 'changed';" },
      ]),
    ],
    root,
  );

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['label'],
  );
  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    ['breaks-route'],
  );
  assert.match(result.refused[0].reason, /route\.ts: .*TS2322:/);
  assert.equal(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8'), reader);
});

test('a fix is not refused for the error that a refused fix of another file causes in it', (context) => {
  const route =
    "import { read } from './reader.js';\nexport const result: number = read();\nexport const label = 'old';\nexport const title = 'old';\n";
  const reader = 'export function read() {\n  return 1;\n}\nexport function other() {\n  return 2;\n}\n';
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'route.ts': route, 'reader.ts': reader });
  const result = applyBulkFixes(
    [
      convergenceFinding('label', [
        { file: 'route.ts', line: 3, before: "export const label = 'old';", after: "export const label = 'new';" },
      ]),
      convergenceFinding('title', [
        { file: 'route.ts', line: 4, before: "export const title = 'old';", after: "export const title = 'new';" },
      ]),
      convergenceFinding('breaks-route', [
        { file: 'reader.ts', line: 2, before: '  return 1;', after: "  return 'changed';" },
      ]),
      convergenceFinding('breaks-reader', [
        { file: 'reader.ts', line: 5, before: '  return 2;', after: '  return missing;' },
      ]),
    ],
    root,
  );

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['label', 'title'],
  );
  const reasons = new Map(result.refused.map(({ finding, reason }) => [finding.id, reason]));
  assert.deepEqual([...reasons.keys()].sort(), ['breaks-reader', 'breaks-route']);
  assert.match(reasons.get('breaks-route') ?? '', /route\.ts: .*TS2322:/);
  assert.match(reasons.get('breaks-reader') ?? '', /Cannot find name 'missing'/);
  assert.equal(fs.readFileSync(path.join(root, 'reader.ts'), 'utf8'), reader);
  assert.match(fs.readFileSync(path.join(root, 'route.ts'), 'utf8'), /label = 'new'[^]*title = 'new'/);
});

test('a stale import refuses its entire finding and retries unrelated files', (context) => {
  const original = "import { current } from './names.js';\n";
  const root = tempProject(context, { 'values.ts': original, 'paired.txt': 'one', 'other.txt': 'two' });
  const result = applyBulkFixes(
    [
      convergenceFinding('stale', [
        {
          file: 'values.ts',
          line: 1,
          before: "import { old } from './names.js';",
          after: "import { old, extra } from './names.js';",
        },
        { file: 'paired.txt', line: 1, before: 'one', after: 'changed' },
      ]),
      convergenceFinding('valid', [{ file: 'other.txt', line: 1, before: 'two', after: 'changed' }]),
    ],
    root,
    { verifyTypes: false },
  );
  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['valid'],
  );
  assert.equal(fs.readFileSync(path.join(root, 'values.ts'), 'utf8'), original);
  assert.match(result.refused[0].reason, /imports changed since the scan/);
  assert.equal(fs.readFileSync(path.join(root, 'paired.txt'), 'utf8'), 'one');
  assert.equal(fs.readFileSync(path.join(root, 'other.txt'), 'utf8'), 'changed');
});

test('a fix that cannot be staged without the others does not stop a type-error split', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': typedProjectConfig,
    'names.ts': "export const one = 'one';\nexport const two = 'two';\n",
    'values.ts': threeFunctions,
  });
  // Merged insertions add the missing module and fail the type check. Alone they need a blank first line.
  const staleImport = (name: string): FixChange => ({
    file: 'values.ts',
    line: 1,
    before: '',
    after: `import { gone } from './gone.js';\nimport { ${name} } from './names.js';`,
  });
  const result = applyBulkFixes(
    [
      convergenceFinding('first-import', [staleImport('one')]),
      convergenceFinding('valid', [
        { file: 'values.ts', line: 5, before: "  return 'b';", after: "  return 'changed';" },
      ]),
      convergenceFinding('second-import', [staleImport('two')]),
    ],
    root,
  );

  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['valid'],
  );
  assert.equal(fs.readFileSync(path.join(root, 'values.ts'), 'utf8'), threeFunctions.replace("'b'", "'changed'"));
});

test('splitting type errors keeps CRLF and earlier errors, and a preview shows what is written', (context) => {
  const original = `const earlier: number = 'baseline';\n${threeFunctions}`.replaceAll('\n', '\r\n');
  const root = tempProject(context, { 'tsconfig.json': typedProjectConfig, 'values.ts': original });
  const findings = [
    convergenceFinding('valid', [{ file: 'values.ts', line: 3, before: "  return 'a';", after: "  return 'new';" }]),
    convergenceFinding('unknown', [{ file: 'values.ts', line: 6, before: "  return 'b';", after: '  return beta;' }]),
    convergenceFinding('overlaps', [{ file: 'values.ts', line: 6, before: "  return 'b';", after: "  return 'd';" }]),
  ];
  const text = () => fs.readFileSync(path.join(root, 'values.ts'), 'utf8');

  const preview = applyBulkFixes(findings, root, { dryRun: true });
  assert.equal(text(), original);
  const result = applyBulkFixes(findings, root);

  assert.deepEqual(
    result.refused.map(({ finding }) => finding.id),
    preview.refused.map(({ finding }) => finding.id),
  );
  assert.equal(preview.updates[0].after, text());
  assert.equal(text(), original.replace("'a'", "'new'").replace("'b'", "'d'"));
  assert.deepEqual(
    result.applied.map(({ id }) => id),
    ['valid', 'overlaps'],
  );
});

test('formatting that would introduce a type error is not written', (context) => {
  const original = [
    'declare function takesNumber(value: number): void;',
    'export function run() {',
    '  // @ts-expect-error',
    "  takesNumber('old');",
    '}',
    '',
  ].join('\n');
  const root = tempProject(context, {
    'tsconfig.json': typedProjectConfig,
    'route.ts': original,
    '.prettierrc': '{"singleQuote":true,"printWidth":70}',
  });
  linkLoadwisePrettier(root);
  const replacement = "  takesNumber('a string literal long enough to push the argument past the print width');";
  const finding = convergenceFinding('long-argument', [
    { file: 'route.ts', line: 4, before: "  takesNumber('old');", after: replacement },
  ]);

  const result = applyBulkFixes([finding], root, { format: true });

  assert.deepEqual(result.refused, []);
  assert.equal(
    fs.readFileSync(path.join(root, 'route.ts'), 'utf8'),
    original.replace("  takesNumber('old');", replacement),
  );
});

test('a file without a byte order mark does not gain one', (context) => {
  const root = tempProject(context, {
    'a.ts': "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\n",
  });
  const file = path.join(root, 'a.ts');
  applyBulkFixes([unusedImportFix(file)], root, { verifyTypes: false });
  assert.equal(fs.readFileSync(file, 'utf8'), "import { readFileSync } from 'node:fs';\n");
});
