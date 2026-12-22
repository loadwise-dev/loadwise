import type { WorkspaceSourceOwnership } from '../analysis/source-inputs.js';
import type { Finding } from '../../shared/types.js';
import type { BaselineRunOptions } from '../../shared/types/baseline.js';
import type { SourceReportResult, SourceReportValues } from '../../shared/types/source-report.js';
import type { PerformancePolicy } from '../types/performance-policy.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';
import type { SourceCommand } from '../types/source-command.js';
import type { ChangedScope, ScanSettings, SourceScanValues } from '../types/source-scan-values.js';

export type PrintLine = (line: string) => void;

/**
 * A workspace package as the report names it: its name and its folder relative to the working
 * directory.
 */

interface WorkspacePackageSummary {
  name: string;
  directory: string;
}

/** The packages of a monorepo scan, with the config each is checked with. */

export interface WorkspaceTarget {
  directory: string;
  readOnly?: true;
  /** Package configs, and the root directory itself when its own config is checked beside them. */
  configs: string[];
  ownership?: WorkspaceSourceOwnership;
  /** Sources of the packages without a config, checked with the standalone defaults. */
  standaloneFiles: string[];
  /** Overrides the default reliability sweep when standalone sources are already inventoried. */
  standaloneScope?: string[];
  skippedSources: string[];
  packages: WorkspacePackageSummary[];
}

/** Where a scan reads its policy from, and how to read it again in watch mode. */

export interface PolicySource {
  filename: string | undefined;
  read(): PerformancePolicy | undefined;
}

/**
 * What a perf scan produces before it is printed: the shared report fields and the engine.
 */

export interface PerformanceScanResult extends SourceReportResult {
  engine?: string;
}

/** The parsed flags once the scan has added its settings and the folder that names the project. */

export interface ScanValues extends SourceScanValues {
  projectDirectory: string;
}

/**
 * The members of the parsed flags that printing reads; `loadwise perf polyglot` supplies only some
 * of them.
 */

export interface PrintValues extends Omit<SourceReportValues, 'projectDirectory' | 'settings'> {
  settings: ScanSettings;
  projectDirectory?: string;
  /** The pillar the report belongs to; `loadwise rel` reports reliability. */
  sourcePillar?: 'performance' | 'reliability' | 'accessibility';
}

export interface SourceCodeOptions {
  allowNoSourceFiles?: boolean;
  project?: string | string[];
  ownership?: WorkspaceSourceOwnership;
  files: string[];
  standaloneFiles?: readonly string[];
  /** Folders eligible for the reliability sweep when scanning a workspace. */
  standaloneScope?: readonly string[];
  standaloneExcluded?: readonly string[];
  policy?: PerformancePolicy;
  onlyFiles?: (filename: string) => boolean;
  analyzers?: SourceAnalyzer[];
  /** Leaves out the files no program holds. */
  programsOnly?: boolean;
}

export type FindingsReporter = (result: PerformanceScanResult, values: PrintValues) => Finding[];

export type ExitCodeReporter = (result: PerformanceScanResult, values: PrintValues) => number | Promise<number>;

export interface PillarOutput {
  findingCount?: number;
  code: number;
  stdout: string;
}

export interface CheckWithPillarsInput {
  values: ScanValues;
  positionals: string[];
  policy: PerformancePolicy | undefined;
  scope: ChangedScope | undefined;
  workspace: WorkspaceTarget | undefined;
  project: string | undefined;
  baselineOptions: BaselineRunOptions;
  inferredFiles: string[] | undefined;
  /** The checkers that share the pass, in report order. */
  commands: SourceCommand[];
  /** Markup files named on the command line, which accessibility reads beside the program. */
  markupFiles: readonly string[];
}

export interface ScanSourceInput {
  values: ScanValues;
  positionals: string[];
  workspace: WorkspaceTarget | undefined;
  inferredFiles: string[] | undefined;
  policy: PerformancePolicy | undefined;
  scope: ChangedScope | undefined;
  engine: string;
  report: ExitCodeReporter | FindingsReporter;
  /** The analyzers of a terminal report; the editor's reporter always runs every source pillar. */
  analyzers: SourceAnalyzer[];
  /** Accessibility without a program to analyze: only markup files are read. */
  skipProgram: boolean;
  allowNoSourceFiles: boolean;
}
