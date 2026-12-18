import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import ts from 'typescript';
import { checkStrayConsole } from '../../../lib/maintainability/quality/stray-console.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { buildFix, createFileCache } from '../../../lib/maintainability/cli/site-fix.js';
import { parseReport } from '../../types/cli-report.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';

const cli = path.join(import.meta.dirname, '../../../bin/loadwise.js');
const serverImport = "import http from 'node:http';\n";

// The classifier reads package.json, so each test project gets its own root with one.
function project(context: TestContext, manifest: object = {}): string {
  const root = tempDirectory(context, 'stray-console-');
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify(manifest));
  return root;
}

function writeSource(root: string, file: string, source: string): void {
  const absolute = path.join(root, file);
  fs.mkdirSync(path.dirname(absolute), { recursive: true });
  fs.writeFileSync(absolute, source);
}

function check(root: string, file: string, source: string): Finding[] {
  writeSource(root, file, source);
  const sourceFile = ts.createSourceFile(path.join(root, file), source, ts.ScriptTarget.Latest, true);
  return checkStrayConsole(sourceFile, file, {});
}

test('flags every console call in server code and says where the output goes', (context) => {
  const root = project(context);
  const findings = check(
    root,
    'src/server/orders.ts',
    `${serverImport}export function handle() {\n  console.log('start');\n  console.error('failed');\n  console.table([]);\n}\n`,
  );
  assert.deepEqual(
    findings.map((finding) => [finding.ruleId, finding.line]),
    [
      ['stray-console', 3],
      ['stray-console', 4],
      ['stray-console', 5],
    ],
  );
  assert.match(findings[0].message, /stdout/);
  assert.match(findings[1].message, /stderr/);
  assert.equal(findings[0].fix, undefined);
});

test('local document and window bindings leave server logs visible', (context) => {
  const root = project(context);
  const source = [
    "import http from 'node:http';",
    'export function save(document) { console.log(document.id); }',
    'export function preview() { const window = cursor(); console.log(window.size); }',
  ].join('\n');
  assert.deepEqual(
    check(root, 'src/server/db.ts', source).map(({ line }) => line),
    [2, 3],
  );
  assert.deepEqual(check(root, 'src/server/db.ts', source + '\nwindow.location.reload();'), []);
  assert.deepEqual(check(root, 'src/server/db.ts', source + '\ndeclare var document: Document;\ndocument.title;'), []);
});

test('switch-local console bindings and proven disjunctions exclude only their own diagnostics', (context) => {
  const source = [
    "import http from 'node:http';",
    'switch (kind) { case 1: const console = custom(); console.log(kind); break; }',
    'switch (kind) { default: const console = custom(); console.log(kind); }',
    'if (__DEV__ || import.meta.env.DEV) console.log(kind);',
    'import.meta.env.PROD || console.log(kind);',
    'if (__DEV__ || allowProduction) console.log(kind);',
    'console.log(kind);',
  ].join('\n');
  assert.deepEqual(
    check(project(context), 'src/server/db.ts', source).map(({ line }) => line),
    [6, 7],
  );
});

test('does not flag browser code', (context) => {
  const root = project(context);
  const tsx = "export function Cart() {\n  console.warn('empty');\n  return <div />;\n}\n";
  assert.deepEqual(check(root, 'src/components/Cart.tsx', tsx), []);
  const plain = `${serverImport}console.log('x');\n`;
  for (const file of ['src/client/api.ts', 'src/web/api.ts', 'public/app.ts', 'src/ui/api.ts']) {
    assert.deepEqual(check(root, file, plain), [], file);
  }
  const domGlobal = `${serverImport}export function open() {\n  console.log(window.location.href);\n}\n`;
  assert.deepEqual(check(root, 'src/open.ts', domGlobal), []);
  const reactImport = "import { useState } from 'react';\nexport const state = useState;\nconsole.log('x');\n";
  assert.deepEqual(check(root, 'src/state.ts', reactImport), []);
});

test('honours eslint-disable comments for no-console', (context) => {
  const root = project(context);
  const body = "export function handle() {\n  console.log('x');\n}\n";
  assert.deepEqual(check(root, 'src/server/a.ts', `/* eslint-disable no-console */\n${serverImport}${body}`), []);
  assert.deepEqual(check(root, 'src/server/b.ts', `/* eslint-disable */\n${serverImport}${body}`), []);
  const nextLine = `${serverImport}export function handle() {\n  // eslint-disable-next-line no-console\n  console.log('x');\n  console.log('y');\n}\n`;
  assert.deepEqual(
    check(root, 'src/server/c.ts', nextLine).map((finding) => finding.line),
    [5],
  );
  const sameLine = `${serverImport}export function handle() {\n  console.log('x'); // eslint-disable-line no-console\n}\n`;
  assert.deepEqual(check(root, 'src/server/d.ts', sameLine), []);
  const otherRule = `/* eslint-disable no-alert */\n${serverImport}${body}`;
  assert.equal(check(root, 'src/server/e.ts', otherRule).length, 1);
  const reenabled = `${serverImport}/* eslint-disable no-console */\nconsole.log('a');\n/* eslint-enable no-console */\nconsole.log('b');\n`;
  assert.deepEqual(
    check(root, 'src/server/f.ts', reenabled).map((finding) => finding.line),
    [5],
  );
});

test('skips vendored, generated, sample and story files', (context) => {
  const root = project(context);
  const source = `${serverImport}console.log('x');\n`;
  for (const file of [
    'vendor/lib.ts',
    'third_party/lib.ts',
    'src/assets/lib.js',
    'src/lib.min.js',
    'docs/sample.ts',
    'examples/app.ts',
    'playground/app.ts',
    '.github/scripts-helper.ts',
    'src/__fixtures__/app.ts',
    'src/Button.stories.ts',
  ]) {
    assert.deepEqual(check(root, file, source), [], file);
  }
  const bundled = `/** @license MIT */\n${serverImport}console.log('x');\n${'// padding\n'.repeat(6000)}`;
  assert.deepEqual(check(root, 'src/server/three.js', bundled), []);
});

test('skips programs run from a terminal, detected by shebang or argv', (context) => {
  const root = project(context);
  const argv = `${serverImport}const [name] = process.argv.slice(2);\nconsole.log(name);\n`;
  assert.deepEqual(check(root, 'src/server/run.ts', argv), []);
  const exit = `${serverImport}export function stop() {\n  console.log('bye');\n  process.exit(0);\n}\n`;
  assert.deepEqual(check(root, 'src/server/stop.ts', exit), []);
});

test('a process.exit in a shutdown handler does not hide other console calls', (context) => {
  const root = project(context);
  const source = `${serverImport}process.on('SIGTERM', () => {\n  console.log('bye');\n  process.exit(0);\n});\nexport function handle() {\n  console.log('x');\n}\n`;
  assert.deepEqual(
    check(root, 'src/server/main.ts', source).map((finding) => finding.line),
    [7],
  );
});

test('skips a failure report directly followed by throw', (context) => {
  const root = project(context);
  const source = `${serverImport}export function start(port?: number) {\n  if (!port) {\n    console.error('PORT is required');\n    throw new Error('PORT is required');\n  }\n  console.error('late');\n}\n`;
  assert.deepEqual(
    check(root, 'src/server/start.ts', source).map((finding) => finding.line),
    [7],
  );
});

test('does not flag scripts, CLIs, tests, configs or unclassified files', (context) => {
  const root = project(context);
  const source = `${serverImport}console.log('x');\n`;
  for (const file of [
    'scripts/build.ts',
    'src/commands/run.ts',
    'src/orders.test.ts',
    'tests/helpers.ts',
    'vite.config.ts',
    'db/seeds/users.ts',
    'db/migrations/001.ts',
    'bin/serve.ts',
  ]) {
    assert.deepEqual(check(root, file, source), [], file);
  }
  assert.deepEqual(check(root, 'src/plain.ts', "console.log('x');\n"), []);
  assert.deepEqual(check(root, 'src/shebang.ts', `#!/usr/bin/env node\n${source}`), []);
});

test('does not flag a package that ships a CLI binary', (context) => {
  const root = project(context, { bin: { tool: 'src/main.js' } });
  assert.deepEqual(check(root, 'src/main.ts', `${serverImport}console.log('x');\n`), []);
});

test('skips calls guarded by a development check', (context) => {
  const root = project(context);
  const findings = check(
    root,
    'src/server/dev.ts',
    [
      serverImport,
      "if (process.env.NODE_ENV !== 'production') console.log('a');",
      "if (__DEV__) { console.log('b'); }",
      "if (import.meta.env.DEV && true) console.debug('c');",
      "process.env.NODE_ENV === 'production' ? 0 : console.log('d');",
      "if (process.env.NODE_ENV === 'production') { console.log('prod'); } else { console.log('e'); }",
      "export const x = process.env.NODE_ENV !== 'production' && console.log('f');",
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7],
  );
});

test('skips files and functions that implement a logger', (context) => {
  const root = project(context);
  assert.deepEqual(check(root, 'src/server/logger.ts', `${serverImport}console.log('x');\n`), []);
  assert.deepEqual(
    check(
      root,
      'src/server/observability.ts',
      `${serverImport}export function createLogger() {\n  return { info: (message: string) => console.info(message) };\n}\n`,
    ),
    [],
  );
  assert.deepEqual(
    check(
      root,
      'src/server/sink.ts',
      `${serverImport}export class ConsoleLogger {\n  write(message: string) { console.log(message); }\n}\n`,
    ),
    [],
  );
});

test('skips last-resort error reporting', (context) => {
  const root = project(context);
  const findings = check(
    root,
    'src/server/main.ts',
    [
      serverImport,
      "process.on('uncaughtException', (error) => { console.error(error); });",
      "process.on('unhandledRejection', function (reason) { console.error(reason); });",
      'main().catch((error) => {',
      '  console.error(error);',
      '  process.exit(1);',
      '});',
      'function main() { return Promise.resolve(); }',
      'export function other() { return main().catch((error) => console.error(error)); }',
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [10],
  );
});

test('skips React error boundaries', (context) => {
  const root = project(context);
  const source =
    "import React from 'react';\nexport class Boundary extends React.Component {\n  componentDidCatch(error: Error) { console.error(error); }\n}\n";
  assert.deepEqual(check(root, 'src/Boundary.tsx', source), []);
});

test('fix rewrites to the logger already imported, with review required', (context) => {
  const root = project(context);
  const source = `${serverImport}import { logger } from './logger.js';\nexport function handle() {\n  console.log('start');\n  console.error('failed');\n  console.trace();\n}\n`;
  const findings = check(root, 'src/server/orders.ts', source);
  const fixes = findings.map((finding) => buildFix(finding, createFileCache(root), { comments: false }));
  assert.equal(fixes[0]?.requiresReview, true);
  assert.ok(fixes[0]?.note);
  assert.match(fixes[0]?.changes[0].after ?? '', /logger\.info\('start'\)/);
  assert.match(fixes[1]?.changes[0].after ?? '', /logger\.error\('failed'\)/);
  assert.equal(fixes[2], undefined);
});

test('logger fixes require an initialized module binding visible at the call', (context) => {
  const root = project(context);
  const file = 'src/server/orders.ts';
  for (const name of ['logger', 'log']) {
    const source = [
      serverImport,
      "console.log('before');",
      `const ${name} = makeLogger();`,
      `${name}.info('ready');`,
      `export function use(${name}) { console.log('shadowed'); }`,
      `export function nested() { console.log('local TDZ'); const ${name} = helper(); }`,
      "export function plain() { console.log('after'); }",
    ].join('\n');
    const findings = check(root, file, source);
    const fixes = findings.map((finding) => buildFix(finding, createFileCache(root), { comments: false }));
    assert.equal(fixes.length, 4);
    assert.deepEqual(fixes.slice(0, 3), [undefined, undefined, undefined]);
    assert.ok(fixes[3]?.changes[0].after.includes(name + ".info('after')"));
  }
});

test('fix uses this.logger.log inside a Nest class with a Logger field', (context) => {
  const root = project(context);
  const source = [
    "import { Injectable, Logger } from '@nestjs/common';",
    '@Injectable()',
    'export class OrdersService {',
    '  private readonly logger = new Logger(OrdersService.name);',
    '  place() {',
    "    console.log('placing');",
    "    console.warn('slow');",
    '  }',
    '}',
  ].join('\n');
  const findings = check(root, 'src/orders.service.ts', source);
  const fixes = findings.map((finding) => buildFix(finding, createFileCache(root), { comments: false }));
  assert.match(fixes[0]?.changes[0].after ?? '', /this\.logger\.log\('placing'\)/);
  assert.match(fixes[1]?.changes[0].after ?? '', /this\.logger\.warn\('slow'\)/);
});

test('fix does not use this.logger where this is not the Nest class', (context) => {
  const root = project(context);
  const source = [
    "import { Logger } from '@nestjs/common';",
    'export class OrdersService {',
    "  before = console.log('early');",
    '  private readonly logger = new Logger(OrdersService.name);',
    '  static {',
    "    console.log('boot');",
    '  }',
    "  static after = console.log('static property');",
    "  static get value() { console.log('static getter'); return 1; }",
    "  static set value(next) { console.log('static setter', next); }",
    "  static run() { console.log('static method'); }",
    '  place() {',
    '    return {',
    "      run() { console.log('inside object'); },",
    "      get label() { console.warn('read'); return 'x'; },",
    '    };',
    '  }',
    '  keep() {',
    "    console.error('kept');",
    '  }',
    '}',
  ].join('\n');
  const findings = check(root, 'src/orders.service.ts', source);
  const fixes = findings.map((finding) => buildFix(finding, createFileCache(root), { comments: false }));
  assert.equal(findings.length, 9);
  assert.ok(fixes.slice(0, -1).every((fix) => fix === undefined));
  assert.match(fixes.at(-1)?.changes[0].after ?? '', /this\.logger\.error\('kept'\)/);
});

test('a project checked out under a tools directory is still scanned', (context) => {
  const root = project(context);
  const nested = path.join(root, 'tools', 'app');
  fs.mkdirSync(nested, { recursive: true });
  fs.writeFileSync(path.join(nested, 'package.json'), '{}');
  const source = `${serverImport}console.log('x');\n`;
  fs.mkdirSync(path.join(nested, 'src'), { recursive: true });
  fs.writeFileSync(path.join(nested, 'src/app.ts'), source);
  const result = spawnSync(process.execPath, [cli, 'maint', nested, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const strays = parseReport(result.stdout).findings.filter((finding) => finding.ruleId === 'stray-console');
  assert.deepEqual(
    strays.map((finding) => finding.file),
    ['src/app.ts'],
  );
});

test('reports without a fix when the file has no logger', (context) => {
  const root = project(context);
  const findings = check(
    root,
    'src/server/orders.ts',
    `${serverImport}console.log('x');\nconst log = (text: string) => text;\n`,
  );
  assert.equal(findings.length, 1);
  assert.equal(buildFix(findings[0], createFileCache(root), { comments: false }), undefined);
});

test('maint CLI reports stray console calls in a server project', (context) => {
  const root = project(context, { dependencies: { express: '^4.0.0' } });
  writeSource(
    root,
    'src/app.ts',
    "import express from 'express';\nexport const app = express();\nconsole.log('listening');\n",
  );
  writeSource(root, 'scripts/seed.ts', "console.log('seeding');\n");
  const result = spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const strays = parseReport(result.stdout).findings.filter((finding) => finding.ruleId === 'stray-console');
  assert.equal(strays.length, 1);
  assert.equal(strays[0].file, 'src/app.ts');
});

test('does not flag a src/cli directory of an express project', (context) => {
  const root = project(context, { dependencies: { express: '^4.0.0' } });
  const source = "import express from 'express';\nconsole.log('x');\n";
  assert.deepEqual(check(root, 'src/cli/x.ts', source), []);
  assert.equal(check(root, 'src/server/x.ts', source).length, 1);
});

test('skips locally constructed or parameter-bound Console instances while flagging global console', (context) => {
  const root = project(context, { dependencies: { express: '^4.0.0' } });
  const source = [
    "import { Console } from 'node:console';",
    "import { Writable } from 'node:stream';",
    'export function writeReceipt(output: Writable, message: string) {',
    '  const console = new Console(output);',
    '  console.log(message);',
    '}',
    'export function writeParam(console: Console, message: string) {',
    '  console.log(message);',
    '}',
    'export function serveOrder(message: string) {',
    '  console.log(message);',
    '}',
    'export function writeHoisted(output: Writable, message: string) {',
    '  {',
    '    var console = new Console(output);',
    '  }',
    '  console.log(message);',
    '}',
  ].join('\n');
  const findings = check(root, 'src/server/orders.ts', source);
  assert.deepEqual(
    findings.map((finding) => [finding.ruleId, finding.line]),
    [['stray-console', 11]],
  );
});

test('keeps a class static block var console from shadowing global console outside the block', (context) => {
  const root = project(context, { dependencies: { express: '^4.0.0' } });
  const source = [
    "import { Console } from 'node:console';",
    'class ReceiptCache {',
    '  static {',
    '    var console = { log() {} };',
    '    console.log("local");',
    '  }',
    '}',
    'export function handleRequest(message: string) {',
    '  console.log(message);',
    '}',
  ].join('\n');
  const findings = check(root, 'src/server/orders.ts', source);
  assert.deepEqual(
    findings.map((finding) => [finding.ruleId, finding.line]),
    [['stray-console', 9]],
  );
});

test('stray-console method allowances are validated and vary with file overrides', (context) => {
  const root = project(context);
  const source = `${serverImport}console.error('intentional');\nconsole.log('report');\n`;
  writeSource(root, 'src/handler.ts', source);
  writeSource(root, 'src/support/handler.ts', source);
  writeSource(root, 'scripts/tool.ts', source);
  const config = {
    rules: { 'stray-console': { level: 'warn', options: { allowedMethods: ['error'] } } },
    overrides: [
      { files: ['src/support/**'], rules: { 'stray-console': { level: 'warn', options: { allowedMethods: [] } } } },
    ],
  };
  const run = () => spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8' });
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  const allowed = run();
  assert.equal(allowed.status, 0, allowed.stderr);
  const stray = parseReport(allowed.stdout).findings.filter(({ ruleId }) => ruleId === 'stray-console');
  assert.deepEqual(
    stray.map(({ file, line }) => [file, line]),
    [
      ['src/handler.ts', 3],
      ['src/support/handler.ts', 2],
      ['src/support/handler.ts', 3],
    ],
  );
  config.rules['stray-console'].options.allowedMethods = ['unknown'];
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  const invalid = run();
  assert.equal(invalid.status, 2, invalid.stderr);
  assert.match(invalid.stderr, /allowedMethods.*error/);
});

test('a subsequent scan sees a new server importer of a CLI helper', async (context) => {
  const root = project(context);
  const policy = { exclude: [], boundaries: [], placement: [], limits: defaultLimits };
  writeSource(root, 'src/backup.ts', `${serverImport}export function backup() { console.log('backup complete'); }\n`);
  writeSource(root, 'scripts/backup.ts', "import { backup } from '../src/backup';\nbackup();\n");
  const first = await scan(root, policy, { parallelFrom: Infinity });
  assert.deepEqual(
    first.findings.filter(({ ruleId }) => ruleId === 'stray-console'),
    [],
  );

  writeSource(root, 'src/server.ts', "import { backup } from './backup';\nexport const handler = backup;\n");
  const second = await scan(root, policy, { parallelFrom: Infinity });
  assert.deepEqual(
    second.findings.filter(({ ruleId }) => ruleId === 'stray-console').map(({ file, line }) => [file, line]),
    [['src/backup.ts', 2]],
  );
});

test('a helper imported only from scripts stays unreported when worker threads analyse the files', async (context) => {
  const root = project(context);
  const policy = { exclude: [], boundaries: [], placement: [], limits: defaultLimits };
  writeSource(root, 'src/backup.ts', `${serverImport}export function backup() { console.log('backup complete'); }\n`);
  writeSource(root, 'scripts/backup.ts', "import { backup } from '../src/backup';\nbackup();\n");
  const result = await scan(root, policy, { parallelFrom: 1 });
  assert.deepEqual(
    result.findings.filter(({ ruleId }) => ruleId === 'stray-console'),
    [],
  );
});

test('looks for CLI callers only inside the scan root, not under a package.json above it', (context) => {
  const parent = project(context);
  writeSource(parent, 'scripts/backup.ts', "import { backup } from '../app/src/backup';\nbackup();\n");
  const source = `${serverImport}export function backup() { console.log('backup complete'); }\n`;
  writeSource(parent, 'app/src/backup.ts', source);
  const sourceFile = ts.createSourceFile(path.join(parent, 'app/src/backup.ts'), source, ts.ScriptTarget.Latest, true);
  assert.deepEqual(
    checkStrayConsole(sourceFile, 'src/backup.ts', {}).map(({ file, line }) => [file, line]),
    [['src/backup.ts', 2]],
  );
});

test('skips helper modules only reachable from CLI or script entrypoints, while flagging server-reachable or unreferenced helpers', (context) => {
  const backupHelper = [
    "import fs from 'node:fs';",
    'export async function makeJsonBackup(file: string, data: unknown) {',
    '  await fs.promises.writeFile(file, JSON.stringify(data));',
    "  console.log('The backup JSON was written to file', file);",
    '}',
    '',
  ].join('\n');
  const cliCallerA = [
    "import { makeJsonBackup } from './make-json-backup';",
    'const args = process.argv.slice(2);',
    'void makeJsonBackup(args[0], {});',
    '',
  ].join('\n');
  const cliCallerB = [
    "import { makeJsonBackup } from './make-json-backup';",
    'const args = process.argv.slice(2);',
    'void makeJsonBackup(args[0], { user: true });',
    '',
  ].join('\n');

  const cleanRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(cleanRoot, 'admin/remove-organization.ts', cliCallerA);
  writeSource(cleanRoot, 'admin/remove-user-account.ts', cliCallerB);
  assert.deepEqual(check(cleanRoot, 'admin/make-json-backup.ts', backupHelper), []);

  const serverRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(serverRoot, 'admin/remove-organization.ts', cliCallerA);
  writeSource(
    serverRoot,
    'src/routes/export.ts',
    "import { makeJsonBackup } from '../../admin/make-json-backup';\nexport function exportData() { return makeJsonBackup('out.json', {}); }\n",
  );
  assert.equal(check(serverRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);

  const orphanRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  assert.equal(check(orphanRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);

  const aliasRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(
    aliasRoot,
    'tsconfig.json',
    JSON.stringify({ compilerOptions: { paths: { '@admin/*': ['./admin/*'] } } }),
  );
  writeSource(aliasRoot, 'admin/remove-organization.ts', cliCallerA);
  writeSource(
    aliasRoot,
    'src/routes/export.ts',
    "import { makeJsonBackup } from '@admin/make-json-backup';\nexport function exportData() { return makeJsonBackup('out.json', {}); }\n",
  );
  assert.equal(check(aliasRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);

  const cycleRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(cycleRoot, 'admin/a.ts', "import './make-json-backup';\nimport './b';\n");
  writeSource(cycleRoot, 'admin/b.ts', "import './a';\n");
  assert.equal(check(cycleRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);

  const runtimeExtensionRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(runtimeExtensionRoot, 'admin/remove-organization.ts', cliCallerA);
  writeSource(
    runtimeExtensionRoot,
    'src/routes/export.ts',
    "import { makeJsonBackup } from '../../admin/make-json-backup.js';\nexport function exportData() { return makeJsonBackup('out.json', {}); }\n",
  );
  assert.equal(check(runtimeExtensionRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);

  const importedCommandRoot = project(context, { name: 'api', dependencies: { express: '^4.0.0' } });
  writeSource(
    importedCommandRoot,
    'src/commands/backup.handler.ts',
    "import { makeJsonBackup } from '../../admin/make-json-backup';\nexport const handle = () => makeJsonBackup('out.json', {});\n",
  );
  writeSource(importedCommandRoot, 'src/app.module.ts', "import './commands/backup.handler';\n");
  assert.equal(check(importedCommandRoot, 'admin/make-json-backup.ts', backupHelper).length, 1);
});

test('skips calls behind a logging switch fixed at false, not a mutable one', (context) => {
  const root = project(context);
  const source = [
    serverImport,
    'const DEBUG = false;',
    'let verbose = false;',
    'export abstract class Calculator {',
    '  protected static readonly ENABLE_LOGGING = false;',
    '  protected static LIVE_LOGGING = false;',
    '  run() {',
    "    if (Calculator.ENABLE_LOGGING) console.log('a');",
    "    if (Calculator.LIVE_LOGGING) console.log('b');",
    "    if (DEBUG) console.log('c');",
    "    if (verbose) console.log('d');",
    "    if (!DEBUG) console.log('e');",
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(
    check(root, 'src/server/calculator.ts', source).map((finding) => finding.line),
    [10, 12, 13],
  );
});

test('skips a program that ends the process from its own top-level code, not a shutdown hook', (context) => {
  const root = project(context);
  const program = `${serverImport}async function main() {\n  console.log('checked');\n  return 0;\n}\nmain().then((code) => process.exit(code));\n`;
  assert.deepEqual(check(root, 'src/server/migrate-status.ts', program), []);
  const hook = `${serverImport}process.on('SIGTERM', () => process.exit(0));\nconsole.log('listening');\n`;
  assert.deepEqual(
    check(root, 'src/server/main.ts', hook).map((finding) => finding.line),
    [3],
  );
});

test('does not treat a conditional exit in a startup callback as a terminal program', (context) => {
  const root = project(context);
  const source = `${serverImport}http.createServer().listen(3000, (error) => {\n  if (error) process.exit(1);\n});\nconsole.log('listening');\n`;
  assert.deepEqual(
    check(root, 'src/server/main.ts', source).map((finding) => finding.line),
    [5],
  );
});

test('does not treat an exit inside a deferred callback as a terminal program', (context) => {
  const root = project(context);
  for (const deferred of ['setTimeout(() => process.exit(0), 1000);', "server.on('close', () => process.exit(0));"]) {
    const source = `${serverImport}declare const server: any;\n${deferred}\nconsole.log('listening');\n`;
    assert.deepEqual(
      check(root, 'src/server/main.ts', source).map((finding) => finding.line),
      [4],
    );
  }
  const iife = `${serverImport}(async () => {\n  process.exit(0);\n})();\nconsole.log('done');\n`;
  assert.deepEqual(check(root, 'src/server/run.ts', iife), []);
});

test('skips a benchmark script by file name', (context) => {
  const root = project(context);
  const source = `${serverImport}console.table({ a: 1 });\n`;
  assert.deepEqual(check(root, 'packages/devtools/src/benchmark.ts', source), []);
  assert.equal(check(root, 'packages/devtools/src/benchmarking.ts', source).length, 1);
});
