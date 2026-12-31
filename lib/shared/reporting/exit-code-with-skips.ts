import type { FormatReport } from '../types/report-formats.js';

function skippedFileCount(skippedFiles: FormatReport['skippedFiles']): number {
  return typeof skippedFiles === 'number' ? skippedFiles : (skippedFiles?.length ?? 0);
}

export { skippedFileCount };
