import fs from 'node:fs';
import path from 'node:path';
import { configFileName, jsoncConfigFileName, loadConfig } from './config.js';
import { coveringConfig } from './covering-config.js';
import { readTsconfig } from './tsconfig-reading.js';
import type { LoadedConfig } from './types/settings.js';
import { projectConfig } from './workspaces.js';

function extendedCompilerFiles(config: string): string[] {
  try {
    // A compiler query lists the whole project. Avoid it when inheritance is impossible.
    // Let the compiler interpret escaped keys and non-UTF-8 inputs.
    if (!/extends|\\|\0/.test(fs.readFileSync(config, 'utf8'))) return [];
  } catch {
    // Preserve the compiler's handling of a missing or unreadable config.
  }
  return readTsconfig(config).extendedFiles;
}

/** Config files and rule packs may sit outside the watched tree or behind symlinks. */
function watchConfig(directory: string, explicit: string | undefined) {
  const files =
    explicit === undefined
      ? [configFileName, jsoncConfigFileName].map((name) => path.join(directory, name))
      : [path.resolve(explicit)];
  let previousSettings: LoadedConfig | null = null;
  let lastValid: string[] = [];
  function dependencies(): string[] {
    const attempted: string[] = [];
    try {
      previousSettings =
        loadConfig({ directory, explicit, onDependency: (filename) => attempted.push(filename) }) ?? null;
      lastValid = attempted;
      return attempted;
    } catch {
      // Keep the last valid chain and the broken dependencies so their repair triggers a scan.
      return [...lastValid, ...attempted];
    }
  }
  function dependenciesForCheck(): string[] {
    const inherited = dependencies();
    const local = projectConfig(directory);
    if (local) return [...inherited, ...extendedCompilerFiles(local)];
    const tracked = [...inherited];
    const compiler = coveringConfig(directory, tracked);
    // A source child reads the covering package's policy unless --config overrides it.
    if (compiler && explicit === undefined) {
      const owner = watchConfig(path.dirname(compiler), undefined);
      tracked.push(...owner.files, ...owner.dependencies());
    }
    return tracked;
  }
  return {
    files,
    dependencies,
    dependenciesForCheck,
    get previousSettings() {
      return previousSettings;
    },
  };
}

export { watchConfig };
