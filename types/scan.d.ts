export type ScanChecker =
  | 'performance'
  | 'reliability'
  | 'maintainability'
  | 'security'
  | 'accessibility'
  | 'perf'
  | 'rel'
  | 'maint'
  | 'sec'
  | 'a11y';

export interface ScanOptions {
  /** Add a confidence classification and a suggested verification step to each finding. */
  confidence?: boolean;
  /** Include findings that need additional context. Findings shown only by this option do not affect the exit status. */
  includeContextual?: boolean;
  directory?: string;
  checkers?: readonly ScanChecker[];
  config?: string;
  workspace?: readonly string[];
  staged?: boolean;
  uncommitted?: boolean;
  changedSince?: string;
  /** Hide findings below this impact level. */
  minImpact?: ImpactLevel;
  /** Rule ids to leave out. Each checker ignores ids it does not own. */
  ignore?: readonly string[];
  /** Checkers to leave out. Cannot be combined with `checkers`. */
  skip?: readonly ScanChecker[];
  /** Baseline file, resolved against `directory`, whose recorded findings are hidden. */
  baseline?: string;
  /** List review comments that no longer match a finding in `unusedDismissals`; any sets exit code 1. Needs a full scan. */
  reportUnusedDismissals?: boolean;
  /** Which findings set exit code 1: `all`, or only those of the contract rules. */
  failOn?: 'all' | 'contract';
  /** Look up dependency advisories online. */
  online?: boolean;
  /** Abort the scan. The promise then settles with status `incomplete`, exit code 2, a null report and an aborted note. */
  signal?: AbortSignal;
}

export type ImpactLevel = 'low' | 'medium' | 'high' | 'critical';

export interface ScanFix {
  changes: readonly {
    file: string;
    line: number;
    before: string;
    after: string;
    create?: boolean;
  }[];
  note?: string;
  comment?: string;
  requiresReview?: boolean;
  safety?: 'safe' | 'unsafe';
  safetyReason?: string;
  requiresExplicitSelection?: boolean;
  sourceSnapshot?: { files: readonly string[]; hash: string; membership?: { root: string; hash: string } };
}

export interface ScanFinding {
  ruleId: string;
  message: string;
  id?: string;
  file?: string;
  line?: number;
  column?: number;
  endLine?: number;
  endColumn?: number;
  checker?: 'perf' | 'rel' | 'maint' | 'sec' | 'a11y';
  level?: 'warn' | 'error';
  pillar?: IncompleteChecker['checker'];
  fixSelectionKey?: string;
  related?: readonly { file?: string; line?: number; column?: number; message?: string }[];
  impactLevel?: ImpactLevel;
  impact?: {
    kind: 'estimated' | 'measured';
    before: string | number;
    after: string | number;
    unit: string;
    method: string;
    measured?: readonly string[];
  };
  contextualReason?: string;
  confidence?: 'confirmed' | 'likely' | 'possible';
  confidenceReason?: string;
  verify?: string;
  fixable?: boolean;
  fix?: ScanFix;
  trace?: readonly { file: string; line: number; text: string }[];
  hotPath?: { rank: string; reason: string };
  [detail: string]: unknown;
}

export interface CheckerResult {
  findings: ScanFinding[];
  engine?: 'go';
  scannedFiles?: number;
  /**
   * Counts contextual sites before baseline exclusions, then subtracts duplicates when the remaining
   * sites share a repair. Selecting explicit IDs preserves separate sites. This count can differ
   * from the number of contextual findings displayed after baseline filtering.
   */
  contextualFindingCount?: number;
  /**
   * Present when a default report left unproven rules unrun; `contextualFindingCount` then counts only the rules that
   * ran. `--all-findings` runs them.
   */
  skippedUnprovenRules?: boolean;
  contractFindingCount?: number;
  baselineHidden?: number;
  baselineStale?: number | null;
  skippedFiles?: readonly { file: string; reason: string }[] | number;
  skippedRules?: readonly string[];
  partialRules?: readonly string[];
  /** Present only when security taint analysis stopped at a configured bound. */
  taintCoverage?: { status: 'incomplete'; callDepth: number; helperSize: number; callSiteCap: number };
  standaloneCoverage?: { checked: number; skipped: number; excluded: number };
  batchedConfigs?: readonly { config: string; batches: number }[];
  packages?: readonly { name: string; directory: string }[];
  [detail: string]: unknown;
}

export type ScanCoverageReason = 'no-source-config' | 'no-frontend-sources' | 'no-supported-sources';

export interface ScanReport {
  performance?: CheckerResult | null;
  reliability?: CheckerResult | null;
  maintainability?: CheckerResult | null;
  security?: CheckerResult | null;
  accessibility?: CheckerResult | null;
  unusedDismissals?: readonly {
    ruleId: 'unused-dismissal';
    dismissedRule: string;
    file: string;
    line: number;
    message: string;
  }[];
  _coverage?: Partial<
    Record<
      IncompleteChecker['checker'],
      | { status: 'not-applicable'; reason: ScanCoverageReason | (string & {}) }
      | { status: 'incomplete'; exitCode: number }
      | { status: 'incomplete'; reason: string }
    >
  >;
}

export interface IncompleteChecker {
  checker: 'performance' | 'reliability' | 'maintainability' | 'security' | 'accessibility';
  /** The `_coverage` reason or `exit-code-<n>`. Without details, `skipped-files` or `no-report`. */
  reason: string;
}

export type ScanResult =
  | {
      status: 'complete';
      exitCode: 0 | 1;
      report: ScanReport;
      notes: string;
      incompleteCheckers: readonly IncompleteChecker[];
    }
  | {
      status: 'incomplete';
      exitCode: 0 | 1 | 2;
      report: ScanReport | null;
      notes: string;
      /** Absent when no report was produced. */
      incompleteCheckers?: readonly IncompleteChecker[];
    }
  | { status: 'invalid-input'; exitCode: 2; notes: string };

export function scan(options?: ScanOptions): Promise<ScanResult>;
