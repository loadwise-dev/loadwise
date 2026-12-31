// Shared shapes used across the checkers. Types only: nothing here exists at runtime, so import it
// with `import type`.
import type { PillarName } from './types/pillar-name.js';
import type { AccessibilityPolicy, RuleOptions, SecurityPolicy } from './types/settings.js';

export type ImpactLevel = 'low' | 'medium' | 'high' | 'critical';
export type Pillar = 'perf' | 'rel' | 'maint' | 'sec' | 'a11y';

/** Whether a generated fix preserves behaviour ('safe') or may change it and needs review ('unsafe'). */
export type FixSafety = 'safe' | 'unsafe';

/** One change of a fix as it appears on a reported finding. */
export interface FixChange {
  file: string;
  line: number;
  before: string;
  after: string;
  create?: boolean;
}

/** Source files that must still match before applying a reviewed edit. */
export interface FixSourceSnapshot {
  files: readonly string[];
  hash: string;
  membership?: { root: string; hash: string };
}

/** `finding.fix` in JSON output. */
export interface FindingFix {
  changes: FixChange[];
  sourceSnapshot?: FixSourceSnapshot;
  note?: string;
  requiresReview?: boolean;
  /** 'unsafe' fixes may change behaviour; `--apply` skips them and `--unsafe-fixes` opts in. Always set with requiresReview. */
  safety?: FixSafety;
  /** Why an unsafe fix needs review, when the rule is classified in fix-safety-tiers.ts. */
  safetyReason?: string;
  /** The bulk fix command leaves this edit pending until the finding is selected by ID. */
  requiresExplicitSelection?: boolean;
  comment?: string;
}

/** Before/after estimate attached to loop findings. */
export interface LoopImpact {
  kind: 'estimated' | 'measured';
  before: string | number;
  after: string | number;
  unit: string;
  method: string;
  measured?: readonly string[];
}

export interface HotPath {
  rank: string;
  reason: string;
}

export interface Finding {
  file?: string;
  line?: number;
  column?: number;
  ruleId: string;
  message: string;
  /** Before/after estimate for loop rules; the severity is `impactLevel`. */
  impact?: LoopImpact;
  impactLevel?: ImpactLevel;
  contextualReason?: string;
  confidence?: 'confirmed' | 'likely' | 'possible';
  confidenceReason?: string;
  verify?: string;
  fix?: FindingFix;
  fixable?: boolean;
  suggestedRecipe?: string;
  trace?: TraceStep[];
  hotPath?: HotPath;
  /** The analyzer that produced the finding, set when several analyzers ran in one pass. */
  pillar?: PillarName;
  /** Configured edit input that must match when selecting the finding by ID. */
  fixSelectionKey?: string;
  id?: string;
  [detail: string]: unknown;
}

/** An edit in offsets of one file's text. */
export interface TextEdit {
  start: number;
  end: number;
  text: string;
}

export interface LoadedFile {
  filename: string;
  absolute: string;
  text: string;
  lineStarts: number[];
}

/** The project policy rules read; each checker uses the members it knows. */
export interface RulePolicy {
  security?: SecurityPolicy;
  accessibility?: AccessibilityPolicy;
  fireAndForget?: readonly string[];
  parallelReads?: unknown;
  prismaScopes?: Readonly<Record<string, ScopePolicy>>;
  drizzleScopes?: Readonly<Record<string, ScopePolicy>>;
  kyselyScopes?: Readonly<Record<string, ScopePolicy>>;
  typeormScopes?: Readonly<Record<string, ScopePolicy>>;
  sequelizeScopes?: Readonly<Record<string, ScopePolicy>>;
  mongooseScopes?: Readonly<Record<string, ScopePolicy>>;
  mongodbScopes?: Readonly<Record<string, ScopePolicy>>;
  mikroOrmScopes?: Readonly<Record<string, ScopePolicy>>;
  knexScopes?: Readonly<Record<string, ScopePolicy>>;
  ruleOptions?: (ruleId: string, relativeFile?: string) => Readonly<RuleOptions> | undefined;
  isRuleEnabled?: (ruleId: string, filename: string) => boolean;
  /** Rule ids named by `--ignore`, which reporting drops after the scan. */
  ignoredRules?: readonly string[];
  minImpact?: ImpactLevel;
  projectDirectory?: string;
  [setting: string]: unknown;
}

/** One model or table whose queries must stay inside an authorization scope. */
export interface ScopePolicy {
  field: string;
  [setting: string]: unknown;
}

export type SinkKind =
  | 'sql'
  | 'nosql'
  | 'ldap'
  | 'shell'
  | 'executable'
  | 'secret-comparison'
  | 'code'
  | 'regex'
  | 'regex-subject'
  | 'url'
  | 'redirect'
  | 'path'
  | 'xpath'
  | 'archive-path'
  | 'html'
  | 'header'
  | 'proto-key'
  | 'mass-assignment'
  | 'template'
  | 'trust-boundary';

/** One hop of a trace from the source to the sink. */
export interface TraceStep {
  file: string;
  line: number;
  text: string;
}

export interface SkippedFile {
  file: string;
  reason: string;
}

/** A config too large for one program, analysed in several; findings across batches may be missing. */
export interface BatchedConfig {
  config: string;
  batches: number;
}

/** A monorepo package whose files are reported together. */
export interface PackageScope {
  name: string;
  directory: string;
}

export interface ScanResult {
  scannedFiles: number;
  findings: Finding[];
  skippedFiles?: SkippedFile[];
  /** Syntax-only reliability sweep. Checked files are included in scannedFiles. */
  standaloneCoverage?: { checked: number; skipped: number; excluded: number };
  batchedConfigs?: BatchedConfig[];
  packages?: PackageScope[];
}
