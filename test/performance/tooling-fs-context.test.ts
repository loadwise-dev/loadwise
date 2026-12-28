import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { reasonOf } from '../types/finding-reason.js';
import { showReviewFirst } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const fsRule = 'node-sync-fs-in-async';
const generator = [
  "import { writeFileSync } from 'node:fs';",
  'export async function emitSchema() {',
  '  await Promise.resolve();',
  "  writeFileSync('schema.graphql', 'type Query { ready: Boolean }');",
  '}',
].join('\n');
const launcher = [
  "import { emitSchema as generate } from './schema.js';",
  'function startServer() {}',
  'if (!process.env.GENERATE_GQL_SCHEMA) {',
  '  startServer();',
  '} else {',
  '  generate();',
  '}',
].join('\n');

function scanFixture(
  context: TestContext,
  { main = launcher, tool = generator, extra = {}, privatePackage = true, explicit = false, discover = false } = {},
) {
  const root = tempDirectory(context, 'loadwise-fs-tooling-test-');
  const manifest = { private: privatePackage, scripts: { schema: 'cross-env GENERATE_GQL_SCHEMA=true node main.js' } };
  const files = {
    'package.json': JSON.stringify(manifest),
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] },
      include: ['*.ts'],
    }),
    'main.ts': main,
    'schema.ts': tool,
    // The rule is hidden by default; the test is about how its context is classified.
    'loadwise.config.json': JSON.stringify({ rules: { [fsRule]: 'error' } }),
    ...extra,
  };
  for (const [name, contents] of Object.entries(files)) fs.writeFileSync(path.join(root, name), contents);
  const input = explicit ? ['main.ts', 'schema.ts'] : discover ? [] : ['-p', 'tsconfig.json'];
  const run = spawnSync(
    process.execPath,
    [bin, ...showReviewFirst(['perf', ...input, '--json', '--include-contextual'])],
    {
      cwd: root,
      encoding: 'utf8',
    },
  );
  assert.ok(run.status !== null && [0, 1].includes(run.status), run.stderr);
  return JSON.parse(run.stdout).findings.filter((finding: Finding) => finding.ruleId === fsRule);
}

test('filesystem work in a schema generator bound only to the private tooling branch is contextual', (context) => {
  const findings = scanFixture(context);
  assert.equal(findings.length, 1);
  assert.match(reasonOf(findings[0]), /schema-generation branch/);
});

// Discovery also reads the JavaScript config beside the TypeScript one, so a consumer there counts.
function assertOneFinding(found: Finding[]) {
  assert.equal(found.length, 1);
  assert.equal(found[0].file, 'schema.ts');
  assert.equal(found[0].line, 4);
  return found[0];
}

const versionedGenerator = `${generator}\nexport const version = 1;`;

function companionFiles(companion: string) {
  return { 'companion.js': companion, 'jsconfig.json': JSON.stringify({ include: ['*.js'] }) };
}

test('a companion JavaScript config keeps the classification unless it consumes the generator', (context) => {
  const versionImport = "import { version } from './schema.js';\nexport const current = version;";
  for (const options of [
    { extra: companionFiles('export const marker = true;') },
    { tool: versionedGenerator, extra: companionFiles(versionImport) },
    {
      tool: versionedGenerator,
      extra: companionFiles(versionImport + "\nexport const nodePath = require('node:path');"),
    },
  ]) {
    const finding = assertOneFinding(scanFixture(context, { ...options, discover: true }));
    assert.match(reasonOf(finding), /schema-generation branch/);
  }
});

test('a companion JavaScript config that reaches the generator retains the finding', (context) => {
  for (const companion of [
    "import { emitSchema } from './schema.js';\nexport async function handle() { await emitSchema(); }",
    "export const generator = require('./schema.js');",
    "export const generator = import('./schema.js');",
  ]) {
    const finding = assertOneFinding(scanFixture(context, { extra: companionFiles(companion), discover: true }));
    assert.equal(finding.contextualReason, undefined);
  }
});

test('partial input and public packages retain visible filesystem findings', (context) => {
  for (const options of [{ explicit: true }, { privatePackage: false }]) {
    const findings = scanFixture(context, options);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined);
  }
});

test('ordinary, aliased, or escaping consumers retain visible filesystem findings', (context) => {
  for (const extra of [
    {
      'handler.ts': "import { emitSchema } from './schema.js'; export async function handle() { await emitSchema(); }",
    },
    { 'handler.ts': "import { emitSchema as tool } from './schema.js'; export const callback = tool;" },
    { 'barrel.ts': "export * from './schema.js';" },
    { 'barrel.ts': "export { emitSchema as generator } from './schema.js';" },
    { 'namespace.ts': "import * as tooling from './schema.js'; export const callback = tooling.emitSchema;" },
    { 'dynamic.ts': "void import('./schema.js').then(({ emitSchema }) => emitSchema());" },
  ]) {
    const findings = scanFixture(context, { extra });
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined);
  }
});

test('a runtime flag used inside a callback or without a normal branch is not a tooling entry', (context) => {
  for (const main of [
    "import { emitSchema } from './schema.js'; if (process.env.GENERATE_GQL_SCHEMA) emitSchema();",
    "import { emitSchema } from './schema.js'; export function run() { if (process.env.GENERATE_GQL_SCHEMA) emitSchema(); else startServer(); }",
    `${launcher}\nstartServer();`,
  ]) {
    const findings = scanFixture(context, { main });
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined);
  }
});
