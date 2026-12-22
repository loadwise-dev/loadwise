import type { CheckerResult } from '../../../types/scan.js';
import type { Finding, ScanResult } from '../types.js';
import type { BaselineRunOptions } from './baseline.js';
import type { LoadwiseSettings } from './settings.js';
import type * as ChangedLinesModule from '../reporting/changed-findings.js';
import type { DependencyCoverage } from '../../security/types/lockfile.js';

/** A source checker's scan result as the shared report prints it. */
export interface SourceReportResult extends ScanResult {
  scannedPackages?: number;
  dependencyCoverage?: DependencyCoverage;
  taintCoverage?: CheckerResult['taintCoverage'];
  contextualFindingCount?: number;
  /** True when the default report left unproven rules unrun (see skipped-rules.ts). */
  skippedUnprovenRules?: boolean;
  contractFindingCount?: number;
  baselineHidden?: number;
  baselineStale?: number | null;
}

/** The command-line values that decide the fix command a report prints. */
export interface FixCommandValues {
  readOnly?: boolean;
  staged?: boolean;
  'changed-since'?: string;
  workspace: readonly string[];
  policy?: string;
  'loadwise-config'?: string;
  schema?: string;
  with?: string;
  native?: boolean;
  engine?: string;
}

/** The changed lines `--staged` and `--changed-since` limit a report to. */
export type ChangedLines = Parameters<typeof ChangedLinesModule.keepChangedFindings>[1];

export interface SourceReportValues {
  settings?: LoadwiseSettings;
  ignore: readonly string[];
  'include-contextual'?: boolean;
  'min-impact'?: string;
  'fail-on'?: string;
  project?: string;
  projectDirectory: string;
  changedLines?: ChangedLines;
  baselineOptions?: BaselineRunOptions;
  fixCommand?: string;
  watch?: boolean;
  format?: string;
  json?: boolean;
}

/**
 * The loadwise subcommand printed in fix commands, and the rule ids `--fail-on contract` enforces.
 */
export interface SourceReportPillar {
  command: string;
  contractRules: ReadonlySet<string>;
  /** Builds the fixes of the findings the report keeps. Dependency findings have none. */
  attachFixes?(findings: Finding[]): Promise<void>;
}
