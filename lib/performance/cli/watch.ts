import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { withNextEnvInventory } from '../../shared/analysis/next-env-config.js';
import {
  analysisOptions,
  analyzeProgram,
  accessibilityAnalyzer,
  diagnosticText,
  reliabilityAnalyzers,
  resolveConfig,
} from '../projects.js';
import type { BuilderProgram, Diagnostic, Program, WatchOfConfigFile } from 'typescript';
import type { SkippedFile } from '../../shared/types.js';
import type { PerformancePolicy } from '../types/performance-policy.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';

/** The settings and policy files being watched, re-read on every refresh. */
interface WatchPolicySource {
  filename: string | undefined;
  settingsFilename?: string;
  read(): PerformancePolicy | undefined;
}

interface WatchCallbacks {
  /** `security` is the separate pass of `securityAnalyzer`, when one is given. */
  onResult(result: ReturnType<typeof analyzeProgram>, security?: ReturnType<typeof analyzeProgram>): void;
  onError(error: unknown): void;
  policySource?: WatchPolicySource;
  securityAnalyzer?: SourceAnalyzer;
  /** The analyzers of the invoked checker; the editor's default shows every checker beside performance. */
  analyzers?: SourceAnalyzer[];
}

function watchProject(
  configPath: string | undefined,
  {
    onResult,
    onError,
    policySource,
    securityAnalyzer,
    analyzers = [...reliabilityAnalyzers, accessibilityAnalyzer],
  }: WatchCallbacks,
) {
  const config = resolveConfig(configPath ?? '.');
  const reportDiagnostic = (diagnostic: Diagnostic) => onError(new Error(diagnosticText(diagnostic)));
  const host = ts.createWatchCompilerHost(
    config,
    analysisOptions,
    ts.sys,
    ts.createAbstractBuilder,
    reportDiagnostic,
    () => {},
  );
  host.jsDocParsingMode = ts.JSDocParsingMode.ParseForTypeErrors;
  host.trace = () => {};
  // Keep the config watcher alive if an editor temporarily removes the project file.
  const readFile = host.readFile;
  host.readFile = (filename) => readFile(filename) ?? (path.resolve(filename) === config ? '{"files":[]}' : undefined);
  let program: Program | undefined;
  function refresh(): void {
    const currentProgram = program;
    if (!currentProgram) return;
    let result: ReturnType<typeof analyzeProgram>;
    let security: ReturnType<typeof analyzeProgram> | undefined;
    try {
      if (!ts.sys.fileExists(config)) throw new Error('Project config does not exist: ' + config);
      if (currentProgram.getProjectReferences()?.length) {
        throw new Error('Watch a leaf project with -p. This config contains project references.');
      }
      const configErrors = currentProgram.getConfigFileParsingDiagnostics();
      if (configErrors.length) throw new Error(configErrors.map(diagnosticText).join('\n'));
      const policy = policySource?.read();
      const nextEnvInputs = new Set<string>();
      // A file that fails to parse still fails the refresh; a rule that fails on one file skips only that file.
      const analyzerFailures: SkippedFile[] = [];
      result = withNextEnvInventory(
        () => analyzeProgram({ program: currentProgram, policy, analyzers, analyzerFailures }),
        nextEnvInputs,
      );
      updateNextEnvWatches(nextEnvInputs);
      if (!result.scannedFiles) throw new Error('No JavaScript or TypeScript source files to check.');
      if (analyzerFailures.length) result.skippedFiles = analyzerFailures;
      // A pass of its own reports exactly what `loadwise sec` finds, on the same Program and type checker. Every
      // refresh rechecks all files, so a change in one file also updates the taint findings of its importers.
      if (securityAnalyzer) {
        const securityFailures: SkippedFile[] = [];
        security = analyzeProgram({
          program: currentProgram,
          policy,
          analyzers: [securityAnalyzer],
          analyzerFailures: securityFailures,
        });
        if (securityFailures.length) security.skippedFiles = securityFailures;
      }
    } catch (error) {
      onError(error);
      return;
    }
    onResult(result, security);
  }
  host.afterProgramCreate = (builder) => {
    program = builder.getProgram();
    refresh();
  };
  // Poll these inputs so atomic replacements and newly created paths keep the same watcher.
  const watchedPolicyFiles = new Set(
    [policySource?.filename, policySource?.settingsFilename].filter((file) => file !== undefined),
  );
  function policyChanged(current: fs.Stats, previous: fs.Stats): void {
    if (current.nlink || previous.nlink) refresh();
  }
  const watchedNextEnvInputs = new Set<string>();
  for (const file of watchedPolicyFiles) fs.watchFile(file, { interval: 250 }, policyChanged);
  function updateNextEnvWatches(inputs: ReadonlySet<string>): void {
    for (const file of watchedNextEnvInputs) {
      if (inputs.has(file)) continue;
      fs.unwatchFile(file, policyChanged);
      watchedNextEnvInputs.delete(file);
    }
    for (const file of inputs) {
      if (watchedPolicyFiles.has(file) || watchedNextEnvInputs.has(file)) continue;
      fs.watchFile(file, { interval: 250 }, policyChanged);
      watchedNextEnvInputs.add(file);
    }
  }
  function unwatchPolicy(): void {
    for (const file of [...watchedPolicyFiles, ...watchedNextEnvInputs]) fs.unwatchFile(file, policyChanged);
  }
  let watcher: WatchOfConfigFile<BuilderProgram>;
  try {
    watcher = ts.createWatchProgram(host);
  } catch (error) {
    unwatchPolicy();
    throw error;
  }
  return {
    ...watcher,
    close() {
      unwatchPolicy();
      watcher.close();
    },
  };
}

export { watchProject };
