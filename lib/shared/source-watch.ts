// `perf --watch`, `rel --watch` and `a11y --watch`: after every change the same command runs again in a child
// process, with the watcher, settling and process cleanup of `check --watch`. The child is the Go engine, marked as one scan
// of a watch (checkrun/standalone_watch.go).
import os from 'node:os';
import path from 'node:path';
import { configFileName, loadConfig } from './config.js';
import { resolveFormat } from './formats/index.js';
import { findRepositoryRoot } from './formats/finding-location.js';
import { resolveConfig } from './covering-config.js';
import { readTsconfig } from './tsconfig-reading.js';
import type { LoadedConfig } from './types/settings.js';
import type { SourceScanValues } from '../performance/types/source-scan-values.js';

const watchScanVariable = 'LOADWISE_INTERNAL_WATCH_SCAN';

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

// Imports reach sibling packages, so the whole repository is watched. A repository at the home folder
// (dotfiles) would be far more than the project.
function watchedRoot(projectDirectory: string): string {
  const root = findRepositoryRoot(projectDirectory);
  return root === os.homedir() ? projectDirectory : root;
}

async function watchSource(
  command: 'perf' | 'rel' | 'a11y',
  args: readonly string[],
  values: SourceScanValues,
  policyFilename: string | undefined,
): Promise<number> {
  if (process.env.LOADWISE_EDITOR_SCAN === '1' && process.env.LOADWISE_EDITOR_WATCH_EVENTS === '1') {
    // An older language server expects one report for every checker; it rescans by itself when this exits.
    throw new Error('This Loadwise version has no editor watcher. Rescanning after each change instead.');
  }
  const directory = values.projectDirectory;
  const config = resolveConfig(values.project ?? '.');
  const schema = values.schema === undefined ? undefined : path.resolve(values.schema);
  const settingsFilename = values.settings.filename ?? path.join(directory, configFileName);
  const requiredSettings = settingsFilename === policyFilename ? settingsFilename : values['loadwise-config'];
  let previousSettings: LoadedConfig | null = null;
  let validSettingsChain: string[] = [];
  function rememberSettings(): string[] {
    const attempted: string[] = [];
    try {
      const loaded = loadConfig({
        directory,
        explicit: requiredSettings,
        onParent: (filename) => attempted.push(filename),
      });
      previousSettings = loaded ?? null;
      validSettingsChain = attempted;
      return attempted;
    } catch {
      // Keep watching the last valid chain and any new parent, so their repair triggers a scan.
      return [...validSettingsChain, ...attempted];
    }
  }
  // Loaded here so one-shot scans do not load the watcher.
  const { watchCheck } = await import('./check-watch.js');
  return watchCheck({
    args,
    directory: watchedRoot(directory),
    format: resolveFormat(values) === 'json' ? 'json' : 'text',
    dependencyFiles: [settingsFilename, policyFilename, config, schema].filter((file) => file !== undefined),
    inheritedConfigFiles: () => {
      // Extended configs can live in node_modules or outside the repository, where the folder watch does not look.
      // The scan reports what is wrong with a config, and the folder watch sees its repair.
      return [...rememberSettings(), ...readTsconfig(config).extendedFiles];
    },
    scanner: {
      command,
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
}

export { watchSource };
