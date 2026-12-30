import type { FixChange, FixSourceSnapshot } from '../../shared/types.js';

/** A change with the absolute file it applies to. */
export interface WorkspaceChange extends FixChange {
  filename: string;
}

/** A site fix whose files are all inside the workspace folder. */
export interface WorkspaceFix {
  changes: WorkspaceChange[];
  sourceSnapshot?: FixSourceSnapshot;
  /** Hashes of each replacement target's saved text at first publication, keyed by fileKey. */
  savedHashes?: Readonly<Record<string, string>>;
  note: string | undefined;
  requiresReview: boolean;
  requiresExplicitSelection?: boolean;
}
