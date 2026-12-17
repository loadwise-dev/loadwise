import type { Finding } from '../types.js';

/**
 * `--baseline [file]` or `--write-baseline [file]`; without a file the project root's default name
 * is used.
 */
export interface BaselineOption {
  file?: string;
}

export interface BaselineFlagOptions {
  baseline?: BaselineOption;
  writeBaseline?: BaselineOption;
}

/**
 * What a scan covered, so `--write-baseline` keeps the recorded entries it could not have reported.
 */
export interface BaselineScope {
  paths: readonly string[];
  workspaces: readonly string[];
  ignoredRules: readonly string[];
  minImpact?: string;
}

export interface BaselineRunOptions extends BaselineFlagOptions {
  partialScan?: boolean;
  scope?: BaselineScope;
}

/**
 * The fingerprint of one finding: rule, file relative to the baseline's folder, and flagged code.
 */
export interface BaselineEntry {
  ruleId: string;
  file: string;
  fingerprint: string;
}

/** How many findings share one fingerprint; N recorded copies allow N findings. */
export interface BaselineCount extends BaselineEntry {
  count: number;
  /**
   * Fallback fingerprints of the surrounding declarations and statement, one per distinct occurrence, used only when
   * the primary one no longer matches. Repeated lines in different functions each keep their own.
   */
  contexts?: string[];
  /** The single context fingerprint older baselines recorded; read, never written. */
  context?: string;
}

export interface BaselineDocument {
  version: number;
  pillars: Record<string, { findings?: BaselineCount[] } | undefined>;
}

/** A finding's fingerprint and the alternatives older versions could have written. */
export interface FindingKey {
  key: BaselineEntry;
  legacyKeys: BaselineEntry[];
  /** The finding's context fingerprint, when its source line has one. */
  context?: string;
}

export interface BaselineWritten {
  written: number;
  file: string;
}

/** `stale` is null when a partial scan cannot tell which recorded findings vanished. */
export interface BaselineFiltered {
  findings: Finding[];
  hidden: number;
  stale: number | null;
}
