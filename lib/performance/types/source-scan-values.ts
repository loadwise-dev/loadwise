import type { loadSettings } from '../../shared/config.js';
import type { SourceCheckValues } from './source-check-values.js';

export type ScanSettings = ReturnType<typeof loadSettings>;

/** The parsed flags once the scan has added its settings and the folder that names the project. */
export interface SourceScanValues extends SourceCheckValues {
  settings: ScanSettings;
  projectDirectory: string;
}
