// Validation of the rules, overrides and per-rule options sections of loadwise.config.json.
import { strayConsoleMethods } from './reporting/stray-console-methods.js';
import { isRecord } from './system/is-record.js';
import { didYouMean } from './system/nearest-match.js';

const overrideKeys = ['files', 'rules'];
const ruleSettingKeys = ['level', 'options'];
const levels = ['off', 'warn', 'error'];

type RuleOptionType = 'integer' | 'number' | 'boolean' | 'string' | 'string-array';

interface RuleOptionSpec {
  type: RuleOptionType;
  min?: number;
  max?: number;
  values?: readonly string[];
}

type RuleOptionsSchema = Record<string, RuleOptionSpec>;

const ruleOptionSchemas: Record<string, RuleOptionsSchema> = {
  'stray-console': { allowedMethods: { type: 'string-array', values: strayConsoleMethods } },
  'deep-control-flow': { maxDepth: { type: 'integer', min: 1 } },
  'high-branch-complexity': { maxComplexity: { type: 'integer', min: 1 } },
  'duplicate-implementation': { minNodes: { type: 'integer', min: 1, max: 8192 } },
  'long-parameter-list': { maxParams: { type: 'integer', min: 1 } },
  'large-module': { maxLines: { type: 'integer', min: 1 } },
  'large-class': { maxMethods: { type: 'integer', min: 1 }, maxLines: { type: 'integer', min: 1 } },
  'bcrypt-low-cost': { minCost: { type: 'integer', min: 1, max: 31 } },
  'orm-deep-offset': { maxOffset: { type: 'integer', min: 1 } },
  'upload-without-size-limit': { maxBytes: { type: 'integer', min: 1 } },
  'pool-without-connection-timeout': { connectionTimeoutMillis: { type: 'integer', min: 1, max: 2 ** 31 - 1 } },
  'llm-call-without-max-tokens': { maxOutputTokens: { type: 'integer', min: 1, max: Number.MAX_SAFE_INTEGER } },
  'weak-password-hash': {
    minArgon2MemoryCost: { type: 'integer', min: 8, max: 2 ** 32 - 1 },
    minPbkdf2Iterations: { type: 'integer', min: 1, max: 2 ** 32 - 1 },
    minScryptCost: { type: 'integer', min: 2, max: 2 ** 32 - 1 },
  },
};

function stringList(value: unknown, label: string, problems: string[]): value is string[] {
  if (!Array.isArray(value) || value.some((entry) => typeof entry !== 'string' || !entry)) {
    problems.push(`${label} must be an array of non-empty strings.`);
    return false;
  }
  return true;
}

function isIgnorePattern(value: unknown): boolean {
  if (typeof value === 'string') return value.length > 0;
  return (
    isRecord(value) && Object.keys(value).length === 1 && typeof value.include === 'string' && value.include.length > 0
  );
}

function isLevel(value: unknown): boolean {
  return levels.some((level) => level === value);
}

function matchesOptionType(value: unknown, type: RuleOptionType): boolean {
  if (type === 'integer') return typeof value === 'number' && Number.isInteger(value);
  if (type === 'number') return typeof value === 'number' && Number.isFinite(value);
  if (type === 'string-array') return Array.isArray(value) && value.every((item) => typeof item === 'string');
  return typeof value === type;
}

function normalizeAllowedOptionValues(
  options: Record<string, unknown>,
  option: string,
  allowed: readonly string[] | undefined,
  label: string,
  problems: string[],
): void {
  const value = options[option];
  if (!allowed || !Array.isArray(value)) return;
  if (value.some((item) => !allowed.includes(item))) {
    problems.push(`option "${option}" for ${label} can contain only: ${allowed.join(', ')}.`);
    return;
  }
  options[option] = [...new Set(value)];
}

function checkRuleOptions(ruleId: string, options: unknown, label: string, problems: string[]): void {
  if (!isRecord(options)) {
    problems.push(`${label}.${ruleId}.options must be an object.`);
    return;
  }
  const schema = Object.hasOwn(ruleOptionSchemas, ruleId) ? ruleOptionSchemas[ruleId] : undefined;
  if (!schema) {
    const keys = Object.keys(options);
    if (!keys.length) {
      problems.push(`rule "${ruleId}" in ${label} does not accept options.`);
      return;
    }
    for (const option of keys) {
      problems.push(`unknown option "${option}" for rule "${ruleId}" in ${label}.`);
    }
    return;
  }
  for (const [option, value] of Object.entries(options)) {
    const spec = Object.hasOwn(schema, option) ? schema[option] : undefined;
    if (!spec) {
      problems.push(
        `unknown option "${option}" for rule "${ruleId}" in ${label}.${didYouMean(option, Object.keys(schema))}`,
      );
      continue;
    }
    if (!matchesOptionType(value, spec.type)) {
      const expected = spec.type === 'string-array' ? 'an array of strings' : `a ${spec.type}`;
      problems.push(`option "${option}" for rule "${ruleId}" in ${label} must be ${expected}.`);
      continue;
    }
    if (typeof value === 'number') {
      if (spec.min !== undefined && value < spec.min) {
        problems.push(`option "${option}" for rule "${ruleId}" in ${label} must be >= ${spec.min}.`);
      }
      if (spec.max !== undefined && value > spec.max) {
        problems.push(`option "${option}" for rule "${ruleId}" in ${label} must be <= ${spec.max}.`);
      }
    }
    normalizeAllowedOptionValues(options, option, spec.values, `rule "${ruleId}" in ${label}`, problems);
  }
}

function checkRuleLevels(rules: unknown, label: string, knownRules: ReadonlySet<string>, problems: string[]): void {
  if (!isRecord(rules)) {
    problems.push(`${label} must be an object of rule ids.`);
    return;
  }
  for (const [ruleId, setting] of Object.entries(rules)) {
    if (!knownRules.has(ruleId))
      problems.push(`unknown rule id "${ruleId}" in ${label}.${didYouMean(ruleId, knownRules)}`);
    const level = isRecord(setting) ? setting.level : setting;
    if (!isLevel(level)) problems.push(`${label}.${ruleId} needs a level of ${levels.join(', ')}.`);
    if (!isRecord(setting)) continue;
    for (const option of Object.keys(setting).filter((key) => !ruleSettingKeys.includes(key))) {
      problems.push(
        `unknown option "${option}" for rule "${ruleId}" in ${label}.${didYouMean(option, ruleSettingKeys)}`,
      );
    }
    if (Object.hasOwn(setting, 'options')) {
      checkRuleOptions(ruleId, setting.options, label, problems);
    }
  }
}

function checkOverrides(overrides: unknown, knownRules: ReadonlySet<string>, problems: string[]): void {
  if (!Array.isArray(overrides)) {
    problems.push('overrides must be an array.');
    return;
  }
  overrides.forEach((override: unknown, index: number) => {
    const label = `overrides[${index}]`;
    if (!isRecord(override)) {
      problems.push(`${label} must be an object.`);
      return;
    }
    for (const key of Object.keys(override).filter((name) => !overrideKeys.includes(name))) {
      problems.push(`unknown key "${key}" in ${label}. Allowed keys: ${overrideKeys.join(', ')}.`);
    }
    if (!Array.isArray(override.files) || !override.files.length)
      problems.push(`${label}.files must be a non-empty array.`);
    else stringList(override.files, `${label}.files`, problems);
    checkRuleLevels(override.rules, `${label}.rules`, knownRules, problems);
  });
}

export { checkOverrides, checkRuleLevels, isIgnorePattern, ruleOptionSchemas, stringList };
