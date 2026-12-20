import { testPathKind, testPathKindInProject } from '../../shared/analysis/execution-context.js';
import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { isVendoredOrSamplePath } from '../analysis/source-exclusions.js';
import { isPathInside } from '../../shared/system/path-inside.js';
import type { Finding, FixResult, LoadedFile } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { isRecord } from '../../shared/system/is-record.js';

const TSCONFIG_FILE = /(?:^|\/)tsconfig(?:\.[\w-]+)*\.json$/i;
// Configs that exist to compile tests, tooling or sample projects are allowed to be looser.
const NON_PRODUCTION_CONFIG =
  /(?:^|[./_-])(?:test|tests|spec|e2e|jest|vitest|cypress|playwright|storybook)(?:[./_-]|$)/i;
const NON_PRODUCTION_FOLDER = /(?:^|\/)(?:templates?|boilerplates?|starters?|samples?|(?:example|sample)[-_][^/]+)\//i;
const LOOSENED_CHECKS = ['strictNullChecks', 'noImplicitAny'];
const GENERATED_HEADER =
  /(?:\/\/|\/\*|^[^\S\r\n\u2028\u2029]*\*)\s*(?:@generated\b|(?:(?:this file (?:is|was)|automatically|auto[- ]?)\s*)?generated\b|do not edit\b)/im;
const CONFIG_HEADER_LENGTH = 2048;
// Count reads and bytes across config discovery and both preview checks, including repeated reads.
const MAX_PREVIEW_FILES = 1024;
const MAX_PREVIEW_BYTES = 16 * 1024 * 1024;

function objectProperties(object: ts.ObjectLiteralExpression, name: string): ts.PropertyAssignment[] {
  return object.properties
    .filter(ts.isPropertyAssignment)
    .filter(
      (property) =>
        (ts.isStringLiteral(property.name) || ts.isIdentifier(property.name)) && property.name.text === name,
    );
}

function objectProperty(object: ts.ObjectLiteralExpression, name: string): ts.PropertyAssignment | undefined {
  return objectProperties(object, name).at(-1);
}

function isFalse(property: ts.PropertyAssignment | undefined): property is ts.PropertyAssignment {
  return property?.initializer.kind === ts.SyntaxKind.FalseKeyword;
}

function compilerOptionsOf(
  sourceFile: ts.JsonSourceFile,
  requireUnique = false,
): ts.ObjectLiteralExpression | undefined {
  const [statement] = sourceFile.statements;
  const root = statement?.expression;
  if (!root || !ts.isObjectLiteralExpression(root)) return;
  const properties = objectProperties(root, 'compilerOptions');
  if (requireUnique && properties.length !== 1) return;
  const initializer = properties.at(-1)?.initializer;
  return initializer && ts.isObjectLiteralExpression(initializer) ? initializer : undefined;
}

interface StrictnessProblem {
  node: ts.Node;
  message: string;
}

// `unknown` is a value the scan cannot see, such as a package `extends` or a config outside the project.
type OptionValue = boolean | 'absent' | 'unknown';

interface ConfigSource {
  sourceFile: ts.JsonSourceFile;
  root: ts.ObjectLiteralExpression;
  options: ts.ObjectLiteralExpression | undefined;
}

interface ScanContext {
  root: string;
  checkedConfigs: ReadonlySet<string>;
  // Relative `extends` may leave the scanned folder (a workspace package) but not the repository.
  repositoryRoot: string;
  configs: Map<string, ConfigSource | undefined>;
  typescriptMajors: Map<string, number | undefined>;
  extendedConfigs?: ReadonlySet<string>;
}

const BOTH_MAIN_CHECKS_OFF_EFFECT =
  'null and undefined values and implicit `any` types pass the compiler and fail at runtime';
const MAIN_CHECK_EFFECTS: Record<string, string> = {
  strictNullChecks: 'null and undefined values pass the compiler and fail at runtime',
  noImplicitAny: 'implicit `any` types pass the compiler unchecked',
};
const STEPWISE_ADVICE = 'or turn it on in steps by fixing the errors per flag.';
// Strict-family flags that `strict: true` turns on and a config can turn back off. `strictPropertyInitialization`
// is left out because decorator-based frameworks (TypeORM, class-validator, DI containers) disable it by design;
// `alwaysStrict` only controls emitted "use strict" prologues, not type checking.
const STRICT_FAMILY_EFFECTS: Record<string, string> = {
  strictFunctionTypes: 'callbacks with incompatible parameter types pass the compiler',
  strictBindCallApply: '`bind`, `call` and `apply` accept arguments of the wrong type',
  noImplicitThis: 'a `this` with an implicit `any` type passes unchecked',
  useUnknownInCatchVariables: 'catch clause variables are typed `any` instead of `unknown`',
  strictBuiltinIteratorReturn: 'results of built-in iterators are typed `any` instead of `undefined`',
};
// TypeScript 6.0 turned `strict` on by default.
const STRICT_BY_DEFAULT_MAJOR = 6;
const MAX_EXTENDS_DEPTH = 16;
// One plain comparator such as `5.4.2`, `^5.4.0` or `~4.9`; `>=5`, `*`, `latest` and unions are unknown.
const SINGLE_VERSION_RANGE = /^(?:npm:typescript@)?[\^~=v]?\s*(\d+)(?:\.(?:\d+|[x*]))*(?:-[\w.]+)?$/;

function readConfig(context: ScanContext, absolute: string): ConfigSource | undefined {
  const key = path.resolve(absolute);
  if (context.configs.has(key)) return context.configs.get(key);
  let config: ConfigSource | undefined;
  if (fs.statSync(key, { throwIfNoEntry: false })?.isFile()) {
    const sourceFile = ts.parseJsonText(normalizeSlashes(key), fs.readFileSync(key, 'utf8'));
    const rootObject = sourceFile.statements[0]?.expression;
    if (rootObject && ts.isObjectLiteralExpression(rootObject))
      config = { sourceFile, root: rootObject, options: compilerOptionsOf(sourceFile) };
  }
  context.configs.set(key, config);
  return config;
}

function literalBoolean(property: ts.PropertyAssignment | undefined): boolean | undefined {
  if (property?.initializer.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (property?.initializer.kind === ts.SyntaxKind.FalseKeyword) return false;
  return undefined;
}

// Same lookup as TypeScript: the path as written, then with `.json` appended. Package names stay unresolved.
function extendedConfigPath(context: ScanContext, configFile: string, parent: string): string | undefined {
  const normalized = normalizeSlashes(parent);
  if (!normalized.startsWith('.') && !path.isAbsolute(normalized)) return;
  const target = path.resolve(path.dirname(configFile), normalized);
  if (!isPathInside(context.repositoryRoot, target)) return;
  if (fs.statSync(target, { throwIfNoEntry: false })?.isFile()) return target;
  return normalized.endsWith('.json') ? undefined : target + '.json';
}

function parentsOf(config: ConfigSource): unknown[] {
  const property = objectProperty(config.root, 'extends');
  if (!property) return [];
  const value = property.initializer;
  if (ts.isStringLiteral(value)) return [value.text];
  if (ts.isArrayLiteralExpression(value))
    return value.elements.map((element) => (ts.isStringLiteral(element) ? element.text : undefined));
  return [undefined];
}

function resolvedOption(context: ScanContext, configFile: string, name: string, depth = 0): OptionValue {
  const config = readConfig(context, configFile);
  if (!config || depth > MAX_EXTENDS_DEPTH) return 'unknown';
  const own = config.options && literalBoolean(objectProperty(config.options, name));
  if (own !== undefined) return own;
  // A later `extends` entry overrides an earlier one.
  for (const parent of parentsOf(config).reverse()) {
    const target = typeof parent === 'string' ? extendedConfigPath(context, configFile, parent) : undefined;
    const value = target ? resolvedOption(context, target, name, depth + 1) : 'unknown';
    if (value !== 'absent') return value;
  }
  return 'absent';
}

function versionMajor(version: unknown): number | undefined {
  if (typeof version !== 'string') return;
  const match = SINGLE_VERSION_RANGE.exec(version.trim());
  return match ? Number(match[1]) : undefined;
}

function readJson(file: string): Record<string, unknown> | undefined {
  if (!fs.statSync(file, { throwIfNoEntry: false })?.isFile()) return;
  try {
    const value: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
    return isRecord(value) ? value : undefined;
  } catch {
    return;
  }
}

function declaredTypescript(manifest: Record<string, unknown> | undefined): unknown {
  for (const field of ['devDependencies', 'dependencies', 'peerDependencies']) {
    const dependencies = manifest?.[field];
    if (isRecord(dependencies) && 'typescript' in dependencies) return dependencies.typescript;
  }
  return undefined;
}

// The repository root ends the climb; a workspace package scanned alone takes its TypeScript from there.
function isClimbEnd(directory: string): boolean {
  return path.dirname(directory) === directory || fs.existsSync(path.join(directory, '.git'));
}

function repositoryRootOf(directory: string): string {
  let current = path.resolve(directory);
  while (!isClimbEnd(current)) current = path.dirname(current);
  return current;
}

function nearest<T>(directory: string, read: (folder: string) => T | undefined): T | undefined {
  for (let current = path.resolve(directory); ; current = path.dirname(current)) {
    const value = read(current);
    if (value !== undefined || isClimbEnd(current)) return value;
  }
}

// The compiler that runs decides what a missing `strict` means: the nearest installed TypeScript, even a
// hoisted one above a package that declares another range, and only without one the nearest declaration.
function typescriptMajor(context: ScanContext, directory: string): number | undefined {
  const key = path.resolve(directory);
  if (context.typescriptMajors.has(key)) return context.typescriptMajors.get(key);
  const installed = nearest(key, (folder) => readJson(path.join(folder, 'node_modules', 'typescript', 'package.json')));
  const major = installed
    ? versionMajor(installed.version)
    : versionMajor(nearest(key, (folder) => declaredTypescript(readJson(path.join(folder, 'package.json')))));
  context.typescriptMajors.set(key, major);
  return major;
}

function strictIsOn(context: ScanContext, configFile: string): boolean {
  const strict = resolvedOption(context, configFile, 'strict');
  if (strict === 'absent') return (typescriptMajor(context, path.dirname(configFile)) ?? 0) >= STRICT_BY_DEFAULT_MAJOR;
  return strict === true;
}

// A hidden preset can enable individual checks independently of strict.
function checkIsOff(context: ScanContext, configFile: string, name: string): boolean {
  const value = resolvedOption(context, configFile, name);
  if (value !== 'absent') return value === false;
  return resolvedOption(context, configFile, 'strict') !== 'unknown' && !strictIsOn(context, configFile);
}

// What the checks that stay off let through, so the message names only those; undefined when none are off.
function offChecksEffect(context: ScanContext, configFile: string): string | undefined {
  const mainOff = LOOSENED_CHECKS.filter((name) => checkIsOff(context, configFile, name));
  if (mainOff.length === LOOSENED_CHECKS.length) return BOTH_MAIN_CHECKS_OFF_EFFECT;
  if (mainOff.length) return MAIN_CHECK_EFFECTS[mainOff[0]];
  const familyOff = Object.keys(STRICT_FAMILY_EFFECTS).filter((name) => checkIsOff(context, configFile, name));
  return familyOff.length ? familyOff.map((name) => STRICT_FAMILY_EFFECTS[name]).join('; ') : undefined;
}

function isScannedProductionTsconfig(context: ScanContext, configFile: string): boolean {
  return (
    isPathInside(path.resolve(context.root), configFile) &&
    isProductionTsconfig(context.root, path.relative(context.root, configFile))
  );
}

// Only configs this rule checks count: a test config or `jsconfig.json` extending a base would not report its gap.
function extendedConfigs(context: ScanContext): ReadonlySet<string> {
  if (context.extendedConfigs) return context.extendedConfigs;
  const targets = new Set<string>();
  const configs = ts.sys.readDirectory(context.root, ['.json'], ['**/.git', '**/node_modules'], ['**/tsconfig*.json']);
  for (const configFile of configs) {
    if (!isScannedProductionTsconfig(context, path.resolve(configFile))) continue;
    const config = readConfig(context, configFile);
    if (!config) continue;
    for (const parent of parentsOf(config)) {
      const target = typeof parent === 'string' && extendedConfigPath(context, configFile, parent);
      if (target) targets.add(caseKey(target));
    }
  }
  context.extendedConfigs = targets;
  return targets;
}

function caseKey(file: string): string {
  const resolved = path.resolve(file);
  return ts.sys.useCaseSensitiveFileNames ? resolved : resolved.toLowerCase();
}

function isEmptyArray(property: ts.PropertyAssignment | undefined): boolean {
  const value = property?.initializer;
  return Boolean(value && ts.isArrayLiteralExpression(value) && value.elements.length === 0);
}

function selectsNoFiles(config: ConfigSource): boolean {
  const files = objectProperty(config.root, 'files');
  const include = objectProperty(config.root, 'include');
  return Boolean((files || include) && (!files || isEmptyArray(files)) && (!include || isEmptyArray(include)));
}

// A config that compiles nothing itself (a solution config) or that another config extends without
// selecting files of its own (a shared base) leaves strictness to the configs that use it. A config named
// `tsconfig.json` without `include` or `files` is not a shared base: tsc and editors compile its folder with it.
function leavesStrictnessToOthers(context: ScanContext, configFile: string, config: ConfigSource): boolean {
  if (selectsNoFiles(config)) return true;
  if (
    objectProperty(config.root, 'files') ||
    objectProperty(config.root, 'include') ||
    path.basename(configFile).toLowerCase() === 'tsconfig.json'
  )
    return false;
  return extendedConfigs(context).has(caseKey(configFile));
}

// Whether this config compiles files without `strict` on a TypeScript that leaves it off by default.
function hasMissingStrictGap(context: ScanContext, configFile: string, config: ConfigSource): boolean {
  if (resolvedOption(context, configFile, 'strict') !== 'absent') return false;
  const major = typescriptMajor(context, path.dirname(configFile));
  if (major === undefined || major >= STRICT_BY_DEFAULT_MAJOR) return false;
  // Turning on the two checks that matter most one by one is a deliberate setup, not a forgotten flag.
  if (LOOSENED_CHECKS.every((name) => resolvedOption(context, configFile, name) === true)) return false;
  return !leavesStrictnessToOthers(context, configFile, config);
}

// A `tsconfig.build.json` extending a `tsconfig.json` that has the same gap inherits it, and the finding on
// that parent (or on its own parent) already covers it.
function inheritsReportedGap(context: ScanContext, configFile: string, config: ConfigSource): boolean {
  return parentsOf(config).some((parent) => {
    const target = typeof parent === 'string' ? extendedConfigPath(context, configFile, parent) : undefined;
    const parentConfig = target && readConfig(context, target);
    return Boolean(
      target &&
      parentConfig &&
      isScannedProductionTsconfig(context, target) &&
      hasMissingStrictGap(context, target, parentConfig),
    );
  });
}

function missingStrictProblem(
  context: ScanContext,
  configFile: string,
  config: ConfigSource,
): StrictnessProblem | undefined {
  if (!hasMissingStrictGap(context, configFile, config) || inheritsReportedGap(context, configFile, config)) return;
  const effect = offChecksEffect(context, configFile);
  if (!effect) return;
  const anchor = objectProperty(config.root, 'compilerOptions') ?? objectProperty(config.root, 'extends');
  return {
    node: anchor ?? config.root,
    message: `This tsconfig never sets \`strict\`, and TypeScript before 6.0 leaves it off by default, so ${effect}. Add \`"strict": true\`, ${STEPWISE_ADVICE}`,
  };
}

// The main checks report explicit opt-outs even when strict mode is off.
function parentReportsOptOut(context: ScanContext, configFile: string, config: ConfigSource, name: string): boolean {
  return parentsOf(config).some((parent) => {
    const target = typeof parent === 'string' ? extendedConfigPath(context, configFile, parent) : undefined;
    if (!target || !context.checkedConfigs.has(caseKey(target))) return false;
    const base = readConfig(context, target);
    if (!base || selectsNoFiles(base) || resolvedOption(context, target, name) !== false) return false;
    return name === 'strict' || LOOSENED_CHECKS.includes(name) || strictIsOn(context, target);
  });
}

// An empty solution does not report its own opt-outs. Only skip past it when the whole
// chain passes a scanned base's explicit strict:false through unchanged.
function inheritsReportedSolutionOptOut(
  context: ScanContext,
  configFile: string,
  config: ConfigSource,
  depth = 0,
): boolean {
  if (depth >= MAX_EXTENDS_DEPTH) return false;
  const parent = objectProperty(config.root, 'extends')?.initializer;
  if (!parent || !ts.isStringLiteral(parent)) return false;
  const { options } = config;
  if (
    options &&
    ['strict', ...LOOSENED_CHECKS, ...Object.keys(STRICT_FAMILY_EFFECTS)].some((name) => objectProperty(options, name))
  )
    return false;
  const target = extendedConfigPath(context, configFile, parent.text);
  if (!target || !context.checkedConfigs.has(caseKey(target))) return false;
  const base = readConfig(context, target);
  if (!base) return false;
  if (selectsNoFiles(base)) return inheritsReportedSolutionOptOut(context, target, base, depth + 1);
  return (
    depth > 0 &&
    !objectProperty(base.root, 'extends') &&
    isFalse(base.options && objectProperty(base.options, 'strict'))
  );
}

function strictFamilyProblem(
  context: ScanContext,
  configFile: string,
  config: ConfigSource,
): StrictnessProblem | undefined {
  if (!strictIsOn(context, configFile)) return;
  for (const name of Object.keys(STRICT_FAMILY_EFFECTS)) {
    if (resolvedOption(context, configFile, name) !== false) continue;
    const own = config.options && objectProperty(config.options, name);
    if (isFalse(own))
      return {
        node: own,
        message: `This tsconfig enables strict mode but turns \`${name}\` back off, so ${STRICT_FAMILY_EFFECTS[name]}. Remove the override, or fix the errors it hides.`,
      };
    if (parentReportsOptOut(context, configFile, config, name)) continue;
    return {
      node: objectProperty(config.root, 'extends') ?? config.root,
      message: `This tsconfig enables strict mode but inherits \`"${name}": false\` through \`extends\`, so ${STRICT_FAMILY_EFFECTS[name]}. Set \`"${name}": true\`, or fix the errors it hides.`,
    };
  }
  return undefined;
}

function disabledProblem(context: ScanContext, configFile: string, node: ts.Node): StrictnessProblem | undefined {
  const effect = offChecksEffect(context, configFile);
  if (
    !effect &&
    resolvedOption(context, configFile, 'strict') === false &&
    LOOSENED_CHECKS.some((name) => resolvedOption(context, configFile, name) === 'unknown')
  ) {
    return {
      node,
      message:
        'This tsconfig disables strict mode. The inherited checks could not be resolved. Review the base settings before enabling strict mode.',
    };
  }
  if (!effect) return;
  const overrides = LOOSENED_CHECKS.filter((name) => resolvedOption(context, configFile, name) === false);
  let advice = `Enable \`"strict": true\`, ${STEPWISE_ADVICE}`;
  if (overrides.length) {
    if (resolvedOption(context, configFile, 'strict') !== 'unknown' && !strictIsOn(context, configFile))
      overrides.unshift('strict');
    const settings = overrides.map((name) => `\`"${name}": true\``).join(' and ');
    advice = `Set ${settings} in \`compilerOptions\`.`;
  }
  return {
    node,
    message: `This tsconfig turns off strict type checking, so ${effect}. ${advice}`,
  };
}

function strictnessProblem(context: ScanContext, configFile: string): StrictnessProblem | undefined {
  const config = readConfig(context, configFile);
  if (!config || selectsNoFiles(config)) return;
  const { options } = config;
  const strict = options && objectProperty(options, 'strict');
  if (isFalse(strict)) return disabledProblem(context, configFile, strict);
  // An explicit opt-out of the two checks that matter most is the same decision, with or without `strict: true`.
  const loosened = options && LOOSENED_CHECKS.map((name) => objectProperty(options, name)).find(isFalse);
  if (loosened) return disabledProblem(context, configFile, loosened);
  const inherited = objectProperty(config.root, 'extends');
  if (
    inherited &&
    ['strict', ...LOOSENED_CHECKS].some(
      (name) =>
        resolvedOption(context, configFile, name) === false && !parentReportsOptOut(context, configFile, config, name),
    )
  )
    return inheritsReportedSolutionOptOut(context, configFile, config)
      ? undefined
      : disabledProblem(context, configFile, inherited);
  return strictFamilyProblem(context, configFile, config) || missingStrictProblem(context, configFile, config);
}

function checkTsconfig(context: ScanContext, file: string): Finding[] {
  const configFile = path.resolve(context.root, file);
  const problem = strictnessProblem(context, configFile);
  const config = readConfig(context, configFile);
  if (!problem || !config) return [];
  const { sourceFile } = config;
  const { line, character } = sourceFile.getLineAndCharacterOfPosition(problem.node.getStart(sourceFile));
  const endLine = sourceFile.getLineAndCharacterOfPosition(problem.node.getEnd()).line;
  return [
    {
      file,
      line: line + 1,
      column: character + 1,
      ...(endLine > line ? { rangeEndLine: endLine + 1 } : {}),
      ruleId: 'tsconfig-strict-disabled',
      message: problem.message,
    },
  ];
}

function isProductionTsconfig(root: string, file: string): boolean {
  const normalized = normalizeSlashes(file);
  return (
    TSCONFIG_FILE.test(normalized) &&
    !isVendoredOrSamplePath(normalized) &&
    !testPathKind(normalized) &&
    !NON_PRODUCTION_FOLDER.test(normalized) &&
    !NON_PRODUCTION_CONFIG.test(path.posix.basename(normalized)) &&
    !testPathKindInProject(path.resolve(root, file))
  );
}

function checkTsconfigStrictness(root: string, inventory: readonly string[]): Finding[] {
  const entries = inventory.filter((file) => isProductionTsconfig(root, file));
  const context: ScanContext = {
    root,
    checkedConfigs: new Set(entries.map((file) => caseKey(path.resolve(root, file)))),
    repositoryRoot: repositoryRootOf(root),
    configs: new Map(),
    typescriptMajors: new Map(),
  };
  return entries.flatMap((file) => {
    try {
      return checkTsconfig(context, file);
    } catch {
      // An unreadable config is not this rule's finding.
      return [];
    }
  });
}

function samePath(left: string, right: string): boolean {
  const resolved = path.resolve(left);
  return ts.sys.useCaseSensitiveFileNames ? resolved === right : resolved.toLowerCase() === right.toLowerCase();
}

function isSharedConfig(root: string, filename: string, readFile: typeof ts.sys.readFile): boolean {
  const configs = ts.sys.readDirectory(
    root,
    ['.json'],
    ['**/.git', '**/node_modules'],
    ['**/tsconfig*.json', '**/jsconfig.json'],
  );
  return configs.some((config) => {
    if (samePath(config, filename)) return false;
    const { config: contents } = ts.readConfigFile(config, readFile);
    const parents: unknown = contents?.extends;
    return (Array.isArray(parents) ? parents : [parents]).some((parent: unknown) => {
      if (typeof parent !== 'string') return false;
      // TypeScript normalizes separators in extends before resolving the config, including on POSIX.
      const normalized = normalizeSlashes(parent);
      if (!normalized.startsWith('.') && !path.isAbsolute(normalized)) return false;
      const target = path.resolve(path.dirname(config), normalized);
      return samePath(target, filename) || samePath(target + '.json', filename);
    });
  });
}

function previewInputs(root: string) {
  const project = fs.realpathSync(root);
  const libraries = fs.realpathSync(path.dirname(ts.getDefaultLibFilePath({})));
  const compilerManifest = path.join(path.dirname(libraries), 'package.json');
  let filesLeft = MAX_PREVIEW_FILES;
  let bytesLeft = MAX_PREVIEW_BYTES;
  let complete = true;

  function readFile(filename: string): string | undefined {
    if (!complete) return;
    const stat = fs.statSync(filename, { throwIfNoEntry: false });
    if (!stat) return;
    const real = fs.realpathSync(filename);
    const bundledLibrary = path.dirname(real) === libraries && /^lib\..*\.d\.ts$/.test(path.basename(real));
    if (
      !stat.isFile() ||
      (!bundledLibrary && real !== compilerManifest && !isPathInside(project, real)) ||
      filesLeft < 1 ||
      stat.size > bytesLeft
    ) {
      complete = false;
      return;
    }
    filesLeft--;
    bytesLeft -= stat.size;
    return ts.sys.readFile(real);
  }

  return { readFile, isComplete: () => complete };
}

function typecheckConfig(
  filename: string,
  text: string,
  inputs: ReturnType<typeof previewInputs>,
): ts.Diagnostic[] | undefined {
  const parsed = ts.getParsedCommandLineOfConfigFile(
    filename,
    {},
    {
      ...ts.sys,
      readFile: (file) => (samePath(file, filename) ? text : inputs.readFile(file)),
      onUnRecoverableConfigFileDiagnostic: () => {},
    },
  );
  if (
    !inputs.isComplete() ||
    !parsed ||
    parsed.errors.length ||
    parsed.options.noCheck ||
    parsed.projectReferences?.length ||
    parsed.fileNames.length > MAX_PREVIEW_FILES ||
    !parsed.fileNames.some((file) => /(?<!\.d)\.[cm]?tsx?$/i.test(file))
  )
    return;
  const host = ts.createCompilerHost(parsed.options);
  host.readFile = inputs.readFile;
  const program = ts.createProgram(parsed.fileNames, parsed.options, host);
  if (!inputs.isComplete()) return;
  // A plain compiler program provides diagnostics without loading plugins or running emit.
  return ts.getPreEmitDiagnostics(program).filter((diagnostic) => diagnostic.category === ts.DiagnosticCategory.Error);
}

function strictnessPreview(finding: Finding, root: string, entry: LoadedFile): FixResult | undefined {
  const { absolute, text } = entry;
  if (
    !isProductionTsconfig(root, path.relative(root, absolute)) ||
    GENERATED_HEADER.test(text.slice(0, CONFIG_HEADER_LENGTH))
  )
    return;
  const sourceFile = ts.parseJsonText(normalizeSlashes(absolute), text);
  const options = compilerOptionsOf(sourceFile, true);
  const strict = options ? objectProperties(options, 'strict') : [];
  const [property] = strict;
  if (strict.length !== 1 || !isFalse(property)) return;
  const location = sourceFile.getLineAndCharacterOfPosition(property.getStart(sourceFile));
  if (finding.line !== location.line + 1 || finding.column !== location.character + 1) return;
  const inputs = previewInputs(root);
  if (isSharedConfig(root, absolute, inputs.readFile) || !inputs.isComplete()) return;

  const start = property.initializer.getStart(sourceFile);
  const end = property.initializer.end;
  const before = typecheckConfig(absolute, text, inputs);
  if (!before) return;
  const after = typecheckConfig(absolute, text.slice(0, start) + 'true' + text.slice(end), inputs);
  if (!after) return;
  // Compiler messages can include local paths or source values from outside the scan inventory.
  const codes = after.slice(0, 3).map(({ code }) => `TS${code}`);
  const note = `Typecheck with TypeScript ${ts.version} (no files emitted): ${before.length} before, ${after.length} after.`;
  return {
    edits: [{ start, end, text: 'true' }],
    requiresReview: true,
    note: codes.length ? `${note}\nExample diagnostic codes include ${codes.join(', ')}.` : note,
  };
}

export { checkTsconfigStrictness, strictnessPreview };
