import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { checkTypeSafetyHygiene } from '../../../lib/maintainability/quality/type-safety-hygiene.js';
import { attachSiteFixes } from '../../../lib/maintainability/cli/site-fix.js';
import { applyFix as applyDirectFix } from '../../../lib/shared/fix/apply-line-fix.js';
import { applyBulkFixes } from '../../../lib/shared/fix.js';
import { tempDirectory, tempProject } from '../../shared/temp-project.js';

test('removing proven only modifiers allows other Node tests to execute', (context) => {
  const root = tempDirectory(context, 'loadwise-only-fix-');
  const name = 'suite.test.cjs';
  const filename = path.join(root, name);
  const source = [
    "const { test, describe } = require('node:test');",
    "test.only('selected test', () => {});",
    "test('ordinary test', () => {});",
    "describe.only('selected suite', () => { test('nested test', () => {}); });",
    "test.skip('skipped test', () => { throw new Error('must remain skipped'); });",
    'const custom = { only() {} }; custom.only();',
    '',
  ].join('\n');
  fs.writeFileSync(filename, source);
  const focusFindings = (text: string) =>
    checkTypeSafetyHygiene(ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true), name).filter(
      ({ ruleId }) => ruleId === 'focused-test-committed',
    );
  const findings = focusFindings(source);
  attachSiteFixes(findings, root, { comments: false });
  assert.equal(findings.length, 2);
  assert.ok(findings.every(({ fix }) => fix));
  const preview = applyBulkFixes(findings, root, { verifyTypes: false, dryRun: true });
  assert.equal(preview.applied.length, 2);
  assert.equal(preview.changedFiles, 1);
  assert.equal(fs.readFileSync(filename, 'utf8'), source);
  const result = applyBulkFixes(findings, root, { verifyTypes: false });
  assert.equal(result.applied.length, 2);

  const after = fs.readFileSync(filename, 'utf8');
  assert.equal(after, preview.updates[0]?.after);
  const rescanned = focusFindings(after);
  assert.deepEqual(rescanned, []);
  assert.equal(applyBulkFixes(rescanned, root, { verifyTypes: false }).changedFiles, 0);
  assert.deepEqual(fs.readFileSync(filename), Buffer.from(after));
  assert.match(after, /test.skip\('skipped test'/);
  assert.match(after, /custom.only\(\)/);
  const env = { ...process.env };
  delete env.NODE_TEST_CONTEXT;
  const run = spawnSync(process.execPath, ['--test', '--test-reporter', 'tap', filename], { encoding: 'utf8', env });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  assert.match(run.stdout, /ok \d+ - ordinary test/);
  assert.match(run.stdout, /ok \d+ - nested test/);
  assert.match(run.stdout, /skipped test # SKIP/);
});

test('only the direct modifier on a proven Vitest registration receives an edit', (context) => {
  const name = 'suite.test.ts';
  const source = [
    "import { test as vitestTest } from 'vitest';",
    "vitestTest.only('direct', () => {});",
    "vitestTest['only']('computed', () => {});",
    "vitestTest.only.each([1])('chained', () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, fix }) => [line, Boolean(fix)]),
    [
      [2, true],
      [3, false],
      [4, false],
    ],
  );
});

test('direct focused fixes check the full source at approval and share proven same-file writes', (context) => {
  const name = 'focused-review.test.cjs';
  const firstRegistration = "test.only('first', () => {});";
  const secondRegistration = "test.only('second', () => {});";
  const source = [
    "const { test } = require('node:test');",
    firstRegistration,
    secondRegistration,
    '// This line is outside both proposed hunks.',
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const file = path.join(root, name);
  const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  const [first, second] = findings.map(({ fix }) => fix);
  assert.ok(first && second);
  const readFile = () => fs.readFileSync(file, 'utf8');
  const writeFile = (_filename: string, text: string) => fs.writeFileSync(file, text);
  const written = new Map();
  const changeRunner = (text: string) =>
    text.replace('// This line is outside both proposed hunks.', 'test.only = () => {};');

  const changedAtApproval = changeRunner(source);
  fs.writeFileSync(file, changedAtApproval);
  assert.match(applyDirectFix(first, { readFile, writeFile }, undefined, written).error ?? '', /rescan/);
  assert.throws(() => applyBulkFixes(findings, root, { verifyTypes: false }), /rescan/);
  assert.equal(readFile(), changedAtApproval);

  fs.writeFileSync(file, source);
  assert.equal(applyDirectFix(first, { readFile, writeFile }, undefined, written).error, undefined);
  const afterFirst = source.replace(firstRegistration, firstRegistration.replace('.only', ''));
  assert.equal(readFile(), afterFirst);
  const changedAfterFirst = changeRunner(afterFirst);
  fs.writeFileSync(file, changedAfterFirst);
  assert.match(applyDirectFix(second, { readFile, writeFile }, undefined, written).error ?? '', /rescan/);
  assert.equal(readFile(), changedAfterFirst);

  fs.writeFileSync(file, afterFirst);
  assert.equal(applyDirectFix(second, { readFile, writeFile }, undefined, written).error, undefined);
  assert.equal(readFile(), afterFirst.replace(secondRegistration, secondRegistration.replace('.only', '')));
});

test('replacing the Node test.describe slot leaves its focused call manual', (context) => {
  const name = 'replaced-suite.test.cjs';
  const source = [
    "const test = require('node:test');",
    "const { describe } = require('node:test');",
    'test.describe = Object.assign(() => {}, { only() {} });',
    "test.describe.only('replacement suite', () => {});",
    "describe.only('captured original suite', () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
    [
      [4, 1, false],
      [5, 1, true],
    ],
  );
});

test('a later CommonJS suite import can capture a replaced Node registration', (context) => {
  const name = 'late-suite-import.test.cjs';
  const source = [
    "const test = require('node:test');",
    "test['describe'] = Object.assign(() => {}, { only() {} });",
    "const { describe, suite } = require('node:test');",
    "describe.only('captured replacement', () => {});",
    "suite.only('untouched export', () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
    [
      [4, 1, false],
      [5, 1, true],
    ],
  );
});

for (const mutation of [
  "require('node:test').only = () => {};",
  "require('node:test')['test'].only = () => {};",
  "require('node:test').describe = Object.assign(() => {}, { only() {} });",
]) {
  test(`a direct Node module load can modify a later runner after ${mutation}`, (context) => {
    const name = 'commonjs-inline-runner.test.cjs';
    const source = [
      mutation,
      "const { test, describe } = require('node:test');",
      "test.only('test entry', () => {});",
      "describe.only('suite entry', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
      [
        [3, 1, false],
        [4, 1, !mutation.includes('.describe')],
      ],
    );
  });
}

test('a shadowed require call leaves an unchanged Node runner eligible', (context) => {
  const name = 'shadowed-require.test.cjs';
  const source = [
    "function configure(require) { require('node:test').only = () => {}; }",
    "const { test } = require('node:test');",
    "test.only('original runner', () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
    [[3, 1, true]],
  );
});

for (const mutation of ['other.only = () => {};', "vitest['test'].only = () => {};"]) {
  test(`Vitest runner aliases share edits blocked by ${mutation}`, (context) => {
    const name = 'shared-vitest.test.ts';
    const source = [
      "import { test as other } from 'vitest';",
      "import { test, describe } from 'vitest';",
      "import * as vitest from 'vitest';",
      mutation,
      "test.only('same registration function', () => {});",
      "describe.only('different registration function', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
      [
        [5, 1, false],
        [6, 1, true],
      ],
    );
  });
}

test('Vitest alternate exports carry test and suite escapes independently', (context) => {
  const name = 'vitest-equivalent-runners.test.ts';
  const source = [
    "import { it, test, describe, suite } from 'vitest';",
    'function configure(runner) { runner.mergeContext({ only: true }); }',
    'configure(it);',
    "test.only('custom context', () => {});",
    "describe.only('ordinary suite', () => {});",
  ].join('\n');
  for (const [runner, expected] of [
    ['it', [false, true]],
    ['suite', [true, false]],
  ] as const) {
    const input = source.replace('configure(it);', `configure(${runner});`);
    const root = tempProject(context, { [name]: input });
    const parsed = ts.createSourceFile(path.join(root, name), input, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, column, fix }) => [line, column, Boolean(fix)]),
      [
        [4, 1, expected[0]],
        [5, 1, expected[1]],
      ],
    );
  }
});

for (const [mutation, suiteFixable] of [
  ["test.only = () => 'stub';", true],
  ["it.only = () => 'stub';", true],
  ["const alias = it; alias.only = () => 'stub';", true],
  ["test['only'] = () => 'stub';", true],
  ["test.describe = () => 'replacement';", true],
  ['delete test.only;', true],
  ["Object.defineProperty(test, 'only', { value: () => 'stub' });", false],
  ["const alias = test; alias.only = () => 'stub';", true],
  ["const alias = test; const copy = alias; copy['only'] = () => 'stub';", true],
  ["let alias = test; alias.only = () => 'stub';", false],
  ["function configure(runner) { runner.only = () => 'stub'; } configure(test);", false],
  ["const holder = { test }; holder.test.only = () => 'stub';", false],
  ["const holder = { runner: test }; holder.runner.only = () => 'stub';", false],
  ["const holder = {}; holder.runner = test; holder.runner.only = () => 'stub';", false],
] as const) {
  test(`overwritten Node registration modifiers remain manual after ${mutation}`, (context) => {
    const name = 'custom-runner.test.cjs';
    const source = [
      "const { test, it, describe } = require('node:test');",
      mutation,
      "test.only('custom', () => {});",
      "describe.only('suite runner', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, fix }) => [line, Boolean(fix)]),
      [
        [3, false],
        [4, suiteFixable],
      ],
    );
    const customFinding = findings.filter(({ line }) => line === 3);
    assert.equal(applyBulkFixes(customFinding, root, { verifyTypes: false }).changedFiles, 0);
    assert.equal(fs.readFileSync(path.join(root, name), 'utf8'), source);
  });
}

for (const mutation of [
  "test.describe.only = () => 'stub';",
  "test['suite']['only'] = () => 'stub';",
  "const alias = test.describe; alias.only = () => 'stub';",
  "function configure(runner) { runner.only = () => 'stub'; } configure(test.describe);",
]) {
  test(`a selected Node suite runner keeps its finding manual after ${mutation}`, (context) => {
    const name = 'custom-suite-runner.test.cjs';
    const source = [
      "const { test, describe, suite } = require('node:test');",
      mutation,
      "describe.only('custom suite', () => {});",
      "suite.only('same suite runner', () => {});",
      "test.only('unchanged test runner', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, fix }) => [line, Boolean(fix)]),
      [
        [3, false],
        [4, false],
        [5, true],
      ],
    );
  });
}

test('harmless aliases and writes to shadowed aliases preserve the focused-test edit', (context) => {
  const name = 'alias-control.test.cjs';
  const source = [
    "const { test, describe } = require('node:test');",
    'const alias = test;',
    'const selfAlias = alias.it;',
    "alias('ordinary', () => {});",
    "selfAlias('ordinary alias', () => {});",
    '{ const alias = {}; alias.only = () => {}; }',
    "test.only('focused', () => {});",
    "describe.only('focused suite', () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, fix }) => [line, Boolean(fix)]),
    [
      [7, true],
      [8, true],
    ],
  );
});

for (const [description, name, imports, exposed] of [
  ['named test export', 'escaped-runner.test.cjs', "const { test, describe, suite } = require('node:test');", 'test'],
  [
    'CommonJS module',
    'escaped-runner.test.cjs',
    "const runner = require('node:test'); const { test, describe, suite } = require('node:test');",
    'runner',
  ],
  [
    'ES module namespace',
    'escaped-runner.test.mjs',
    "import * as runner from 'node:test'; import { test, describe, suite } from 'node:test';",
    'runner',
  ],
]) {
  test(`passing the ${description} exposes both runners even after a direct test mutation`, (context) => {
    const source = [
      imports,
      "test.only = () => 'stub';",
      `const alias = ${exposed};`,
      "function configure(runner) { runner.describe.only = () => 'stub'; }",
      'configure(alias);',
      "test.only('custom test', () => {});",
      "describe.only('custom suite', () => {});",
      "suite.only('same suite', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, fix }) => [line, Boolean(fix)]),
      [
        [6, false],
        [7, false],
        [8, false],
      ],
    );
    assert.equal(applyBulkFixes(findings, root, { verifyTypes: false }).changedFiles, 0);
  });
}

for (const escape of ['export const runner = test;', 'const runner = test; export { runner as sharedRunner };']) {
  test(`a published Node alias keeps the focused-test finding manual after ${escape}`, (context) => {
    const name = 'exported-runner.test.mjs';
    const source = [
      "import { test, describe } from 'node:test';",
      escape,
      "test.only('shared runner', () => {});",
      "describe.only('shared suite runner', () => {});",
    ].join('\n');
    const root = tempProject(context, { [name]: source });
    const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
    const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
    attachSiteFixes(findings, root, { comments: false });
    assert.deepEqual(
      findings.map(({ line, fix }) => [line, Boolean(fix)]),
      [
        [3, false],
        [4, false],
      ],
    );
  });
}

test('focus in registration options prevents an incomplete modifier edit', (context) => {
  const name = 'focus-options.test.cjs';
  const source = [
    "const { test } = require('node:test');",
    'const options = { only: true };',
    "test.only('both', { only: true }, () => {});",
    "test.only('spread', { ...options }, () => {});",
    "test.only('opaque', options, () => {});",
    "test.only('false', { only: false }, () => {});",
    "test.only('unrelated', { timeout: 50 }, () => {});",
  ].join('\n');
  const root = tempProject(context, { [name]: source });
  const parsed = ts.createSourceFile(path.join(root, name), source, ts.ScriptTarget.Latest, true);
  const findings = checkTypeSafetyHygiene(parsed, name).filter(({ ruleId }) => ruleId === 'focused-test-committed');
  attachSiteFixes(findings, root, { comments: false });
  assert.deepEqual(
    findings.map(({ line, fix }) => [line, Boolean(fix)]),
    [
      [3, false],
      [4, false],
      [5, false],
      [6, true],
      [7, true],
    ],
  );
});
