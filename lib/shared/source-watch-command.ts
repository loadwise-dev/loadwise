// `perf --watch`, `rel --watch` and `a11y --watch`: the checks made before the watch starts. Each refresh is then the
// engine's own scan (lib/shared/source-watch.ts).
import fs from 'node:fs';
import path from 'node:path';
import { extractBaselineFlags } from './reporting/baseline.js';
import { parseCommand, showHelp, performanceUsage } from './cli-arguments.js';
import { loadSourceSettings } from './config.js';
import { resolveConfig } from './covering-config.js';
import { loadSnapshot } from './schema-snapshot-file.js';
import { sourceCheckOptions, validateWatchOptions } from './source-options.js';
import { sourcePolicy } from './source-policy.js';
import { watchSource } from './source-watch.js';
import { accessibilityUsage } from './usage/accessibility.js';
import { reliabilityUsage } from './usage/reliability.js';
import { CliUsageError } from './system/sentry.js';
import { discoverWorkspaces, projectConfig } from './workspaces.js';
import { chooseWorkspaces, noteUncheckedWorkspaces } from './workspace-choice.js';
import type { SourceCheckValues } from '../performance/types/source-check-values.js';

const watchedUsages = {
  perf: performanceUsage,
  rel: reliabilityUsage,
  a11y: accessibilityUsage,
} as const;

type WatchedCommand = keyof typeof watchedUsages;

function isWatchedCommand(command: string): command is WatchedCommand {
  return Object.hasOwn(watchedUsages, command);
}

/** A watch follows one project config, so a monorepo root that would scan several packages is refused. */
function requireOneProject({ project, workspace }: Pick<SourceCheckValues, 'project' | 'workspace'>): void {
  const directory = path.resolve(project ?? '.');
  if (!fs.statSync(directory, { throwIfNoEntry: false })?.isDirectory()) {
    if (workspace.length) throw new CliUsageError('--workspace needs a monorepo directory.');
    return;
  }
  if (!workspace.length && projectConfig(directory)) return;
  const discovered = discoverWorkspaces(directory, workspace);
  const { chosen, unchecked } = chooseWorkspaces(directory, discovered, { ...discovered, keepsSource: () => true });
  noteUncheckedWorkspaces(unchecked);
  if (chosen.length) throw new CliUsageError('--watch needs one project config, not a monorepo.');
  if (workspace.length)
    throw new CliUsageError('--workspace found no workspace package with JavaScript or TypeScript.');
}

async function runSourceWatch(command: WatchedCommand, args: readonly string[]): Promise<number> {
  const { args: sourceArgs, ...baselineFlags } = extractBaselineFlags(args);
  const { values: parsed, positionals } = parseCommand(sourceArgs, sourceCheckOptions);
  if (parsed.help) return showHelp(watchedUsages[command]);
  validateWatchOptions(parsed, positionals, baselineFlags);
  if (parsed.staged || parsed['changed-since'] !== undefined) {
    if (parsed.staged && parsed['changed-since'] !== undefined)
      throw new CliUsageError('Choose either --staged or --changed-since.');
    throw new CliUsageError('--staged and --changed-since cannot be combined with explicit files, --watch or --fix.');
  }
  if (parsed.schema !== undefined) loadSnapshot(path.resolve(parsed.schema));
  requireOneProject(parsed);
  const directory = path.dirname(resolveConfig(parsed.project ?? '.'));
  const values = {
    ...parsed,
    settings: loadSourceSettings(parsed, directory),
    projectDirectory: directory,
  };
  const policy = sourcePolicy(parsed.policy, values.settings);
  // An unreadable policy stops the watch before it starts.
  policy.read();
  return watchSource(command, sourceArgs, values, policy.filename);
}

export { isWatchedCommand, runSourceWatch };
