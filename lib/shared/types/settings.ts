import type { Finding, RulePolicy } from '../types.js';
import type { DeclarativeImportRule } from '../declarative-rule-packs.js';
import type { IgnorePattern } from '../system/glob.js';
import type { SecurityModels } from '../project-models.js';

export type RuleOptionValue = number | boolean | string | readonly string[];
export type RuleOptions = Record<string, RuleOptionValue>;

/**
 * A rule's level in loadwise.config.json: the level alone or an object holding it and optional
 * per-rule options.
 */
export type RuleSetting = string | { level: string; options?: RuleOptions };

export interface ConfigOverride {
  files: string[];
  rules: Record<string, RuleSetting>;
}

/** The contents of loadwise.config.json once validated. */
export interface LoadwiseConfig {
  $schema?: string;
  extends?: string;
  checkers?: string[];
  ignore?: IgnorePattern[];
  rules?: Record<string, RuleSetting>;
  /** Shows performance, reliability and security rules that labelled evidence has not admitted yet. */
  showUnprovenRules?: boolean;
  overrides?: ConfigOverride[];
  performance?: RulePolicy;
  maintainability?: RulePolicy;
  rulePacks?: string[];
  security?: SecurityPolicy;
  accessibility?: AccessibilityPolicy;
}

export interface AccessibilityPolicy {
  /** Component names mapped to the native element each renders, such as { Image: 'img' }. */
  components?: Readonly<Record<string, string>>;
}

export type TrustedBindingUse = 'auth-route-middleware' | 'redirect-target-predicate';

export interface TrustedSecurityBinding {
  module: string;
  export: string;
  use: TrustedBindingUse;
}

export interface SecurityPolicy {
  trustedBindings?: readonly TrustedSecurityBinding[];
  /** Project functions declared as sanitizers, validators, rate limiters, CSRF protections or authentication checks. */
  models?: SecurityModels;
}

export interface LoadedConfig {
  filename: string;
  directory: string;
  config: LoadwiseConfig;
  parent?: LoadedConfig;
  declarativeRules?: readonly DeclarativeImportRule[];
}

/**
 * The rule settings of one config of the chain, as data: what `ruleOptions` and `isRuleEnabled` answer from. The Go
 * scan engine receives the layers and answers the same questions itself.
 */
export interface RuleSettingsLayer {
  /** The config's folder, which its override globs match files against. */
  directory: string;
  rules?: Record<string, RuleSetting>;
  overrides: ConfigOverride[];
}

/**
 * What a checker needs from the config: its policy section, plus the filters that apply to its
 * findings.
 */
export interface LoadwiseSettings {
  filename: string | undefined;
  /** The folder of the loaded config, the base its override globs match against. */
  directory: string | undefined;
  /**
   * When subtree is true, tests whether the entire directory can be skipped.
   */
  isIgnored: ((fileBase: string, file: string, subtree?: boolean) => boolean) | undefined;
  performance: RulePolicy | undefined;
  maintainability: RulePolicy | undefined;
  security: SecurityPolicy | undefined;
  accessibility?: AccessibilityPolicy;
  checkers: string[] | undefined;
  declarativeRules?: readonly DeclarativeImportRule[];
  /** The loaded config and the configs it extends, outermost first; a later layer wins. */
  ruleLayers: readonly RuleSettingsLayer[];
  /** Returns the effective per-rule options for a rule and optional relative file path, if any. */
  ruleOptions(ruleId: string, relativeFile?: string): RuleOptions | undefined;
  /** True when the global rule or any file override could enable this rule. */
  mayEnableRule(ruleId: string): boolean;
  /** Returns whether the rule runs for this source file, using the config's override precedence. */
  isRuleEnabled(ruleId: string, filename: string): boolean;
  isRuleEnabled(ruleId: string, fileBase: string, file: string): boolean;
  /** True when neither the global setting nor any path override can enable a rule. */
  isRuleOffEverywhere(ruleId: string): boolean;
  /**
   * True when the config could show a rule the default policy hides: `showUnprovenRules`, or a "warn" or "error"
   * level in any layer or path override.
   */
  mayShowHiddenRule(ruleId: string): boolean;
  /** Drops ignored paths and "off" rules and tags the rest with their "warn" or "error" level. */
  apply(findings: Finding[], fileBase: string): Finding[];
  /**
   * Contextual findings never count unless isShownWithoutContextual keeps them; of the rest, "warn" never counts,
   * "error" always counts, and others count when isContract allows them.
   */
  exitCount(
    findings: Finding[],
    isContract?: (finding: Finding) => boolean,
    isShownWithoutContextual?: (finding: Finding) => boolean,
  ): number;
  warningNote(findings: Finding[]): string;
}
