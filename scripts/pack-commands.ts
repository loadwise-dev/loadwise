import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { reportNames } from '../lib/shared/reporting/checker-names.js';
import { recognizedCommands } from '../lib/shared/check-options.js';
import { agentCommands, checkAgentCommands } from './pack-agent-smoke.js';
import { checkerCommands, checkCheckerCommands } from './pack-checker-smoke.js';
import { editorCommands, checkEditorCommands } from './pack-editor-smoke.js';

type Run = (args: string[], expected?: number, cwd?: string) => string;

const checkers = Object.keys(reportNames);
const shells = ['bash', 'zsh', 'fish', 'powershell'];
const covered = new Set([
  'check',
  ...checkers,
  'fix',
  'explain',
  'report-fp',
  'lsp',
  'editor',
  'agent',
  'completion',
  ...shells.map((shell) => 'completion ' + shell),
  ...agentCommands,
  ...checkerCommands.map((command) => command.split(' ').slice(0, 2).join(' ')),
  ...editorCommands,
]);

// A new command needs an installed-package exercise, even if its help still works.
export function verifyCommandCoverage(command: string, help: string): void {
  assert(covered.has(command), 'Missing installed CLI test for ' + command);
  const children = new RegExp('^\\s*(?:Usage:\\s*)?loadwise ' + command + ' ([a-z][a-z0-9-]*)(?=\\s|$)', 'gm');
  for (const [, child] of help.matchAll(children)) {
    const name = command + ' ' + child;
    assert(covered.has(name), 'Missing installed CLI test for ' + name);
  }
  if (command === 'completion') {
    assert.deepEqual(
      help
        .match(/completion <([^>]+)>/)?.[1]
        .split('|')
        .sort(),
      [...shells].sort(),
    );
  }
}

function checkHelp(run: Run): void {
  for (const command of recognizedCommands) {
    if (command.startsWith('-')) continue;
    const help = run([command, '--help']);
    assert.match(help, /Usage:/i, command + ' --help');
    verifyCommandCoverage(command, help);
  }
  for (const flag of ['-h', '--help']) assert.match(run([flag]), /Usage: loadwise/);
  assert.equal(run(['-v']).trim(), run(['--version']).trim());
}

function checkFix(project: string, run: Run): void {
  const source = path.join(project, 'src', 'orders.ts');
  const original = fs.readFileSync(source, 'utf8');
  assert.match(run(['fix']), /array-repeated-find/);
  assert.equal(fs.readFileSync(source, 'utf8'), original, 'fix preview edited the fixture');
  const apply = ['fix', '--only', 'perf', '--apply', '--json'];
  const preview = JSON.parse(run([...apply, '--dry-run']));
  assert.equal(preview.dryRun, true);
  assert.equal(preview.changedFiles, 1);
  assert.equal(fs.readFileSync(source, 'utf8'), original, 'dry run edited the fixture');
  const applied = JSON.parse(run(apply));
  assert.equal(applied.dryRun, false);
  assert.equal(applied.changedFiles, 1);
  assert.match(fs.readFileSync(source, 'utf8'), /new Map/);
}

export async function checkInstalledCommands(
  project: string,
  run: Run,
  rules: Record<(typeof reportNames)[keyof typeof reportNames], string>,
): Promise<void> {
  checkHelp(run);
  const clean = fs.mkdtempSync(path.join(project, 'clean-'));
  fs.writeFileSync(path.join(clean, 'package.json'), '{"private":true}');
  fs.writeFileSync(path.join(clean, 'index.js'), 'export const answer = 42;');
  assert.match(run(['check'], 0, clean), /Total: 0 findings/);
  run(['check', '--invalid-smoke-option'], 2, clean);
  for (const args of [[], ['check']]) {
    const report = run(args, 1);
    for (const rule of Object.values(rules)) assert(report.includes(rule), 'Text report missing ' + rule);
  }
  for (const [checker, name] of Object.entries(reportNames)) {
    // The fixture's maintainability findings are below its default failure threshold.
    const report = JSON.parse(run([checker, '--json'], checker === 'maint' ? 0 : 1));
    assert(
      report.findings.some((finding: { ruleId: string }) => finding.ruleId === rules[name]),
      checker + ' missing ' + rules[name],
    );
  }
  const rule = 'array-repeated-find';
  assert.match(run(['explain', rule]), /array-repeated-find/);
  assert.match(run(['explain', '--list']), /array-repeated-find/);
  assert.match(run(['report-fp', '--rule', rule]), /github\.com\/loadwise-dev\/loadwise\/issues\/new/);
  for (const shell of shells) assert.match(run(['completion', shell]), /loadwise/i);
  checkFix(project, run);
  checkCheckerCommands(project, run);
  await checkEditorCommands(project, run);
  checkAgentCommands(project, run);
}
