// What the engine answers about PostgreSQL statements.

export interface ParseErrorInfo {
  message: string;
  line: number;
  column: number;
}

export type ExplainCandidate =
  | { error: ParseErrorInfo }
  | { kind: string | null; hasInto: boolean; hasLockingClause: boolean; hasDataModifyingCte: boolean };
