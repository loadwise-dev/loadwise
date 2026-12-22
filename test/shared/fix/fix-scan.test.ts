import assert from 'node:assert/strict';
import childProcess, { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { scanForFixes } from '../../../lib/shared/fix/fix-scan.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { tempProject } from '../temp-project.js';

const source = [
  "import { join } from 'node:path';",
  "import { readFileSync } from 'node:fs';",
  'export function load(file: string) {',
  "  var text = readFileSync(file, 'utf8');",
  '  return text;',
  '}',
  '',
].join('\n');

function project(context: TestContext): string {
  return tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "types": [] }, "include": ["src"] }',
    'loadwise.config.json': reviewFirstOptInConfig,
    'src/load.ts': source,
  });
}

/** Scans with the named engine and returns the findings with every process the scan started. */
async function scanWith(context: TestContext, engine: 'go' | 'js', ...scan: Parameters<typeof scanForFixes>) {
  const spawn = context.mock.method(childProcess, 'spawn');
  context.mock.method(process.stderr, 'write', () => true);
  syncBuiltinESMExports();
  const selected = process.env.LOADWISE_ENGINE;
  process.env.LOADWISE_ENGINE = engine;
  try {
    const findings = await scanForFixes(...scan);
    return { findings, started: spawn.mock.calls.map(({ arguments: [command, args] }) => ({ command, args })) };
  } finally {
    process.env.LOADWISE_ENGINE = selected;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
}

test('the Go engine scans for fixes in one process and reports what the Node checkers report', async (context) => {
  const root = project(context);
  const engine = await scanWith(context, 'go', undefined, [root]);
  assert.equal(engine.started.length, 1);
  assert.match(path.basename(String(engine.started[0].command)), /^loadwise-engine/);
  assert.deepEqual(engine.started[0].args, ['check', '--runs', '--json', root, '--fix-selection', 'all']);
  assert.deepEqual(
    engine.findings.filter(({ fix }) => fix).map(({ checker, ruleId, file }) => [checker, ruleId, file]),
    [['maint', 'unused-import', 'src/load.ts']],
  );
  const node = await scanWith(context, 'js', undefined, [root]);
  assert.ok(node.started.every(({ command }) => command === process.execPath));
  assert.deepEqual(engine.findings, node.findings);
});

test('a rule filter and chosen ids narrow the engine scan to the owning checker and the chosen edits', async (context) => {
  const root = project(context);
  const all = await scanWith(context, 'go', undefined, [root]);
  const chosen = all.findings.find(({ ruleId }) => ruleId === 'unused-import')?.id;
  assert.ok(chosen);
  const narrowed = [undefined, [root], undefined, new Set([chosen]), new Set(['unused-import'])] as const;
  const engine = await scanWith(context, 'go', ...narrowed);
  assert.deepEqual(engine.started[0].args, [
    'check',
    '--runs',
    '--json',
    root,
    '--only',
    'maint',
    '--fix-selection',
    chosen,
  ]);
  assert.deepEqual(
    engine.findings,
    all.findings.filter(({ checker }) => checker === 'maint'),
  );
  assert.deepEqual(engine.findings, (await scanWith(context, 'js', ...narrowed)).findings);
});

test('a folder reached through a link has its changed files scanned by the engine as by the Node checkers', async (context) => {
  const root = project(context);
  const linked = path.join(tempProject(context), 'linked');
  fs.symlinkSync(root, linked, process.platform === 'win32' ? 'junction' : 'dir');
  const git = (...flags: string[]) =>
    execFileSync('git', ['-c', 'core.autocrlf=false', '-c', 'core.hooksPath=/dev/null', ...flags], { cwd: root });
  git('init', '--quiet');
  git('add', '.');
  git(
    '-c',
    'user.email=test@example.com',
    '-c',
    'user.name=Test',
    '-c',
    'commit.gpgsign=false',
    'commit',
    '-qm',
    'base',
  );
  // A source checker reads the file by its real path, where the engine has to look for the changed lines too.
  fs.writeFileSync(path.join(root, 'src/load.ts'), fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'));
  const scope = [['perf'], [linked, '--uncommitted']] as const;
  const engine = await scanWith(context, 'go', ...scope);
  assert.ok(engine.findings.length);
  assert.deepEqual(engine.findings, (await scanWith(context, 'js', ...scope)).findings);
});

test('a command line the engine refuses fails with the words of the Node CLI', async (context) => {
  const root = project(context);
  const failure = (engine: 'go' | 'js') =>
    scanWith(context, engine, undefined, [root, '--changed-since', 'no-such-revision']).then(
      () => assert.fail('the scan ran'),
      (error: unknown) => (error instanceof Error ? `${error.constructor.name}: ${error.message}` : String(error)),
    );
  const refused = await failure('go');
  assert.match(refused, /^CliUsageError: --changed-since /);
  assert.equal(refused, await failure('js'));
});
