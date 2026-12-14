import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  appliedChanges,
  checkFindings,
  findingBaseline,
  findingChanges,
  fixEachChecker,
  incompleteCheckers,
  main,
  requireCompleteChecks,
  sweepExitCode,
} from '../../scripts/fix-sweep.js';
import type { RepoSweep } from '../../scripts/fix-sweep.js';
import { nearestConfig, newTypeErrors, originalLine, parseHunks, rulesForLine } from '../../scripts/fix-sweep-types.js';
import { createTempDirectory, removeTempDirectory } from './temp-project.js';

const emptySweep: RepoSweep = {
  repo: 'demo',
  incomplete: [],
  applied: {},
  pendingReview: {},
  manual: 0,
  skippedFixes: [],
  newTypeErrors: [],
  newFindings: [],
  persistingFindings: [],
  notes: [],
  ms: 0,
};

function writeFiles(root: string, files: Record<string, string>) {
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
}

test('checkFindings reads every checker section, skips underscore metadata keys and tags each finding', () => {
  const findings = checkFindings({
    performance: { findings: [{ ruleId: 'a', file: 'x.ts', line: 1 }] },
    security: { findings: [] },
    _meta: { findings: [{ ruleId: 'not-a-checker' }] },
  });
  assert.deepEqual(findings, [{ ruleId: 'a', file: 'x.ts', line: 1, checker: 'perf' }]);
});

test('findingChanges lists a finding a fix added, not one a fix comment pushed down', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.ts': 'const value = 1;\nconsole.log(value);\n' });
  const baseline = findingBaseline([{ checker: 'perf', ruleId: 'r', file: 'a.ts', line: 2 }], root);
  writeFiles(root, { 'a.ts': '// Loadwise note\nconst value = 1;\nconsole.log(value);\nconsole.log(1);\n' });
  const moved = { checker: 'perf', ruleId: 'r', file: 'a.ts', line: 3 };
  const added = { checker: 'perf', ruleId: 'r', file: 'a.ts', line: 4 };
  assert.deepEqual(findingChanges(baseline, [moved, added], [], root), {
    introduced: [{ rule: 'perf/r', file: 'a.ts', line: 4 }],
    persisting: [],
  });
});

test('findingChanges does not list a finding whose line another rule rewrote', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.ts': 'load(readFileSync(name));\n' });
  const baseline = findingBaseline([{ checker: 'sec', ruleId: 'path', file: 'a.ts', line: 1 }], root);
  writeFiles(root, { 'a.ts': '// Loadwise sync-fs\nload(await readFile(name));\n' });
  const rewritten = { checker: 'sec', ruleId: 'path', file: 'a.ts', line: 2 };
  const fixedByOtherRule = { checker: 'perf', ruleId: 'sync-fs', file: 'a.ts', line: 1 };
  assert.deepEqual(findingChanges(baseline, [rewritten], [fixedByOtherRule], root), { introduced: [], persisting: [] });
});

test('findingChanges reports a fix that leaves its own finding as persisting, not new', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.ts': 'res.redirect(to);\n' });
  const finding = { checker: 'sec', ruleId: 'open-redirect', file: 'a.ts', line: 1 };
  const baseline = findingBaseline([finding], root);
  writeFiles(root, { 'a.ts': '// Loadwise open-redirect\nres.redirect(safe(to));\n' });
  assert.deepEqual(findingChanges(baseline, [{ ...finding, line: 2 }], [finding], root), {
    introduced: [],
    persisting: [{ rule: 'sec/open-redirect', file: 'a.ts', line: 2 }],
  });
});

test('findingChanges reports a fixed rule that left more findings than its baseline as new', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.ts': 'res.redirect(to);\n' });
  const finding = { checker: 'sec', ruleId: 'open-redirect', file: 'a.ts', line: 1 };
  const baseline = findingBaseline([finding], root);
  writeFiles(root, { 'a.ts': 'res.redirect(safe(to));\nres.redirect(other);\n' });
  const after = [
    { ...finding, line: 1 },
    { ...finding, line: 2 },
  ];
  const changes = findingChanges(baseline, after, [finding], root);
  assert.equal(changes.introduced.length, 1);
  assert.equal(changes.persisting.length, 1);
  assert.equal(sweepExitCode([{ ...emptySweep, newFindings: changes.introduced }]), 1);
});

test('incompleteCheckers names a crashed checker, an incomplete coverage entry and a failed exit', () => {
  const crashed = { performance: null, security: { findings: [] }, accessibility: null };
  assert.deepEqual(incompleteCheckers(crashed, 0), ['performance', 'accessibility']);
  assert.deepEqual(incompleteCheckers({ ...crashed, _coverage: { accessibility: { status: 'not-applicable' } } }, 1), [
    'performance',
  ]);
  assert.deepEqual(
    incompleteCheckers({ security: { findings: [] }, _coverage: { security: { status: 'incomplete' } } }, 2),
    ['security', 'exit 2'],
  );
  assert.deepEqual(incompleteCheckers({ security: { findings: [] } }, 1), []);
});

test('requireCompleteChecks fails the repo when either run is incomplete, naming the run and checker', () => {
  const complete = { report: { security: { findings: [] } }, status: 0 };
  assert.doesNotThrow(() => requireCompleteChecks({ before: complete, after: complete }));
  assert.throws(
    () => requireCompleteChecks({ before: complete, after: { report: { security: null }, status: 0 } }),
    /incomplete check \(after: security\)/,
  );
});

test('parseHunks reads unified diff headers, including the single-line short form', () => {
  assert.deepEqual(parseHunks('@@ -3 +3,2 @@\n-a\n+b\n+c\n@@ -10,0 +11 @@\n+d\n'), [
    { oldStart: 3, oldCount: 1, newStart: 3, newCount: 2 },
    { oldStart: 10, oldCount: 0, newStart: 11, newCount: 1 },
  ]);
});

test('rulesForLine names the rules whose change the hunk covers, and none for an unchanged line', () => {
  const hunks = [{ oldStart: 4, oldCount: 1, newStart: 4, newCount: 3 }];
  const changes = [
    { rule: 'performance/a', file: 'f', line: 4, lineCount: 1 },
    { rule: 'reliability/b', file: 'f', line: 9, lineCount: 1 },
  ];
  assert.deepEqual(rulesForLine(5, hunks, changes), ['performance/a']);
  assert.equal(rulesForLine(8, hunks, changes), undefined);
});

test('newTypeErrors reports an error a fix added, with its line and rule, and ignores existing ones', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-copy-');
  const originals = createTempDirectory('loadwise-fix-sweep-original-');
  context.after(() => {
    removeTempDirectory(root);
    removeTempDirectory(originals);
  });
  const tsconfig = JSON.stringify({ compilerOptions: { strict: true, noEmit: true, types: [] }, include: ['src'] });
  const original =
    'const broken: number = "already";\nexport function total(values: number[]) {\n  return values.length;\n}\n';
  writeFiles(originals, { 'tsconfig.json': tsconfig, 'src/a.ts': original });
  writeFiles(root, {
    'tsconfig.json': tsconfig,
    'src/a.ts': original.replace('return values.length;', 'return values.size;'),
  });
  const fixed = path.join(root, 'src', 'a.ts');
  const result = newTypeErrors(root, [{ rule: 'performance/demo', file: fixed, line: 3, lineCount: 1 }], (file) =>
    path.join(originals, path.relative(root, file)),
  );
  assert.deepEqual(result.notes, []);
  assert.equal(result.newErrors.length, 1);
  const [error] = result.newErrors;
  assert.equal(error.file, 'src/a.ts');
  assert.equal(error.line, 3);
  assert.equal(error.code, 2339);
  assert.deepEqual(error.rules, ['performance/demo']);
  assert.equal(error.inChangedLine, true);
});

test('newTypeErrors attributes an error in a file a fix created to that fix, not an empty rule list', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-created-');
  context.after(() => removeTempDirectory(root));
  const tsconfig = JSON.stringify({ compilerOptions: { strict: true, noEmit: true, types: [] }, include: ['src'] });
  writeFiles(root, {
    'tsconfig.json': tsconfig,
    'src/created.ts': 'export const ok = 1;\nexport const broken: number = "created";\n',
  });
  const created = path.join(root, 'src', 'created.ts');
  const result = newTypeErrors(root, [{ rule: 'perf/demo', file: created, line: 1, lineCount: 0 }], () => undefined);
  assert.equal(result.newErrors.length, 1);
  const [error] = result.newErrors;
  assert.equal(error.file, 'src/created.ts');
  assert.equal(error.line, 2);
  assert.deepEqual(error.rules, ['perf/demo']);
  assert.equal(error.inChangedLine, false);
});

test('the sweep accepts double-dot filename prefixes but excludes the parent directory', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-dots-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['..config.ts'] }),
    '..config.ts': 'export const broken: number = "created";\n',
  });
  const file = path.join(root, '..config.ts');
  const result = newTypeErrors(root, [{ rule: 'perf/demo', file, line: 1, lineCount: 0 }], () => undefined);
  assert.deepEqual(
    result.newErrors.map((error) => error.file),
    ['..config.ts'],
  );
  assert.equal(nearestConfig(file, path.join(root, 'nested')), undefined);
});

test('newTypeErrors ignores imports the uninstalled copy cannot resolve but reports a missing relative module', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-copy-');
  const originals = createTempDirectory('loadwise-fix-sweep-original-');
  context.after(() => {
    removeTempDirectory(root);
    removeTempDirectory(originals);
  });
  const tsconfig = JSON.stringify({ compilerOptions: { strict: true, noEmit: true, types: [] }, include: ['src'] });
  writeFiles(originals, { 'tsconfig.json': tsconfig, 'src/a.ts': 'export const one = 1;\n' });
  writeFiles(root, {
    'tsconfig.json': tsconfig,
    'src/a.ts': [
      "import { readFile } from 'node:fs/promises';",
      "import logger from '@scope/logger';",
      "import { missing } from './missing.js';",
      'export const one = [readFile, logger, missing].length;',
      '',
    ].join('\n'),
  });
  const result = newTypeErrors(
    root,
    [{ rule: 'perf/demo', file: path.join(root, 'src', 'a.ts'), line: 1, lineCount: 1 }],
    (file) => path.join(originals, path.relative(root, file)),
  );
  assert.deepEqual(
    result.newErrors.map(({ code, message }) => `TS${code} ${message}`),
    ["TS2307 Cannot find module './missing.js' or its corresponding type declarations."],
  );
});

test('newTypeErrors reports an unresolved import that a tsconfig paths alias maps into the project', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-copy-');
  const originals = createTempDirectory('loadwise-fix-sweep-original-');
  context.after(() => {
    removeTempDirectory(root);
    removeTempDirectory(originals);
  });
  const tsconfig = JSON.stringify({
    compilerOptions: { strict: true, noEmit: true, types: [], baseUrl: '.', paths: { '@/*': ['src/*'] } },
    include: ['src'],
  });
  writeFiles(originals, { 'tsconfig.json': tsconfig, 'src/a.ts': 'export const one = 1;\n' });
  writeFiles(root, {
    'tsconfig.json': tsconfig,
    'src/a.ts':
      "import { gone } from '@/gone';\nimport logger from '@scope/logger';\nexport const one = [gone, logger];\n",
  });
  const result = newTypeErrors(
    root,
    [{ rule: 'perf/demo', file: path.join(root, 'src', 'a.ts'), line: 1, lineCount: 1 }],
    (file) => path.join(originals, path.relative(root, file)),
  );
  assert.deepEqual(
    result.newErrors.map(({ code, message }) => `TS${code} ${message}`),
    ["TS2307 Cannot find module '@/gone' or its corresponding type declarations."],
  );
});

test('originalLine maps a line of an edited file back through the earlier hunks', () => {
  // One comment line inserted above line 3 (original), and original line 8 replaced by three lines.
  const hunks = [
    { oldStart: 2, oldCount: 0, newStart: 3, newCount: 1 },
    { oldStart: 8, oldCount: 1, newStart: 10, newCount: 3 },
  ];
  assert.equal(originalLine(2, hunks), 2);
  assert.equal(originalLine(4, hunks), 3);
  assert.equal(originalLine(9, hunks), 8);
  assert.equal(originalLine(11, hunks), 8);
  assert.equal(originalLine(14, hunks), 11);
  assert.equal(originalLine(3, [{ oldStart: 3, oldCount: 2, newStart: 2, newCount: 0 }]), 5);
});

test('newTypeErrors marks the sweep incomplete for a changed file no tsconfig.json or jsconfig.json covers', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-untyped-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.js': 'module.exports = 1;\n' });
  const result = newTypeErrors(
    root,
    [{ rule: 'performance/demo', file: path.join(root, 'a.js'), line: 1, lineCount: 1 }],
    () => undefined,
  );
  assert.deepEqual(result.newErrors, []);
  assert.match(result.incomplete[0], /no tsconfig\.json or jsconfig\.json covers a\.js/);
});

test('newTypeErrors distinguishes valid exclusions from configuration errors', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-config-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'a.ts': 'export const one = 1;', 'b.ts': 'export const two = 2;' });
  const check = (compilerOptions: object) => {
    writeFiles(root, { 'tsconfig.json': JSON.stringify({ files: ['b.ts'], compilerOptions }) });
    return newTypeErrors(
      root,
      [{ rule: 'perf/demo', file: path.join(root, 'a.ts'), line: 1, lineCount: 1 }],
      () => undefined,
    );
  };
  const excluded = check({});
  assert.deepEqual(excluded.incomplete, []);
  assert.match(excluded.notes[0], /not part of tsconfig/);
  assert.match(check({ target: 'invalid' }).incomplete[0], /cannot parse tsconfig/);
});

test('newTypeErrors marks the sweep incomplete when a covering tsconfig cannot be read', (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-unreadable-config-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, { 'src/a.ts': 'export const one = 1;\n' });
  // A directory named tsconfig.json is found as the nearest config but cannot be read.
  fs.mkdirSync(path.join(root, 'tsconfig.json'));
  const result = newTypeErrors(
    root,
    [{ rule: 'performance/demo', file: path.join(root, 'src', 'a.ts'), line: 1, lineCount: 1 }],
    () => undefined,
  );
  assert.deepEqual(result.newErrors, []);
  assert.deepEqual(result.incomplete, ['cannot parse tsconfig.json; 1 changed files not type-checked']);
});

test('fixEachChecker marks every checker incomplete when the fix run fails or exits outside 0', async (context) => {
  const root = createTempDirectory('loadwise-fix-sweep-stub-cli-');
  context.after(() => removeTempDirectory(root));
  writeFiles(root, {
    'crash.mjs': 'process.exitCode = 3;\n',
    'refuse.mjs': 'process.stdout.write(JSON.stringify({ applied: [] }));\nprocess.exitCode = 2;\n',
  });
  const crashed: string[] = [];
  await fixEachChecker(root, true, crashed, () => undefined, path.join(root, 'crash.mjs'));
  assert.equal(crashed.length, 5);
  assert.match(crashed[0], /^performance not fixed: loadwise fix: exited with code 3/);
  const refused: string[] = [];
  await fixEachChecker(root, true, refused, () => undefined, path.join(root, 'refuse.mjs'));
  assert.equal(refused.length, 5);
  assert.equal(refused[3], 'loadwise fix security exited 2');
});

test('main rejects a --repos name the manifest does not list', async (context) => {
  const errors = context.mock.method(console, 'error', () => {});
  assert.equal(await main(['--repos', 'no-such-repository']), 2);
  assert.deepEqual(
    errors.mock.calls.map((call) => call.arguments),
    [['Unknown corpus repositories: "no-such-repository"']],
  );
});

test('appliedChanges resolves change files inside the copy and counts the replaced lines', () => {
  const root = path.resolve('copy');
  const changes = appliedChanges(
    [
      {
        checker: 'reliability',
        ruleId: 'r',
        fix: {
          changes: [
            { file: 'src/a.ts', line: 2, before: 'one\ntwo' },
            { file: 'src/new.ts', line: 1, before: '', create: true },
          ],
        },
      },
    ],
    root,
  );
  assert.deepEqual(changes, [
    { rule: 'reliability/r', file: path.join(root, 'src/a.ts'), line: 2, lineCount: 2 },
    { rule: 'reliability/r', file: path.join(root, 'src/new.ts'), line: 1, lineCount: 0 },
  ]);
});

test('the sweep fails on a new type error or finding and is incomplete when a repo was not swept', () => {
  assert.equal(sweepExitCode([emptySweep]), 0);
  assert.equal(sweepExitCode([{ ...emptySweep, error: 'HEAD differs' }]), 2);
  assert.equal(sweepExitCode([{ ...emptySweep, incomplete: ['security not fixed'] }]), 2);
  assert.equal(sweepExitCode([{ ...emptySweep, newFindings: [{ rule: 'r', file: 'a.ts', line: 1 }] }]), 1);
  const typeError = { file: 'a.ts', line: 1, code: 2339, message: 'm', rules: ['r'], inChangedLine: true };
  assert.equal(
    sweepExitCode([
      { ...emptySweep, error: 'x' },
      { ...emptySweep, newTypeErrors: [typeError] },
    ]),
    1,
  );
});
