import type { RulePolicy } from '../types.js';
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

/** What a run needs from the config before the Go engine starts. */
export interface LoadwiseSettings {
  filename: string | undefined;
  checkers: string[] | undefined;
}
