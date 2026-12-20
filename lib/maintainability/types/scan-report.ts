import type { Finding, SkippedFile } from '../../shared/types.js';
import type { ModuleEdge } from './module-graph.js';

/** How a scan is limited and tuned. */
export interface ScanOptions {
  /** The file count from which analysis moves to worker threads. */
  parallelFrom?: number;
  /** Limits the report to files the caller cares about. */
  inScope?: (file: string) => boolean;
  /** Keep each file's identifier index for private-method fixes. */
  indexIdentifiers?: boolean;
  /** Whether the effective config can enable a rule anywhere; a changed-lines scan reports only those it skipped. */
  mayEnableRule?: (ruleId: string) => boolean;
}

/** How much of the project a source scan covered. */
export interface SourceCoverage {
  discoveredFiles: number;
  scannedFiles: number;
  dependencyFiles: number;
  placementFiles: number;
  resolvedInternalEdges: number;
  languageCounts: Record<string, number>;
}

/** What a source scan looked at, from which its coverage is counted. */
export interface SourceCoverageInput {
  inventory: readonly string[];
  jsFiles: readonly string[];
  otherSources: readonly string[];
  edges: readonly ModuleEdge[];
  placementRuleCount: number;
  inScope?: (file: string) => boolean;
}

/** The result of scanning a project's source files. */
export interface SourceScan extends SourceCoverage {
  mode: 'source';
  findings: Finding[];
  skippedFiles?: SkippedFile[];
  /** Rules a changed-lines scan did not run, because they need every file. Absent from full scans. */
  skippedRules?: string[];
  /** Rules a changed-lines scan ran only on the changed files' part of the project, such as cycles through them. */
  partialRules?: string[];
  ignoredAllSources?: boolean;
  identifierIndex?: Map<string, string>;
  /** Complete project listing for private-method previews, when verified by the scan. */
  projectFiles?: readonly string[];
}

/** Scan details for site-fix previews only. They never belong in the printed report. */
export interface PreviewInputs extends Pick<SourceScan, 'identifierIndex' | 'projectFiles'> {
  /** At most two distinct files per name suffice to prove a use outside the declaring file. */
  identifierWitnesses?: ReadonlyMap<string, readonly string[]>;
}

export type PreviewScan = SourceScan & PreviewInputs;

/** The result of reading a module graph another tool exported. */
export interface GraphScan {
  mode: 'graph';
  graphFiles: number;
  graphEdges: number;
  findings: Finding[];
  skippedFiles?: SkippedFile[];
}

/**
 * Counts the report adds once findings are filtered, contextual ones are set aside and a baseline
 * is applied.
 */
interface ReportCounts {
  contextualFindingCount?: number;
  contractFindingCount?: number;
  baselineHidden?: number;
  baselineStale?: number | null;
}

/** What `loadwise maint` prints, from a source scan or a module graph. */
export type MaintainabilityReport = (SourceScan | GraphScan) & ReportCounts;
