import type { Program } from 'typescript';
import type { SkippedFile } from '../../shared/types.js';
import type { PerformancePolicy } from './performance-policy.js';
import type { SourceAnalyzer } from './source-analyzer.js';

export type AnalyzerSkips = Partial<Record<SourceAnalyzer['pillar'] | 'standaloneReliability', SkippedFile[]>>;

/** What `analyzeProgram` scans and how; everything but the program has a default. */
export interface ProgramScanOptions {
  program: Program;
  /** The root files to report on; defaults to all of the program's roots. */
  inputs?: readonly string[];
  /** Canonical names of files already scanned, shared across programs. */
  scanned?: Set<string>;
  policy?: PerformancePolicy;
  unresolvedPackages?: Set<string>;
  analyzers?: SourceAnalyzer[];
  /** Where unparsable files are recorded; without it they throw. */
  skippedFiles?: SkippedFile[];
  /** Where analyzer failures are recorded when `skippedFiles` is absent, so a watch keeps the other files. */
  analyzerFailures?: SkippedFile[];
  /** Separate analyzer failures from parser failures when a scan serves multiple checkers. */
  analyzerSkips?: AnalyzerSkips;
}
