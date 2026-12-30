// loadwise.config.json: one file for the checker selection, ignored paths, per-rule levels and each pillar's policy.
// Every checker calls loadSettings once and filters its findings through the result, so a new pillar gets the
// whole configuration by making that one call.
import fs from 'node:fs';
import path from 'node:path';
import { relativeToBase } from './project-root.js';
import { defaultHidingReason, unprovenRuleReason } from './review-first-rules.js';
import { withdrawConfirmation } from './reporting/confidence.js';
import { rememberedVerdicts } from './agent/remembered-verdicts.js';
import { configuredRuleIds, pillarNames } from './reporting/pillar-rules.js';
import { createGlobMatcher, createIgnoreMatcher } from './system/glob.js';
import { errorCode } from './system/error-code.js';
import { isEditorScan } from './system/environment.js';
import { isRecord } from './system/is-record.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { jsoncSyntaxError, maskJsonComments } from './system/jsonc-config.js';
import type { Finding } from './types.js';
import type {
  ConfigOverride,
  LoadedConfig,
  LoadwiseConfig,
  LoadwiseSettings,
  RuleOptions,
  RuleSetting,
} from './types/settings.js';
import { rejectDuplicateKeys } from './query-policy.js';
import { loadEditorRulePacks, loadRulePacks } from './declarative-rule-packs.js';
import type { DeclarativeImportRule } from './declarative-rule-packs.js';
import {
  checkOverrides,
  checkRuleLevels,
  isIgnorePattern,
  ruleOptionSchemas,
  stringList,
} from './config-rule-validation.js';
import { normalizeSlashes } from './system/posix-path.js';
import { didYouMean } from './system/nearest-match.js';
import { noteIgnoredJsoncConfig } from './config-jsonc-note.js';
import { validateAccessibilityPolicy } from './component-settings.js';
import { validateSecurityModels } from './project-models.js';

const configFileName = 'loadwise.config.json';
const showUnprovenRulesVariable = /^(?:1|true)$/i;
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
    if (knownRules.has(ruleId)) throw new Error(`${filename}: duplicate inherited rule ID ${ruleId}.`);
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
  if (visited.has(identity)) throw new Error(`Circular config inheritance at ${filename}.`);
  if (visited.size >= maxInheritanceFiles)
    throw new Error(`Config inheritance exceeds ${maxInheritanceFiles} files at ${filename}.`);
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
    const tooLarge = 'Inherited editor config exceeds the limit of 256 KiB: ' + identity;
    if (opened.size > BigInt(maxEditorPolicyBytes)) throw new Error(tooLarge);
    const buffer = Buffer.alloc(maxEditorPolicyBytes + 1);
    let used = 0;
    while (used < buffer.length) {
      const bytes = fs.readSync(file, buffer, used, buffer.length - used, null);
      if (!bytes) break;
      used += bytes;
    }
    if (used > maxEditorPolicyBytes) throw new Error(tooLarge);
    return buffer.toString('utf8', 0, used);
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

function loadEditorConfigFile(filename: string, source: string, directory: string): LoadedConfig {
  let root: string | undefined;
  return loadConfigChain(filename, new Set(), { getEditorRoot: () => (root ??= editorPolicyRoot(directory)), source });
}

type ReadEditorParent = (filename: string) => Promise<{ identity: string; source: string }>;

async function parseEditorConfigFile(
  filename: string,
  source: string,
  signal: AbortSignal,
  readParent: ReadEditorParent,
): Promise<LoadedConfig> {
  const visited = new Set<string>();
  async function load(parsed: ConfigSource): Promise<LoadedConfig> {
    signal.throwIfAborted();
    let parent: LoadedConfig | undefined;
    if (parsed.parentPath) {
      if (!visited.size) recordConfig(visited, await fs.promises.realpath(parsed.filename), parsed.filename);
      signal.throwIfAborted();
      const inherited = await readParent(parsed.parentPath);
      signal.throwIfAborted();
      recordConfig(visited, inherited.identity, parsed.parentPath);
      parent = await load(parseConfigSource(parsed.parentPath, inherited.source));
    }
    const knownRules = configuredRuleIds();
    const declarativeRules = parsed.packPaths.length
      ? await loadEditorRulePacks(parsed.directory, parsed.packPaths, knownRules, signal)
      : undefined;
    signal.throwIfAborted();
    return validatedConfig(parsed, knownRules, declarativeRules, parent);
  }

  signal.throwIfAborted();
  return load(parseConfigSource(filename, source));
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
      if (!pillarNames.some((known) => known === name))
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

function levelOf(setting: RuleSetting | undefined): string | undefined {
  return typeof setting === 'object' ? setting.level : setting;
}

function optionsOf(setting: RuleSetting | undefined): RuleOptions | undefined {
  return typeof setting === 'object' ? setting.options : undefined;
}

// What a checker needs from the config: its policy section, plus the filters that apply to its
// findings.
function createSettings(loaded: LoadedConfig | undefined, cliIgnore: readonly string[]): LoadwiseSettings {
  const config: LoadwiseConfig = loaded?.config ?? {};
  const cliOff = new Set(cliIgnore);
  const sources: LoadedConfig[] = [];
  for (let source = loaded; source; source = source.parent) sources.unshift(source);
  const layers = sources.map(({ directory, config }) => {
    const overrides = (config.overrides ?? []).map(({ files, rules }: ConfigOverride) => ({
      matches: createGlobMatcher(files),
      rules,
    }));
    const optionOverrides = new Map<
      string,
      { matches: ReturnType<typeof createGlobMatcher>; options: RuleOptions }[]
    >();
    for (const { matches, rules } of overrides) {
      for (const [ruleId, setting] of Object.entries(rules)) {
        const options = optionsOf(setting);
        if (!options) continue;
        const entries = optionOverrides.get(ruleId) ?? [];
        entries.push({ matches, options });
        optionOverrides.set(ruleId, entries);
      }
    }
    return {
      directory,
      config,
      isIgnored: createIgnoreMatcher(config.ignore ?? []),
      overrides,
      optionOverrides,
    };
  });
  // LOADWISE_SHOW_UNPROVEN_RULES turns it on for one run or CI job; otherwise the nearest config that sets it
  // decides, like a rule level.
  const showUnprovenRules =
    showUnprovenRulesVariable.test(process.env.LOADWISE_SHOW_UNPROVEN_RULES ?? '') ||
    layers.reduce<boolean>((shown, layer) => layer.config.showUnprovenRules ?? shown, false);

  function* ruleSettings(ruleId: string, file?: string): Generator<RuleSetting> {
    for (const layer of layers) {
      const rules = layer.config.rules;
      if (rules && Object.hasOwn(rules, ruleId)) yield rules[ruleId];
      if (file === undefined || !layer.overrides.length) continue;
      const relative = relativeToBase(layer.directory, file);
      for (const override of layer.overrides) {
        if (Object.hasOwn(override.rules, ruleId) && override.matches(relative)) yield override.rules[ruleId];
      }
    }
  }

  function levelFor(ruleId: string, file: string | undefined): string | undefined {
    if (cliOff.has(ruleId)) return 'off';
    let level: string | undefined;
    for (const setting of ruleSettings(ruleId, file)) level = levelOf(setting);
    return level;
  }

  function ruleOptions(ruleId: string, relativeFile = ''): RuleOptions | undefined {
    let merged: RuleOptions | undefined;
    const file = loaded && relativeFile ? path.resolve(loaded.directory, relativeFile) : undefined;
    for (const layer of layers) {
      const rules = layer.config.rules;
      const baseOptions = rules && Object.hasOwn(rules, ruleId) ? optionsOf(rules[ruleId]) : undefined;
      if (baseOptions) merged = { ...merged, ...baseOptions };
      if (file === undefined) continue;
      const entries = layer.optionOverrides.get(ruleId);
      if (!entries) continue;
      const relative = relativeToBase(layer.directory, file);
      for (const { matches, options } of entries) {
        if (matches(relative)) merged = { ...merged, ...options };
      }
    }
    return merged;
  }

  function isRuleOffEverywhere(ruleId: string): boolean {
    if (cliOff.has(ruleId)) return true;
    let disabled = false;
    for (const layer of layers) {
      const rules = layer.config.rules;
      if (rules && Object.hasOwn(rules, ruleId)) disabled = levelOf(rules[ruleId]) === 'off';
      if (
        disabled &&
        layer.overrides.some(({ rules }) => Object.hasOwn(rules, ruleId) && levelOf(rules[ruleId]) !== 'off')
      )
        disabled = false;
    }
    return disabled;
  }

  function isIgnoredIn(fileBase: string, file: string, subtree?: boolean): boolean {
    const absolute = path.resolve(fileBase, file);
    return layers.some(
      (layer) => layer.config.ignore?.length && layer.isIgnored(relativeToBase(layer.directory, absolute), subtree),
    );
  }

  return {
    filename: loaded?.filename,
    directory: loaded?.directory,
    // Lets a checker leave ignored files out of its scan; undefined when the config ignores
    // nothing.
    isIgnored: layers.some((layer) => layer.config.ignore?.length) ? isIgnoredIn : undefined,
    performance: config.performance,
    maintainability: config.maintainability,
    security: config.security,
    accessibility: config.accessibility,
    checkers: config.checkers,
    ...(loaded?.declarativeRules && { declarativeRules: loaded.declarativeRules }),
    ruleLayers: layers.map(({ directory, config }) => ({
      directory,
      ...(config.rules && { rules: config.rules }),
      overrides: config.overrides ?? [],
    })),
    ruleOptions,
    mayEnableRule: (ruleId: string): boolean => !isRuleOffEverywhere(ruleId),
    isRuleEnabled(ruleId: string, fileBaseOrFilename: string, file?: string): boolean {
      return levelFor(ruleId, path.resolve(fileBaseOrFilename, file ?? '')) !== 'off';
    },
    isRuleOffEverywhere,
    mayShowHiddenRule(ruleId: string): boolean {
      if (showUnprovenRules) return true;
      const shows = (setting: RuleSetting) => ['warn', 'error'].includes(levelOf(setting) ?? '');
      return layers.some(
        ({ config, overrides }) =>
          (config.rules !== undefined && Object.hasOwn(config.rules, ruleId) && shows(config.rules[ruleId])) ||
          overrides.some(({ rules }) => Object.hasOwn(rules, ruleId) && shows(rules[ruleId])),
      );
    },
    // Drops ignored paths and "off" rules and tags the rest with their "warn" or "error" level.
    // fileBase is the folder the findings' file paths are relative to.
    apply(findings: Finding[], fileBase: string): Finding[] {
      const remembered = rememberedVerdicts(fileBase, { findings });
      return findings.filter((finding: Finding) => {
        if (finding.file && isIgnoredIn(fileBase, finding.file)) return false;
        const level = levelFor(finding.ruleId, finding.file ? path.resolve(fileBase, finding.file) : undefined);
        if (level === 'off') return false;
        if (level) finding.level = level;
        // An agent's saved false-positive or intentional verdict for this unchanged line; analyzer reasons stay.
        const verdict = finding.contextualReason ? undefined : remembered(finding);
        if (verdict) finding.contextualReason = verdict;
        // An explicit "warn" or "error" opts the rule out of the hidden-by-default policy, and so does a factual
        // confirmation (an exact dependency advisory match or a provider token format); other reasons stay.
        // `showUnprovenRules` shows the rules evidence has not admitted yet, as before the strict default.
        let hidingReason = level === 'warn' || level === 'error' ? undefined : defaultHidingReason(finding);
        if (hidingReason === unprovenRuleReason && showUnprovenRules) hidingReason = undefined;
        if (!finding.contextualReason && hidingReason) finding.contextualReason = hidingReason;
        if (finding.contextualReason) withdrawConfirmation(finding);
        return true;
      });
    },
    // A contextual finding never counts, even when --include-contextual lists it, unless the checker shows it
    // without that option. Of the rest, "warn" never counts, "error" always counts, and others count when
    // isContract allows them.
    exitCount(
      findings: Finding[],
      isContract: (finding: Finding) => boolean = () => true,
      isShownWithoutContextual: (finding: Finding) => boolean = () => false,
    ): number {
      return findings.filter(
        (finding: Finding) =>
          (!finding.contextualReason || isShownWithoutContextual(finding)) &&
          finding.level !== 'warn' &&
          (finding.level === 'error' || isContract(finding)),
      ).length;
    },
    warningNote(findings: Finding[]): string {
      const count = findings.filter((finding: Finding) => finding.level === 'warn').length;
      return count ? `${count} finding(s) are warnings and do not affect the exit code.` : '';
    },
  };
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

// Source commands apply --ignore during reporting so explicit fix IDs can still name those
// findings. Validate against the same built-in and project rules as other commands.
export function loadSourceSettings(
  values: { ignore: readonly string[]; 'loadwise-config'?: string },
  directory: string,
): LoadwiseSettings {
  const settings = loadSettings({ directory, explicit: values['loadwise-config'] });
  const [unknown] = unknownRuleIds(values.ignore, settings.declarativeRules);
  if (unknown !== undefined) throw new Error('Unknown source rule: ' + unknown);
  return settings;
}

// The one hook every checker calls. ignore holds rule ids from the command line, which beat the
// config.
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
  return createSettings(loaded, ignore);
}

export { loadConfig, loadSettings, ruleOptionSchemas };
export {
  configFileName,
  jsoncConfigFileName,
  loadEditorConfigFile,
  parseConfigFile,
  parseEditorConfigFile,
  projectConfigFile,
};
