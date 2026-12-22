// `perf --watch`, `rel --watch` and `a11y --watch`: after every change the same command runs again in a child
// process, with the watcher, settling and process cleanup of `check --watch`. The child is marked as one scan of
// a watch, so it scans and reports once instead of watching. It is the Go engine where that can run the command
// (checkrun/standalone_watch.go), else Node.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import ts from 'typescript';
import { configFileName, loadConfig, loadSourceSettings, settingsFromConfig } from '../../shared/config.js';
import { resolveFormat } from '../../shared/formats/index.js';
import { findRepositoryRoot } from '../../shared/formats/finding-location.js';
import { childHeapFlags } from '../../shared/system/heap-limit.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { errorMessage } from '../../shared/cli-arguments.js';
import { resolveConfig } from '../projects.js';
import type { LoadedConfig } from '../../shared/types/settings.js';
import type { ScanResult } from '../../shared/types.js';
import type { EngineCommand } from '../analysis/source-pillars.js';
import type { ScanValues } from './cli-types.js';

const watchScanVariable = 'LOADWISE_INTERNAL_WATCH_SCAN';
// A file that does not parse is skipped with the compiler's diagnostic, which ends in its code.
const syntaxFailure = /\(TS\d+\)$/;

/** What the watching process hands each scan, because only it remembers what it started with. */
interface WatchScan {
  /** The project config found at start, so deleting it is an error instead of a switch to another one. */
  config: string;
  /** The Loadwise config that must exist, when the watch started from it. */
  requiredSettings?: string;
  /** Invalid new settings keep the previous ones, unless they also hold the query policy. */
  keepsPreviousSettings: boolean;
  previousSettings: LoadedConfig | null;
}

function currentWatchScan(): WatchScan | undefined {
  if (process.env[watchScanVariable] !== '1') return;
  return JSON.parse(fs.readFileSync(0, 'utf8'));
}

function requireWatchedConfig({ config }: WatchScan): void {
  if (!fs.existsSync(config)) throw new Error('Project config does not exist: ' + config);
  if (ts.readConfigFile(config, ts.sys.readFile).config?.references?.length)
    throw new Error('Watch a leaf project with -p. This config contains project references.');
}

/** A half-written file fails the whole refresh, so its findings do not look fixed while it is being typed. */
function requireParsedSources({ skippedFiles = [] }: Pick<ScanResult, 'skippedFiles'>): void {
  const unparsed = skippedFiles.filter(({ reason }) => syntaxFailure.test(reason));
  if (unparsed.length) throw new Error(unparsed.map(({ reason }) => reason).join('\n'));
}

function watchScanSettings(scan: WatchScan, values: Pick<ScanValues, 'ignore'>, directory: string) {
  try {
    return loadSourceSettings({ ignore: values.ignore, 'loadwise-config': scan.requiredSettings }, directory);
  } catch (error) {
    if (!scan.keepsPreviousSettings) throw error;
    console.error('Keeping previous watch settings: ' + terminalSafe(errorMessage(error)));
    return settingsFromConfig(scan.previousSettings ?? undefined, values.ignore);
  }
}

// Extended configs can live in node_modules or outside the repository, where the folder watch does not look.
function extendedTsconfigs(config: string): string[] {
  try {
    const source = ts.readJsonConfigFile(config, ts.sys.readFile);
    const host = { ...ts.sys, readDirectory: () => [] };
    ts.parseJsonSourceFileConfigFileContent(source, host, path.dirname(config), undefined, config);
    return source.extendedSourceFiles ?? [];
  } catch {
    // The scan reports what is wrong with the config, and the folder watch sees its repair.
    return [];
  }
}

// Imports reach sibling packages, so the whole repository is watched. A repository at the home folder
// (dotfiles) would be far more than the project.
function watchedRoot(projectDirectory: string): string {
  const root = findRepositoryRoot(projectDirectory);
  return root === os.homedir() ? projectDirectory : root;
}

async function watchSource(
  args: readonly string[],
  values: ScanValues,
  { command }: EngineCommand,
  policyFilename: string | undefined,
): Promise<number> {
  if (process.env.LOADWISE_EDITOR_SCAN === '1' && process.env.LOADWISE_EDITOR_WATCH_EVENTS === '1') {
    // An older language server expects one report for every checker; it rescans by itself when this exits.
    throw new Error('This Loadwise version has no editor watcher. Rescanning after each change instead.');
  }
  const directory = values.projectDirectory;
  const config = resolveConfig(values.project ?? '.');
  const settingsFilename = values.settings.filename ?? path.join(directory, configFileName);
  const requiredSettings = settingsFilename === policyFilename ? settingsFilename : values['loadwise-config'];
  let previousSettings: LoadedConfig | null = null;
  let settingsChain: string[] = [];
  function rememberSettings(): void {
    const attempted: string[] = [];
    try {
      const loaded = loadConfig({
        directory,
        explicit: requiredSettings,
        onParent: (filename) => attempted.push(filename),
      });
      previousSettings = loaded ?? null;
      settingsChain = attempted;
    } catch {
      // Keep watching the last valid chain and any new parent, so their repair triggers a scan.
      settingsChain = [...settingsChain, ...attempted];
    }
  }
  // Loaded here so one-shot scans do not load the watcher.
  const { watchCheck } = await import('../../shared/check-watch.js');
  await watchCheck({
    args,
    directory: watchedRoot(directory),
    format: resolveFormat(values) === 'json' ? 'json' : 'text',
    dependencyFiles: [settingsFilename, policyFilename, config].filter((file) => file !== undefined),
    inheritedConfigFiles: () => {
      rememberSettings();
      return [...settingsChain, ...extendedTsconfigs(config)];
    },
    scanner: {
      command,
      nodeArgs: [...childHeapFlags(), ...process.execArgv],
      env: { [watchScanVariable]: '1' },
      input: () => {
        const scan: WatchScan = {
          config,
          requiredSettings,
          keepsPreviousSettings: settingsFilename !== policyFilename,
          previousSettings,
        };
        return JSON.stringify(scan);
      },
    },
  });
  return 0;
}

/** An error of one scan: the watch goes on, so it is printed like any other watch message. */
function reportWatchScanError(error: unknown): number {
  console.error(terminalSafe(errorMessage(error)));
  return 2;
}

export {
  currentWatchScan,
  reportWatchScanError,
  requireParsedSources,
  requireWatchedConfig,
  watchScanSettings,
  watchSource,
};
export type { WatchScan };
