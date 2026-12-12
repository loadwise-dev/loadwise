import path from 'node:path';
import { scanResponse } from './reporting/scan-response.js';
import { optionArguments } from './system/shell-argument.js';
import { isProjectDirectory } from './system/project-directory.js';
import type { ScanOptions, ScanResult } from '../../types/scan.js';

function scanArguments({
  checkers,
  config,
  workspace = [],
  staged,
  uncommitted,
  changedSince,
  confidence,
  includeContextual,
}: ScanOptions): string[] {
  return [
    ...(checkers ? optionArguments('--only', checkers.join(',')) : []),
    ...(config === undefined ? [] : optionArguments('--config', config)),
    ...workspace.flatMap((selector) => optionArguments('--workspace', selector)),
    ...(staged ? ['--staged'] : []),
    ...(confidence ? ['--confidence'] : []),
    ...(includeContextual ? ['--include-contextual'] : []),
    ...(uncommitted ? ['--uncommitted'] : []),
    ...(changedSince === undefined ? [] : optionArguments('--changed-since', changedSince)),
  ];
}

export async function scan(options: ScanOptions = {}): Promise<ScanResult> {
  if (
    !options ||
    typeof options !== 'object' ||
    Array.isArray(options) ||
    [options.directory, options.config, options.changedSince].some(
      (value) => value !== undefined && typeof value !== 'string',
    ) ||
    [options.staged, options.uncommitted, options.confidence, options.includeContextual].some(
      (value) => value !== undefined && typeof value !== 'boolean',
    ) ||
    [options.checkers, options.workspace].some(
      (values) => values !== undefined && (!Array.isArray(values) || values.some((value) => typeof value !== 'string')),
    )
  )
    return {
      status: 'invalid-input',
      exitCode: 2,
      notes: 'Expected scan options with string paths, lists of names and boolean scope and reporting flags.',
    };
  const root = path.resolve(options.directory ?? process.cwd());
  if (!(await isProjectDirectory(root)))
    return { status: 'invalid-input', exitCode: 2, notes: 'Expected a project directory.' };
  const args = scanArguments({
    ...options,
    config: options.config === undefined ? undefined : path.resolve(root, options.config),
  });
  const { spawnChecker } = await import('./reporting/spawn-checker.js');
  const { code, stdout, stderr } = await spawnChecker(['check', '--json', ...args], root);
  const notes = stderr.trim();
  if (!stdout.trim()) {
    // A checker can stop before emitting JSON. Only a failed CLI argument/config check establishes invalid input.
    const { parseCheckArgs } = await import('./check.js');
    try {
      parseCheckArgs(['--json', ...args, root]);
    } catch (error) {
      return { status: 'invalid-input', exitCode: 2, notes: notes || String(error) };
    }
    return { status: 'incomplete', exitCode: 2, report: null, notes };
  }
  return scanResponse(code, stdout, notes, options.checkers);
}
