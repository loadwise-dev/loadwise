// loadwise.config.json: one file for the checker selection, ignored paths, per-rule levels and each pillar's policy.
// The launcher and the Node API load it to reject mistakes and read the checker selection.
import fs from 'node:fs';
import path from 'node:path';

import { configuredRuleIds, pillarNames } from './reporting/pillar-rules.js';

import { errorCode } from './system/error-code.js';
import { isEditorScan } from './system/environment.js';
import { isRecord } from './system/is-record.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { jsoncSyntaxError, maskJsonComments } from './system/jsonc-config.js';

import type { LoadedConfig, LoadwiseConfig, LoadwiseSettings } from './types/settings.js';
import { rejectDuplicateKeys } from './query-policy.js';
import { loadRulePacks } from './declarative-rule-packs.js';
import type { DeclarativeImportRule } from './declarative-rule-packs.js';
import {
  checkOverrides,
  checkRuleLevels,
  isIgnorePattern,
  ruleOptionSchemas,
  stringList,
} from './config-rule-validation.js';
import { normalizeSlashes } from './system/posix-path.js';
import { readPolicyTextSync } from './system/read-policy-text.js';
import { CliUsageError } from './system/sentry.js';
import { didYouMean } from './system/nearest-match.js';
import { noteIgnoredJsoncConfig } from './config-jsonc-note.js';
import { validateAccessibilityPolicy } from './component-settings.js';
import { validateSecurityModels } from './project-models.js';

const configFileName = 'loadwise.config.json';
const jsoncConfigFileName = 'loadwise.config.jsonc';
const topLevelKeys = [
  '$schema',
  'extends',
  'checkers',
  'ignore',
  'rules',
  'showUnprovenRules',
  'overrides',
  'performance',
  'maintainability',
  'rulePacks',
  'security',
  'accessibility',
];

function readConfigFile(filename: string): string {
  try {
    return fs.readFileSync(filename, 'utf8');
  } catch (error) {
    if (errorCode(error) === 'ENOENT') throw new Error('Cannot find config file ' + filename);
    throw error;
  }
}

function parseConfigSource(filename: string, source: string) {
  const text = source.replace(/^\uFEFF/, '');
  const jsonc = path.extname(filename).toLowerCase() === '.jsonc';
  const contents = jsonc ? maskJsonComments(filename, text) : text;
  let config: unknown;
  try {
    config = JSON.parse(contents);
    // A repeated key silently drops its first value, which would hide a policy scope or a rule
    // level.
    rejectDuplicateKeys(contents, 'config key');
  } catch (error) {
    if (error instanceof TypeError) throw new Error(`Invalid ${filename}: ${error.message}`);
    if (error instanceof SyntaxError) {
      throw jsoncSyntaxError(filename, contents, error, jsonc ? 'JSONC' : 'JSON');
    }
    throw error;
  }
  if (!isRecord(config)) throw new Error(`Invalid ${filename}: expected a JSON object.`);
  const packPaths = Object.hasOwn(config, 'rulePacks') ? config.rulePacks : [];
  const problems: string[] = [];
  if (!stringList(packPaths, 'rulePacks', problems)) throw new Error(`Invalid ${filename}: ${problems[0]}`);
  const directory = path.dirname(filename);
  const requested = config.extends;
  if (
    Object.hasOwn(config, 'extends') &&
    (typeof requested !== 'string' ||
      !requested ||
      requested !== requested.trim() ||
      /[\r\n]/.test(requested) ||
      /(?:^(?:[\w+.-]+:|[/\\]))|\0/.test(requested))
  ) {
    throw new Error(`Invalid ${filename}: extends must name a relative local configuration file.`);
  }
  const parentPath = typeof requested === 'string' ? path.resolve(directory, normalizeSlashes(requested)) : undefined;
  return { filename, directory, config, packPaths, parentPath };
}

type ConfigSource = ReturnType<typeof parseConfigSource>;

function validatedConfig(
  { filename, directory, config }: ConfigSource,
  knownRules: Set<string>,
  declarativeRules: readonly DeclarativeImportRule[] | undefined,
  parent?: LoadedConfig,
): LoadedConfig {
  for (const { ruleId } of parent?.declarativeRules ?? []) knownRules.add(ruleId);
  for (const { ruleId } of declarativeRules ?? []) {
    if (knownRules.has(ruleId)) throw new CliUsageError(`${filename}: duplicate inherited rule ID ${ruleId}.`);
    knownRules.add(ruleId);
  }
  validateConfig(config, filename, knownRules);
  if (!parent) return { filename, directory, config, ...(declarativeRules && { declarativeRules }) };
  const inherited = parent.config;
  return {
    filename,
    directory,
    parent,
    config: {
      ...config,
      checkers: config.checkers ?? inherited.checkers,
      performance: config.performance ?? inherited.performance,
      maintainability: config.maintainability ?? inherited.maintainability,
      security: config.security ?? inherited.security,
      accessibility: config.accessibility ?? inherited.accessibility,
    },
    ...(parent.declarativeRules || declarativeRules
      ? { declarativeRules: [...(parent.declarativeRules ?? []), ...(declarativeRules ?? [])] }
      : {}),
  };
}

function parseLocalConfig(
  parsed: ConfigSource,
  parent?: LoadedConfig,
  onDependency?: (filename: string) => void,
): LoadedConfig {
  const knownRules = configuredRuleIds();
  const declarativeRules = parsed.packPaths.length
    ? loadRulePacks(parsed.directory, parsed.packPaths, knownRules, onDependency)
    : undefined;
  return validatedConfig(parsed, knownRules, declarativeRules, parent);
}

function parseConfigFile(filename: string, source: string): LoadedConfig {
  return parseLocalConfig(parseConfigSource(filename, source));
}

const maxInheritanceFiles = 32;

function recordConfig(visited: Set<string>, identity: string, filename: string): void {
  if (visited.has(identity)) throw new CliUsageError(`Circular config inheritance at ${filename}.`);
  if (visited.size >= maxInheritanceFiles)
    throw new CliUsageError(`Config inheritance exceeds ${maxInheritanceFiles} files at ${filename}.`);
  visited.add(identity);
}

function editorPolicyRoot(directory: string): string {
  const canonicalRoot = fs.realpathSync.native(directory);
  for (let candidate = canonicalRoot; ; candidate = path.dirname(candidate)) {
    const git = fs.lstatSync(path.join(candidate, '.git'), { throwIfNoEntry: false });
    if (git?.isDirectory() || git?.isFile()) return candidate;
    if (candidate === path.dirname(candidate)) return canonicalRoot;
  }
}

const maxEditorPolicyBytes = 256 * 1024;

function readInheritedEditorConfig(identity: string): string {
  const before = fs.lstatSync(identity, { bigint: true });
  if (!before.isFile()) throw new Error('Cannot read inherited config file ' + identity);
  const file = fs.openSync(identity, fs.constants.O_RDONLY | fs.constants.O_NONBLOCK | (fs.constants.O_NOFOLLOW ?? 0));
  try {
    const opened = fs.fstatSync(file, { bigint: true });
    if (!opened.isFile() || before.dev !== opened.dev || before.ino !== opened.ino)
      throw new Error('Inherited config changed before it could be read: ' + identity);
    const source = readPolicyTextSync(file, opened.size, maxEditorPolicyBytes);
    if (source === undefined) throw new Error('Inherited editor config exceeds the limit of 256 KiB: ' + identity);
    return source;
  } finally {
    fs.closeSync(file);
  }
}

function loadConfigChain(
  filename: string,
  visited: Set<string>,
  options: { getEditorRoot?: () => string; source?: string; onDependency?: (filename: string) => void },
): LoadedConfig {
  const { getEditorRoot, source, onDependency } = options;
  let identity: string | undefined;
  if (visited.size && getEditorRoot) {
    try {
      identity = fs.realpathSync.native(filename);
    } catch (error) {
      if (errorCode(error) === 'ENOENT' || errorCode(error) === 'ENOTDIR')
        throw new Error('Cannot find config file ' + filename, { cause: error });
      throw error;
    }
    if (!isPathInsideOrEqual(getEditorRoot(), identity))
      throw new Error('Inherited config is outside the editor project: ' + filename);
  }
  const parsed = parseConfigSource(
    filename,
    source ?? (identity ? readInheritedEditorConfig(identity) : readConfigFile(filename)),
  );
  if (parsed.parentPath || visited.size) recordConfig(visited, identity ?? fs.realpathSync.native(filename), filename);
  if (parsed.parentPath) onDependency?.(parsed.parentPath);
  const parent = parsed.parentPath
    ? loadConfigChain(parsed.parentPath, visited, { getEditorRoot, onDependency })
    : undefined;
  return parseLocalConfig(parsed, parent, onDependency);
}

const trustedBindingKeys = ['module', 'export', 'use'];
const moduleSpecifier = /^[\w@./:#-]+$/;
const exportName = /^[A-Za-z_$][\w$]*$/;
const trustedBindingUses = ['auth-route-middleware', 'redirect-target-predicate'];
const securityKeys = ['trustedBindings', 'models'];

function validateSecurityPolicy(security: unknown, problems: string[]): void {
  if (!isRecord(security)) {
    problems.push('security must be an object.');
    return;
  }
  for (const key of Object.keys(security)) {
    if (!securityKeys.includes(key)) problems.push(`unknown key "${key}" in security.`);
  }
  if (Object.hasOwn(security, 'models')) validateSecurityModels(security.models, problems);
  if (!Object.hasOwn(security, 'trustedBindings')) return;
  const bindings = security.trustedBindings;
  if (!Array.isArray(bindings)) {
    problems.push('security.trustedBindings must be an array.');
    return;
  }
  const seen = new Set<string>();
  for (const [index, binding] of bindings.entries()) {
    const label = `security.trustedBindings[${index}]`;
    if (!isRecord(binding) || Object.keys(binding).some((key) => !trustedBindingKeys.includes(key))) {
      problems.push(`${label} must be an object with module, export and use.`);
      continue;
    }
    const { module, export: exported, use } = binding;
    if (typeof module !== 'string' || !moduleSpecifier.test(module))
      problems.push(`${label}.module must be an exact module specifier.`);
    if (typeof exported !== 'string' || !exportName.test(exported))
      problems.push(`${label}.export must be an exact export name.`);
    if (!trustedBindingUses.some((known) => known === use))
      problems.push(`${label}.use must be one of ${trustedBindingUses.join(', ')}.`);
    const identity = JSON.stringify([module, exported, use]);
    if (seen.has(identity)) problems.push(`${label} is a duplicate binding.`);
    seen.add(identity);
  }
}

function validateConfig(
  config: Record<string, unknown>,
  filename: string,
  knownRules: ReadonlySet<string>,
): asserts config is LoadwiseConfig & Record<string, unknown> {
  const problems: string[] = [];
  if (!isRecord(config)) throw new Error(`Invalid ${filename}: expected a JSON object.`);
  for (const key of Object.keys(config).filter((name) => !topLevelKeys.includes(name))) {
    problems.push(`unknown key "${key}". Allowed keys: ${topLevelKeys.join(', ')}.${didYouMean(key, topLevelKeys)}`);
  }
  if (Object.hasOwn(config, '$schema') && typeof config.$schema !== 'string')
    problems.push('$schema must be a string.');
  validateConfiguredCheckers(config, problems);
  if (Object.hasOwn(config, 'ignore') && (!Array.isArray(config.ignore) || !config.ignore.every(isIgnorePattern))) {
    problems.push('ignore must be an array of non-empty strings or objects with one non-empty include glob.');
  }
  if (Object.hasOwn(config, 'rules')) checkRuleLevels(config.rules, 'rules', knownRules, problems);
  if (Object.hasOwn(config, 'showUnprovenRules') && typeof config.showUnprovenRules !== 'boolean')
    problems.push('showUnprovenRules must be true or false.');
  if (Object.hasOwn(config, 'overrides')) checkOverrides(config.overrides, knownRules, problems);
  for (const section of ['performance', 'maintainability']) {
    if (Object.hasOwn(config, section) && !isRecord(config[section])) problems.push(`${section} must be an object.`);
  }
  if (Object.hasOwn(config, 'security')) validateSecurityPolicy(config.security, problems);
  if (Object.hasOwn(config, 'accessibility')) validateAccessibilityPolicy(config.accessibility, problems);
  if (problems.length)
    throw new Error(`Invalid ${filename}:\n${problems.map((problem) => '  - ' + problem).join('\n')}`);
}

function validateConfiguredCheckers(config: Record<string, unknown>, problems: string[]): void {
  if (Object.hasOwn(config, 'checkers')) {
    const { checkers } = config;
    if (stringList(checkers, 'checkers', problems) && !checkers.length) {
      problems.push('checkers needs at least one name.');
    }
    const names: unknown[] = Array.isArray(checkers) ? checkers : [];
    for (const name of names) {
      if (typeof name === 'string' && !pillarNames.some((known) => known === name))
        problems.push(`unknown checker "${name}"; use ${pillarNames.join(', ')}.`);
    }
  }
}

function isFile(filename: string): boolean {
  return fs.statSync(filename, { throwIfNoEntry: false })?.isFile() ?? false;
}

// loadwise.config.json, or loadwise.config.jsonc when it is the only one in the folder.
function projectConfigFile(directory: string): string | undefined {
  return [configFileName, jsoncConfigFileName].map((name) => path.join(directory, name)).find(isFile);
}

// The explicit file wins; otherwise the config sits in the project folder. Returns undefined when
// there is none.
function loadConfig({
  directory,
  explicit,
  editorDirectory = isEditorScan() ? directory : undefined,
  onDependency,
}: {
  directory: string;
  explicit?: string;
  editorDirectory?: string;
  onDependency?: (filename: string) => void;
}): LoadedConfig | undefined {
  if (explicit !== undefined && !explicit.trim()) throw new Error('Expected a configuration file path.');
  const filename = explicit === undefined ? projectConfigFile(directory) : path.resolve(explicit);
  if (filename === undefined) return undefined;
  let editorRoot: string | undefined;
  const getEditorRoot =
    editorDirectory === undefined ? undefined : () => (editorRoot ??= editorPolicyRoot(editorDirectory));
  return loadConfigChain(filename, new Set(), { getEditorRoot, onDependency });
}

function knownRuleIds(rules: readonly DeclarativeImportRule[] = []): Set<string> {
  const known = configuredRuleIds();
  for (const { ruleId } of rules) known.add(ruleId);
  return known;
}

function unknownRuleIds(ignore: readonly string[], rules: readonly DeclarativeImportRule[] = []): string[] {
  if (!ignore.length) return [];
  const known = knownRuleIds(rules);
  return ignore.filter((ruleId) => !known.has(ruleId));
}

function unknownRuleIdMessage(unknown: readonly string[], rules?: readonly DeclarativeImportRule[]): string {
  return 'Unknown rule id: ' + unknown.join(', ') + didYouMean(unknown[0], knownRuleIds(rules));
}

// Rejects an invalid config, rule pack or --ignore rule id before a run starts, and reports which checkers the
// config selects. ignore holds rule ids from the command line. The Go engine applies the config to findings.
function loadSettings({
  directory,
  explicit,
  ignore = [],
  configFlag = '--loadwise-config',
}: {
  directory: string;
  explicit?: string;
  ignore?: readonly string[];
  // The flag that selects a config file differs between `check` and the single checkers.
  configFlag?: string;
}): LoadwiseSettings {
  const loaded = loadConfig({ directory, explicit });
  if (explicit === undefined) noteIgnoredJsoncConfig(directory, configFileName, jsoncConfigFileName, configFlag);
  const unknown = unknownRuleIds(ignore, loaded?.declarativeRules);
  if (unknown.length) throw new Error(unknownRuleIdMessage(unknown, loaded?.declarativeRules));
  return { filename: loaded?.filename, checkers: loaded?.config.checkers };
}

export { loadConfig, loadSettings, ruleOptionSchemas };
export { configFileName, jsoncConfigFileName, parseConfigFile, projectConfigFile };
