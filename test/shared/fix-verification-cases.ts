import type { FileMap } from '../types/project-files.js';

/** Set on a sample that is known to fail; node:test reports it as a todo instead of a failure. */
type TodoMarker = boolean | string;

/** One sample project for a fix. */
export interface FixVerificationCase {
  ruleId: string;
  files: FileMap;
  /** The `performance` section of the project's Loadwise config, or `maintainability` for a maintainability sample. */
  policy?: Record<string, unknown>;
  todo?: TodoMarker;
}

export type VerifyFixRequest = Omit<FixVerificationCase, 'todo'> & {
  pillar: 'performance' | 'security' | 'reliability' | 'accessibility' | 'maintainability';
};
