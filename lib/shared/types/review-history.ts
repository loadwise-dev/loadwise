/** A project's private review-history directory and the project root it belongs to. */
export interface HistoryStorage {
  root: string;
  directory: string;
}

/** A reviewer's decision about one finding, saved to review history. */
export interface ReviewOutcome {
  id: string;
  checker: string;
  ruleId?: string;
  file?: string;
  line?: number;
  column?: number;
  status: string;
  evidence: string;
  /** The file relative to the review history root, so a later scan from another folder still matches. */
  rootFile?: string;
  /** Hash of the flagged line's whitespace-normalized text; a changed line no longer matches the decision. */
  lineHash?: string;
  /** Fallback hash of the enclosing declarations and the whole statement, for a line that was only reformatted. */
  contextHash?: string;
}
