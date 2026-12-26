import type { CheckerResult } from '../../../types/scan.js';
import type { ScanResult } from '../types.js';
import type { BaselineRunOptions } from './baseline.js';
import type { LoadwiseSettings } from './settings.js';
import type { DependencyCoverage } from '../../security/types/lockfile.js';

/** A source checker's scan result as the shared report prints it. */
export interface SourceReportResult extends ScanResult {
  scannedPackages?: number;
  dependencyCoverage?: DependencyCoverage;
  taintCoverage?: CheckerResult['taintCoverage'];
  contextualFindingCount?: number;
  contractFindingCount?: number;
  baselineHidden?: number;
  baselineStale?: number | null;
}

export interface SourceReportValues {
  settings?: LoadwiseSettings;
  ignore: readonly string[];
  'include-contextual'?: boolean;
  'min-impact'?: string;
  'fail-on'?: string;
  project?: string;
  projectDirectory: string;
  baselineOptions?: BaselineRunOptions;
  format?: string;
  json?: boolean;
}
