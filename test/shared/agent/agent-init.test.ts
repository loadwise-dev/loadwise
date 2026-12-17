import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import type { TestContext } from 'node:test';
import { isolateHistory } from '../history-test-state.js';
import { tempDirectory } from '../temp-project.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { collidingFileIds, withFileId } from '../file-id-stats.js';
import { findProjectRoot, initAgent as runInit } from '../../../lib/shared/agent/agent-init.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
isolateHistory();

function tempRoot(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-agent-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  return root;
}

test('init keeps CRLF separators on repeated writes', (context) => {
  const root = tempRoot(context);
  for (const name of ['AGENTS.md', 'CLAUDE.md']) fs.writeFileSync(path.join(root, name), 'Local notes\r\n');
  for (let pass = 0; pass < 2; pass++) {
    const result = initAgent(root);
    assert.equal(result.status, 0, result.stderr);
    for (const name of ['AGENTS.md', 'CLAUDE.md']) {
      const contents = fs.readFileSync(path.join(root, name), 'utf8');
      assert.match(contents, /^Local notes\r\n\r\n/);
      assert.doesNotMatch(contents, /(?<!\r)\n|\r(?!\n)/);
    }
  }
});

function initAgent(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, 'agent', 'init', ...args], { cwd: root, encoding: 'utf8' });
}

test('agent history accepts --json and reports usage errors without crash text', (context) => {
  const root = tempRoot(context);
  const history = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'history', ...args], { cwd: root, encoding: 'utf8' });
  const accepted = history('--json');
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.deepEqual(Object.keys(JSON.parse(accepted.stdout)).sort(), ['enabled', 'reviews', 'runs']);
  for (const args of [['--bogus'], ['nonsense']]) {
    const invalid = history(...args);
    assert.equal(invalid.status, 2);
    assert.match(invalid.stderr, /agent history/);
    assert.doesNotMatch(invalid.stderr, /Unexpected Loadwise error|report-crashes/);
  }
});

test('MCP configuration pins the executable and project even when the client starts elsewhere', (context) => {
  const root = tempRoot(context);
  const project = path.join(root, 'project with spaces');
  fs.mkdirSync(project);
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'mcp', ...args], { cwd: root, encoding: 'utf8' });
  const result = run('project with spaces', '--print-config');
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout), {
    type: 'stdio',
    command: process.execPath,
    args: [bin, 'agent', 'mcp', fs.realpathSync(project)],
  });
  for (const args of [['missing'], ['.', '.'], ['--unknown']]) {
    const invalid = run(...args);
    assert.equal(invalid.status, 2);
    assert.equal(invalid.stdout, '');
  }
});

test('starter config previews without setup and writes without overwriting', (context) => {
  const root = tempRoot(context);
  const configFile = path.join(root, 'loadwise.config.json');
  const relativeSchema = './node_modules/loadwise/schema/loadwise.config.schema.json';
  const fallback = initAgent(root, '--print-config');
  assert.equal(fallback.status, 0, fallback.stderr);
  assert.match(JSON.parse(fallback.stdout).$schema, /^https:\/\/.*loadwise\.config\.schema\.json$/);
  assert.equal(fs.existsSync(configFile), false);

  const packagedSchema = path.join(root, relativeSchema);
  fs.mkdirSync(path.dirname(packagedSchema), { recursive: true });
  fs.writeFileSync(packagedSchema, '{}');
  const preview = initAgent(root, '--print-config');
  assert.equal(preview.status, 0, preview.stderr);
  assert.deepEqual(JSON.parse(preview.stdout), { $schema: relativeSchema, rules: {} });
  assert.equal(fs.existsSync(configFile), false);

  for (const incompatible of [
    ['--print-config', '--write-config'],
    ['--write-config', '--mode=ask'],
    ['--write-config', '--hook'],
  ]) {
    assert.equal(initAgent(root, ...incompatible).status, 2);
    assert.equal(fs.existsSync(configFile), false);
  }
  const written = initAgent(root, '--write-config');
  assert.equal(written.status, 0, written.stderr);
  assert.deepEqual(JSON.parse(fs.readFileSync(configFile, 'utf8')), JSON.parse(preview.stdout));
  fs.writeFileSync(configFile, '{"rules":{"unused-binding":"off"}}');
  const refused = initAgent(root, '--write-config');
  assert.equal(refused.status, 2);
  assert.match(refused.stderr, /already exists/);
  assert.equal(fs.readFileSync(configFile, 'utf8'), '{"rules":{"unused-binding":"off"}}');
  fs.renameSync(configFile, path.join(root, 'loadwise.config.jsonc'));
  const shadowing = initAgent(root, '--write-config');
  assert.equal(shadowing.status, 2);
  assert.match(shadowing.stderr, /loadwise\.config\.jsonc already exists/);
  assert.equal(fs.existsSync(configFile), false);
  for (const filename of ['AGENTS.md', 'CLAUDE.md', '.git']) {
    assert.equal(fs.existsSync(path.join(root, filename)), false);
  }
});

test('agent init writes one block covering every checker', (context) => {
  const root = tempRoot(context);
  assert.equal(initAgent(root).status, 0);
  const text = fs.readFileSync(path.join(root, 'AGENTS.md'), 'utf8');
  assert.equal(text.match(/<!-- loadwise:agent:start -->/g)?.length, 1);
  assert.match(text, /npx loadwise check --json/);
  assert.match(text, /npx loadwise perf --fix --only <id>/);
  assert.match(text, /npx loadwise maint --fix --only <id>/);
  assert.match(text, /npx loadwise rel --fix --only <id>/);
  assert.match(text, /npx loadwise sec --fix --only <id>/);
  assert.match(text, /npx loadwise a11y --fix --only <id>/);
  assert.match(text, /\/\/ loadwise-reviewed <rule-id> -- <specific reason>/);
  assert.match(text, /check, audit, preview or handoff-only request, report the results without editing/);
  assert.match(text, /explicit request to fix findings already authorizes work/);
  assert.doesNotMatch(text, /warden|â€/);
});

test('agent init replaces its own block and keeps the other text', (context) => {
  const root = tempRoot(context);
  const agentsFile = path.join(root, 'AGENTS.md');
  fs.writeFileSync(agentsFile, '# Team rules\n\nKeep functions small.\n');
  assert.equal(initAgent(root).status, 0);
  assert.equal(initAgent(root, '--mode', 'auto').status, 0);
  const text = fs.readFileSync(agentsFile, 'utf8');
  assert.ok(text.startsWith('# Team rules\n\nKeep functions small.\n'));
  assert.equal(text.match(/loadwise:agent:start/g)?.length, 1);
  assert.match(text, /Mode: auto/);
  assert.match(text, /fix\.requiresReview.*approval for that individual fix/);
  assert.doesNotMatch(text, /Mode: ask/);
  fs.appendFileSync(agentsFile, '\nAfter the block.\n');
  assert.match(initAgent(root, '--mode', 'auto').stdout, /already up to date/);
  assert.match(fs.readFileSync(agentsFile, 'utf8'), /After the block\.\n$/);
  assert.equal(initAgent(root, '--mode', 'sometimes').status, 2);
});

test('ask and auto instructions assess all findings and verify actual changes within scope', (context) => {
  const root = tempRoot(context);
  for (const mode of ['ask', 'auto']) {
    assert.equal(initAgent(root, '--mode', mode).status, 0);
    const text = fs.readFileSync(path.join(root, 'AGENTS.md'), 'utf8');
    assert.match(text, /start with a read-only `npx loadwise check --json`/);
    assert.match(text, /Whenever you run Loadwise, automatically review every finding/);
    assert.match(text, /loadwise agent history/);
    assert.match(text, /loadwise agent verify --outcomes/);
    assert.match(text, /Evaluate both generated and manual findings against the actual code, callers and tests/);
    assert.match(text, /A unified `check --config <file>` maps to `--loadwise-config <file>`/);
    assert.match(text, /same scan use the same checker and project settings.*approved ids.*`--only <id>,<id>`/);
    assert.match(text, /overlapping changes need a rescan.*original scoped check.*review the updated fix/);
    assert.match(text, /npx loadwise fix --only <checker> --id <id>.*--staged.*--uncommitted.*--changed-since/);
    assert.match(text, /bare `loadwise fix` previews automatic edits/);
    assert.match(text, /Preserve `--dry-run`.*Show the preview and stop before making edits/);
    assert.match(text, /`loadwise fix --apply`.*original scope.*`--uncommitted`/);
    assert.match(text, /before\/after hunks and per-finding outcomes with `--json`/);
    assert.match(text, /command the user already ran, review every actual applied hunk/);
    assert.match(text, /even when zero manual findings remain/);
    assert.match(text, /Run the applicable tests or typecheck, then repeat the scoped check/);
  }
});

test('agent init imports AGENTS.md from CLAUDE.md exactly once', (context) => {
  const root = tempRoot(context);
  const claudeFile = path.join(root, 'CLAUDE.md');
  initAgent(root);
  assert.equal(fs.readFileSync(claudeFile, 'utf8'), '@AGENTS.md\n');
  fs.writeFileSync(claudeFile, '# Project notes\n');
  initAgent(root);
  initAgent(root);
  assert.equal(fs.readFileSync(claudeFile, 'utf8'), '# Project notes\n\n@AGENTS.md\n');
});

test('perf agent init and maint agent init write the same single block', (context) => {
  const root = tempRoot(context);
  for (const checker of ['perf', 'maint']) {
    const result = spawnSync(process.execPath, [bin, checker, 'agent', 'init'], { cwd: root, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
  }
  const text = fs.readFileSync(path.join(root, 'AGENTS.md'), 'utf8');
  assert.equal(text.match(/agent:start/g)?.length, 1);
});

test('agent init imports AGENTS.md when distinct file ids round to the same number', (context) => {
  const root = tempRoot(context);
  fs.writeFileSync(path.join(root, 'CLAUDE.md'), '# Claude notes\n');
  const [agentsId, claudeId] = collidingFileIds;
  const realStat = fs.statSync;
  context.mock.method(fs, 'statSync', (filename: fs.PathLike, options?: fs.StatSyncOptions) => {
    const stats = realStat(filename, options);
    const name = path.basename(String(filename));
    if (!stats || (name !== 'AGENTS.md' && name !== 'CLAUDE.md')) return stats;
    return withFileId(stats, name === 'AGENTS.md' ? agentsId : claudeId);
  });
  runInit(root);
  assert.equal(fs.readFileSync(path.join(root, 'CLAUDE.md'), 'utf8'), '# Claude notes\n\n@AGENTS.md\n');
});

test('agent verify accounts for refused fixes in notApplied output', (context) => {
  const root = tempRoot(context);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(
    path.join(root, 'site.ts'),
    'export function labels(names: string[]) {\n  return names.reduce<string[]>((labels, name) => [...labels, name], []);\n}\n',
  );
  // reduce-copy-accumulator is hidden by default; the fix needs it shown.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const git = (...args: string[]) => assert.equal(spawnSync('git', args, { cwd: root }).status, 0);
  git('init', '--quiet');
  git('config', 'user.name', 'Test');
  git('config', 'user.email', 'test@example.com');
  git('add', 'site.ts');
  fs.appendFileSync(path.join(root, 'site.ts'), '// unstaged\n');

  const fixRun = spawnSync(process.execPath, [bin, 'fix', '--apply', '--only', 'perf', '--staged', '--json'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  const fixPath = path.join(root, 'fix.json');
  fs.writeFileSync(fixPath, fixRun.stdout);
  const fixJson = JSON.parse(fixRun.stdout);
  assert.equal(fixJson.notApplied.length, 1);
  assert.equal(fixJson.notApplied[0].checker, 'perf');
  assert.equal(fixJson.notApplied[0].ruleId, 'reduce-copy-accumulator');

  const emptyOutcomes = path.join(root, 'outcomes.json');
  fs.writeFileSync(emptyOutcomes, JSON.stringify({ outcomes: [] }));
  const verifyMissing = spawnSync(process.execPath, [bin, 'agent', 'verify', '--outcomes', emptyOutcomes, fixPath], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(verifyMissing.status, 1);

  const validOutcomes = path.join(root, 'outcomes-valid.json');
  fs.writeFileSync(
    validOutcomes,
    JSON.stringify({
      outcomes: [
        {
          checker: 'perf',
          id: fixJson.notApplied[0].id,
          status: 'deferred',
          evidence: 'Staged guard refused because site.ts has unstaged edits.',
        },
      ],
    }),
  );
  const verifyOk = spawnSync(process.execPath, [bin, 'agent', 'verify', '--outcomes', validOutcomes, fixPath], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(verifyOk.status, 0, verifyOk.stderr);
});

test('agent verify accepts fix runs that omit notApplied', (context) => {
  const root = tempRoot(context);
  const reportPath = path.join(root, 'fix-without-not-applied.json');
  fs.writeFileSync(reportPath, JSON.stringify({ applied: [], manual: [], pendingReview: [] }));
  const outcomesPath = path.join(root, 'outcomes.json');
  fs.writeFileSync(outcomesPath, JSON.stringify({ outcomes: [] }));
  const verifyResult = spawnSync(process.execPath, [bin, 'agent', 'verify', '--outcomes', outcomesPath, reportPath], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(verifyResult.status, 0, verifyResult.stderr);
});

test('the project root stops at the Git work tree and never takes the home folder package.json', (context) => {
  const outer = tempDirectory(context, 'loadwise-agent-root-');
  fs.writeFileSync(path.join(outer, 'package.json'), '{}');
  const repository = path.join(outer, 'repository');
  fs.mkdirSync(path.join(repository, '.git'), { recursive: true });
  fs.mkdirSync(path.join(repository, 'src'));
  assert.equal(findProjectRoot(path.join(repository, 'src')), repository);

  // HOME names the home folder through a link, as a Windows 8.3 short name or a linked home folder would.
  const project = path.join(outer, 'project');
  fs.mkdirSync(path.join(project, 'src'), { recursive: true });
  fs.writeFileSync(path.join(project, 'tsconfig.json'), '{}');
  const linkedHome = path.join(tempDirectory(context, 'loadwise-agent-home-'), 'home');
  fs.symlinkSync(outer, linkedHome, process.platform === 'win32' ? 'junction' : 'dir');
  const saved = { HOME: process.env.HOME, USERPROFILE: process.env.USERPROFILE };
  context.after(() => {
    for (const [name, value] of Object.entries(saved)) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
  process.env.HOME = linkedHome;
  process.env.USERPROFILE = linkedHome;
  assert.equal(findProjectRoot(path.join(project, 'src')), project);
  assert.equal(findProjectRoot(outer), outer);
});
