import { execFile } from 'node:child_process';
import fs from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { packagePath } from '../lib/shared/package-root.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { runPool, validCorpusName } from './score-corpus-runner.js';

interface Pin {
  name: string;
  url: string;
  commit: string;
}

const exec = promisify(execFile);
const GIT_TIMEOUT_MS = 10 * 60 * 1000;
// Let Git stop an idle HTTP transfer before the overall command deadline.
const HTTP_STALL_LIMIT = { GIT_HTTP_LOW_SPEED_LIMIT: '1', GIT_HTTP_LOW_SPEED_TIME: '120' };

async function git(cwd: string, args: string[]): Promise<string> {
  const { stdout } = await exec('git', args, {
    cwd,
    windowsHide: true,
    timeout: GIT_TIMEOUT_MS,
    env: { ...process.env, ...HTTP_STALL_LIMIT, GIT_TERMINAL_PROMPT: '0', GCM_INTERACTIVE: 'never' },
  });
  return stdout.trim();
}

function validPin(value: unknown): value is Pin {
  return (
    isRecord(value) &&
    validCorpusName(value.name) &&
    typeof value.url === 'string' &&
    /^https:\/\/github\.com\/[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\.git$/.test(value.url) &&
    typeof value.commit === 'string' &&
    /^[0-9a-f]{40}$/.test(value.commit)
  );
}

// Network waits can overlap without running multiple large compiler processes together.
// Each task owns a new directory. Never reuse a checkout left by an earlier run.
export async function prepareCorpus(root: string, manifest: unknown, run = git): Promise<void> {
  const repos: unknown = isRecord(manifest) ? manifest.repos : undefined;
  if (!Array.isArray(repos) || !repos.length || !repos.every(validPin)) throw new Error('Invalid corpus manifest.');
  if (new Set(repos.map(({ name }) => name)).size !== repos.length) throw new Error('Duplicate corpus directory.');
  fs.mkdirSync(root);
  await runPool(
    repos.map(({ name, url, commit }) => async () => {
      const directory = path.join(root, name);
      fs.mkdirSync(directory);
      await run(directory, ['init', '--quiet']);
      await run(directory, ['fetch', '--quiet', '--no-tags', '--depth=1', url, commit]);
      await run(directory, ['checkout', '--quiet', '--detach', commit]);
      if ((await run(directory, ['rev-parse', 'HEAD'])) !== commit)
        throw new Error('Checkout does not match pin for ' + name);
    }),
    3,
  );
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  const holdout = process.argv.length === 3 && process.argv[2] === '--holdout';
  if (process.argv.length > 2 && !holdout) throw new Error('The corpus is always prepared in the temporary directory.');
  const root = path.join(tmpdir(), holdout ? 'loadwise-holdout' : 'loadwise-corpus');
  await prepareCorpus(root, parseJsonFile(packagePath('bench', 'corpus', holdout ? 'holdout' : '', 'manifest.json')));
}
