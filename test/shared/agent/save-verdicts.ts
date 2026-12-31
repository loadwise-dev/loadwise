import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { createTempDirectory, removeTempDirectory } from '../temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

function agent(directory: string, ...args: string[]) {
  const result = spawnSync(process.execPath, [bin, 'agent', ...args], { cwd: directory, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

/** A decision as `agent verify --save` takes it and `agent history` returns it. */
export interface ReviewOutcome {
  id: string;
  checker: string;
  ruleId: string;
  file: string;
  line?: number;
  column?: number;
  status: string;
  evidence?: string;
  lineHash?: string;
  contextHash?: string;
}

/** The folder of a project root's history in the isolated state folder; agent sessions add a suffix. */
export function historyDirectory(root: string, suffix = ''): string {
  const state = process.env[process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME'];
  assert.ok(state, 'isolateHistory() sets the state folder');
  const identity = createHash('sha256').update(fs.realpathSync.native(root)).digest('hex');
  return path.join(state, 'loadwise', 'review-history', identity + suffix);
}

/** Turns history on for a project, as an opt-in does. */
export function enableHistory(root: string, suffix = ''): void {
  fs.mkdirSync(historyDirectory(root, suffix), { recursive: true, mode: 0o700 });
}

/** Saves the decisions with `loadwise agent verify --save` and returns how many were new. */
export function saveVerdicts(directory: string, outcomes: readonly ReviewOutcome[]): number {
  const reports = createTempDirectory('loadwise-verdicts-');
  try {
    const write = (name: string, contents: object) => {
      const file = path.join(reports, name);
      fs.writeFileSync(file, JSON.stringify(contents));
      return file;
    };
    const decisions = outcomes.map(({ checker, id, status, evidence }) => ({ checker, id, status, evidence }));
    const findings = outcomes.map((outcome) => ({ ...outcome, status: undefined, evidence: undefined }));
    const saved = agent(
      directory,
      'verify',
      '--save',
      '--outcomes',
      write('outcomes.json', { outcomes: decisions }),
      write('before.json', { findings }),
    );
    return saved.saved;
  } finally {
    removeTempDirectory(reports);
  }
}

/** Forgets the decisions a `loadwise agent forget` selector such as `--rule open-redirect` names. */
export function forgetVerdicts(directory: string, ...selector: string[]): number {
  return agent(directory, 'forget', ...selector).forgotten;
}

export function revokeVerdict(directory: string, id: string): number {
  return agent(directory, 'verdicts', 'revoke', id).revoked;
}

/** The verdicts that hold findings back, as `loadwise agent verdicts list` shows them. */
export function listVerdicts(
  directory: string,
  ...selector: string[]
): { id: string; ruleId: string; status: string; file: string; line?: number }[] {
  return agent(directory, 'verdicts', 'list', '--json', ...selector).verdicts;
}

export function verdictStats(
  directory: string,
): { ruleId: string; reviewed: number; falsePositive: number; verified: number; falsePositiveRate: number }[] {
  return agent(directory, 'verdicts', 'stats', '--json').rules;
}

export function verdictHistory(
  directory: string,
  ...checkers: string[]
): { enabled: boolean; reviews: ReviewOutcome[] } {
  return agent(directory, 'history', ...checkers);
}
