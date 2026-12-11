import type { FolderBoundary } from './module-graph.js';

/**
 * Thresholds for the size rules; the "maintainability" config section can override each one under "limits".
 */
export interface SizeLimits {
  largeModuleLines: number;
  largeClassMembers: number;
  longParameterCount: number;
}

/** Per-file limits after applying rule options and matching overrides. */
export interface AnalysisLimits extends SizeLimits {
  maxDepth?: number;
  maxComplexity?: number;
  maxClassLines?: number;
  allowedConsoleMethods?: readonly string[];
  minDuplicateNodes?: number;
}

/** A placement rule as written in the policy file, before it is validated. */
export interface PlacementRule {
  suffix?: unknown;
  under?: unknown;
}

/**
 * The validated `dataAccess` section: packages and project paths only approved folders may import.
 */
export interface DataAccessPolicy {
  modules: ReadonlySet<string>;
  localPaths: readonly string[];
  allowedPaths: readonly string[];
  typescriptExecution: 'emit' | 'node';
}

/** The project policy the scan modes read. */
export interface MaintainabilityPolicy {
  exclude: string[];
  boundaries: FolderBoundary[];
  placement: PlacementRule[];
  dataAccess?: DataAccessPolicy;
  declarativeRules?: readonly DeclarativeImportRule[];
  limits: SizeLimits;
  limitsFor?: (file: string) => AnalysisLimits;
  /** Set by the CLI when the workspace config ignores files. */
  isIgnored?: (file: string, subtree?: boolean) => boolean;
}
import type { DeclarativeImportRule } from '../../shared/declarative-rule-packs.js';
