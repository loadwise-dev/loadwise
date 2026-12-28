import type { ScanResult } from '../types.js';

const invalidInputExitCode = 2;

/** A scan that skipped files is incomplete, whatever its findings say. */
function exitCodeWithSkips(result: Pick<ScanResult, 'skippedFiles'>, code: number): number {
  return result.skippedFiles?.length ? invalidInputExitCode : code;
}

export { exitCodeWithSkips };
