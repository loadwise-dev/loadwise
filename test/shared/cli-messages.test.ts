import assert from 'node:assert/strict';
import fs from 'node:fs';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { nearestMatch } from '../../lib/shared/system/nearest-match.js';
import { tempDirectory } from './temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const run = (directory: string, ...args: string[]) =>
  spawnSync(process.execPath, [cli, ...args], {
    cwd: directory,
    encoding: 'utf8',
    env: {
      ...process.env,
      HOME: directory,
      USERPROFILE: directory,
      LOCALAPPDATA: directory,
      XDG_STATE_HOME: directory,
      LOADWISE_NO_CACHE: '1',
      LOADWISE_AGENT: '0',
      LOADWISE_CRASH_REPORTS: '0',
      LOADWISE_SENTRY_DSN: '',
    },
  });

test('a missing directory that resembles a command keeps the directory message and suggests the command', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-typo-');
  const mistyped = run(directory, 'chekc');
  assert.equal(mistyped.status, 2);
  assert.match(mistyped.stderr, /^No such project directory: chekc\. Did you mean the "check" command\?/);
  assert.doesNotMatch(mistyped.stderr, /Unexpected Loadwise error/);
});

test('a missing project path is named in the error', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-missing-');
  const missing = run(directory, 'no-such-folder-here');
  assert.equal(missing.status, 2);
  assert.match(missing.stderr, /^No such project directory: no-such-folder-here/);
  const nested = run(directory, './sub/dir');
  assert.equal(nested.status, 2);
  assert.match(nested.stderr, /^No such project directory: \.\/sub\/dir/);
});

test('an unknown check option suggests the nearest option and points to help', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-option-');
  const typo = run(directory, 'check', '--onyl', 'perf');
  assert.equal(typo.status, 2);
  assert.match(typo.stderr, /^Unknown option --onyl\. Did you mean --only\? Run loadwise check --help/);
  assert.doesNotMatch(typo.stderr, /place it at the end|Unexpected Loadwise error/);
  const distant = run(directory, 'check', '--zzzzzzzz');
  assert.equal(distant.status, 2);
  assert.match(distant.stderr, /^Unknown option --zzzzzzzz\. Run loadwise check --help/);
});

test('check directs misplaced fix options to the fix help without running an edit', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-fix-option-');
  for (const args of [['--apply'], ['check', '--dry-run'], ['check', '--id=123']]) {
    const result = run(directory, ...args);
    assert.equal(result.status, 2);
    assert.equal(result.stdout, '');
    assert.match(result.stderr, /^Unknown option --(?:apply|dry-run|id) for check\. Run loadwise fix --help/);
    assert.doesNotMatch(result.stderr, /Unexpected Loadwise error/);
  }
});

test('root and fix help pair the local preview with an equally scoped apply', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-help-');
  for (const args of [['--help'], ['fix', '--help']]) {
    const result = run(directory, ...args);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /loadwise fix --uncommitted +Preview.*\n +loadwise fix --uncommitted --apply/);
    if (args[0] === 'fix') assert.match(result.stdout, /--id applies .* without --apply\. Add --dry-run/);
  }
});

test('an unknown option on a checker, a checker subcommand or fix names that command help', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-checker-option-');
  const cases = [
    [['perf', '--watc'], /^Unknown option --watc\. Did you mean --watch\? Run loadwise perf --help/],
    [
      ['perf', 'traces', '--treshold'],
      /^Unknown option --treshold\. Did you mean --threshold\? Run loadwise perf traces --help/,
    ],
    [['maint', '--zzzzzzzz'], /^Unknown option --zzzzzzzz\. Run loadwise maint --help/],
    [['fix', '--aply'], /^Unknown option --aply\. Did you mean --apply\? Run loadwise fix --help/],
  ] as const;
  for (const [args, expected] of cases) {
    const result = run(directory, ...args);
    assert.equal(result.status, 2, args.join(' '));
    assert.match(result.stderr, expected);
    assert.doesNotMatch(result.stderr, /place it at the end|Unexpected Loadwise error/);
    assert.equal(result.stdout, '');
  }
});

test('--staged and --changed-since outside a Git repository fail with one usage line', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-no-git-');
  for (const [flags, flag] of [
    [['--staged'], '--staged'],
    [['--changed-since', 'main'], '--changed-since'],
  ] as const) {
    const result = run(directory, 'check', ...flags);
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, new RegExp(`^${flag} requires a Git repository`));
    assert.equal(result.stderr.trim().split('\n').length, 1, result.stderr);
  }
});

test('nearestMatch counts a swapped pair of neighbouring letters as one edit', () => {
  assert.equal(nearestMatch('chekc', ['fix', 'check']), 'check');
  assert.equal(nearestMatch('onyl', ['skip', 'only']), 'only');
  assert.equal(nearestMatch('qqqqqq', ['fix', 'check']), undefined);
});

test('nearestMatch includes the edit limit and keeps the first tie until a better match', () => {
  assert.equal(nearestMatch('abcdef', ['abc', 'abcdefgh']), 'abcdefgh');
  assert.equal(nearestMatch('check', ['cheek', 'checks']), 'cheek');
  assert.equal(nearestMatch('check', ['cheek', 'CHECK', 'check']), 'CHECK');
});

test('a refused command is reported as a usage error, without the crash report hint', (context) => {
  const directory = tempDirectory(context, 'loadwise-cli-usage-');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(path.join(directory, 'loadwise.config.jsonc'), '{}');
  const refused: [args: string[], message: RegExp][] = [
    [['agent', 'init', '--write-config'], /^loadwise\.config\.jsonc already exists\./],
    [['agent', 'init', '--edit-hooks', 'maybe'], /^--edit-hooks must be on or off\./],
    [['agent', 'init', '--print-config', '--hook'], /^Choose one starter configuration option/],
    [['fix', '--review'], /^--review saves an applied fix report/],
    [['fix', '--recipe', 'x', '--only', 'perf'], /^--recipe needs --all/],
    [['fix', '--polyglot-preview', 'abc', '--id', 'x'], /^--polyglot-preview needs the saved SHA-256/],
    [['fix', '--record-reversal'], /^--record-reversal requires an applied run/],
    [['fix', '--handoff', '--json'], /^--handoff prints Markdown/],
  ];
  for (const [args, message] of refused) {
    const result = run(directory, ...args);
    assert.equal(result.status, 2, args.join(' '));
    assert.match(result.stderr, message);
    assert.doesNotMatch(result.stderr, /Unexpected Loadwise error|report-crashes/, args.join(' '));
  }
});

test('the launcher and engine both document interactive edits and unused dismissals in check help', () => {
  const checkUsage = (file: string) =>
    fs
      .readFileSync(path.join(packageRoot, file), 'utf8')
      .match(/const checkUsage = `([^`]+)`/)?.[1]
      .replaceAll('\r\n', '\n');
  const engineHelp = checkUsage('engine/internal/checkrun/help.go');
  assert.ok(engineHelp);
  assert.match(engineHelp, /^ {2}--report-unused-dismissals /m);
  assert.match(engineHelp, /^ {2}--tui .*apply .*fixes/m);
  assert.equal(checkUsage('bin/loadwise.ts'), engineHelp);
});
