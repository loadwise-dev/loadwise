// Everything a command loads only when the TypeScript engine runs it: LOADWISE_ENGINE=js, --engine js, --native, a
// command the Go engine hands over, or a platform without an engine binary. It is removed together with that engine,
// and nothing else may import the checker CLIs, the scan of `check` or the bundled compiler on a command's normal path.
import { createRequire } from 'node:module';
import path from 'node:path';
import type * as TypeScript from 'typescript';
import type { TsconfigReading } from './tsconfig-reading.js';
import type { ChildRun } from './types/checker-run.js';
import type { parseCheckArgs } from './check-args.js';

type CheckerMain = (args: string[]) => Promise<number> | number;

const require = createRequire(import.meta.url);

/** The `main` of a checker's CLI; `command` is one of perf, rel, maint, sec and a11y. */
async function checkerMain(command: string): Promise<CheckerMain> {
  if (command === 'perf') return (await import('../performance/cli.js')).main;
  if (command === 'rel') return (await import('../reliability/cli.js')).main;
  if (command === 'maint') return (await import('../maintainability/cli.js')).main;
  if (command === 'sec') return (await import('../security/cli.js')).main;
  return (await import('../accessibility/cli.js')).main;
}

async function runNodeCheck(args: readonly string[], usage: string): Promise<number> {
  return (await import('./check.js')).runCheck(args, usage);
}

async function scanForFixesWithNode(options: ReturnType<typeof parseCheckArgs>, fixSelection: string) {
  return (await import('./check.js')).scanForFixesWithNode(options, fixSelection);
}

/** The full scan `baseline prune` compares the baseline with. */
async function scanForPruneWithNode(options: ReturnType<typeof parseCheckArgs>) {
  const { values } = options;
  return (await import('./check.js')).scanCheck({
    ...options,
    format: 'json',
    baselineOptions: {},
    values: { ...values, 'include-contextual': true },
  });
}

/** A checker child whose report is replayed from the scan cache for an unchanged project. */
async function cachedCheckerRun(args: readonly string[], cwd: string): Promise<ChildRun> {
  const [{ cachedRun }, { spawnChecker }] = await Promise.all([
    import('./analysis/scan-cache.js'),
    import('./reporting/spawn-checker.js'),
  ]);
  return cachedRun(args, cwd, (receiveFingerprint, sourceWatch, workingTreeListing) =>
    spawnChecker(args, cwd, receiveFingerprint, sourceWatch, undefined, workingTreeListing),
  );
}

function compilerTsconfig(config: string): TsconfigReading {
  const ts: typeof TypeScript = require('typescript');
  // An uninstalled base config still leaves the include list readable.
  const parsed = ts.getParsedCommandLineOfConfigFile(
    config,
    {},
    { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
  );
  return {
    files: parsed?.fileNames ?? null,
    extendedFiles: extendedConfigs(ts, config),
    hasReferences: Boolean(ts.readConfigFile(config, ts.sys.readFile).config?.references?.length),
  };
}

function extendedConfigs(ts: typeof TypeScript, config: string): string[] {
  try {
    const source = ts.readJsonConfigFile(config, ts.sys.readFile);
    const host = { ...ts.sys, readDirectory: () => [] };
    ts.parseJsonSourceFileConfigFileContent(source, host, path.dirname(config), undefined, config);
    return source.extendedSourceFiles ?? [];
  } catch {
    return [];
  }
}

export { cachedCheckerRun, checkerMain, compilerTsconfig, runNodeCheck, scanForFixesWithNode, scanForPruneWithNode };
export type { CheckerMain };
