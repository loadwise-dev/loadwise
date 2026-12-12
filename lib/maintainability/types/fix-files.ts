import type { Finding, FixChange } from '../../shared/types.js';
import type { FixScope } from '../../shared/fix/fix-scope.js';

/** How a fix reads and writes the project files it changes. */
export interface FileAccessors {
  readFile(file: string): string;
  writeFile(file: string, text: string): void;
}

/** Receives each change as it is applied, with the lines it really replaced. */
export type CaptureChange = (change: FixChange) => void;

/** A capture that also records the changes it saw once the write is confirmed. */
export interface ChangeCapture extends CaptureChange {
  commit(): void;
  recover(finding: Finding): void;
}

/** What `--fix` takes from the command line besides the findings. */
export interface FixRunOptions {
  scope?: FixScope;
  json?: boolean;
  /** `false` leaves out the why-comment above each fixed statement. */
  comments?: boolean;
  /** `false` skips formatting the changed lines. */
  format?: boolean;
}
