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
  /** Include findings that need additional context. This can affect the exit status. */
  includeContextual?: boolean;
  directory?: string;
  checkers?: readonly ScanChecker[];
  config?: string;
  workspace?: readonly string[];
  staged?: boolean;
  uncommitted?: boolean;
  changedSince?: string;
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
  engine?: 'js' | 'native';
  scannedFiles?: number;
  contextualFindingCount?: number;
  contractFindingCount?: number;
  baselineHidden?: number;
  baselineStale?: number | null;
  skippedFiles?: readonly { file: string; reason: string }[] | number;
  skippedRules?: readonly string[];
  partialRules?: readonly string[];
  standaloneCoverage?: { checked: number; skipped: number; excluded: number };
  batchedConfigs?: readonly { config: string; batches: number }[];
  [detail: string]: unknown;
}

export interface ScanReport {
  performance?: CheckerResult | null;
  reliability?: CheckerResult | null;
  maintainability?: CheckerResult | null;
  security?: CheckerResult | null;
  accessibility?: CheckerResult | null;
  _coverage?: Record<string, { status: 'not-applicable'; reason: string } | { status: 'incomplete'; exitCode: number }>;
}

export type ScanResult =
  | { status: 'complete'; exitCode: 0 | 1; report: ScanReport; notes: string }
  | { status: 'incomplete'; exitCode: 0 | 1 | 2; report: ScanReport | null; notes: string }
  | { status: 'invalid-input'; exitCode: 2; notes: string };

export function scan(options?: ScanOptions): Promise<ScanResult>;
