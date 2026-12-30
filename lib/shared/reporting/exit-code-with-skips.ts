import type { FormatReport } from '../types/report-formats.js';

const invalidInputExitCode = 2;

function skippedFileCount(skippedFiles: FormatReport['skippedFiles']): number {
  return typeof skippedFiles === 'number' ? skippedFiles : (skippedFiles?.length ?? 0);
}

/** A scan that skipped files is incomplete, whatever its findings say. */
function exitCodeWithSkips(result: Pick<FormatReport, 'skippedFiles'>, code: number): number {
  return skippedFileCount(result.skippedFiles) > 0 ? invalidInputExitCode : code;
}

export { exitCodeWithSkips, skippedFileCount };
