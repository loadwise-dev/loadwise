import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { cliEntryPath } from '../../../lib/shared/package-root.js';
import { withReviewFirstOptIn } from '../../shared/show-review-first.js';
import { tempProject } from '../../shared/temp-project.js';
import type { CleanupContext, ProjectFiles } from '../../shared/temp-project.js';
import type { Finding } from '../../../lib/shared/types.js';

export function runCli(root: string, args: readonly string[]) {
  return spawnSync(process.execPath, [cliEntryPath, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
}

/** Every finding of a complete scan, including contextual ones and rules hidden by default. */
export function scanDirectory(root: string, checker = 'perf'): Finding[] {
  const result = runCli(root, [checker, '-p', '.', '--json', '--include-contextual']);
  assert.ok(result.status === 0 || result.status === 1, result.stderr || result.stdout);
  const report: { findings: Finding[] } = JSON.parse(result.stdout);
  return report.findings;
}

export function scanProject(context: CleanupContext, files: ProjectFiles, checker = 'perf') {
  const root = tempProject(context, withReviewFirstOptIn(files));
  return { root, findings: scanDirectory(root, checker) };
}

/** `file:line` of each finding of one rule, sorted, so that many cases of one scan read as one list. */
export function locations(findings: readonly Finding[], ruleId: string): string[] {
  return findings
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ file, line }) => `${file?.replaceAll('\\', '/')}:${line}`)
    .sort((left, right) => left.localeCompare(right, 'en', { numeric: true }));
}
