import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  tempDirectory,
  createTempDirectory,
  removeTempDirectory,
  boundaryManifest,
} from '../../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import ts from 'typescript';
import { createResolver } from '../../../lib/maintainability/cli/inputs.js';
import { validateDataAccess, checkDataAccess } from '../../../lib/maintainability/architecture/data-access.js';
import { relativeName } from '../../../lib/maintainability/project.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const defaultRule = { modules: ['pg', '@prisma/client', './generated'], allowIn: ['reviewed'] };
const defaultFiles: FileMap = {
  'generated/db.ts': 'export const db = {};',
  'generated-other/db.ts': 'export const db = {};',
};

function findings(
  source: string,
  rule: typeof defaultRule & { typescriptExecution?: string } = defaultRule,
  extraFiles = defaultFiles,
  compilerOptions: ts.CompilerOptions = {},
  entryFile = 'main.ts',
) {
  const root = createTempDirectory('maintainability-access-');
  try {
    const files = { 'package.json': boundaryManifest, [entryFile]: source, ...extraFiles };
    for (const [name, contents] of Object.entries(files)) {
      fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
      fs.writeFileSync(path.join(root, name), contents);
    }
    const resolve = createResolver(root, new Set(Object.keys(files)));
    const sourceFile = ts.createSourceFile(path.join(root, entryFile), source, ts.ScriptTarget.Latest, true);
    return checkDataAccess(sourceFile, entryFile, resolve, validateDataAccess(rule, relativeName), compilerOptions);
  } finally {
    removeTempDirectory(root);
  }
}

test('validates literal module names, aliases and portable in-project paths', () => {
  const validated = validateDataAccess(
    {
      modules: ['pg', 'pg', '@scope/driver', '@/database', '#models', 'node:sqlite', './generated'],
      allowIn: ['services/data', 'jobs/maintenance.ts'],
    },
    relativeName,
  );
  assert.deepEqual([...validated.modules], ['pg', '@scope/driver', '@/database', '#models', 'node:sqlite']);
  assert.deepEqual(validated.allowedPaths, ['services/data', 'jobs/maintenance.ts']);
  assert.deepEqual(validated.localPaths, ['generated']);
  for (const invalid of [
    null,
    [],
    {},
    { ...defaultRule, typo: true },
    { ...defaultRule, typescriptExecution: 'unknown' },
    { ...defaultRule, allowIn: [] },
    { ...defaultRule, modules: ['pg/*'] },
    { ...defaultRule, modules: ['pg/../other'] },
    { ...defaultRule, modules: [' pg'] },
    { ...defaultRule, modules: ['@scope/'] },
    { ...defaultRule, modules: ['https://example.test/db'] },
    { ...defaultRule, modules: [false] },
    { ...defaultRule, allowIn: ['../outside'] },
    { ...defaultRule, modules: ['./../outside'] },
    { ...defaultRule, allowIn: ['/absolute'] },
    { ...defaultRule, allowIn: ['D:other'] },
    { ...defaultRule, allowIn: ['C:\\absolute'] },
    { ...defaultRule, allowIn: ['\\\\server\\other'] },
  ])
    assert.throws(() => validateDataAccess(invalid, relativeName), /dataAccess|project-relative/);
});

test('flags runtime static imports, reexports, dynamic literal imports and Node require calls', () => {
  const report = findings(
    [
      "import { Pool } from 'pg';",
      "import 'pg/lib/client';",
      "export * from '@prisma/client';",
      "export { Pool as DatabasePool } from 'pg';",
      "import driver = require('pg');",
      "const client = require('@prisma/client');",
      "const future = import('pg');",
      'const workers = import(`./generated/db.js`);',
      "import { db } from './generated/db.js';",
    ].join('\n'),
  );
  assert.deepEqual(
    report.map((finding) => finding.line),
    [1, 2, 3, 4, 5, 6, 7, 8, 9],
  );
  assert.ok(report.every((finding) => finding.ruleId === 'data-access-boundary'));
});

test('policy permits types, approved import sites, shadowed require and distinct module names', () => {
  const source = [
    "import type { Pool } from 'pg';",
    "import { type Client } from 'pg';",
    "export type { PrismaClient } from '@prisma/client';",
    "export { type Pool as PoolType } from 'pg';",
    "import 'pg-cursor';",
    "import '@prisma/client-utils';",
    "import { db } from './generated-other/db.js';",
    "function local(require: (name: string) => {}) { return require('pg'); }",
    'declare const driverName: string;',
    'import(driverName);',
    "const metadata = 'pg';",
  ].join('\n');
  assert.deepEqual(findings(source), []);
  assert.deepEqual(findings("import 'pg';", { ...defaultRule, allowIn: ['main.ts'] }), []);
  assert.equal(findings("import 'pg';", { ...defaultRule, allowIn: ['main'] }).length, 1);
});

test('a file-local Node createRequire still loads restricted modules', () => {
  const source = [
    "import * as nodeModule from 'module';",
    'const require = nodeModule.createRequire(import.meta.url);',
    "require('pg');",
    "function local(require) { require('pg'); }",
  ].join('\n');
  assert.deepEqual(
    findings(source).map(({ line }) => line),
    [3],
  );
  assert.deepEqual(findings(source.replace("'module'", "'custom-loader'")), []);
});

test('ambient module imports are erased while ordinary namespaces can load a driver', () => {
  const source = [
    "declare module 'kit' { import { Pool } from 'pg'; export const pool: Pool; }",
    "declare namespace Types { export import driver = require('pg'); }",
    "namespace Runtime { export const driver = require('pg'); }",
  ].join('\n');
  assert.deepEqual(
    findings(source).map(({ line }) => line),
    [3],
  );
});

test('uses the resolved file for local restrictions and respects file-versus-directory precedence', () => {
  const modules = { 'store.ts': 'export const value = 1;', 'store/index.ts': 'export const value = 2;' };
  const source = ["import { value } from './store';", "export { value as nested } from './store/index.js';"].join('\n');
  assert.deepEqual(
    findings(source, { modules: ['./store'], allowIn: ['reviewed'] }, modules).map((finding) => finding.line),
    [2],
  );
  assert.deepEqual(
    findings(source, { modules: ['./store.ts'], allowIn: ['reviewed'] }, modules).map((finding) => finding.line),
    [1],
  );
});

test('inline type-only specifiers preserve runtime side effects in verbatimModuleSyntax projects', () => {
  const source = [
    "import type { Driver } from 'driver';",
    "import { type Inline } from 'driver';",
    "export type { Model } from 'driver';",
    "export { type Forwarded } from 'driver';",
  ].join('\n');
  const rule = { modules: ['driver'], allowIn: ['reviewed'] };
  assert.deepEqual(findings(source, rule, {}), []);
  assert.deepEqual(
    findings(source, rule, {}, { verbatimModuleSyntax: true }).map((finding) => finding.line),
    [2, 4],
  );
});

test('empty named declarations follow TypeScript elision and JavaScript runtime imports', () => {
  const source = ["import {} from 'pg';", "export {} from 'pg';", "import 'pg';", "export { Pool } from 'pg';"].join(
    '\n',
  );
  assert.deepEqual(
    findings(source).map(({ line }) => line),
    [3, 4],
  );
  assert.deepEqual(
    findings(source, defaultRule, {}, { verbatimModuleSyntax: true }).map(({ line }) => line),
    [1, 2, 3, 4],
  );
  assert.deepEqual(
    findings(source, defaultRule, {}, {}, 'main.mjs').map(({ line }) => line),
    [1, 2, 3, 4],
  );
});

test('direct Node TypeScript mode preserves empty import and export clauses', () => {
  const source = [
    "import {} from 'pg';",
    "export {} from 'pg';",
    "import type { Pool } from 'pg';",
    "export type { Client } from 'pg';",
  ].join('\n');
  assert.deepEqual(findings(source, defaultRule, {}, { noEmit: true }, 'main.mts'), []);
  assert.deepEqual(
    findings(source, { ...defaultRule, typescriptExecution: 'node' }, {}, {}, 'main.mts').map(({ line }) => line),
    [1, 2],
  );
});

test('the CLI loads dataAccess from the config file and fails the default contract check', (context) => {
  const root = tempDirectory(context, 'maintainability-access-cli-');
  fs.mkdirSync(path.join(root, 'data'));
  fs.writeFileSync(
    path.join(root, 'app.ts'),
    "import { Pool } from 'pg';\nimport { pool } from './data/db';\nexport const pools = [Pool, pool];\n",
  );
  fs.writeFileSync(path.join(root, 'data', 'db.ts'), "import { Pool } from 'pg';\nexport const pool = Pool;\n");
  fs.writeFileSync(
    path.join(root, 'policy.json'),
    JSON.stringify({ dataAccess: { modules: ['pg'], allowIn: ['data'] } }),
  );
  const cli = path.join(import.meta.dirname, '..', '..', '..', 'bin', 'loadwise.js');
  const run = spawnSync(process.execPath, [cli, 'maint', root, '--config', path.join(root, 'policy.json'), '--json'], {
    encoding: 'utf8',
  });
  assert.equal(run.status, 1, run.stderr);
  assert.deepEqual(
    JSON.parse(run.stdout).findings.map((finding: Finding) => [finding.file, finding.ruleId]),
    [['app.ts', 'data-access-boundary']],
  );
});

test('ambient declarations in a restricted folder do not place the external module implementation there', () => {
  const declarations = {
    'protected/ambient.d.ts': "declare module 'external-driver' { export function read(): number }",
  };
  const rule = { modules: ['./protected'], allowIn: ['reviewed'] };
  assert.deepEqual(findings("import {read} from 'external-driver'; read();", rule, declarations), []);
});

test('module and file-relative require aliases respect shadowing', () => {
  const source = [
    "import {createRequire} from 'node:module';",
    'const load = createRequire(import.meta.url);',
    "module.require('pg');",
    "load('pg');",
    "function custom(module,load) { module.require('pg'); load('pg'); }",
  ].join('\n');
  assert.deepEqual(
    findings(source)
      .map((item) => item.line)
      .sort(),
    [3, 4],
  );
});
